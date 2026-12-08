package trader

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// SYNC-U-01: fan-out processes each item exactly once across workers.
func TestFanOut(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]int{}
	done, failed := fanOut(context.Background(),
		[]string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}, 4,
		func(addr string) error {
			mu.Lock()
			seen[addr]++
			mu.Unlock()
			if addr == "c" || addr == "g" {
				return errors.New("boom")
			}
			return nil
		})
	if done != 8 || failed != 2 {
		t.Errorf("done=%d failed=%d", done, failed)
	}
	for a, n := range seen {
		if n != 1 {
			t.Errorf("%s processed %d times", a, n)
		}
	}
	if len(seen) != 10 {
		t.Errorf("coverage: %d", len(seen))
	}
}

// SYNC-U-04 (W5): first-backfill lookback resolves hot/cold/missing.
func TestLookbackForTier(t *testing.T) {
	now := time.Now().UTC()
	opts := SyncOptions{
		ColdAfter:           7 * 24 * time.Hour,
		FullLookbackHot:     365 * 24 * time.Hour,
		FullLookbackDefault: 90 * 24 * time.Hour,
	}
	recent := now.Add(-24 * time.Hour)
	old := now.Add(-30 * 24 * time.Hour)
	if got := lookbackForTier(&recent, now, opts); got != opts.FullLookbackHot {
		t.Fatalf("hot lookback = %v", got)
	}
	if got := lookbackForTier(&old, now, opts); got != opts.FullLookbackDefault {
		t.Fatalf("cold lookback = %v", got)
	}
	if got := lookbackForTier(nil, now, opts); got != opts.FullLookbackDefault {
		t.Fatalf("missing last_trade_at must use default, got %v", got)
	}
}

// SYNC-U-06 (W5 regression): positions stay gated on a completed backfill.
func TestPositionsSyncEligible(t *testing.T) {
	completed := time.Now().UTC()
	if positionsSyncEligible(nil, true) {
		t.Fatal("nil state must not sync positions")
	}
	if positionsSyncEligible(&SyncState{}, true) {
		t.Fatal("pending first pass must not sync positions")
	}
	if positionsSyncEligible(&SyncState{BackfillCompletedAt: &completed}, false) {
		t.Fatal("cold wallet must not sync positions")
	}
	if !positionsSyncEligible(&SyncState{BackfillCompletedAt: &completed}, true) {
		t.Fatal("hot wallet after backfill must sync positions")
	}
}

// SYNC-U-07 (D2): raw fill staging retention defaults to 14d.
func TestDefaultSyncOptions_PurgeRetention(t *testing.T) {
	if got := DefaultSyncOptions().PurgeRetention; got != 14*24*time.Hour {
		t.Fatalf("PurgeRetention default = %v", got)
	}
}

// SYNC-U-05 (W5): cold portfolio cadence defaults to 72h and is preserved by
// withDefaults; hot keeps PortfolioInterval (30m per data-consistency v1.0).
func TestSyncOptions_PortfolioCadenceDefaults(t *testing.T) {
	def := DefaultSyncOptions()
	if def.PortfolioInterval != 30*time.Minute {
		t.Fatalf("hot cadence = %v", def.PortfolioInterval)
	}
	if def.PortfolioColdInterval != 72*time.Hour {
		t.Fatalf("cold cadence = %v", def.PortfolioColdInterval)
	}
	var zero SyncOptions
	got := zero.withDefaults()
	if got.PortfolioColdInterval != 72*time.Hour {
		t.Fatalf("withDefaults cold cadence = %v", got.PortfolioColdInterval)
	}
	if got.FullLookbackHot != def.FullLookbackHot || got.FullLookbackDefault != def.FullLookbackDefault {
		t.Fatalf("withDefaults lookbacks = %v/%v", got.FullLookbackHot, got.FullLookbackDefault)
	}
}

