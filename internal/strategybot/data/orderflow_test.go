package data

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/orderbook"
)

func TestOrderFlowRecorder_SnapshotTopNAndInterval(t *testing.T) {
	store := NewMemoryOrderFlow()
	venueID := uuid.New()
	rec, err := NewOrderFlowRecorder(RecorderConfig{
		VenueID: venueID, Symbol: "BTCUSDT", Depth: 3, Interval: 5 * time.Second, Store: store,
	})
	if err != nil {
		t.Fatalf("NewOrderFlowRecorder: %v", err)
	}
	base := time.Date(2023, 11, 14, 0, 0, 0, 0, time.UTC)
	bids := []BookLevel{{100, 1}, {99.5, 2}, {99, 3}, {98.5, 4}, {98, 5}}
	asks := []BookLevel{{100.5, 1}, {101, 2}, {101.5, 3}, {102, 4}, {102.5, 5}}
	ctx := context.Background()

	stored, err := rec.RecordSnapshot(ctx, base, bids, asks)
	if err != nil || !stored {
		t.Fatalf("first snapshot: stored=%v err=%v", stored, err)
	}
	snap, err := store.LatestBookAt(ctx, venueID, "BTCUSDT", base)
	if err != nil || snap == nil {
		t.Fatalf("LatestBookAt: snap=%v err=%v", snap, err)
	}
	if len(snap.Bids) != 3 || len(snap.Asks) != 3 {
		t.Fatalf("depth not respected: bids=%d asks=%d", len(snap.Bids), len(snap.Asks))
	}
	if snap.Bids[2].Price != 99 || snap.Asks[2].Price != 101.5 {
		t.Fatalf("top-N levels mismatch: %+v", snap)
	}

	stored, err = rec.RecordSnapshot(ctx, base.Add(2*time.Second), bids, asks)
	if err != nil || stored {
		t.Fatalf("2s later must be throttled: stored=%v err=%v", stored, err)
	}
	stored, err = rec.RecordSnapshot(ctx, base.Add(4*time.Second), bids, asks)
	if err != nil || stored {
		t.Fatalf("4s after base must be throttled: stored=%v err=%v", stored, err)
	}
	stored, err = rec.RecordSnapshot(ctx, base.Add(5*time.Second), bids, asks)
	if err != nil || !stored {
		t.Fatalf("5s later must record: stored=%v err=%v", stored, err)
	}
	stored, err = rec.RecordSnapshot(ctx, base.Add(4*time.Second), bids, asks)
	if err != nil || stored {
		t.Fatalf("out-of-order snapshot must be skipped: stored=%v err=%v", stored, err)
	}
	snapAt, err := store.LatestBookAt(ctx, venueID, "BTCUSDT", base.Add(5*time.Second))
	if err != nil || snapAt == nil || snapAt.TS != base.Add(5*time.Second) {
		t.Fatalf("latest snapshot ts=%v err=%v", snapAt, err)
	}
}

func TestOrderFlowRecorder_ConfigValidation(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryOrderFlow()
	if _, err := NewOrderFlowRecorder(RecorderConfig{Symbol: "BTCUSDT", Store: store}); err != nil {
		// defaults (depth 10, interval 5s) are valid
		t.Fatalf("default config should be valid: %v", err)
	}
	if _, err := NewOrderFlowRecorder(RecorderConfig{Symbol: "BTCUSDT"}); err == nil {
		t.Fatalf("nil store should fail")
	}
	if _, err := NewOrderFlowRecorder(RecorderConfig{Store: store}); err == nil {
		t.Fatalf("empty symbol should fail")
	}
	if _, err := NewOrderFlowRecorder(RecorderConfig{Symbol: "BTCUSDT", Store: store, Depth: -1}); err == nil {
		t.Fatalf("negative depth should fail")
	}
	if _, err := NewOrderFlowRecorder(RecorderConfig{Symbol: "BTCUSDT", Store: store, Interval: 2 * time.Second}); err == nil {
		t.Fatalf("interval below 5s should fail")
	}
	if _, err := NewOrderFlowRecorder(RecorderConfig{Symbol: "BTCUSDT", Store: store, Interval: 11 * time.Second}); err == nil {
		t.Fatalf("interval above 10s should fail")
	}
	rec, err := NewOrderFlowRecorder(RecorderConfig{Symbol: "BTCUSDT", Store: store, Interval: 10 * time.Second, Depth: 2})
	if err != nil {
		t.Fatalf("10s interval should be valid: %v", err)
	}
	base := time.Now().UTC()
	if stored, err := rec.RecordSnapshot(ctx, base, []BookLevel{{1, 1}}, []BookLevel{{2, 1}}); err != nil || !stored {
		t.Fatalf("record with Now default: %v", err)
	}
}

