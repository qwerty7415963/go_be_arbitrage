package copytrade

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeMids struct {
	m   map[string]string
	err error
}

func (f fakeMids) FetchAllMids(context.Context) (map[string]string, error) { return f.m, f.err }

func TestMarkStore_RefreshAndRead(t *testing.T) {
	s := NewMarkStore(nil, [16]byte{}, fakeMids{m: map[string]string{"btc": "100.5", "ETH": "bad", "SOL": "-1"}})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p, ok := s.MarkPrice(context.Background(), "BTC"); !ok || p != 100.5 {
		t.Fatalf("BTC=%v ok=%v", p, ok)
	}
	if _, ok := s.MarkPrice(context.Background(), "ETH"); ok {
		t.Fatal("invalid mid must be ignored")
	}
	if _, ok := s.MarkPrice(context.Background(), "SOL"); ok {
		t.Fatal("non-positive mid must be ignored")
	}
}

func TestMarkStore_RefreshErrorKeepsCache(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	s := NewMarkStore(nil, [16]byte{}, f)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	f2 := fakeMids{err: errors.New("down")}
	s.fetcher = f2
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	if p, ok := s.MarkPrice(context.Background(), "BTC"); !ok || p != 100 {
		t.Fatalf("cache must survive failure, got %v %v", p, ok)
	}
}

func TestMarkStore_PersistDebounceAndRetry(t *testing.T) {
	f := &fakeMids{m: map[string]string{"BTC": "100", "ETH": "200"}}
	s := NewMarkStore(nil, uuid.New(), f)
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	persists := 0
	var lastCoins int
	s.persistFn = func(_ context.Context, _ uuid.UUID, next map[string]MarkPoint, _ time.Time) error {
		persists++
		lastCoins = len(next)
		return nil
	}
	ctx := context.Background()
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if persists != 1 || lastCoins != 2 {
		t.Fatalf("first refresh must persist all coins: persists=%d coins=%d", persists, lastCoins)
	}
	now = now.Add(5 * time.Second)
	f.m = map[string]string{"BTC": "101", "ETH": "201", "SOL": "50"}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if persists != 1 {
		t.Fatalf("refresh inside 30s must not persist: persists=%d", persists)
	}
	if p, ok := s.MarkPrice(ctx, "SOL"); !ok || p != 50 {
		t.Fatalf("cache must refresh even when persist is debounced: %v %v", p, ok)
	}
	now = now.Add(30 * time.Second)
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if persists != 2 || lastCoins != 3 {
		t.Fatalf("refresh at 30s must persist all coins: persists=%d coins=%d", persists, lastCoins)
	}

	// DB error must not poison the cache and must retry on the next tick.
	errBoom := errors.New("db down")
	s.persistFn = func(context.Context, uuid.UUID, map[string]MarkPoint, time.Time) error {
		persists++
		return errBoom
	}
	now = now.Add(30 * time.Second)
	f.m = map[string]string{"BTC": "102"}
	if err := s.Refresh(ctx); !errors.Is(err, errBoom) {
		t.Fatalf("want persist error, got %v", err)
	}
	if p, ok := s.MarkPrice(ctx, "BTC"); !ok || p != 102 {
		t.Fatalf("cache must update despite persist error: %v %v", p, ok)
	}
	if persists != 3 {
		t.Fatalf("persist attempts = %d, want 3", persists)
	}
	f.m = map[string]string{"BTC": "103"}
	s.persistFn = func(_ context.Context, _ uuid.UUID, next map[string]MarkPoint, _ time.Time) error {
		persists++
		return nil
	}
	if err := s.Refresh(ctx); err != nil {
		t.Fatalf("retry next tick must persist: %v", err)
	}
	if persists != 4 {
		t.Fatalf("retry must attempt persist immediately: persists=%d", persists)
	}
}

func TestMarkStale(t *testing.T) {
	now := time.Now()
	if MarkStale(MarkPoint{At: now.Add(-61 * time.Second)}, now, 60*time.Second) != true {
		t.Fatal("61s must be stale")
	}
	if MarkStale(MarkPoint{At: now.Add(-59 * time.Second)}, now, 60*time.Second) != false {
		t.Fatal("59s must be fresh")
	}
	if MarkStale(MarkPoint{}, now, 60*time.Second) != true {
		t.Fatal("missing timestamp must be stale")
	}
}