// SYNC-U-03: tier classification.
func TestTierFor(t *testing.T) {
	now := time.Now().UTC()
	recent := now.Add(-24 * time.Hour)
	old := now.Add(-30 * 24 * time.Hour)
	if tierFor(&recent, true, now, 7*24*time.Hour) != tierHot {
		t.Error("recent trade must be hot")
	}
	if tierFor(&old, true, now, 7*24*time.Hour) != tierCold {
		t.Error("old trade must be cold")
	}
	if tierFor(nil, true, now, 7*24*time.Hour) != tierCold {
		t.Error("never-traded must be cold")
	}
	if tierFor(&recent, false, now, 7*24*time.Hour) != tierPending {
		t.Error("never-backfilled must be pending")
	}
}

// TestPublishPortfolioCache_UsesConfiguredTTL (M6): sync-warmed entries use
// HL_PORTFOLIO_CACHE_TTL instead of the cache-wide TTL.
func TestPublishPortfolioCache_UsesConfiguredTTL(t *testing.T) {
	cache := NewOnDemandCache(LiveCacheTTL)
	syncSvc := NewSyncService(nil, nil, uuid.Nil, DefaultSyncOptions()).
		WithLiveCache(cache).
		WithPortfolioCacheTTL(2 * time.Minute)
	now := time.Now().UTC()
	raw := map[string]hyperliquid.PortfolioSeries{"day": {}}
	syncSvc.publishPortfolioCache("0xabc", raw, now)
	it, ok := cache.getEntry(portfolioCacheKey(DefaultVenue, "0xabc"))
	if !ok {
		t.Fatal("portfolio entry not published")
	}
	if got := it.expiresAt.Sub(it.fetchedAt); got != 2*time.Minute {
		t.Fatalf("published TTL = %v, want 2m", got)
	}
}

// TestPublishPortfolioCache_UsesConfiguredMaxWallets (R4): sync warming honors
// the configured wallet bound instead of the package default.
func TestPublishPortfolioCache_UsesConfiguredMaxWallets(t *testing.T) {
	cache := NewOnDemandCache(LiveCacheTTL)
	syncSvc := NewSyncService(nil, nil, uuid.Nil, DefaultSyncOptions()).
		WithLiveCache(cache).
		WithCacheMaxWallets(3)
	now := time.Now().UTC()
	raw := map[string]hyperliquid.PortfolioSeries{"day": {}}
	for i := 0; i < 6; i++ {
		addr := fmt.Sprintf("0x%040x", i+1)
		syncSvc.publishPortfolioCache(addr, raw, now.Add(time.Duration(i)*time.Second))
	}
	cache.mu.Lock()
	n := countWalletCacheKeysLocked(cache)
	cache.mu.Unlock()
	if n > 3 {
		t.Fatalf("wallet keys = %d, want <= 3", n)
	}
}

