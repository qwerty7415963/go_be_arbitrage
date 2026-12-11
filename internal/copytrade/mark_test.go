package copytrade

import (
	"context"
	"errors"
	"testing"
	"time"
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