func TestOrderFlowRecorder_SnapshotFromOrderBook(t *testing.T) {
	book := &orderbook.OrderBook{
		LastUpdate: time.Date(2023, 11, 14, 1, 0, 0, 0, time.UTC),
		Bids: []orderbook.PriceLevel{
			{Price: "100.5", Quantity: "1.5"}, {Price: "100", Quantity: "2"}, {Price: "99.5", Quantity: "3"},
		},
		Asks: []orderbook.PriceLevel{
			{Price: "101", Quantity: "1"}, {Price: "101.5", Quantity: "2"}, {Price: "102", Quantity: "3"},
		},
	}
	bids, asks, err := SnapshotFromOrderBook(book, 2)
	if err != nil {
		t.Fatalf("SnapshotFromOrderBook: %v", err)
	}
	if len(bids) != 2 || len(asks) != 2 || bids[0].Price != 100.5 || asks[1].Qty != 2 {
		t.Fatalf("conversion mismatch: bids=%+v asks=%+v", bids, asks)
	}
	if _, _, err := SnapshotFromOrderBook(nil, 2); err == nil {
		t.Fatalf("nil book should error")
	}
	bad := &orderbook.OrderBook{Bids: []orderbook.PriceLevel{{Price: "x", Quantity: "1"}}}
	if _, _, err := SnapshotFromOrderBook(bad, 2); err == nil {
		t.Fatalf("invalid price should error")
	}
	store := NewMemoryOrderFlow()
	venueID := uuid.New()
	rec, err := NewOrderFlowRecorder(RecorderConfig{VenueID: venueID, Symbol: "BTCUSDT", Depth: 2, Store: store})
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}
	stored, err := rec.RecordSnapshotFromBook(context.Background(), book)
	if err != nil || !stored {
		t.Fatalf("RecordSnapshotFromBook: stored=%v err=%v", stored, err)
	}
	snap, err := store.LatestBookAt(context.Background(), venueID, "BTCUSDT", book.LastUpdate)
	if err != nil || snap == nil || len(snap.Bids) != 2 {
		t.Fatalf("stored book snapshot mismatch: %+v err=%v", snap, err)
	}
}

func TestOrderFlowRecorder_TradeTapeAggressor(t *testing.T) {
	store := NewMemoryOrderFlow()
	venueID := uuid.New()
	rec, err := NewOrderFlowRecorder(RecorderConfig{VenueID: venueID, Symbol: "BTCUSDT", Store: store})
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}
	base := time.Date(2023, 11, 14, 0, 0, 0, 0, time.UTC)
	n, err := rec.RecordTrades(context.Background(), []TapeTrade{
		{TS: base, Price: 100.5, Qty: 0.5, Side: "BUY", Aggressor: true},
		{TS: base.Add(time.Second), Price: 100.25, Qty: 1.25, Side: "sell", Aggressor: false},
	})
	if err != nil || n != 2 {
		t.Fatalf("RecordTrades: n=%d err=%v", n, err)
	}
	rows, err := store.ListTapeRange(context.Background(), venueID, "BTCUSDT", base, base.Add(time.Second), 0)
	if err != nil || len(rows) != 2 {
		t.Fatalf("ListTapeRange: rows=%d err=%v", len(rows), err)
	}
	if rows[0].Side != "buy" || !rows[0].Aggressor || rows[1].Side != "sell" || rows[1].Aggressor {
		t.Fatalf("side/aggressor mismatch: %+v", rows)
	}
	if rows[0].Price != 100.5 || rows[0].Qty != 0.5 || rows[0].VenueID != venueID {
		t.Fatalf("row fields mismatch: %+v", rows[0])
	}
	if _, err := rec.RecordTrades(context.Background(), []TapeTrade{{TS: base, Price: 1, Qty: 1, Side: "hold"}}); err == nil {
		t.Fatalf("invalid side should fail")
	}
	if _, err := rec.RecordTrades(context.Background(), []TapeTrade{{TS: base, Price: 0, Qty: 1, Side: "buy"}}); err == nil {
		t.Fatalf("invalid price should fail")
	}
	if _, err := rec.RecordTrades(context.Background(), []TapeTrade{{TS: base, Price: 1, Qty: math.NaN(), Side: "buy"}}); err == nil {
		t.Fatalf("NaN qty should fail")
	}
}

