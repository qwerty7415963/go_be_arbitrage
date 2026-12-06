//go:build integration

package trader

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// TestRepo_LiveDBFallback (W3): a live fetch failure with no live cache
// returns the synced read model with metrics_source=synced and
// data_status=error when the DB vintage is fresh enough.
func TestRepo_LiveDBFallback(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	pnl, roi, vol := 12.5, 4.2, 5000.0
	tc := int64(7)
	asOf := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	if err := repo.UpsertPeriodMetrics(ctx, &PeriodMetrics{
		VenueID: venueID, WalletAddress: addr, Period: Period30D,
		AsOf: asOf, PnL: &pnl, ROI: &roi, Volume: &vol, TradeCount: &tc,
		DataStatus: DataReady, CalculationVersion: CurrentCalculationVersion,
	}); err != nil {
		t.Fatalf("period metrics: %v", err)
	}

	fake := &countingUniverseFake{
		fillsErr:     errors.New("fills 429"),
		portfolioErr: errors.New("portfolio 429"),
	}
	svc := NewService(repo, nil, []byte("db-fallback-integration-secret!!")).
		WithOnDemand(fake, NewOnDemandCache(LiveCacheTTL)).
		WithDBFallbackMaxAge(24 * time.Hour)

	detail, err := svc.Detail(ctx, testVenueCode, addr, Period30D, false)
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail.DataStatus != DataError || detail.MetricsSource != "synced" {
		t.Fatalf("detail fallback status: %+v", detail)
	}
	if detail.Metrics == nil || detail.Metrics.PnL == nil || *detail.Metrics.PnL != pnl {
		t.Fatalf("detail fallback metrics: %+v", detail.Metrics)
	}
	if detail.AsOf == nil || !detail.AsOf.Equal(asOf) {
		t.Fatalf("detail as_of must be the DB vintage, got %v", detail.AsOf)
	}

	perf, err := svc.Performance(ctx, testVenueCode, addr, Period30D, PerformanceModePerps, false, false)
	if err != nil {
		t.Fatalf("performance: %v", err)
	}
	if perf.MetricsSource != "synced" || perf.Metrics == nil || perf.Metrics.DataStatus != DataError {
		t.Fatalf("performance fallback: %+v / %+v", perf, perf.Metrics)
	}
	if perf.Metrics.PnL == nil || *perf.Metrics.PnL != pnl {
		t.Fatalf("performance fallback pnl: %+v", perf.Metrics)
	}
	if perf.Metrics.MetricsAsOf == nil || !perf.Metrics.MetricsAsOf.Equal(asOf) {
		t.Fatalf("performance as_of = %v", perf.Metrics.MetricsAsOf)
	}

	// Too-old vintage: no fallback (live error shape preserved).
	if _, err := pool.Exec(ctx, `
		UPDATE trader_period_metrics SET updated_at = NOW() - INTERVAL '48 hours'
		WHERE venue_id = $1 AND wallet_address = $2`, venueID, addr); err != nil {
		t.Fatalf("age row: %v", err)
	}
	stale, err := svc.Detail(ctx, testVenueCode, addr, Period30D, false)
	if err != nil {
		t.Fatalf("stale detail: %v", err)
	}
	if stale.Metrics != nil || stale.MetricsSource != "live" {
		t.Fatalf("stale DB vintage must not fall back: %+v", stale)
	}
}

// syncPortfolioFake exposes the raw snapshot seam used by W3 publishing.
type syncPortfolioFake struct {
	raw   map[string]hyperliquid.PortfolioSeries
	calls int
}

func (f *syncPortfolioFake) FetchPortfolio(context.Context, string) (map[string][]EquityPoint, error) {
	f.calls++
	return equityWindowsFromPortfolio(f.raw), nil
}

func (f *syncPortfolioFake) FetchPortfolioSnapshot(context.Context, string) (map[string]hyperliquid.PortfolioSeries, error) {
	f.calls++
	return f.raw, nil
}

