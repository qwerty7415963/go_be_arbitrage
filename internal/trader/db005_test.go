package trader

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func db005DeadlockErr() error { return &pgconn.PgError{Code: "40P01"} }

func db005Event(key, market string, at time.Time) WalletEventInput {
	return WalletEventInput{
		Market: market, EventType: "fill", SizeDelta: 1,
		OccurredAt: at, DedupKey: key,
	}
}

// DB-005 AC2: same dedup_key + same occurred_at (microsecond UTC) keeps only
// the first occurrence.
func TestDedupWalletEventBatch_SameKeySameTime(t *testing.T) {
	base := time.Date(2026, 12, 28, 10, 0, 0, 123456000, time.UTC)
	otherZone := time.FixedZone("UTC+7", 7*3600)
	evs := []WalletEventInput{
		db005Event("k1", "FIRST", base),
		db005Event("k1", "DUP_EXACT", base),
		db005Event("k1", "DUP_ZONE", base.In(otherZone)),
		db005Event("k1", "DUP_SUBMICRO", base.Add(400*time.Nanosecond)),
		db005Event("k2", "OTHER_KEY", base),
	}
	got := dedupWalletEventBatch(evs)
	if len(got) != 2 {
		t.Fatalf("dedup len = %d, want 2 (%+v)", len(got), got)
	}
	if got[0].DedupKey != "k1" || got[0].Market != "FIRST" {
		t.Errorf("first kept = %+v, want k1/FIRST", got[0])
	}
	if got[1].DedupKey != "k2" || got[1].Market != "OTHER_KEY" {
		t.Errorf("second kept = %+v, want k2/OTHER_KEY", got[1])
	}
}

// DB-005 AC2: same dedup_key with different occurred_at (microsecond) is kept.
func TestDedupWalletEventBatch_SameKeyDifferentTimeKept(t *testing.T) {
	base := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	evs := []WalletEventInput{
		db005Event("k", "A", base),
		db005Event("k", "B", base.Add(time.Microsecond)),
		db005Event("k", "C", base.Add(-time.Microsecond)),
	}
	got := dedupWalletEventBatch(evs)
	if len(got) != 3 {
		t.Fatalf("dedup len = %d, want 3 (%+v)", len(got), got)
	}
	for i, want := range []string{"A", "B", "C"} {
		if got[i].Market != want {
			t.Errorf("got[%d].Market = %q, want %q", i, got[i].Market, want)
		}
	}
}

// DB-005 AC2: nil/empty safe, first occurrence kept, stable order.
func TestDedupWalletEventBatch_EmptyAndStableOrder(t *testing.T) {
	if got := dedupWalletEventBatch(nil); len(got) != 0 {
		t.Errorf("nil input: len = %d, want 0", len(got))
	}
	if got := dedupWalletEventBatch([]WalletEventInput{}); len(got) != 0 {
		t.Errorf("empty input: len = %d, want 0", len(got))
	}
	base := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	evs := []WalletEventInput{
		db005Event("k1", "M1", base),
		db005Event("k2", "M2", base),
		db005Event("k1", "DUP", base),
		db005Event("k3", "M3", base),
		db005Event("k2", "M2B", base.Add(time.Microsecond)),
		db005Event("k1", "LATE", base.Add(time.Hour)),
	}
	got := dedupWalletEventBatch(evs)
	wantMarkets := []string{"M1", "M2", "M3", "M2B", "LATE"}
	if len(got) != len(wantMarkets) {
		t.Fatalf("dedup len = %d, want %d (%+v)", len(got), len(wantMarkets), got)
	}
	for i, want := range wantMarkets {
		if got[i].Market != want {
			t.Errorf("got[%d].Market = %q, want %q (order must be stable)", i, got[i].Market, want)
		}
	}
	// Input slice must not be mutated.
	if len(evs) != 6 || evs[2].Market != "DUP" {
		t.Errorf("input mutated: %+v", evs)
	}
}

