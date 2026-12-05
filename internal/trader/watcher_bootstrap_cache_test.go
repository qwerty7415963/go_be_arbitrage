package trader

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

type watcherBootstrapFake struct {
	fillsCalls   atomic.Int64
	ordersCalls  atomic.Int64
	fundingCalls atomic.Int64
	raw          []hyperliquid.Fill
}

func (f *watcherBootstrapFake) FetchClearinghouseState(context.Context, string, ...string) (*hyperliquid.ClearinghouseState, error) {
	return nil, nil
}
func (f *watcherBootstrapFake) FetchPerpDexs(context.Context) ([]string, error) { return nil, nil }
func (f *watcherBootstrapFake) FetchSpotState(context.Context, string) (*hyperliquid.SpotState, error) {
	return nil, nil
}
func (f *watcherBootstrapFake) FetchUserFills(context.Context, string) ([]hyperliquid.Fill, error) {
	f.fillsCalls.Add(1)
	return f.raw, nil
}
func (f *watcherBootstrapFake) FetchOpenOrders(context.Context, string, ...string) ([]hyperliquid.OpenOrder, error) {
	f.ordersCalls.Add(1)
	return []hyperliquid.OpenOrder{}, nil
}
func (f *watcherBootstrapFake) FetchHistoricalOrders(context.Context, string) ([]hyperliquid.HistoricalOrder, error) {
	return nil, nil
}
func (f *watcherBootstrapFake) FetchLedgerUpdates(context.Context, string, int64) ([]hyperliquid.LedgerUpdate, error) {
	return nil, nil
}
func (f *watcherBootstrapFake) FetchFillsWindow(context.Context, string, int64, int64) ([]hyperliquid.Fill, bool, error) {
	return nil, false, nil
}
func (f *watcherBootstrapFake) FetchUserFunding(context.Context, string, int64, int64) ([]hyperliquid.FundingUpdate, error) {
	f.fundingCalls.Add(1)
	return []hyperliquid.FundingUpdate{}, nil
}
func (f *watcherBootstrapFake) FetchPortfolio(context.Context, string) (map[string]hyperliquid.PortfolioSeries, error) {
	return nil, nil
}

type countingDialer struct {
	subs atomic.Int64
}

func (d *countingDialer) Subscribe(context.Context, string) error {
	d.subs.Add(1)
	return nil
}
func (d *countingDialer) Unsubscribe(string) error { return nil }

// TestWatcher_BootstrapCacheReuse: repeated subscribe/teardown reuses cached
// fills/orders/funding instead of reissuing REST bootstrap calls.
func TestWatcher_BootstrapCacheReuse(t *testing.T) {
	now := time.Now().UTC()
	fake := &watcherBootstrapFake{raw: []hyperliquid.Fill{
		rawFillForUniverse("BTC", "B", "1", "50000", "0", "1", now.Add(-time.Hour), 1),
	}}
	mgr := NewWatcherManager(NewActivityHub(), fake, nil, 4).
		WithBootstrapCache(NewOnDemandCache(LiveCacheTTL), time.Minute, 8)
	wallet := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	c := mgr.Subscribe(wallet)
	mgr.Unsubscribe(c)
	if got := fake.fillsCalls.Load(); got != 1 {
		t.Fatalf("first bootstrap fills = %d, want 1", got)
	}
	c = mgr.Subscribe(wallet)
	mgr.Unsubscribe(c)
	if got := fake.fillsCalls.Load(); got != 1 {
		t.Fatalf("second bootstrap must reuse cache, fills = %d", got)
	}
	if got := fake.ordersCalls.Load(); got != 1 {
		t.Fatalf("orders cache reuse failed: %d", got)
	}
	if got := fake.fundingCalls.Load(); got != 1 {
		t.Fatalf("funding cache reuse failed: %d", got)
	}
}

