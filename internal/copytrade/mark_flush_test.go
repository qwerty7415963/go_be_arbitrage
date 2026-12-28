package copytrade

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// db005Mids is a goroutine-safe MidsFetcher for Start/drain tests.
type db005Mids struct {
	mu sync.Mutex
	m  map[string]string
}

func (d *db005Mids) FetchAllMids(context.Context) (map[string]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]string, len(d.m))
	for k, v := range d.m {
		out[k] = v
	}
	return out, nil
}

func (d *db005Mids) set(coin, price string) {
	d.mu.Lock()
	d.m[coin] = price
	d.mu.Unlock()
}

// DB-005 AC4: Flush persists a dirty snapshot immediately, bypassing
// persistInterval; a clean snapshot is a no-op.
func TestMarkStore_DB005_Flush_BypassesIntervalWhenDirty(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f, MarkStoreOptions{
		RefreshInterval: time.Hour, PersistInterval: time.Hour,
	})
	base := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }

	var mu sync.Mutex
	var persisted []float64
	s.persistFn = func(_ context.Context, _ uuid.UUID, next map[string]MarkPoint, _ time.Time) error {
		mu.Lock()
		defer mu.Unlock()
		persisted = append(persisted, next["BTC"].Price)
		return nil
	}
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if st := s.Stats(); st.Persists != 1 || st.Dirty {
		t.Fatalf("after first refresh: %+v", st)
	}

	// Clean Flush: no write.
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if st := s.Stats(); st.Persists != 1 {
		t.Fatalf("Flush on clean store persisted: %+v", st)
	}

	// Dirty within interval: Refresh skips, Flush must persist now.
	now = base.Add(5 * time.Second)
	f.m = map[string]string{"BTC": "101"}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if st := s.Stats(); st.Persists != 1 || !st.Dirty || st.Skipped != 1 {
		t.Fatalf("expected debounced dirty snapshot: %+v", st)
	}
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	st := s.Stats()
	if st.Persists != 2 || st.Dirty {
		t.Fatalf("Flush must persist dirty snapshot: %+v", st)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(persisted) != 2 || persisted[1] != 101 {
		t.Fatalf("persisted prices = %v, want [100 101]", persisted)
	}
}

// DB-005 AC4: Flush persists when the store was never persisted, even if not
// marked dirty; errors keep dirty state and do not bump Persists.
func TestMarkStore_DB005_Flush_NeverPersistedAndError(t *testing.T) {
	f := &fakeMids{m: map[string]string{}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f) // PersistInterval defaults to 30s
	var mu sync.Mutex
	calls := 0
	failNext := false
	s.persistFn = func(_ context.Context, _ uuid.UUID, _ map[string]MarkPoint, _ time.Time) error {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if failNext {
			return errors.New("db down")
		}
		return nil
	}
	s.mu.Lock()
	s.marks = map[string]MarkPoint{
		"BTC": {Price: 100, At: time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), Source: "test"},
	}
	s.mu.Unlock()

	ctx := context.Background()
	if err := s.Flush(ctx); err != nil {
		t.Fatalf("Flush never-persisted store: %v", err)
	}
	if st := s.Stats(); st.Persists != 1 || st.Dirty {
		t.Fatalf("stats after Flush: %+v", st)
	}

	// Dirty + error: Flush returns the error, dirty retained, persists unchanged.
	s.mu.Lock()
	s.marks["BTC"] = MarkPoint{Price: 105, At: time.Now().UTC(), Source: "test"}
	s.dirty = true
	s.mu.Unlock()
	failNext = true
	if err := s.Flush(ctx); err == nil {
		t.Fatal("Flush error not returned")
	}
	if st := s.Stats(); st.Persists != 1 || !st.Dirty || st.Errors != 1 {
		t.Fatalf("stats after failed Flush: %+v", st)
	}
}

// DB-005 AC4: Start flushes dirty marks on cancel with a detached ctx, then
// closes Done.
func TestMarkStore_DB005_Start_FlushesOnCancelAndClosesDone(t *testing.T) {
	f := &db005Mids{m: map[string]string{"BTC": "100"}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f, MarkStoreOptions{
		RefreshInterval: 10 * time.Millisecond, PersistInterval: time.Hour,
	})

	type persistCall struct {
		price  float64
		ctxErr error
	}
	var mu sync.Mutex
	var calls []persistCall
	s.persistFn = func(ctx context.Context, _ uuid.UUID, next map[string]MarkPoint, _ time.Time) error {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, persistCall{price: next["BTC"].Price, ctxErr: ctx.Err()})
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		s.Start(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("Start did not refresh/persist")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-s.Done():
		cancel()
		t.Fatal("Done closed before ctx cancel")
	default:
	}

	// Price changes within persistInterval → dirty, not persisted yet.
	f.set("BTC", "105")
	deadline = time.Now().Add(2 * time.Second)
	for {
		if s.Stats().Dirty {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("store never became dirty: %+v", s.Stats())
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case <-s.Done():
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
	if len(calls) != 2 {
		t.Fatalf("persist calls = %d, want 2 (%+v)", len(calls), calls)
	}
	if calls[1].price != 105 {
		t.Errorf("final flush price = %v, want 105", calls[1].price)
	}
	if calls[1].ctxErr != nil {
		t.Errorf("final flush used cancelled ctx: %v", calls[1].ctxErr)
	}
	if st := s.Stats(); st.Persists != 2 || st.Dirty {
		t.Errorf("stats after final flush: %+v", st)
	}
}