// DB-005 AC1: retryDeadlock increments WriteRetries on each deadlock retry and
// WriteRetriesExhausted when all attempts are exhausted (delta-based).
func TestRetryDeadlock_Counters(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, SyncOptions{})
	base := svc.Stats()

	calls := 0
	err := retryDeadlock(context.Background(), 3, func() error {
		calls++
		if calls == 1 {
			return db005DeadlockErr()
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("transient deadlock: err=%v calls=%d, want nil/2", err, calls)
	}
	afterOK := svc.Stats()
	if d := afterOK.WriteRetries - base.WriteRetries; d != 1 {
		t.Errorf("WriteRetries delta after 1 retry = %d, want 1", d)
	}
	if d := afterOK.WriteRetriesExhausted - base.WriteRetriesExhausted; d != 0 {
		t.Errorf("WriteRetriesExhausted delta after success = %d, want 0", d)
	}

	calls = 0
	err = retryDeadlock(context.Background(), 3, func() error {
		calls++
		return db005DeadlockErr()
	})
	if err == nil || calls != 3 {
		t.Fatalf("exhausted deadlock: err=%v calls=%d, want err/3", err, calls)
	}
	afterExhaust := svc.Stats()
	if d := afterExhaust.WriteRetries - afterOK.WriteRetries; d != 2 {
		t.Errorf("WriteRetries delta on exhausted path = %d, want 2 (two retries)", d)
	}
	if d := afterExhaust.WriteRetriesExhausted - afterOK.WriteRetriesExhausted; d != 1 {
		t.Errorf("WriteRetriesExhausted delta = %d, want 1", d)
	}

	calls = 0
	err = retryDeadlock(context.Background(), 3, func() error {
		calls++
		return errors.New("non-deadlock boom")
	})
	if err == nil || calls != 1 {
		t.Fatalf("non-deadlock: err=%v calls=%d, want err/1", err, calls)
	}
	afterPlain := svc.Stats()
	if afterPlain.WriteRetries != afterExhaust.WriteRetries ||
		afterPlain.WriteRetriesExhausted != afterExhaust.WriteRetriesExhausted {
		t.Errorf("non-deadlock changed retry counters: %+v -> %+v", afterExhaust, afterPlain)
	}
}

// DB-005 AC1/AC4: SyncOptions.DrainTimeout defaults to 10s.
func TestSyncOptions_DrainTimeoutDefault(t *testing.T) {
	if got := DefaultSyncOptions().DrainTimeout; got != 10*time.Second {
		t.Errorf("DefaultSyncOptions().DrainTimeout = %v, want 10s", got)
	}
	if got := (SyncOptions{}).withDefaults().DrainTimeout; got != 10*time.Second {
		t.Errorf("withDefaults().DrainTimeout = %v, want 10s", got)
	}
}

// DB-005 AC4: Start closes Done on ctx cancel and stops launching work.
func TestSyncService_Start_ClosesDoneOnCancel(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, DefaultSyncOptions())
	var calls atomic.Int64
	svc.syncAllFn = func(ctx context.Context, now time.Time) (int, int) {
		calls.Add(1)
		return 0, 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		svc.Start(ctx, 10*time.Millisecond)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() < 1 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("Start did not invoke a sync pass")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-svc.Done():
		cancel()
		t.Fatal("Done closed before ctx cancel")
	default:
	}

	cancel()
	select {
	case <-svc.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done not closed within 2s after cancel")
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return after cancel")
	}
	n := calls.Load()
	time.Sleep(60 * time.Millisecond)
	if got := calls.Load(); got != n {
		t.Errorf("sync passes launched after cancel: %d -> %d", n, got)
	}
}

// DB-005 AC4: on cancel the in-flight pass keeps a live worker ctx bounded by
// DrainTimeout; Done closes only after the drain bound expires.
func TestSyncService_Start_DrainAbortsAfterTimeout(t *testing.T) {
	opts := DefaultSyncOptions()
	opts.DrainTimeout = 150 * time.Millisecond
	svc := NewSyncService(nil, nil, uuid.Nil, opts)

	started := make(chan struct{})
	workerErr := make(chan error, 1)
	var once sync.Once
	svc.syncAllFn = func(ctx context.Context, now time.Time) (int, int) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		workerErr <- ctx.Err()
		return 1, 0
	}
	parent, cancel := context.WithCancel(context.Background())
	go svc.Start(parent, time.Hour)

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("Start did not invoke the in-flight pass")
	}

	cancelAt := time.Now()
	cancel()

	// In-flight pass must NOT see parent cancellation immediately.
	select {
	case err := <-workerErr:
		t.Fatalf("in-flight worker ctx ended early after parent cancel: %v", err)
	case <-svc.Done():
		t.Fatalf("Done closed after %v, drain did not wait for in-flight pass", time.Since(cancelAt))
	case <-time.After(40 * time.Millisecond):
	}

	select {
	case <-svc.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done not closed within 2s after drain timeout")
	}
	if elapsed := time.Since(cancelAt); elapsed < opts.DrainTimeout {
		t.Errorf("Done closed after %v, before DrainTimeout %v", elapsed, opts.DrainTimeout)
	}
	select {
	case err := <-workerErr:
		if err == nil {
			t.Error("worker ctx err = nil after drain abort")
		}
	case <-time.After(time.Second):
		t.Error("in-flight pass did not observe ctx end after drain abort")
	}
}

