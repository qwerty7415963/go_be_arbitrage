package data

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/orderbook"
)

type fakeSnapshotSubscriber struct {
	mu           sync.Mutex
	channels     map[string]chan *orderbook.OrderBookSnapshot
	unsubscribed []string
}

func snapshotSubKey(venueID, instrumentID uuid.UUID) string {
	return venueID.String() + "/" + instrumentID.String()
}

func (f *fakeSnapshotSubscriber) Subscribe(venueID, instrumentID uuid.UUID) chan *orderbook.OrderBookSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.channels == nil {
		f.channels = map[string]chan *orderbook.OrderBookSnapshot{}
	}
	key := snapshotSubKey(venueID, instrumentID)
	ch := make(chan *orderbook.OrderBookSnapshot, 16)
	f.channels[key] = ch
	return ch
}

func (f *fakeSnapshotSubscriber) Unsubscribe(venueID, instrumentID uuid.UUID, ch chan *orderbook.OrderBookSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := snapshotSubKey(venueID, instrumentID)
	f.unsubscribed = append(f.unsubscribed, key)
	if existing, ok := f.channels[key]; ok && existing == ch {
		delete(f.channels, key)
		close(ch)
	}
}

func (f *fakeSnapshotSubscriber) send(t *testing.T, venueID, instrumentID uuid.UUID, snap *orderbook.OrderBookSnapshot) {
	t.Helper()
	f.mu.Lock()
	ch := f.channels[snapshotSubKey(venueID, instrumentID)]
	f.mu.Unlock()
	if ch == nil {
		t.Fatalf("no subscription channel for %s/%s", venueID, instrumentID)
	}
	ch <- snap
}

