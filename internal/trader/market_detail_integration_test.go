//go:build integration

package trader

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type rollupRow struct {
	Market      string
	Trades      int64
	Wins        int64
	Pnl         float64
	Volume      float64
	Long        int64
	Short       int64
	LastTradeAt *time.Time
}

func readRollupRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, addr string, day time.Time) map[string]rollupRow {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT market, trade_count, win_count, realized_pnl, volume,
		       long_count, short_count, last_trade_at
		FROM trader_market_daily_stats
		WHERE venue_id = $1 AND wallet_address = $2
		  AND stat_date = ($3::timestamptz AT TIME ZONE 'UTC')::date`,
		venueID, addr, day)
	if err != nil {
		t.Fatalf("read rollup: %v", err)
	}
	defer rows.Close()
	out := map[string]rollupRow{}
	for rows.Next() {
		var r rollupRow
		if err := rows.Scan(&r.Market, &r.Trades, &r.Wins, &r.Pnl, &r.Volume,
			&r.Long, &r.Short, &r.LastTradeAt); err != nil {
			t.Fatalf("scan rollup: %v", err)
		}
		out[r.Market] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rollup rows: %v", err)
	}
	return out
}

// MD-I-01: ReplaceTradesForDay maintains the rollup for the wallet/day and
// removes markets that disappeared when the day is recomputed.
func TestRepo_MarketDailyRollup_Maintenance(t *testing.T) {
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
	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)

	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, []CompletedTrade{
		{Market: "BTC", Long: true, OpenTime: day.Add(time.Hour), CloseTime: day.Add(2 * time.Hour), Volume: 1000, PnL: 100, Fees: 1, Fills: 1},
		{Market: "BTC", Long: false, OpenTime: day.Add(3 * time.Hour), CloseTime: day.Add(4 * time.Hour), Volume: 500, PnL: -20, Fees: 1, Fills: 1},
		{Market: "ETH", Long: false, OpenTime: day.Add(5 * time.Hour), CloseTime: day.Add(6 * time.Hour), Volume: 700, PnL: 30, Fees: 1, Fills: 1},
	}); err != nil {
		t.Fatalf("replace day1: %v", err)
	}

	got := readRollupRows(t, ctx, pool, venueID, addr, day)
	if len(got) != 2 {
		t.Fatalf("want 2 rollup markets, got %d: %+v", len(got), got)
	}
	btc, ok := got["BTC"]
	if !ok {
		t.Fatalf("BTC rollup missing: %+v", got)
	}
	if btc.Trades != 2 || btc.Wins != 1 || math.Abs(btc.Pnl-80) > 1e-9 ||
		math.Abs(btc.Volume-1500) > 1e-9 || btc.Long != 1 || btc.Short != 1 {
		t.Errorf("BTC rollup wrong: %+v", btc)
	}
	if btc.LastTradeAt == nil || !btc.LastTradeAt.Equal(day.Add(4*time.Hour)) {
		t.Errorf("BTC last_trade_at = %v, want %v", btc.LastTradeAt, day.Add(4*time.Hour))
	}

	// Recompute the same day with only BTC: ETH must be removed as stale.
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, []CompletedTrade{
		{Market: "BTC", Long: true, OpenTime: day.Add(time.Hour), CloseTime: day.Add(2 * time.Hour), Volume: 3000, PnL: 200, Fees: 2, Fills: 1},
	}); err != nil {
		t.Fatalf("replace day2: %v", err)
	}
	got = readRollupRows(t, ctx, pool, venueID, addr, day)
	if len(got) != 1 {
		t.Fatalf("want 1 rollup market after recompute, got %d: %+v", len(got), got)
	}
	if b := got["BTC"]; b.Trades != 1 || b.Wins != 1 || math.Abs(b.Pnl-200) > 1e-9 || math.Abs(b.Volume-3000) > 1e-9 {
		t.Errorf("BTC rollup not updated: %+v", b)
	}
	if _, ok := got["ETH"]; ok {
		t.Error("stale ETH row must be removed when the day is recomputed")
	}

	// Empty recompute clears the day.
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, nil); err != nil {
		t.Fatalf("replace empty: %v", err)
	}
	if got = readRollupRows(t, ctx, pool, venueID, addr, day); len(got) != 0 {
		t.Errorf("empty recompute must clear rollup: %+v", got)
	}
}

// MD-I-02: GetMarketWallets matches a raw-trade reference aggregation over the
// same inclusive UTC day range, including exact last_trade_after filtering.
func TestRepo_GetMarketWallets_ParityWithRawTrades(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)

	day1 := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)

	type seed struct {
		addr   string
		equity float64
		trades map[time.Time][]CompletedTrade // day -> trades
	}
	seeds := []seed{
		{
			addr: testAddr(), equity: 2500,
			trades: map[time.Time][]CompletedTrade{
				day1: {
					{Market: "BTC", Long: true, OpenTime: day1.Add(time.Hour), CloseTime: day1.Add(2 * time.Hour), Volume: 1000, PnL: 100, Fees: 1, Fills: 1},
					{Market: "BTC", Long: false, OpenTime: day1.Add(3 * time.Hour), CloseTime: day1.Add(4 * time.Hour), Volume: 500, PnL: -25, Fees: 1, Fills: 1},
					{Market: "ETH", Long: true, OpenTime: day1.Add(3 * time.Hour), CloseTime: day1.Add(4 * time.Hour), Volume: 400, PnL: 10, Fees: 1, Fills: 1},
				},
				day2: {
					{Market: "BTC", Long: false, OpenTime: day2.Add(time.Hour), CloseTime: day2.Add(2 * time.Hour), Volume: 2000, PnL: 60, Fees: 2, Fills: 2},
				},
			},
		},
		{
			addr: testAddr(), equity: 200000,
			trades: map[time.Time][]CompletedTrade{
				day1: {
					{Market: "BTC", Long: true, OpenTime: day1.Add(5 * time.Hour), CloseTime: day1.Add(6 * time.Hour), Volume: 800, PnL: -40, Fees: 1, Fills: 1},
				},
			},
		},
		{
			addr: testAddr(), equity: 25000,
			trades: map[time.Time][]CompletedTrade{
				day2: {
					{Market: "BTC", Long: true, OpenTime: day2.Add(2 * time.Hour), CloseTime: day2.Add(3 * time.Hour), Volume: 650, PnL: 5, Fees: 1, Fills: 1},
				},
			},
		},
	}
	equity := map[string]float64{}
	for _, s := range seeds {
		equity[s.addr] = s.equity
		cleanupAddrs(t, pool, venueID, s.addr)
		if _, _, err := repo.UpsertRegistry(ctx, venueID, s.addr, SourceLeaderboard, nil, nil); err != nil {
			t.Fatalf("registry %s: %v", s.addr, err)
		}
		for day, trades := range s.trades {
			if err := repo.ReplaceTradesForDay(ctx, venueID, s.addr, day, trades); err != nil {
				t.Fatalf("replace %s %v: %v", s.addr, day, err)
			}
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_equity_daily (venue_id, wallet_address, stat_date, end_equity)
			VALUES ($1, $2, $3, $4)`, venueID, s.addr, day2, s.equity); err != nil {
			t.Fatalf("equity %s: %v", s.addr, err)
		}
	}

	rows, total, err := repo.GetMarketWallets(ctx, venueID, "BTC", day1, day2, nil, nil, nil, nil, "volume", "desc", 1, 100)
	if err != nil {
		t.Fatalf("GetMarketWallets: %v", err)
	}
	if total != len(seeds) {
		t.Errorf("total = %d, want %d", total, len(seeds))
	}
	if len(rows) != len(seeds) {
		t.Fatalf("rows = %d, want %d", len(rows), len(seeds))
	}

	// Reference aggregation straight from durable trades (inclusive UTC days).
	ref := referenceMarketAgg(t, ctx, pool, venueID, "BTC", day1, day2.Add(24*time.Hour))
	byAddr := map[string]MarketWalletRow{}
	for _, r := range rows {
		byAddr[r.Address] = r
	}
	for addr, want := range ref {
		got, ok := byAddr[addr]
		if !ok {
			t.Errorf("wallet %s missing from GetMarketWallets", addr)
			continue
		}
		if got.Trades != want.trades || got.LongCount != want.long || got.ShortCount != want.short {
			t.Errorf("%s counts: got %+v want %+v", addr, got, want)
		}
		if !approx(got.Volume, want.volume) || !approx(got.RealizedPnl, want.pnl) {
			t.Errorf("%s volume/pnl: got %.6f/%.6f want %.6f/%.6f", addr, got.Volume, got.RealizedPnl, want.volume, want.pnl)
		}
		if got.WinRate == nil || !approx(*got.WinRate, want.winRate) {
			t.Errorf("%s win_rate: got %v want %.6f", addr, got.WinRate, want.winRate)
		}
		if got.LastTradeAt == nil || !got.LastTradeAt.Equal(*want.lastTradeAt) {
			t.Errorf("%s last_trade_at: got %v want %v", addr, got.LastTradeAt, want.lastTradeAt)
		}
		if got.Cohort != AccountBucketFor(equity[addr]) {
			t.Errorf("%s cohort: got %q want %q", addr, got.Cohort, AccountBucketFor(equity[addr]))
		}
		if got.Bias != Sentiment(want.long, want.short) {
			t.Errorf("%s bias: got %q want %q", addr, got.Bias, Sentiment(want.long, want.short))
		}
	}

	// Exact last_trade_after: only wallets whose MAX(closed_at) is at/after the
	// cutoff survive. A last trade exactly at 06:00 must pass (>= semantics).
	cutoff := day1.Add(6 * time.Hour)
	filtered, ftotal, err := repo.GetMarketWallets(ctx, venueID, "BTC", day1, day2, nil, nil, &cutoff, nil, "last_trade", "desc", 1, 100)
	if err != nil {
		t.Fatalf("filtered GetMarketWallets: %v", err)
	}
	if ftotal != len(filtered) {
		t.Errorf("filtered total mismatch: %d vs %d", ftotal, len(filtered))
	}
	for _, r := range filtered {
		if r.LastTradeAt == nil || r.LastTradeAt.Before(cutoff) {
			t.Errorf("wallet %s survived last_trade_after with last %v", r.Address, r.LastTradeAt)
		}
	}
	// Wallet A last day2 02:00, wallet B last exactly day1 06:00, wallet C last
	// day2 03:00 → A, B and C all qualify; add a wallet seeded with no BTC
	// trades is irrelevant. Expect all three seeds here.
	if len(filtered) != len(seeds) {
		t.Errorf("last_trade_after inclusive cutoff: got %d rows, want %d", len(filtered), len(seeds))
	}
}