// DB-005 AC3: OldestPendingAge is 0 when empty, else the age of the oldest
// pending event.
func TestWSHarvestStats_OldestPendingAge(t *testing.T) {
	svc := NewWSHarvestService(nil, uuid.Nil, 500, time.Hour)
	if got := svc.Stats().OldestPendingAge; got != 0 {
		t.Errorf("empty pending: OldestPendingAge = %v, want 0", got)
	}
	now := time.Now().UTC()
	svc.mu.Lock()
	svc.pending["0x"+strings.Repeat("a", 40)] = now.Add(-10 * time.Minute)
	svc.pending["0x"+strings.Repeat("b", 40)] = now.Add(-2 * time.Minute)
	svc.mu.Unlock()
	got := svc.Stats().OldestPendingAge
	if got < 9*time.Minute+50*time.Second || got > 10*time.Minute+5*time.Second {
		t.Errorf("OldestPendingAge = %v, want ~10m", got)
	}
}

// DB-005 AC4: on cancel Start merges/flushes pending with a detached, bounded
// ctx and then closes Done.
func TestWSHarvest_Start_DrainsQueueOnCancel(t *testing.T) {
	svc := NewWSHarvestService(nil, uuid.New(), 500, time.Hour)
	svc.logf = func(string, ...any) {}

	type flushCall struct {
		addrs   []string
		times   []time.Time
		ctxErr  error
		hasDead bool
	}
	var mu sync.Mutex
	var calls []flushCall
	svc.persistFn = func(ctx context.Context, _ uuid.UUID, addrs []string, times []time.Time) error {
		_, hasDeadline := ctx.Deadline()
		mu.Lock()
		calls = append(calls, flushCall{
			addrs:   append([]string(nil), addrs...),
			times:   append([]time.Time(nil), times...),
			ctxErr:  ctx.Err(),
			hasDead: hasDeadline,
		})
		mu.Unlock()
		return nil
	}

	base := time.Now().UTC().Truncate(time.Second)
	a := "0x" + strings.Repeat("a", 40)
	b := "0x" + strings.Repeat("b", 40)
	svc.Submit([]WSTradeEvent{
		{Coin: "BTC", Time: base.Add(-5 * time.Minute), Buyer: a, Seller: ""},
		{Coin: "BTC", Time: base.Add(-2 * time.Minute), Buyer: b, Seller: ""},
	})

	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		svc.Start(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for svc.Stats().Pending != 2 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("queued events not merged into pending: %+v", svc.Stats())
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-svc.Done():
		cancel()
		t.Fatal("Done closed before ctx cancel")
	default:
	}

	cancel()
	select {
	case <-svc.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done not closed within 2s after cancel")
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return after cancel")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("drain flush calls = %d, want 1", len(calls))
	}
	if calls[0].ctxErr != nil {
		t.Errorf("drain flush used cancelled ctx: %v", calls[0].ctxErr)
	}
	if !calls[0].hasDead {
		t.Error("drain flush ctx has no deadline (must be bounded timeout)")
	}
	gotAddrs := map[string]bool{}
	for _, ad := range calls[0].addrs {
		gotAddrs[ad] = true
	}
	if len(calls[0].addrs) != 2 || !gotAddrs[a] || !gotAddrs[b] {
		t.Errorf("drain flush addrs = %v, want %s and %s", calls[0].addrs, a, b)
	}
	if st := svc.Stats(); st.Pending != 0 || st.Flushes != 1 {
		t.Errorf("stats after drain = %+v, want Pending=0 Flushes=1", st)
	}
}
