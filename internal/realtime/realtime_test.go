package realtime

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/config"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func TestSubscriptionBudget_Total(t *testing.T) {
	b := SubscriptionBudget{Coins: 234, Priority: 8, FeedsPer: 2, Warn: 900, Limit: 1000}
	if b.Total() != 250 {
		t.Fatalf("got %d", b.Total())
	}
}

func TestSubscriptionBudget_Validate(t *testing.T) {
	b := SubscriptionBudget{Coins: 300, Priority: 8, FeedsPer: 2, Warn: 900, Limit: 1000}
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	b2 := SubscriptionBudget{Coins: 996, Priority: 8, FeedsPer: 2, Warn: 900, Limit: 1000}
	if err := b2.Validate(); err == nil {
		t.Fatal("expected error")
	}
}

func TestFillKey(t *testing.T) {
	id := uuid.New()
	tm := time.UnixMilli(123)
	k := FillKey(id, "0xabc", "BTC", 42, tm)
	if k == "" {
		t.Fatal("empty")
	}
}

func TestSelectPriorityWallets(t *testing.T) {
	now := time.Now()
	early := now.Add(-time.Hour)
	ws := []WatchedWallet{
		{WalletAddress: "0xbbb", HasGroupAlert: false, FollowCreatedAt: &now},
		{WalletAddress: "0xaaa", HasGroupAlert: true, GroupAddedAt: &early},
	}
	got := SelectPriorityWallets(ws, 1)
	if len(got) != 1 || got[0] != "0xaaa" {
		t.Fatalf("got %v", got)
	}
}

type countingFetcher struct {
	calls atomic.Int64
	fills []hyperliquid.Fill
}

func (f *countingFetcher) FetchUserFillsDetailed(ctx context.Context, address string, startMs, endMs int64) ([]hyperliquid.Fill, bool, error) {
	f.calls.Add(1)
	return f.fills, false, nil
}

type recordingDispatcher struct {
	mu     sync.Mutex
	events []trader.WalletEvent
}

func (d *recordingDispatcher) Enqueue(ev trader.WalletEvent) bool {
	d.mu.Lock()
	d.events = append(d.events, ev)
	d.mu.Unlock()
	return true
}

func (d *recordingDispatcher) snapshot() []trader.WalletEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]trader.WalletEvent{}, d.events...)
}

func testRealtimeConfig() config.RealtimeConfig {
	return config.RealtimeConfig{
		PriorityWallets:    8,
		CoalesceWindow:     time.Second,
		CoalesceMaxFills:   50,
		RestConcurrency:    1,
		RestWeightBudget:   900,
		FillRestOverlap:    2 * time.Minute,
		WSSubscriptionWarn: 900,
		WSSubscriptionMax:  1000,
		TradesCoinCap:      300,
	}
}

func TestMatcher_StartDoesNotBackfill(t *testing.T) {
	fetcher := &countingFetcher{}
	tracker := NewTracker()
	m := NewMatcher(testRealtimeConfig(), fetcher, nil, nil, tracker, nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	m.Start(ctx)
	time.Sleep(50 * time.Millisecond)
	cancel()
	m.Stop()

	if got := fetcher.calls.Load(); got != 0 {
		t.Fatalf("matcher start queried historical fills: calls=%d", got)
	}
	if !tracker.RealtimeStatus().Enabled {
		t.Fatal("tracker should be enabled when matcher exists")
	}
}

type recordingPriority struct {
	mu      sync.Mutex
	records []trader.FillDTO
}

func (p *recordingPriority) SetPriorityWallets([]string) {}

func (p *recordingPriority) RecordFill(_ string, fill trader.FillDTO) {
	p.mu.Lock()
	p.records = append(p.records, fill)
	p.mu.Unlock()
}

func TestMatcher_ProcessBatch_RecordsFillForDuration(t *testing.T) {
	at := time.Now()
	matched := hyperliquid.Fill{
		Coin: "BTC", Px: "100", Sz: "1", Side: "B", Time: at.UnixMilli(),
		Dir: "Open Long", ClosedPnl: "0", Fee: "0.1", Tid: 42, Oid: 7,
	}
	fetcher := &countingFetcher{fills: []hyperliquid.Fill{matched}}
	disp := &recordingDispatcher{}
	rec := &recordingPriority{}
	m := NewMatcher(testRealtimeConfig(), fetcher, nil, disp, nil, rec, nil)

	batch := &fillBatch{
		wallet: "0xabc",
		hints:  []hint{{wallet: "0xabc", fill: hyperliquid.WSTradeFill{Coin: "BTC", Tid: 42, Time: at}, side: "BUY"}},
	}
	m.processBatch(context.Background(), batch)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.records) != 1 || rec.records[0].Tid != 42 {
		t.Fatalf("recorded fills=%+v", rec.records)
	}
}

func TestMatcher_ProcessBatch_LiveHintedFillDispatchedOnce(t *testing.T) {
	at := time.Now()
	matched := hyperliquid.Fill{
		Coin: "BTC", Px: "100", Sz: "1", Side: "B", Time: at.UnixMilli(),
		Dir: "Open Long", ClosedPnl: "0", Fee: "0.1", Tid: 42, Oid: 7,
	}
	unrelated := hyperliquid.Fill{
		Coin: "ETH", Px: "10", Sz: "1", Side: "A", Time: at.UnixMilli(),
		Dir: "Open Short", ClosedPnl: "0", Fee: "0.1", Tid: 99, Oid: 8,
	}
	fetcher := &countingFetcher{fills: []hyperliquid.Fill{matched, unrelated}}
	disp := &recordingDispatcher{}
	m := NewMatcher(testRealtimeConfig(), fetcher, nil, disp, nil, nil, nil)

	wst := hyperliquid.WSTradeFill{Coin: "BTC", Tid: 42, Time: at}
	batch := &fillBatch{
		wallet: "0xabc",
		hints: []hint{
			{wallet: "0xabc", fill: wst, side: "BUY"},
			{wallet: "0xabc", fill: wst, side: "BUY"},
		},
	}
	m.processBatch(context.Background(), batch)

	if got := fetcher.calls.Load(); got != 1 {
		t.Fatalf("REST enrichment calls=%d, want 1", got)
	}
	events := disp.snapshot()
	if len(events) != 1 {
		t.Fatalf("dispatched events=%d, want 1", len(events))
	}
	if events[0].Type != trader.EvtFillCreated {
		t.Fatalf("event type=%v", events[0].Type)
	}
	dto, ok := events[0].Data.(trader.FillDTO)
	if !ok || dto.Tid != 42 {
		t.Fatalf("unexpected fill payload: %#v", events[0].Data)
	}
}
