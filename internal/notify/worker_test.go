package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/telegram"
)

type fakeAttempt struct {
	attempts int
	next     time.Time
	lastErr  string
}

type fakeOutboxStore struct {
	rows          []OutboxRow
	expiredCutoff time.Time
	expiredCalls  int
	listLimit     int
	sent          []int64
	attempts      map[int64]fakeAttempt
}

func (f *fakeOutboxStore) ExpireOutboxBefore(_ context.Context, cutoff time.Time) (int64, error) {
	f.expiredCutoff = cutoff
	f.expiredCalls++
	return 0, nil
}

func (f *fakeOutboxStore) ListPendingOutboxLimit(_ context.Context, limit int) ([]OutboxRow, error) {
	f.listLimit = limit
	return f.rows, nil
}

func (f *fakeOutboxStore) MarkSent(_ context.Context, id int64) error {
	f.sent = append(f.sent, id)
	return nil
}

func (f *fakeOutboxStore) MarkAttempt(_ context.Context, id int64, attempts int, next time.Time, lastErr string) error {
	if f.attempts == nil {
		f.attempts = map[int64]fakeAttempt{}
	}
	f.attempts[id] = fakeAttempt{attempts: attempts, next: next, lastErr: lastErr}
	return nil
}

func okTelegram(t *testing.T, calls *int32) *telegram.Sender {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	t.Cleanup(ts.Close)
	return telegram.NewSender("token", ts.URL)
}

func TestWorker_RunOnce_SendsBatchAndExpiresOld(t *testing.T) {
	var calls int32
	store := &fakeOutboxStore{rows: []OutboxRow{
		{ID: 2, ChatID: 10, Body: "newest"},
		{ID: 1, ChatID: 11, Body: "older"},
	}}
	w := NewWorker(store, okTelegram(t, &calls))
	w.batchSize = 10
	w.chatInterval = 0

	if err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if calls != 2 {
		t.Fatalf("telegram calls=%d want 2", calls)
	}
	if len(store.sent) != 2 || store.sent[0] != 2 || store.sent[1] != 1 {
		t.Fatalf("sent=%v want [2 1]", store.sent)
	}
	if store.listLimit != 10 {
		t.Fatalf("list limit=%d want 10", store.listLimit)
	}
	if store.expiredCalls != 1 {
		t.Fatalf("expire calls=%d want 1", store.expiredCalls)
	}
	if age := time.Since(store.expiredCutoff); age < 59*time.Minute || age > 61*time.Minute {
		t.Fatalf("expire cutoff age=%v want ~1h", age)
	}
}

func TestWorker_RunOnce_PermanentErrorDropsRow(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	defer ts.Close()
	store := &fakeOutboxStore{rows: []OutboxRow{{ID: 7, ChatID: 999, Body: "x"}}}
	w := NewWorker(store, telegram.NewSender("token", ts.URL))
	w.chatInterval = 0

	if err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(store.sent) != 0 {
		t.Fatalf("permanent failure must not mark sent: %v", store.sent)
	}
	got := store.attempts[7]
	if got.attempts != outboxMaxAttempts {
		t.Fatalf("attempts=%d want %d", got.attempts, outboxMaxAttempts)
	}
}

func TestWorker_RunOnce_HonorsRetryAfterPause(t *testing.T) {
	var calls int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 60","parameters":{"retry_after":60}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer ts.Close()
	store := &fakeOutboxStore{rows: []OutboxRow{
		{ID: 3, ChatID: 10, Body: "a"},
		{ID: 2, ChatID: 10, Body: "b"},
		{ID: 1, ChatID: 10, Body: "c"},
	}}
	w := NewWorker(store, telegram.NewSender("token", ts.URL))
	w.chatInterval = 0

	if err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if calls != 1 {
		t.Fatalf("telegram calls=%d want 1 (halted by 429)", calls)
	}
	got := store.attempts[3]
	if got.attempts != 1 {
		t.Fatalf("attempts=%d want 1", got.attempts)
	}
	if d := time.Until(got.next); d < 55*time.Second {
		t.Fatalf("next attempt in %v, want >=60s", d)
	}

	if err := w.RunOnce(context.Background()); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if calls != 1 {
		t.Fatalf("paused worker must not send, calls=%d", calls)
	}
}