// TestWatcher_UserFillsSnapshotSeedsActivity: the WS snapshot fills the
// watcher activity buffer, bounded at 200 and deduped.
func TestWatcher_UserFillsSnapshotSeedsActivity(t *testing.T) {
	mgr := NewWatcherManager(NewActivityHub(), nil, nil, 4)
	wallet := "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	c := mgr.Subscribe(wallet)
	_ = drainRawEvents(c)

	now := time.Now().UTC()
	fills := make([]hyperliquid.Fill, 0, 250)
	for i := 0; i < 250; i++ {
		fills = append(fills, hyperliquid.Fill{
			Coin: "BTC", Side: "B", Sz: "1", Px: "50000", Time: now.UnixMilli(),
			Dir: "Open Long", ClosedPnl: "0", Tid: int64(i + 1),
		})
	}
	mgr.OnUserFillsSnapshot(wallet, fills)
	snap := mgr.Snapshot(wallet)
	if len(snap.Fills) != 200 {
		t.Fatalf("snapshot fills must be bounded at 200, got %d", len(snap.Fills))
	}
	if snap.Fills[0].Tid != 250 {
		t.Fatalf("newest fill must lead, got tid %d", snap.Fills[0].Tid)
	}
	mgr.OnUserFillsSnapshot(wallet, fills)
	snap = mgr.Snapshot(wallet)
	if len(snap.Fills) != 200 {
		t.Fatalf("repeat snapshot must stay bounded, got %d", len(snap.Fills))
	}
}

// TestWatcher_UserSubCap: non-priority wallets subscribe up to the cap; a
// priority wallet is always eligible.
func TestWatcher_UserSubCap(t *testing.T) {
	dialer := &countingDialer{}
	mgr := NewWatcherManager(NewActivityHub(), nil, dialer, 4).WithUserSubCap(1)
	if got := mgr.userSubCap; got != 1 {
		t.Fatalf("cap=%d", got)
	}
	mgr.SetPriorityWallets([]string{"0xdddddddddddddddddddddddddddddddddddddddd"})

	a := mgr.Subscribe("0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if got := dialer.subs.Load(); got != 1 {
		t.Fatalf("first wallet must subscribe, got %d", got)
	}
	b := mgr.Subscribe("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	if got := dialer.subs.Load(); got != 1 {
		t.Fatalf("over-cap wallet must stay REST-only, got %d", got)
	}
	prio := mgr.Subscribe("0xdddddddddddddddddddddddddddddddddddddddd")
	if got := dialer.subs.Load(); got != 2 {
		t.Fatalf("priority wallet must always subscribe, got %d", got)
	}
	mgr.Unsubscribe(a)
	mgr.Unsubscribe(b)
	mgr.Unsubscribe(prio)
	if got := mgr.userSubs; got != 0 {
		t.Fatalf("subscription refcount leak: %d", got)
	}
}

// TestWatcher_RestBootstrapMergesWSFills (M1): a REST resync must not drop
// fresher fills already seeded from the user WS snapshot.
func TestWatcher_RestBootstrapMergesWSFills(t *testing.T) {
	now := time.Now().UTC()
	fake := &watcherBootstrapFake{raw: []hyperliquid.Fill{
		rawFillForUniverse("BTC", "B", "1", "50000", "0", "1", now.Add(-2*time.Hour), 1),
	}}
	mgr := NewWatcherManager(NewActivityHub(), fake, nil, 4)
	wallet := "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	c := mgr.Subscribe(wallet)
	_ = drainRawEvents(c)

	mgr.OnUserFillsSnapshot(wallet, []hyperliquid.Fill{
		rawFillForUniverse("ETH", "A", "2", "3000", "5", "1", now.Add(-time.Minute), 2),
	})
	mgr.Reconnect(wallet)

	snap := mgr.Snapshot(wallet)
	tids := map[int64]bool{}
	for _, f := range snap.Fills {
		tids[f.Tid] = true
	}
	if !tids[1] || !tids[2] {
		t.Fatalf("bootstrap must merge REST + WS fills, got %+v", snap.Fills)
	}
	if snap.Fills[0].Tid != 2 {
		t.Fatalf("fresher WS fill must lead, got tid %d", snap.Fills[0].Tid)
	}
}
