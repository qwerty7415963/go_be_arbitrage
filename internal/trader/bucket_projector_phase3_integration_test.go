//go:build integration

package trader

import (
	"context"
	"testing"
	"time"
)

func TestBucketProjector_RefreshActiveWarmsVenue(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID, venueCode := newSeriesVenue(t, pool, "p3-bucket")
	t.Cleanup(func() {
		c := context.Background()
		for _, q := range []string{
			`DELETE FROM trader_bucket_detail WHERE venue_id=$1`,
			`DELETE FROM trader_bucket_members WHERE venue_id=$1`,
			`DELETE FROM trader_bucket_markets WHERE venue_id=$1`,
			`DELETE FROM trader_bucket_counts WHERE venue_id=$1`,
			`DELETE FROM trader_bucket_projector_state WHERE venue_id=$1`,
			`DELETE FROM trader_daily_stats WHERE venue_id=$1`,
			`DELETE FROM trader_equity_daily WHERE venue_id=$1`,
			`DELETE FROM trader_period_metrics WHERE venue_id=$1`,
			`DELETE FROM trader_registry WHERE venue_id=$1`,
		} {
			_, _ = pool.Exec(c, q, venueID)
		}
	})

	addr := testAddr()
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	now := time.Now().UTC()
	day := now.Truncate(24 * time.Hour)
	pnl := 500000.0
	vol := 1000.0
	lc, sc := int64(2), int64(1)
	tc := int64(3)
	if err := repo.UpsertPeriodMetrics(ctx, &PeriodMetrics{
		VenueID: venueID, WalletAddress: addr, Period: Period30D, AsOf: now,
		PnL: &pnl, RealizedPnL: &pnl, Volume: &vol, TradeCount: &tc,
		LongCount: &lc, ShortCount: &sc, DataStatus: DataReady,
		CalculationVersion: CurrentCalculationVersion,
	}); err != nil {
		t.Fatalf("period metrics: %v", err)
	}
	eq := 600000.0
	if err := repo.UpsertEquityDaily(ctx, venueID, addr, EquityDay{
		Date: day, StartEquity: &eq, EndEquity: &eq, PeakEquity: &eq,
	}); err != nil {
		t.Fatalf("equity: %v", err)
	}
	rp := 10.0
	if err := repo.UpsertDailyStats(ctx, &DailyStats{
		VenueID: venueID, WalletAddress: addr, StatDate: day,
		RealizedPnL: &rp, TradeCount: 1, LongCount: 1,
	}); err != nil {
		t.Fatalf("daily stats: %v", err)
	}

	svc := NewService(repo, nil, nil)
	// Cold fallback before any read model exists must remain correct.
	detail, err := svc.BucketDetail(ctx, venueCode, "pnl", "very_profitable", "30D", "30D")
	if err != nil || detail == nil {
		t.Fatalf("cold bucket fallback: detail=%v err=%v", detail, err)
	}
	if detail.WalletCount != 1 {
		t.Errorf("fallback wallet_count=%d want 1", detail.WalletCount)
	}

	proj := NewBucketProjector(repo, svc)
	svc.WithBucketProjector(proj)
	proj.RefreshActive(ctx, venueID)

	state, err := repo.GetProjectorState(ctx, venueID)
	if err != nil || state == nil || state.RefreshStatus != "ready" {
		t.Fatalf("projector state after RefreshActive: state=%+v err=%v", state, err)
	}
	payload, err := repo.GetBucketDetailPayload(ctx, venueID, "pnl", "very_profitable", "30D", "30D")
	if err != nil || payload == nil {
		t.Fatalf("bucket read model not warmed: payload=%v err=%v", payload, err)
	}
	// Warm read model path returns detail without recomputing.
	warm, err := svc.BucketDetail(ctx, venueCode, "pnl", "very_profitable", "30D", "30D")
	if err != nil || warm == nil || warm.WalletCount != 1 {
		t.Fatalf("warm bucket detail: detail=%+v err=%v", warm, err)
	}
}