func TestMarketDataProvider_NilRepoIsSafe(t *testing.T) {
	p := &MarketDataProvider{}
	if p.Book("BTCUSDT", 1000) != nil {
		t.Fatalf("nil repo Book should be nil")
	}
	if p.Tape("BTCUSDT", 0, 1000) != nil {
		t.Fatalf("nil repo Tape should be nil")
	}
	if p.FundingRate("BTCUSDT", "1h", 1000) != 0 || p.OpenInterest("BTCUSDT", 1000) != 0 || p.MarkPrice("BTCUSDT", 1000) != 0 {
		t.Fatalf("nil repo derivatives should be 0")
	}
	var nilProvider *MarketDataProvider
	if nilProvider.Book("BTCUSDT", 1) != nil || nilProvider.Tape("BTCUSDT", 0, 1) != nil {
		t.Fatalf("nil provider should be safe")
	}
}

func TestOrderFlowRetention_TrimsOldRows(t *testing.T) {
	store := NewMemoryOrderFlow()
	venueID := uuid.New()
	rec, err := NewOrderFlowRecorder(RecorderConfig{VenueID: venueID, Symbol: "BTCUSDT", Store: store})
	if err != nil {
		t.Fatalf("recorder: %v", err)
	}
	ctx := context.Background()
	base := time.Date(2023, 11, 14, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		ts := base.Add(time.Duration(i) * 5 * time.Second)
		if stored, err := rec.RecordSnapshot(ctx, ts, []BookLevel{{1, 1}}, []BookLevel{{2, 1}}); err != nil || !stored {
			t.Fatalf("snapshot %d: stored=%v err=%v", i, stored, err)
		}
	}
	if _, err := rec.RecordTrades(ctx, []TapeTrade{
		{TS: base, Price: 1, Qty: 1, Side: "buy", Aggressor: true},
		{TS: base.Add(10 * time.Second), Price: 2, Qty: 1, Side: "sell", Aggressor: false},
	}); err != nil {
		t.Fatalf("trades: %v", err)
	}
	snaps, tapes, err := RunRetention(ctx, store, base.Add(20*time.Second), 10*time.Second)
	if err != nil {
		t.Fatalf("RunRetention: %v", err)
	}
	if snaps != 2 || tapes != 1 {
		t.Fatalf("trimmed snaps=%d tapes=%d want 2/1", snaps, tapes)
	}
	if _, err := store.LatestBookAt(ctx, venueID, "BTCUSDT", base.Add(20*time.Second)); err != nil {
		t.Fatalf("latest after retention: %v", err)
	}
	// Only ts >= base+10s survives.
	old, err := store.LatestBookAt(ctx, venueID, "BTCUSDT", base.Add(5*time.Second))
	if err != nil || old != nil {
		t.Fatalf("old snapshot should be gone: %+v err=%v", old, err)
	}
	remaining, err := store.ListTapeRange(ctx, venueID, "BTCUSDT", base, base.Add(20*time.Second), 0)
	if err != nil || len(remaining) != 1 || remaining[0].TS != base.Add(10*time.Second) {
		t.Fatalf("remaining tape=%+v err=%v", remaining, err)
	}
	snaps, tapes, err = RunRetention(ctx, store, base.Add(20*time.Second), 10*time.Second)
	if err != nil || snaps != 0 || tapes != 0 {
		t.Fatalf("second retention should trim nothing: snaps=%d tapes=%d err=%v", snaps, tapes, err)
	}
	if _, _, err := RunRetention(ctx, store, base, 0); err == nil {
		t.Fatalf("zero maxAge should error")
	}
	if _, _, err := RunRetention(ctx, nil, base, time.Hour); err == nil {
		t.Fatalf("nil store should error")
	}
}