// MD-I-04: total is the true filtered count even when OFFSET skips past the
// last row (empty page). Regression for COUNT(*) OVER() returning no rows.
func TestRepo_GetMarketWallets_PaginationTotal(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	market := "PGTEST"
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

	addrs := []string{testAddr(), testAddr(), testAddr()}
	for i, addr := range addrs {
		cleanupAddrs(t, pool, venueID, addr)
		if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
			t.Fatalf("registry %s: %v", addr, err)
		}
		if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day, []CompletedTrade{
			{Market: market, Long: true, OpenTime: day.Add(time.Hour), CloseTime: day.Add(2 * time.Hour), Volume: float64(100 * (i + 1)), PnL: 10, Fees: 1, Fills: 1},
		}); err != nil {
			t.Fatalf("replace %s: %v", addr, err)
		}
	}

	// Page 1 of 2: two rows, total 3.
	rows, total, err := repo.GetMarketWallets(ctx, venueID, market, day, day, nil, nil, nil, nil, "volume", "desc", 1, 2)
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if len(rows) != 2 || total != 3 {
		t.Errorf("page 1: len=%d total=%d, want len=2 total=3", len(rows), total)
	}

	// Page 2: one row, total still 3.
	rows, total, err = repo.GetMarketWallets(ctx, venueID, market, day, day, nil, nil, nil, nil, "volume", "desc", 2, 2)
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(rows) != 1 || total != 3 {
		t.Errorf("page 2: len=%d total=%d, want len=1 total=3", len(rows), total)
	}

	// Page 3: offset past the end → empty page but true total 3.
	rows, total, err = repo.GetMarketWallets(ctx, venueID, market, day, day, nil, nil, nil, nil, "volume", "desc", 3, 2)
	if err != nil {
		t.Fatalf("page 3: %v", err)
	}
	if len(rows) != 0 || total != 3 {
		t.Errorf("page 3: len=%d total=%d, want len=0 total=3", len(rows), total)
	}
}