// TestSync_WarmsPortfolioCache (W3): a successful syncEquity publishes the
// portfolio entry; an immediate live read reuses it with 0 portfolio calls.
func TestSync_WarmsPortfolioCache(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)

	now := time.Now().UTC()
	raw := map[string]hyperliquid.PortfolioSeries{
		"day": {AccountValue: []hyperliquid.PortfolioPoint{{Time: now.Add(-time.Hour).UnixMilli(), Value: "100"}}},
	}
	pf := &syncPortfolioFake{raw: raw}
	cache := NewOnDemandCache(LiveCacheTTL)
	syncSvc := NewSyncService(repo, nil, venueID, DefaultSyncOptions()).
		WithPortfolio(pf).
		WithLiveCache(cache)
	syncSvc.syncEquity(ctx, addr, now)
	if pf.calls != 1 {
		t.Fatalf("sync portfolio calls = %d", pf.calls)
	}

	liveFake := &countingUniverseFake{
		portfolioErr: errors.New("must not be called"),
		raw:          []hyperliquid.Fill{},
	}
	svc := NewService(repo, nil, []byte("sync-warm-integration-secret-32!")).
		WithOnDemand(liveFake, cache)
	got, fetchedAt, err := svc.getPortfolio(ctx, DefaultVenue, addr, now)
	if err != nil {
		t.Fatalf("live getPortfolio: %v", err)
	}
	if got["day"].AccountValue[0].Value != "100" {
		t.Fatalf("live must reuse sync portfolio: %+v", got)
	}
	if fetchedAt.Before(now) || time.Since(fetchedAt) > time.Minute {
		t.Fatalf("published fetchedAt = %v, want >= %v", fetchedAt, now)
	}
	if liveFake.portfolioCalls.Load() != 0 {
		t.Fatalf("live portfolio fetch must be 0, got %d", liveFake.portfolioCalls.Load())
	}
}

// TestRepo_DegradedLiveSnapshotFallback (W3 follow-up): a nil-error live
// snapshot with DataError metrics falls back for Detail; Performance keeps
// usable live equity and only falls back when no live series exist.
func TestRepo_DegradedLiveSnapshotFallback(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	now := time.Now().UTC()
	asOf := now.Add(-time.Hour).Truncate(time.Microsecond)

	seed := func(addr, period string, pnl float64) {
		t.Helper()
		cleanupAddrs(t, pool, venueID, addr)
		if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
			t.Fatalf("registry: %v", err)
		}
		roi, vol := 1.0, 1000.0
		tc := int64(2)
		if err := repo.UpsertPeriodMetrics(ctx, &PeriodMetrics{
			VenueID: venueID, WalletAddress: addr, Period: period,
			AsOf: asOf, PnL: &pnl, ROI: &roi, Volume: &vol, TradeCount: &tc,
			DataStatus: DataReady, CalculationVersion: CurrentCalculationVersion,
		}); err != nil {
			t.Fatalf("period metrics: %v", err)
		}
	}

	// A: fills fail while portfolio is OK (metrics DataError + live equity).
	addrA := testAddr()
	seed(addrA, Period30D, 77.0)
	fakeA := &countingUniverseFake{
		fillsErr:  errors.New("fills 429"),
		portfolio: testPortfolio("123"),
	}
	svcA := NewService(repo, nil, []byte("degraded-live-fallback-secret-1!")).
		WithOnDemand(fakeA, NewOnDemandCache(LiveCacheTTL)).
		WithDBFallbackMaxAge(24 * time.Hour)

	detailA, err := svcA.Detail(ctx, testVenueCode, addrA, Period30D, false)
	if err != nil {
		t.Fatalf("detail A: %v", err)
	}
	if detailA.DataStatus != DataError || detailA.MetricsSource != "synced" ||
		detailA.Metrics == nil || detailA.Metrics.PnL == nil || *detailA.Metrics.PnL != 77.0 {
		t.Fatalf("detail A must use DB fallback on degraded live metrics: %+v / %+v", detailA, detailA.Metrics)
	}
	if detailA.AsOf == nil || !detailA.AsOf.Equal(asOf) {
		t.Fatalf("detail A as_of = %v, want %v", detailA.AsOf, asOf)
	}

	perfA, err := svcA.Performance(ctx, testVenueCode, addrA, Period30D, PerformanceModePerps, false, false)
	if err != nil {
		t.Fatalf("performance A: %v", err)
	}
	if perfA.MetricsSource != "synced" || perfA.Metrics == nil ||
		perfA.Metrics.PnL == nil || *perfA.Metrics.PnL != 77.0 {
		t.Fatalf("performance A must prefer fresh DB metrics while keeping live series: %+v / %+v", perfA, perfA.Metrics)
	}
	if len(perfA.Equity) == 0 {
		t.Fatalf("performance A must keep live equity: %+v", perfA)
	}

	// B: fills fail and portfolio is empty -> no usable live equity/series.
	addrB := testAddr()
	seed(addrB, Period30D, 88.0)
	fakeB := &countingUniverseFake{
		fillsErr:  errors.New("fills 429"),
		portfolio: map[string]hyperliquid.PortfolioSeries{},
	}
	svcB := NewService(repo, nil, []byte("degraded-live-fallback-secret-2!")).
		WithOnDemand(fakeB, NewOnDemandCache(LiveCacheTTL)).
		WithDBFallbackMaxAge(24 * time.Hour)
	perfB, err := svcB.Performance(ctx, testVenueCode, addrB, Period30D, PerformanceModePerps, false, false)
	if err != nil {
		t.Fatalf("performance B: %v", err)
	}
	if perfB.MetricsSource != "synced" || perfB.Metrics == nil || perfB.Metrics.PnL == nil || *perfB.Metrics.PnL != 88.0 {
		t.Fatalf("performance B must use DB fallback without live series: %+v / %+v", perfB, perfB.Metrics)
	}
	if len(perfB.Equity) != 0 {
		t.Fatalf("performance B fallback equity must be empty: %+v", perfB.Equity)
	}

	// C: ALL equity-only live snapshot (nil metrics) stays ready; nil metrics
	// is not a degraded payload and must not fall back.
	addrC := testAddr()
	seed(addrC, PeriodALL, 99.0)
	fakeC := &countingUniverseFake{portfolio: testPortfolio("456")}
	svcC := NewService(repo, nil, []byte("degraded-live-fallback-secret-3!")).
		WithOnDemand(fakeC, NewOnDemandCache(LiveCacheTTL)).
		WithDBFallbackMaxAge(24 * time.Hour)
	detailC, err := svcC.Detail(ctx, testVenueCode, addrC, PeriodALL, false)
	if err != nil {
		t.Fatalf("detail C: %v", err)
	}
	if detailC.DataStatus != DataReady || detailC.MetricsSource != "live" || detailC.Metrics != nil {
		t.Fatalf("ALL equity-only must stay ready with nil metrics: %+v / %+v", detailC, detailC.Metrics)
	}
	if detailC.AsOf == nil {
		t.Fatal("ALL equity-only as_of must be set")
	}

	// D (H1): ALL equity-only Performance (nil metrics + usable live series)
	// stays metrics=nil/ready and must not use the fresh DB row.
	perfC, err := svcC.Performance(ctx, testVenueCode, addrC, PeriodALL, PerformanceModePerps, false, false)
	if err != nil {
		t.Fatalf("performance C: %v", err)
	}
	if perfC.Metrics != nil {
		t.Fatalf("ALL equity-only metrics must stay nil: %+v", perfC.Metrics)
	}
	if perfC.MetricsSource == "synced" {
		t.Fatalf("ALL equity-only must not fall back to DB: %+v", perfC)
	}
	if len(perfC.Equity) == 0 {
		t.Fatalf("ALL equity-only must keep live equity: %+v", perfC)
	}
}