func TestIsDeadlockError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"deadlock-detected", errors.New("deadlock detected (SQLSTATE 40P01)"), true},
		{"sqlstate-only", errors.New("ERROR: 40P01"), true},
		{"normal", errors.New("connection refused"), false},
	}
	for _, c := range cases {
		if got := isDeadlockError(c.err); got != c.want {
			t.Errorf("%s: isDeadlockError = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRetryDeadlock_SucceedsOnSecondAttempt(t *testing.T) {
	calls := 0
	err := retryDeadlock(context.Background(), 3, func() error {
		calls++
		if calls == 1 {
			return errors.New("deadlock detected (SQLSTATE 40P01)")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestRetryDeadlock_ExhaustsCapReturningLastError(t *testing.T) {
	calls := 0
	var last error
	err := retryDeadlock(context.Background(), 3, func() error {
		calls++
		last = fmt.Errorf("deadlock detected (SQLSTATE 40P01) attempt %d", calls)
		return last
	})
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	if err == nil || err.Error() != last.Error() {
		t.Fatalf("err = %v, want last error %v", err, last)
	}
}

func TestRetryDeadlock_DoesNotRetryNonDeadlock(t *testing.T) {
	calls := 0
	err := retryDeadlock(context.Background(), 3, func() error {
		calls++
		return errors.New("connection refused")
	})
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if err == nil || err.Error() != "connection refused" {
		t.Fatalf("err = %v, want non-deadlock error", err)
	}
}

func TestRetryDeadlock_AbortsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := retryDeadlock(ctx, 3, func() error {
		calls++
		return errors.New("deadlock detected (SQLSTATE 40P01)")
	})
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestRetryDeadlock_AttemptsBelowOneTreatedAsOne(t *testing.T) {
	calls := 0
	err := retryDeadlock(context.Background(), 0, func() error {
		calls++
		return errors.New("deadlock detected (SQLSTATE 40P01)")
	})
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestSyncService_SetIntervals(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, SyncOptions{})
	if svc.walletHotInterval() != 30*time.Minute {
		t.Fatalf("hot default = %v", svc.walletHotInterval())
	}
	if svc.portfolioHotInterval() != 30*time.Minute {
		t.Fatalf("portfolio hot default = %v", svc.portfolioHotInterval())
	}
	if svc.portfolioColdInterval() != 72*time.Hour {
		t.Fatalf("portfolio cold default = %v", svc.portfolioColdInterval())
	}

	svc.SetIntervals(5*time.Minute, 10*time.Minute, 24*time.Hour)
	if svc.walletHotInterval() != 5*time.Minute || svc.portfolioHotInterval() != 10*time.Minute || svc.portfolioColdInterval() != 24*time.Hour {
		t.Fatalf("intervals not applied: %v/%v/%v", svc.walletHotInterval(), svc.portfolioHotInterval(), svc.portfolioColdInterval())
	}

	svc.SetIntervals(0, 0, 0)
	if svc.portfolioHotInterval() != 10*time.Minute {
		t.Fatalf("zero must keep value, got %v", svc.portfolioHotInterval())
	}
}

func TestSyncService_WalletDue_HotGate(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, DefaultSyncOptions())
	now := time.Now().UTC()
	recentTrade := now.Add(-time.Minute)
	syncedFiveMinAgo := now.Add(-5 * time.Minute)
	hot := SyncItem{Address: "0xhot", LastTradeAt: &recentTrade, LastSuccess: &syncedFiveMinAgo}

	if svc.walletDue(hot, now) {
		t.Fatal("hot wallet within 30m gate must not be due")
	}
	svc.SetIntervals(time.Minute, 0, 0)
	if !svc.walletDue(hot, now) {
		t.Fatal("hot wallet past 1m gate must be due")
	}

	pending := SyncItem{Address: "0xnew"}
	if !svc.walletDue(pending, now) {
		t.Fatal("pending wallet must always be due")
	}

	coldTrade := now.Add(-30 * 24 * time.Hour)
	cold := SyncItem{Address: "0xcold", LastTradeAt: &coldTrade, LastSuccess: &syncedFiveMinAgo}
	if svc.walletDue(cold, now) {
		t.Fatal("cold wallet within 24h cold interval must not be due")
	}
}

func TestSyncService_WalletDue_JitterBoundary(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, DefaultSyncOptions())
	now := time.Now().UTC()
	base := backoffDelay(0)
	for i := 0; i < 1000; i++ {
		addr := fmt.Sprintf("0x%040x", i+1)
		jitter := retryJitter(addr, 0, base)
		if jitter == 0 {
			continue
		}
		inside := SyncItem{Address: addr, Status: "error", RetryCount: 0,
			UpdatedAt: now.Add(-base - jitter + time.Second)}
		if svc.walletDue(inside, now) {
			t.Fatal("error wallet inside backoff+jitter must not be due")
		}
		outside := inside
		outside.UpdatedAt = now.Add(-base - jitter - time.Second)
		if !svc.walletDue(outside, now) {
			t.Fatal("error wallet past backoff+jitter must be due")
		}
		return
	}
	t.Fatal("no address with positive jitter found")
}

func TestSyncService_SetBatchSize(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, SyncOptions{})
	if svc.batchSize() != defaultSyncBatchSize {
		t.Fatalf("default batch = %d", svc.batchSize())
	}
	svc.SetBatchSize(50)
	if svc.batchSize() != 50 {
		t.Fatalf("batch = %d", svc.batchSize())
	}
	svc.SetBatchSize(0)
	if svc.batchSize() != minSyncBatchSize {
		t.Fatalf("low clamp = %d", svc.batchSize())
	}
	svc.SetBatchSize(9999)
	if svc.batchSize() != maxSyncBatchSize {
		t.Fatalf("high clamp = %d", svc.batchSize())
	}
}

func TestRetryJitter_DeterministicAndBounded(t *testing.T) {
	base := 10 * time.Minute
	a := retryJitter("0xAbCdEf", 3, base)
	b := retryJitter("0xabcdef", 3, base)
	if a != b {
		t.Fatalf("jitter must be deterministic: %v vs %v", a, b)
	}
	if a < 0 || a > base*3/10 {
		t.Fatalf("jitter out of range: %v", a)
	}
	if retryJitter("0xabc", 3, 0) != 0 {
		t.Fatal("zero base must yield zero jitter")
	}
}

func TestSelectDueBatch_LimitAndDue(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, DefaultSyncOptions())
	now := time.Now().UTC()
	hourAgo := now.Add(-time.Hour)
	fiveMinAgo := now.Add(-5 * time.Minute)
	items := []SyncItem{
		{Address: "0x1", LastTradeAt: &hourAgo, LastSuccess: &hourAgo},
		{Address: "0x2", LastTradeAt: &fiveMinAgo, LastSuccess: &fiveMinAgo},
		{Address: "0x3", Status: "error", UpdatedAt: now.Add(-time.Minute), LastTradeAt: &hourAgo, LastSuccess: &hourAgo},
		{Address: "0x4", Status: "error", UpdatedAt: now.Add(-time.Hour), LastTradeAt: &hourAgo, LastSuccess: &hourAgo},
		{Address: "0x5"},
	}

	got := svc.selectDueBatch(items, now, 2)
	if len(got) != 2 || got[0] != "0x1" || got[1] != "0x4" {
		t.Fatalf("limited selection = %v", got)
	}
	got = svc.selectDueBatch(items, now, 10)
	if len(got) != 3 || got[0] != "0x1" || got[1] != "0x4" || got[2] != "0x5" {
		t.Fatalf("due selection = %v", got)
	}
}

func TestFanOutAbort_EarlyStopOnRateLimit(t *testing.T) {
	items := make([]string, 20)
	for i := range items {
		items[i] = fmt.Sprintf("0x%02d", i)
	}
	done, failed, aborted := fanOutAbort(context.Background(), items, 1, 3, func(string) error {
		return errors.New("hyperliquid info: status 429")
	})
	if !aborted {
		t.Fatal("expected early abort")
	}
	if done != 0 || failed < 3 || failed >= len(items) {
		t.Fatalf("done=%d failed=%d", done, failed)
	}
}

func TestSyncComplete_Throttled(t *testing.T) {
	svc := NewSyncService(nil, nil, uuid.Nil, SyncOptions{SyncCompleteMinInterval: 5 * time.Minute})
	t0 := time.Now().UTC()
	if !svc.shouldFireSyncComplete(t0) {
		t.Fatal("first completion must fire")
	}
	if svc.shouldFireSyncComplete(t0.Add(time.Minute)) {
		t.Fatal("completion inside interval must be throttled")
	}
	if !svc.shouldFireSyncComplete(t0.Add(5 * time.Minute)) {
		t.Fatal("completion at interval must fire")
	}
}