type refAgg struct {
	trades      int
	winRate     float64
	volume      float64
	pnl         float64
	long, short int64
	lastTradeAt *time.Time
}

func referenceMarketAgg(t *testing.T, ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, market string, from, to time.Time) map[string]refAgg {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT wallet_address,
		  COUNT(*)::int AS trades,
		  COUNT(*) FILTER (WHERE pnl > 0)::int AS wins,
		  COALESCE(SUM(volume), 0) AS volume,
		  COALESCE(SUM(pnl), 0) AS realized_pnl,
		  COUNT(*) FILTER (WHERE side = 'LONG')::bigint AS long_count,
		  COUNT(*) FILTER (WHERE side = 'SHORT')::bigint AS short_count,
		  MAX(closed_at) AS last_trade_at
		FROM trader_trades
		WHERE venue_id = $1 AND market = $2 AND closed_at >= $3 AND closed_at < $4
		GROUP BY wallet_address`, venueID, market, from, to)
	if err != nil {
		t.Fatalf("reference agg: %v", err)
	}
	defer rows.Close()
	out := map[string]refAgg{}
	for rows.Next() {
		var addr string
		var a refAgg
		var wins int
		if err := rows.Scan(&addr, &a.trades, &wins, &a.volume, &a.pnl,
			&a.long, &a.short, &a.lastTradeAt); err != nil {
			t.Fatalf("scan reference: %v", err)
		}
		if a.trades > 0 {
			a.winRate = 100.0 * float64(wins) / float64(a.trades)
		}
		out[addr] = a
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reference rows: %v", err)
	}
	return out
}

// MD-I-03: snapshot aggregation is unchanged with the new trader_positions index.
func TestRepo_GetMarketSnapshot_Unchanged(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)

	coin := "MDTEST"
	addrs := []string{testAddr(), testAddr()}
	for _, a := range addrs {
		cleanupAddrs(t, pool, venueID, a)
		if _, _, err := repo.UpsertRegistry(ctx, venueID, a, SourceLeaderboard, nil, nil); err != nil {
			t.Fatalf("registry: %v", err)
		}
	}
	stamp := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_positions
			(venue_id, wallet_address, coin, side, size, position_value, unrealized_pnl, margin_used, leverage, as_of, updated_at)
		VALUES
			($1,$2,$4,'LONG',1,1000,50,100,10,$5,$5),
			($1,$3,$4,'SHORT',1,500,-20,60,5,$5,$5)`,
		venueID, addrs[0], addrs[1], coin, stamp); err != nil {
		t.Fatalf("positions: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM trader_positions WHERE venue_id=$1 AND coin=$2`, venueID, coin)
	})

	snap, err := repo.GetMarketSnapshot(ctx, venueID, coin)
	if err != nil {
		t.Fatalf("GetMarketSnapshot: %v", err)
	}
	if !approx(snap.OpenNotionalLong, 1000) || !approx(snap.OpenNotionalShort, 500) {
		t.Errorf("notional: long=%v short=%v", snap.OpenNotionalLong, snap.OpenNotionalShort)
	}
	if !approx(snap.UnrealizedPnlLong, 50) || !approx(snap.UnrealizedPnlShort, -20) {
		t.Errorf("upnl: long=%v short=%v", snap.UnrealizedPnlLong, snap.UnrealizedPnlShort)
	}
	if snap.TradersLong != 1 || snap.TradersShort != 1 || snap.TradersTotal != 2 {
		t.Errorf("traders: %+v", snap)
	}
	if !approx(snap.LongShortRatio, 2) {
		t.Errorf("long/short ratio = %v, want 2", snap.LongShortRatio)
	}
	if snap.SyncedAt != stamp.Format(time.RFC3339) {
		t.Errorf("synced_at = %q, want %q", snap.SyncedAt, stamp.Format(time.RFC3339))
	}
}

func approx(a, b float64) bool {
	return math.Abs(a-b) <= 1e-6*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}
