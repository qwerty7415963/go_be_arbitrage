//go:build integration

package trader

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRepo_AggregateOverviewSeries_SingleQueryAndParity(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID, _ := newSeriesVenue(t, pool, "p3-parity")
	t.Cleanup(func() {
		c := context.Background()
		for _, q := range []string{
			`DELETE FROM trader_daily_stats WHERE venue_id=$1`,
			`DELETE FROM trader_equity_daily WHERE venue_id=$1`,
			`DELETE FROM trader_period_metrics WHERE venue_id=$1`,
			`DELETE FROM trader_registry WHERE venue_id=$1`,
		} {
			_, _ = pool.Exec(c, q, venueID)
		}
	})

	now := time.Now().UTC()
	day := now.Truncate(24 * time.Hour)
	w1, w2, w3, w4 := testAddr(), testAddr(), testAddr(), testAddr()
	for _, a := range []string{w1, w2, w3, w4} {
		if _, _, err := repo.UpsertRegistry(ctx, venueID, a, SourceLeaderboard, nil, nil); err != nil {
			t.Fatalf("registry: %v", err)
		}
	}
	pnl := func(v float64) *float64 { return &v }
	lc, sc := int64(3), int64(1)
	tc := int64(4)
	vol := 1000.0
	for _, item := range []struct {
		addr string
		pnl  *float64
	}{{w1, pnl(500000)}, {w2, pnl(-50000)}, {w3, pnl(0)}, {w4, nil}} {
		if item.pnl == nil {
			continue
		}
		m := &PeriodMetrics{VenueID: venueID, WalletAddress: item.addr, Period: Period30D,
			AsOf: now, PnL: item.pnl, RealizedPnL: item.pnl, Volume: &vol,
			TradeCount: &tc, LongCount: &lc, ShortCount: &sc,
			DataStatus: DataReady, CalculationVersion: CurrentCalculationVersion}
		if err := repo.UpsertPeriodMetrics(ctx, m); err != nil {
			t.Fatalf("period metrics: %v", err)
		}
	}
	// w1: latest equity 600000 -> whale; w2: perp equity overrides combined -> large;
	// w4: equity 5000 -> small but no period metrics.
	eq := func(addr string, d time.Time, start, end, endPerp *float64) {
		if err := repo.UpsertEquityDaily(ctx, venueID, addr, EquityDay{
			Date: d, StartEquity: start, EndEquity: end, PeakEquity: end,
			StartEquityPerp: start, EndEquityPerp: endPerp, PeakEquityPerp: endPerp,
		}); err != nil {
			t.Fatalf("equity: %v", err)
		}
	}
	eq(w1, day.AddDate(0, 0, -2), pnl(100), pnl(500000), nil)
	eq(w1, day.AddDate(0, 0, -1), pnl(500000), pnl(600000), nil)
	eq(w2, day.AddDate(0, 0, -1), pnl(100), pnl(500), pnl(200000))
	eq(w4, day, pnl(5000), pnl(5000), nil)
	// Daily stats in window: include null realized_pnl row and rows outside window.
	r1, r2, r3 := 100.0, -50.0, 25.0
	for _, ds := range []*DailyStats{
		{VenueID: venueID, WalletAddress: w1, StatDate: day.AddDate(0, 0, -1), RealizedPnL: &r1, TradeCount: 1, LongCount: 1},
		{VenueID: venueID, WalletAddress: w1, StatDate: day, RealizedPnL: &r2, TradeCount: 1, ShortCount: 1},
		{VenueID: venueID, WalletAddress: w2, StatDate: day.AddDate(0, 0, -1), RealizedPnL: &r3, TradeCount: 1, LongCount: 1},
		{VenueID: venueID, WalletAddress: w2, StatDate: day, RealizedPnL: nil, TradeCount: 1},
		{VenueID: venueID, WalletAddress: w3, StatDate: day, RealizedPnL: &r1, TradeCount: 1},
		{VenueID: venueID, WalletAddress: w4, StatDate: day, RealizedPnL: &r1, TradeCount: 1},
		{VenueID: venueID, WalletAddress: w1, StatDate: day.AddDate(0, 0, -40), RealizedPnL: &r1, TradeCount: 1},
	} {
		if err := repo.UpsertDailyStats(ctx, ds); err != nil {
			t.Fatalf("daily stats: %v", err)
		}
	}
	since := day.AddDate(0, 0, -29)

	legacyPnl, err := repo.AggregateDailyPnLSeries(ctx, venueID, Period30D, "realized_pnl", since)
	if err != nil {
		t.Fatalf("legacy pnl: %v", err)
	}
	legacyAcct, err := repo.AggregateAccountDailyPnLSeries(ctx, venueID, since)
	if err != nil {
		t.Fatalf("legacy account: %v", err)
	}
	legacyCount, err := repo.SeriesWalletCount(ctx, venueID, Period30D, "realized_pnl", since)
	if err != nil {
		t.Fatalf("legacy count: %v", err)
	}
	gotPnl, gotAcct, gotCount, err := repo.AggregateOverviewSeries(ctx, venueID, Period30D, "realized_pnl", since)
	if err != nil {
		t.Fatalf("aggregate series: %v", err)
	}
	if gotCount != legacyCount {
		t.Errorf("series_wallets=%d want %d", gotCount, legacyCount)
	}
	compareSeriesRows := func(label string, got, want []DailyPnLSeriesRow) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s rows=%d want %d\ngot=%v\nwant=%v", label, len(got), len(want), got, want)
		}
		for i := range want {
			if !got[i].Date.Equal(want[i].Date) || got[i].Bucket != want[i].Bucket || got[i].Pnl != want[i].Pnl {
				t.Errorf("%s[%d]=%+v want %+v", label, i, got[i], want[i])
			}
		}
	}
	compareSeriesRows("pnl", gotPnl, legacyPnl)
	compareSeriesRows("account", gotAcct, legacyAcct)

	// Empty venue: both slices absent/empty and wallet count 0.
	emptyVenue, _ := newSeriesVenue(t, pool, "p3-empty")
	ePnl, eAcct, eCount, err := repo.AggregateOverviewSeries(ctx, emptyVenue, Period30D, "realized_pnl", since)
	if err != nil {
		t.Fatalf("empty aggregate: %v", err)
	}
	if len(ePnl) != 0 || len(eAcct) != 0 || eCount != 0 {
		t.Errorf("empty venue got pnl=%v acct=%v count=%d", ePnl, eAcct, eCount)
	}

	// One consolidated series query (pnl+account in a single daily pass) plus
	// the second wallet-count distinct pass; transactions also SET LOCAL jit=off.
	rec := &queryRecorder{}
	rpool := testPoolWithRecorder(t, rec)
	rrepo := NewRepository(rpool)
	rec.reset()
	if _, _, _, err := rrepo.AggregateOverviewSeries(ctx, emptyVenue, Period30D, "realized_pnl", since); err != nil {
		t.Fatalf("recorded aggregate: %v", err)
	}
	if n := rec.count("trader_daily_stats"); n != 2 {
		t.Errorf("overview series must issue one consolidated series query + one wallet count query; got %d touching daily_stats", n)
	}
	if n := rec.count("FILTER (WHERE wb.pnl_bucket"); n != 1 {
		t.Errorf("pnl/account series filters must be consolidated into one query; got %d", n)
	}
	if n := rec.count("daily_wallets"); n != 1 {
		t.Errorf("wallet count must use one distinct pass; got %d", n)
	}
	if n := rec.count("SET LOCAL jit = off"); n != 2 {
		t.Errorf("analytics queries must disable JIT locally; got %d SET LOCAL statements", n)
	}
}

func TestRepo_AggregateOverviewSeries_EquityPerpIndexUsed(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	venueID := testVenue(t, pool)
	since := time.Now().UTC().AddDate(0, 0, -29).Truncate(24 * time.Hour)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	// Isolate the new covering index from the legacy one for a deterministic plan.
	if _, err := tx.Exec(ctx, `DROP INDEX IF EXISTS idx_equity_wallet_date`); err != nil {
		t.Fatalf("drop legacy index in tx: %v", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatalf("set enable_seqscan: %v", err)
	}
	rows, err := tx.Query(ctx, `EXPLAIN (FORMAT TEXT) `+overviewSeriesQuery("realized_pnl"),
		venueID, Period30D, since.Format("2006-01-02"))
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain: %v", err)
		}
		lines = append(lines, line)
	}
	rows.Close()
	plan := strings.Join(lines, "\n")
	if !strings.Contains(plan, "idx_equity_wallet_date_perp") {
		t.Errorf("EXPLAIN did not use idx_equity_wallet_date_perp:\n%s", plan)
	}
}