func orderBookSnapshot(venueID, instrumentID uuid.UUID, ts time.Time, levels int) *orderbook.OrderBookSnapshot {
	bids := make([]orderbook.PriceLevel, levels)
	asks := make([]orderbook.PriceLevel, levels)
	for i := 0; i < levels; i++ {
		bids[i] = orderbook.PriceLevel{Price: fmt.Sprintf("%.2f", 100-float64(i)), Quantity: fmt.Sprintf("%d", i+1)}
		asks[i] = orderbook.PriceLevel{Price: fmt.Sprintf("%.2f", 101+float64(i)), Quantity: fmt.Sprintf("%d", i+1)}
	}
	return &orderbook.OrderBookSnapshot{
		VenueID: venueID, InstrumentID: instrumentID, Bids: bids, Asks: asks, Timestamp: ts,
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

func TestRecorderService_BackgroundSnapshotsTradesAndRetention(t *testing.T) {
	store := NewMemoryOrderFlow()
	sub := &fakeSnapshotSubscriber{}
	svc, err := NewRecorderService(store, sub)
	if err != nil {
		t.Fatalf("NewRecorderService: %v", err)
	}
	venueID, instrumentID := uuid.New(), uuid.New()
	if err := svc.AddSubscription(RecorderSubscription{
		VenueID: venueID, InstrumentID: instrumentID, Symbol: "BTCUSDT", Depth: 2, Interval: 5 * time.Second,
	}); err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	if err := svc.AddSubscription(RecorderSubscription{
		VenueID: venueID, InstrumentID: instrumentID, Symbol: "BTCUSDT", Depth: 2, Interval: 5 * time.Second,
	}); err == nil {
		t.Fatalf("duplicate subscription should fail")
	}
	if err := svc.AddSubscription(RecorderSubscription{
		VenueID: venueID, InstrumentID: uuid.New(), Symbol: "ETHUSDT", Depth: 2, Interval: 2 * time.Second,
	}); err == nil {
		t.Fatalf("interval below 5s should fail")
	}
	if svc.SubscriptionCount() != 1 {
		t.Fatalf("subscription count=%d want 1", svc.SubscriptionCount())
	}

	ctx := context.Background()
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	base := time.Date(2023, 11, 14, 0, 0, 0, 0, time.UTC)
	sub.send(t, venueID, instrumentID, orderBookSnapshot(venueID, instrumentID, base, 3))
	sub.send(t, venueID, instrumentID, orderBookSnapshot(venueID, instrumentID, base.Add(2*time.Second), 3))
	sub.send(t, venueID, instrumentID, orderBookSnapshot(venueID, instrumentID, base.Add(5*time.Second), 3))
	waitFor(t, 2*time.Second, func() bool {
		snap, err := store.LatestBookAt(context.Background(), venueID, "BTCUSDT", base.Add(5*time.Second))
		return err == nil && snap != nil && snap.TS.Equal(base.Add(5*time.Second))
	}, "two throttled snapshots")
	latest, err := store.LatestBookAt(ctx, venueID, "BTCUSDT", base.Add(5*time.Second))
	if err != nil || latest == nil || len(latest.Bids) != 2 || len(latest.Asks) != 2 {
		t.Fatalf("latest snapshot depth mismatch: %+v err=%v", latest, err)
	}
	if latest.Bids[0].Price != 100 || latest.Bids[1].Price != 99 || latest.Asks[1].Price != 102 {
		t.Fatalf("top-2 levels mismatch: %+v", latest)
	}
	throttled, err := store.LatestBookAt(ctx, venueID, "BTCUSDT", base.Add(2*time.Second))
	if err != nil || throttled == nil || !throttled.TS.Equal(base) {
		t.Fatalf("snapshot at +2s should be throttled (latest=%v err=%v)", throttled, err)
	}

	n, err := svc.RecordTrades(ctx, []TapeTrade{
		{VenueID: venueID, Symbol: "BTCUSDT", TS: base, Price: 100, Qty: 1, Side: "BUY", Aggressor: true},
		{VenueID: venueID, Symbol: "BTCUSDT", TS: base.Add(5 * time.Second), Price: 101, Qty: 2, Side: "sell", Aggressor: false},
	})
	if err != nil || n != 2 {
		t.Fatalf("RecordTrades n=%d err=%v", n, err)
	}
	rows, err := store.ListTapeRange(ctx, venueID, "BTCUSDT", base, base.Add(5*time.Second), 0)
	if err != nil || len(rows) != 2 || rows[0].Side != "buy" || !rows[0].Aggressor || rows[1].Side != "sell" || rows[1].Aggressor {
		t.Fatalf("trade tape mismatch: %+v err=%v", rows, err)
	}
	if _, err := svc.RecordTrades(ctx, []TapeTrade{{VenueID: venueID, Symbol: "BTCUSDT", TS: base, Price: 1, Qty: 1, Side: "hold"}}); err == nil {
		t.Fatalf("invalid trade side should fail")
	}

	snaps, tapes, err := svc.RunRetention(ctx, base.Add(20*time.Second), 15*time.Second)
	if err != nil {
		t.Fatalf("RunRetention: %v", err)
	}
	if snaps != 1 || tapes != 1 {
		t.Fatalf("retention snaps=%d tapes=%d want 1/1", snaps, tapes)
	}
	remaining, _ := store.ListTapeRange(ctx, venueID, "BTCUSDT", base, base.Add(20*time.Second), 0)
	if len(remaining) != 1 || !remaining[0].TS.Equal(base.Add(5*time.Second)) {
		t.Fatalf("remaining tape=%+v", remaining)
	}

	svc.Stop()
	svc.Stop() // idempotent
	sub.mu.Lock()
	unsub := append([]string(nil), sub.unsubscribed...)
	sub.mu.Unlock()
	if len(unsub) != 1 {
		t.Fatalf("unsubscribe calls=%d want 1", len(unsub))
	}

	// Add subscription after stop resumes on Start.
	otherInst := uuid.New()
	if err := svc.AddSubscription(RecorderSubscription{
		VenueID: venueID, InstrumentID: otherInst, Symbol: "ETHUSDT", Depth: 1, Interval: 5 * time.Second,
	}); err != nil {
		t.Fatalf("AddSubscription after stop: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("restart: %v", err)
	}
	sub.send(t, venueID, otherInst, orderBookSnapshot(venueID, otherInst, base, 2))
	waitFor(t, 2*time.Second, func() bool {
		snap, err := store.LatestBookAt(context.Background(), venueID, "ETHUSDT", base)
		return err == nil && snap != nil && len(snap.Bids) == 1
	}, "post-restart snapshot")
	svc.Stop()
}

func TestRecorderService_ConfigurationErrors(t *testing.T) {
	if _, err := NewRecorderService(nil, nil); err == nil {
		t.Fatalf("nil store should fail")
	}
	svc, err := NewRecorderService(NewMemoryOrderFlow(), nil)
	if err != nil {
		t.Fatalf("NewRecorderService: %v", err)
	}
	if err := svc.AddSubscription(RecorderSubscription{VenueID: uuid.New(), InstrumentID: uuid.New(), Symbol: "BTCUSDT"}); err != nil {
		t.Fatalf("default depth/interval should be valid: %v", err)
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start without subscriber: %v", err)
	}
	svc.Stop()
	if _, _, err := svc.RunRetention(context.Background(), time.Now(), 0); err == nil {
		t.Fatalf("zero maxAge should fail")
	}
}
