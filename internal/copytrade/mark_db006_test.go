package copytrade

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMarkStore_DB006_OptionsDefaultsAndOverride(t *testing.T) {
	f := fakeMids{m: map[string]string{}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f, MarkStoreOptions{RefreshInterval: 2 * time.Second, PersistInterval: 10 * time.Second})
	if s.interval != 2*time.Second {
		t.Fatalf("refresh interval = %v", s.interval)
	}
	if s.persistInterval != 10*time.Second {
		t.Fatalf("persist interval = %v", s.persistInterval)
	}
	if s.StaleAfter != 60*time.Second {
		t.Fatalf("stale after = %v", s.StaleAfter)
	}
	s2 := NewMarkStore(nil, vid, f, MarkStoreOptions{})
	if s2.interval != 5*time.Second || s2.persistInterval != 30*time.Second {
		t.Fatalf("defaults not applied: %v %v", s2.interval, s2.persistInterval)
	}
}

func TestMarkStore_DB006_DirtyIntervalAndCounters(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f)
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	persists := 0
	s.persistFn = func(_ context.Context, _ uuid.UUID, next map[string]MarkPoint, _ time.Time) error {
		persists++
		return nil
	}
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st := s.Stats()
	if st.Refreshes != 1 || st.Persists != 1 || st.Rows != 1 || st.Skipped != 0 || st.Errors != 0 {
		t.Fatalf("after first: %+v", st)
	}
	if st.Dirty || st.CacheCoins != 1 {
		t.Fatalf("dirty/cache: %+v", st)
	}
	if st.LastRefresh != base {
		t.Fatalf("lastRefresh = %v want %v", st.LastRefresh, base)
	}

	now = base.Add(5 * time.Second)
	f.m = map[string]string{"BTC": "101"}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st = s.Stats()
	if st.Refreshes != 2 || st.Persists != 1 || st.Skipped != 1 {
		t.Fatalf("debounced counters: %+v", st)
	}
	if !st.Dirty {
		t.Fatal("expected dirty after price change")
	}
	if st.LastPersist != base {
		t.Fatalf("lastPersist advanced early: %v", st.LastPersist)
	}

	now = base.Add(31 * time.Second)
	f.m = map[string]string{"BTC": "101"}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st = s.Stats()
	if st.Persists != 2 || st.Skipped != 1 || st.Dirty {
		t.Fatalf("due persist: %+v", st)
	}
	if st.LastPersist != base.Add(31*time.Second) {
		t.Fatalf("lastPersist not updated: %v", st.LastPersist)
	}
}

func TestMarkStore_DB006_PersistErrorRetainsDirty(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f)
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	s.persistFn = func(_ context.Context, _ uuid.UUID, _ map[string]MarkPoint, _ time.Time) error {
		return nil
	}
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	now = base.Add(31 * time.Second)
	errBoom := errors.New("db down")
	s.persistFn = func(context.Context, uuid.UUID, map[string]MarkPoint, time.Time) error {
		return errBoom
	}
	f.m = map[string]string{"BTC": "102"}
	if err := s.Refresh(ctx); !errors.Is(err, errBoom) {
		t.Fatalf("want persist error, got %v", err)
	}
	st := s.Stats()
	if st.Errors != 1 || st.Persists != 1 {
		t.Fatalf("counters: %+v", st)
	}
	if !st.Dirty {
		t.Fatal("dirty must be retained on error")
	}
	if st.LastPersist != base {
		t.Fatalf("lastPersist advanced on error: %v", st.LastPersist)
	}
	if p, ok := s.MarkPrice(ctx, "BTC"); !ok || p != 102 {
		t.Fatalf("cache must update: %v %v", p, ok)
	}
}

func TestMarkStore_DB006_PersistDeadlockRetries(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f)
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base.Add(31 * time.Second)
	s.now = func() time.Time { return now }
	ctx := context.Background()
	calls := 0
	s.persistFn = func(_ context.Context, _ uuid.UUID, _ map[string]MarkPoint, _ time.Time) error {
		calls++
		if calls < 3 {
			return &pgconn.PgError{Code: "40P01"}
		}
		return nil
	}
	// lastPersist zero initially, so first refresh persists
	f.m = map[string]string{"BTC": "100"}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("deadlock retries: calls=%d want 3", calls)
	}
	if s.Stats().Persists != 1 {
		t.Fatalf("persists=%d", s.Stats().Persists)
	}
}

func TestMarkStore_DB006_Staleness(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	s := NewMarkStore(nil, uuid.Nil, f)
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st := s.Stats()
	if st.Stale {
		t.Fatal("fresh cache must not be stale")
	}
	if st.StaleCoins != 0 {
		t.Fatalf("stale coins=%d", st.StaleCoins)
	}
	now = base.Add(61 * time.Second)
	st = s.Stats()
	if !st.Stale {
		t.Fatal("old cache must be stale")
	}
	if st.StaleCoins != 1 {
		t.Fatalf("stale coins=%d want 1", st.StaleCoins)
	}
	if st.StaleAfter != 60*time.Second {
		t.Fatalf("stale after=%v", st.StaleAfter)
	}
}

func TestMarkStore_DB006_SnapshotCacheFallback(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	s := NewMarkStore(nil, uuid.Nil, f)
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Snapshot(ctx, "BTC")
	if !ok || p.Price != 100 {
		t.Fatalf("snapshot cache: %v %v", p, ok)
	}
	if _, ok := s.Snapshot(ctx, "NOPE"); ok {
		t.Fatal("missing coin must be false")
	}
}

func TestMarkStore_DB006_SnapshotPrecedence(t *testing.T) {
	// Unit-level: with no DB pool, cache wins. DB precedence covered in integration.
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	s := NewMarkStore(nil, uuid.Nil, f)
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Snapshot(ctx, "BTC")
	if !ok || p.Price != 100 {
		t.Fatalf("got %v %v", p, ok)
	}
}

func TestMarkStore_DB006_DirtyIgnoresAt(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	vid := uuid.New()
	s := NewMarkStore(nil, vid, f)
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	ctx := context.Background()
	s.persistFn = func(_ context.Context, _ uuid.UUID, _ map[string]MarkPoint, _ time.Time) error {
		return nil
	}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// At changes (time advances) but price/source stay the same: dirty must remain false.
	now = base.Add(5 * time.Second)
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st := s.Stats()
	if st.Dirty {
		t.Fatal("dirty must ignore At-only changes")
	}
	if st.Skipped != 1 {
		t.Fatalf("skipped = %d want 1", st.Skipped)
	}
}

func TestMarkStore_DB006_SnapshotStaleCacheFallback(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	s := NewMarkStore(nil, uuid.Nil, f)
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base
	s.now = func() time.Time { return now }
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// Make cache stale; with no DB pool, Snapshot must still return stale cache.
	now = base.Add(61 * time.Second)
	p, ok := s.Snapshot(ctx, "BTC")
	if !ok || p.Price != 100 {
		t.Fatalf("stale cache fallback: %v %v", p, ok)
	}
}