// TestLivePerformance_ALLStalePortfolioNotReady (M2): a stale portfolio used
// through stale-on-error must mark DataError even when leaderboard refs supply
// metrics; as_of stays the stale fetch time.
func TestLivePerformance_ALLStalePortfolioNotReady(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	pnl, roi, vol := 55.0, 3.5, 900.0
	if err := repo.UpsertLeaderboardRef(ctx, &LeaderboardRef{
		VenueID: venueID, WalletAddress: addr, Window: LBWindowForPeriod[PeriodALL],
		PnL: &pnl, ROI: &roi, Volume: &vol, FetchedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("leaderboard ref: %v", err)
	}

	now := time.Now().UTC()
	staleAt := now.Add(-2 * time.Minute)
	cache := NewOnDemandCache(LiveCacheTTL)
	key := portfolioCacheKey(DefaultVenue, addr)
	cache.setWithTTL(key, testPortfolio("100"), 20*time.Millisecond)
	cache.mu.Lock()
	it := cache.m[key]
	it.fetchedAt = staleAt
	it.expiresAt = staleAt.Add(20 * time.Millisecond)
	cache.m[key] = it
	cache.mu.Unlock()

	svc := NewService(repo, nil, []byte("all-stale-portfolio-secret-32b!")).
		WithOnDemand(&countingUniverseFake{portfolioErr: errors.New("portfolio 429")}, cache).
		WithCacheConfig(20*time.Millisecond, 50*time.Millisecond, 1024)
	snap, err := fetchLivePerformance(ctx, svc, venueID, addr, DefaultVenue,
		PeriodALL, PerformanceModePerps, false, now)
	if err != nil {
		t.Fatalf("ALL: %v", err)
	}
	if snap.Metrics == nil || snap.Metrics.DataStatus != DataError {
		t.Fatalf("stale portfolio must mark metrics DataError: %+v", snap.Metrics)
	}
	if !snap.AsOf.Equal(staleAt) {
		t.Fatalf("as_of = %v, want stale portfolio vintage %v", snap.AsOf, staleAt)
	}
	if len(snap.Equity) == 0 {
		t.Fatal("stale portfolio equity should still be served")
	}
}
