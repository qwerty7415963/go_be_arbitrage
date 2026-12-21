// Command seed prepares an isolated performance database for the k6 HTTP
// performance suite. It only writes to databases whose name contains "test"
// or "perf", and every row it creates is scoped to the perf venue/user so
// -clean can remove it without touching other test fixtures.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const (
	perfVenueCode = "perf-hyperliquid"
	perfEmail     = "perf-load@arbitrage.local"
	perfUserID    = "11111111-2222-4333-8444-555555555555"
	defaultDSN    = "postgres://test:test@localhost:5433/arbitrage_test?sslmode=disable"
)

var perfMarkets = []string{"BTC", "ETH", "SOL"}

type seedConfig struct {
	DSN             string
	Password        string
	Wallets         int
	OverviewWallets int
	Days            int
	TradesPerWallet int
	Groups          int
	MembersPerGroup int
	Follows         int
	EventWallets    int
	Clean           bool
}

func envInt(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		fmt.Fprintf(os.Stderr, "ignore invalid %s=%q, using %d\n", name, raw, def)
		return def
	}
	return n
}

func loadConfig() seedConfig {
	dsn := strings.TrimSpace(os.Getenv("PERF_DB_URL"))
	if dsn == "" {
		dsn = defaultDSN
	}
	password := os.Getenv("PERF_PASSWORD")
	if password == "" {
		password = "PerfLoadPass123!"
	}
	return seedConfig{
		DSN:             dsn,
		Password:        password,
		Wallets:         envInt("PERF_WALLETS", 100000),
		OverviewWallets: envInt("PERF_OVERVIEW_WALLETS", 30000),
		Days:            envInt("PERF_DAYS", 30),
		TradesPerWallet: envInt("PERF_TRADES_PER_WALLET", 4),
		Groups:          envInt("PERF_GROUPS", 10),
		MembersPerGroup: envInt("PERF_GROUP_MEMBERS", 50),
		Follows:         envInt("PERF_FOLLOWS", 500),
		EventWallets:    envInt("PERF_EVENT_WALLETS", 3000),
	}
}

func guardDatabaseName(dsn string) error {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("parse PERF_DB_URL: %w", err)
	}
	name := strings.ToLower(cfg.ConnConfig.Database)
	if !strings.Contains(name, "test") && !strings.Contains(name, "perf") {
		return fmt.Errorf("refusing to seed database %q: name must contain \"test\" or \"perf\"", cfg.ConnConfig.Database)
	}
	if cfg.ConnConfig.Host != "localhost" && cfg.ConnConfig.Host != "127.0.0.1" && cfg.ConnConfig.Host != "::1" {
		fmt.Fprintf(os.Stderr, "warning: seeding non-local database host %q\n", cfg.ConnConfig.Host)
	}
	return nil
}

func main() {
	cleanOnly := flag.Bool("clean", false, "remove perf rows and exit")
	flag.Parse()

	cfg := loadConfig()
	cfg.Clean = *cleanOnly
	if err := guardDatabaseName(cfg.DSN); err != nil {
		fatal(err)
	}
	if cfg.OverviewWallets > cfg.Wallets {
		cfg.OverviewWallets = cfg.Wallets
	}
	if cfg.MembersPerGroup > cfg.OverviewWallets {
		cfg.MembersPerGroup = cfg.OverviewWallets
	}
	if cfg.TradesPerWallet > 4 {
		cfg.TradesPerWallet = 4
	}
	if cfg.Days < 22 && cfg.TradesPerWallet > 3 {
		cfg.TradesPerWallet = 3
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DSN)
	if err != nil {
		fatal(err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		fatal(fmt.Errorf("ping database: %w", err))
	}

	if err := cleanup(ctx, pool); err != nil {
		fatal(fmt.Errorf("cleanup: %w", err))
	}
	if cfg.Clean {
		fmt.Println("perf rows cleaned")
		return
	}
	if err := seed(ctx, pool, cfg); err != nil {
		fatal(fmt.Errorf("seed: %w", err))
	}
	fmt.Printf("perf seed complete: venue=%s user=%s wallets=%d cohort=%d days=%d\n",
		perfVenueCode, perfEmail, cfg.Wallets, cfg.OverviewWallets, cfg.Days)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "perf-seed:", err)
	os.Exit(1)
}

func walletAddr(i int) string { return fmt.Sprintf("0xbeef%036x", i+1) }

func deterministicUUID(key string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("perf:"+key))
}

func cleanup(ctx context.Context, pool *pgxpool.Pool) error {
	venueIDs, err := idsWhere(ctx, pool, `SELECT id FROM venues WHERE code = $1`, perfVenueCode)
	if err != nil {
		return err
	}
	userIDs, err := idsWhere(ctx, pool, `SELECT id FROM users WHERE email = $1 OR id = $2`, perfEmail, perfUserID)
	if err != nil {
		return err
	}
	// Groups have no ON DELETE CASCADE from users: deleting them first also
	// removes members, alerts, alert events and membership events.
	if _, err := pool.Exec(ctx, `DELETE FROM trader_groups WHERE user_id = ANY($1::uuid[])`, userIDs); err != nil {
		return fmt.Errorf("delete groups: %w", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_follows WHERE user_id = ANY($1::uuid[]) OR venue_id = ANY($2::uuid[])`, userIDs, venueIDs); err != nil {
		return fmt.Errorf("delete follows: %w", err)
	}
	// Bulk-delete children before trader_registry: explicit venue-scoped
	// deletes are much faster than cascading millions of rows one by one.
	for _, table := range []string{
		"trader_bucket_counts", "trader_bucket_detail", "trader_bucket_markets",
		"trader_bucket_members", "trader_bucket_projector_state", "trader_overview_snapshots",
		"trader_period_metrics", "trader_daily_stats", "trader_equity_daily",
		"trader_equity_intraday", "trader_leaderboard_ref", "trader_market_daily_stats",
		"trader_positions", "trader_position_summary", "trader_trades", "trader_wallet_event",
		"trader_sync_state", "trader_fill_buffer", "trader_wallet_event_state",
		"trader_wallet_cycle_state", "trader_position_snapshot_daily",
	} {
		if _, err := pool.Exec(ctx, `DELETE FROM `+table+` WHERE venue_id = ANY($1::uuid[])`, venueIDs); err != nil {
			return fmt.Errorf("delete %s: %w", table, err)
		}
	}
	if _, err := pool.Exec(ctx, `DELETE FROM trader_registry WHERE venue_id = ANY($1::uuid[])`, venueIDs); err != nil {
		return fmt.Errorf("delete registry: %w", err)
	}

	// Venue teardown runs in one transaction and locks the venue rows first so
	// a background bucket projector cannot re-insert read-model rows between
	// cleanup statements and block the final DELETE.
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin venue cleanup: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT id FROM venues WHERE id = ANY($1::uuid[]) FOR UPDATE`, venueIDs); err != nil {
		return fmt.Errorf("lock venues: %w", err)
	}
	for _, table := range []string{
		"trader_bucket_counts", "trader_bucket_detail", "trader_bucket_markets",
		"trader_bucket_members", "trader_bucket_projector_state", "trader_overview_snapshots",
		"funding_rates", "venue_instruments", "watched_markets",
	} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE venue_id = ANY($1::uuid[])`, venueIDs); err != nil {
			return fmt.Errorf("delete %s: %w", table, err)
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM instruments WHERE canonical_symbol LIKE 'PERF-%'`); err != nil {
		return fmt.Errorf("delete instruments: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM venues WHERE id = ANY($1::uuid[])`, venueIDs); err != nil {
		return fmt.Errorf("delete venues: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit venue cleanup: %w", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, userIDs); err != nil {
		return fmt.Errorf("delete users: %w", err)
	}
	return nil
}

func idsWhere(ctx context.Context, pool *pgxpool.Pool, q string, args ...any) ([]uuid.UUID, error) {
	rows, err := pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func copyRows(ctx context.Context, pool *pgxpool.Pool, table string, cols []string, total int, row func(i int) []any) error {
	const batch = 5000
	for start := 0; start < total; start += batch {
		end := start + batch
		if end > total {
			end = total
		}
		rows := make([][]any, 0, end-start)
		for i := start; i < end; i++ {
			rows = append(rows, row(i))
		}
		if _, err := pool.CopyFrom(ctx, pgx.Identifier{table}, cols, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("%s rows [%d:%d]: %w", table, start, end, err)
		}
	}
	return nil
}

func seed(ctx context.Context, pool *pgxpool.Pool, cfg seedConfig) error {
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	// The backend only wires Hyperliquid clients when this venue exists
	// (migrations seed it; keep the seeder tolerant of an empty DB).
	if _, err := pool.Exec(ctx, `
		INSERT INTO venues (code, name, venue_type, status)
		VALUES ('hyperliquid', 'Hyperliquid', 'PERP_DEX', 'ACTIVE')
		ON CONFLICT (code) DO NOTHING`); err != nil {
		return fmt.Errorf("ensure hyperliquid venue: %w", err)
	}

	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO venues (code, name, venue_type, status)
		VALUES ($1, 'Perf Hyperliquid', 'PERP_DEX', 'ACTIVE')
		ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name, status = 'ACTIVE'
		RETURNING id`, perfVenueCode).Scan(&venueID); err != nil {
		return fmt.Errorf("upsert perf venue: %w", err)
	}
	if err := seedMarkets(ctx, pool, venueID, now); err != nil {
		return err
	}

	userID := uuid.MustParse(perfUserID)
	hash, err := bcrypt.GenerateFromPassword([]byte(cfg.Password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("bcrypt: %w", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, password_hash, status, role, auth_method)
		VALUES ($1, $2, $3, 'ACTIVE', 'user', 'email')
		ON CONFLICT (id) DO UPDATE SET
			email = EXCLUDED.email, password_hash = EXCLUDED.password_hash,
			status = 'ACTIVE', role = 'user', auth_method = 'email', updated_at = NOW()`,
		userID, perfEmail, string(hash)); err != nil {
		return fmt.Errorf("upsert perf user: %w", err)
	}
	fmt.Println("seeding registry...")
	if err := seedRegistry(ctx, pool, venueID, cfg, now); err != nil {
		return err
	}
	fmt.Println("seeding period metrics...")
	if err := seedPeriodMetrics(ctx, pool, venueID, cfg, now); err != nil {
		return err
	}
	fmt.Println("seeding daily stats and equity...")
	if err := seedDailyAndEquity(ctx, pool, venueID, cfg, today); err != nil {
		return err
	}
	fmt.Println("seeding leaderboard refs...")
	if err := seedLeaderboardRefs(ctx, pool, venueID, cfg, now); err != nil {
		return err
	}
	fmt.Println("seeding positions and summaries...")
	if err := seedPositions(ctx, pool, venueID, cfg, now); err != nil {
		return err
	}
	fmt.Println("seeding trades and market daily stats...")
	if err := seedTrades(ctx, pool, venueID, cfg, today); err != nil {
		return err
	}
	fmt.Println("seeding wallet events...")
	if err := seedWalletEvents(ctx, pool, venueID, cfg, now); err != nil {
		return err
	}
	fmt.Println("seeding groups, follows and alerts...")
	if err := seedWatchlist(ctx, pool, venueID, userID, cfg, now); err != nil {
		return err
	}
	fmt.Println("analyzing tables...")
	if _, err := pool.Exec(ctx, `ANALYZE trader_registry, trader_period_metrics, trader_daily_stats,
		trader_equity_daily, trader_leaderboard_ref, trader_positions, trader_position_summary,
		trader_trades, trader_market_daily_stats, trader_wallet_event, trader_groups,
		trader_group_members, trader_follows, group_alerts, group_alert_events`); err != nil {
		return fmt.Errorf("analyze: %w", err)
	}
	return nil
}

func seedMarkets(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, now time.Time) error {
	marks := map[string]string{"BTC": "61500", "ETH": "3050", "SOL": "155"}
	for _, market := range perfMarkets {
		instID := deterministicUUID("instrument:" + market)
		if _, err := pool.Exec(ctx, `
			INSERT INTO instruments (id, canonical_symbol, base_asset, quote_asset, instrument_type,
				contract_type, price_tick, quantity_step, discovery_status, trading_enabled)
			VALUES ($1, $2, $3, 'USDC', 'PERP', 'LINEAR', 0.01, 0.001, 'REVIEWED', false)
			ON CONFLICT (canonical_symbol) DO UPDATE SET base_asset = EXCLUDED.base_asset`,
			instID, "PERF-"+market+"-PERP", market); err != nil {
			return fmt.Errorf("instrument %s: %w", market, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO venue_instruments (venue_id, instrument_id, venue_symbol, status)
			VALUES ($1, $2, $3, 'ACTIVE')
			ON CONFLICT (venue_id, venue_symbol) DO UPDATE SET instrument_id = EXCLUDED.instrument_id, status = 'ACTIVE'`,
			venueID, instID, market); err != nil {
			return fmt.Errorf("venue instrument %s: %w", market, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO funding_rates (venue_id, instrument_id, observed_at, funding_rate,
				interval_seconds, next_funding_at, mark_price, index_price, open_interest)
			VALUES ($1, $2, $3, '0.0001', 3600, $4, $5, $5, '125000000')`,
			venueID, instID, now, now.Add(time.Hour), marks[market]); err != nil {
			return fmt.Errorf("funding rate %s: %w", market, err)
		}
	}
	return nil
}

func seedRegistry(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, cfg seedConfig, now time.Time) error {
	cols := []string{"venue_id", "wallet_address", "discovery_source", "display_name", "last_seen_at", "last_trade_at", "leaderboard_seen_at"}
	return copyRows(ctx, pool, "trader_registry", cols, cfg.Wallets, func(i int) []any {
		lastTrade := now.Add(-time.Duration(1+(i%72)) * time.Hour)
		return []any{venueID, walletAddr(i), "leaderboard", fmt.Sprintf("Perf Trader %06d", i+1), now, lastTrade, now}
	})
}

type metricVals struct {
	pnl, roi, winRate, volume, grossProfit, grossLoss, profitFactor, avgTradePnl, maxDD, hold float64
	tradeCount, longCount, longWins, shortCount, shortWins                                    int64
	lastTrade                                                                                 time.Time
}

func makeMetricVals(rng *rand.Rand, now time.Time) metricVals {
	pnl := rng.ExpFloat64()*20000 - 5000
	if rng.Intn(40) == 0 {
		pnl = 0
	}
	wins := int64(rng.Intn(300) + 1)
	losses := int64(rng.Intn(300) + 1)
	tradeCount := wins + losses
	winRate := float64(wins) * 100 / float64(tradeCount)
	longCount := int64(rng.Intn(int(tradeCount)/2 + 1))
	longWins := int64(rng.Intn(int(longCount) + 1))
	shortCount := tradeCount - longCount
	shortWins := wins - longWins
	if shortWins < 0 {
		shortWins = 0
	}
	if shortWins > shortCount {
		shortWins = shortCount
	}
	gp := math.Abs(pnl)*rng.Float64() + 500
	gl := -(math.Abs(pnl)*rng.Float64() + 250)
	return metricVals{
		pnl: pnl, roi: rng.Float64()*80 - 30, winRate: winRate,
		volume: rng.Float64()*2_000_000 + 1000, grossProfit: gp, grossLoss: gl,
		profitFactor: gp / math.Abs(gl), avgTradePnl: pnl / float64(tradeCount),
		maxDD: rng.Float64() * 35, hold: rng.Float64() * 7200,
		tradeCount: tradeCount, longCount: longCount, longWins: longWins,
		shortCount: shortCount, shortWins: shortWins,
		lastTrade: now.Add(-time.Duration(rng.Intn(72)) * time.Hour),
	}
}

func seedPeriodMetrics(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, cfg seedConfig, now time.Time) error {
	cols := []string{
		"venue_id", "wallet_address", "period", "as_of", "pnl", "realized_pnl", "roi", "win_rate",
		"trade_count", "volume", "gross_profit", "gross_loss", "profit_factor", "avg_trade_pnl",
		"long_count", "long_wins", "short_count", "short_wins", "max_drawdown_pct",
		"avg_holding_time_sec", "last_trade_at", "data_status", "calculation_version",
		"is_partial", "pnl_source", "roi_source",
	}
	insertPeriod := func(period string, limit int, seed int64) error {
		rng := rand.New(rand.NewSource(seed))
		return copyRows(ctx, pool, "trader_period_metrics", cols, limit, func(i int) []any {
			v := makeMetricVals(rng, now)
			return []any{venueID, walletAddr(i), period, now, v.pnl, v.pnl, v.roi, v.winRate,
				v.tradeCount, v.volume, v.grossProfit, v.grossLoss, v.profitFactor, v.avgTradePnl,
				v.longCount, v.longWins, v.shortCount, v.shortWins, v.maxDD, v.hold, v.lastTrade,
				"ready", 1, false, "computed", "fallback"}
		})
	}
	if err := insertPeriod("30D", cfg.Wallets, 42); err != nil {
		return err
	}
	for idx, period := range []string{"1D", "7D", "ALL"} {
		if err := insertPeriod(period, cfg.OverviewWallets, int64(142+idx)); err != nil {
			return err
		}
	}
	return nil
}

func seedDailyAndEquity(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, cfg seedConfig, today time.Time) error {
	dailyCols := []string{
		"venue_id", "wallet_address", "stat_date", "trade_count", "win_count", "loss_count",
		"breakeven_count", "realized_pnl", "fees", "volume", "gross_profit", "gross_loss",
		"long_count", "long_wins", "short_count", "short_wins", "holding_time_sec_sum",
		"holding_time_sec_count", "last_trade_at",
	}
	equityCols := []string{
		"venue_id", "wallet_address", "stat_date", "start_equity", "end_equity", "peak_equity",
		"daily_return", "start_equity_perp", "end_equity_perp", "peak_equity_perp", "daily_return_perp",
	}
	total := cfg.OverviewWallets * cfg.Days
	tradeRng := rand.New(rand.NewSource(77))
	if err := copyRows(ctx, pool, "trader_daily_stats", dailyCols, total, func(n int) []any {
		w := n / cfg.Days
		day := today.AddDate(0, 0, -(cfg.Days - 1 - n%cfg.Days))
		trades := int64(tradeRng.Intn(20))
		wins := int64(tradeRng.Intn(int(trades) + 1))
		losses := trades - wins
		pnl := tradeRng.NormFloat64()*400 + 50
		volume := 5000 + tradeRng.Float64()*80000
		gp := math.Max(pnl, 0) + 100
		gl := math.Min(pnl, 0) - 100
		lc := int64(tradeRng.Intn(int(trades) + 1))
		sc := trades - lc
		lw := int64(tradeRng.Intn(int(lc) + 1))
		sw := wins - lw
		if sw < 0 {
			sw = 0
		}
		if sw > sc {
			sw = sc
		}
		return []any{venueID, walletAddr(w), day, trades, wins, losses, 0, pnl,
			volume * 0.00045, volume, gp, gl, lc, lw, sc, sw,
			float64(trades) * 3600, trades, day.Add(12 * time.Hour)}
	}); err != nil {
		return err
	}
	eqRng := rand.New(rand.NewSource(99))
	// Base equity is stable per wallet; draw it once per wallet in a compact
	// precomputed slice so all days share the same starting capital.
	bases := make([]float64, cfg.OverviewWallets)
	for i := range bases {
		bases[i] = math.Pow(10, 3+eqRng.Float64()*3.7)
	}
	if err := copyRows(ctx, pool, "trader_equity_daily", equityCols, total, func(n int) []any {
		w := n / cfg.Days
		d := n % cfg.Days
		day := today.AddDate(0, 0, -(cfg.Days - 1 - d))
		base := bases[w]
		start := base * (1 + 0.004*float64(d-1) + 0.02*math.Sin(float64(w+d)))
		end := base * (1 + 0.004*float64(d) + 0.02*math.Sin(float64(w+d+1)))
		peak := math.Max(start, end) * 1.01
		perpStart, perpEnd, perpPeak := start*0.95, end*0.95, peak*0.95
		dr := (end - start) / start
		return []any{venueID, walletAddr(w), day, start, end, peak, dr, perpStart, perpEnd, perpPeak, dr}
	}); err != nil {
		return err
	}
	return nil
}

func seedLeaderboardRefs(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, cfg seedConfig, now time.Time) error {
	windows := []string{"day", "week", "month", "allTime"}
	cols := []string{"venue_id", "wallet_address", "lb_window", "pnl", "roi", "volume", "account_value", "fetched_at"}
	rng := rand.New(rand.NewSource(123))
	return copyRows(ctx, pool, "trader_leaderboard_ref", cols, cfg.OverviewWallets*len(windows), func(n int) []any {
		w := n / len(windows)
		win := windows[n%len(windows)]
		scale := map[string]float64{"day": 0.03, "week": 0.15, "month": 0.5, "allTime": 1}[win]
		pnl := (rng.Float64()*200000 - 40000) * scale
		return []any{venueID, walletAddr(w), win, pnl, rng.Float64()*2 - 0.3,
			rng.Float64() * 5_000_000 * scale, 100000 * (0.5 + rng.Float64()*20), now}
	})
}

func seedPositions(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, cfg seedConfig, now time.Time) error {
	// One in four cohort wallets carries two positions (BTC long, ETH short).
	walletIdx := func(n int) int { return n * 4 }
	count := (cfg.OverviewWallets + 3) / 4
	posCols := []string{
		"venue_id", "wallet_address", "coin", "side", "size", "entry_price", "mark_price",
		"position_value", "unrealized_pnl", "return_on_equity", "liquidation_price",
		"leverage", "max_leverage", "margin_used", "as_of", "updated_at",
	}
	rng := rand.New(rand.NewSource(321))
	if err := copyRows(ctx, pool, "trader_positions", posCols, count*2, func(n int) []any {
		w := walletIdx(n / 2)
		coin := "BTC"
		entry, mark, lev := 60000.0, 61500.0, 5.0
		sizeFactor := 0.002
		if n%2 == 1 {
			coin, entry, mark, lev, sizeFactor = "ETH", 3100.0, 3050.0, 3.0, 0.05
		}
		equity := 50000 + float64(w%200)*2500
		size := equity * sizeFactor * (0.5 + rng.Float64())
		if coin == "ETH" {
			size = -(equity * sizeFactor * (0.5 + rng.Float64()))
		}
		side := "LONG"
		if size < 0 {
			side = "SHORT"
		}
		notional := math.Abs(size) * mark
		upnl := size * (mark - entry)
		roe := upnl / math.Max(notional/lev, 1)
		liq := entry * 0.65
		if side == "SHORT" {
			liq = entry * 1.55
		}
		return []any{venueID, walletAddr(w), coin, side, math.Abs(size), entry, mark,
			notional, upnl, roe, liq, lev, 50.0, notional / lev, now, now}
	}); err != nil {
		return err
	}
	summaryCols := []string{"venue_id", "wallet_address", "account_value", "total_ntl_pos", "total_margin_used", "as_of", "updated_at"}
	return copyRows(ctx, pool, "trader_position_summary", summaryCols, count, func(n int) []any {
		w := walletIdx(n)
		equity := 50000 + float64(w%200)*2500
		return []any{venueID, walletAddr(w), equity * 2, equity * 0.9, equity * 0.25, now, now}
	})
}

func seedTrades(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, cfg seedConfig, today time.Time) error {
	tradeCols := []string{
		"venue_id", "wallet_address", "market", "side", "opened_at", "closed_at", "volume",
		"pnl", "fees", "fills", "updated_at", "entry_price", "exit_price", "size",
	}
	mktCols := []string{
		"venue_id", "market", "wallet_address", "stat_date", "trade_count", "win_count",
		"realized_pnl", "volume", "long_count", "short_count", "last_trade_at", "updated_at",
	}
	total := cfg.OverviewWallets * cfg.TradesPerWallet
	rng := rand.New(rand.NewSource(555))
	// Generate the per-wallet base equity once so trade sizes are realistic.
	bases := make([]float64, cfg.OverviewWallets)
	for i := range bases {
		bases[i] = math.Pow(10, 3+math.Mod(float64(i*37), 3.7))
	}
	type tradeRow struct {
		market, side                 string
		openedAt, closedAt, statDate time.Time
		volume, pnl, fees            float64
		entry, exit, size            float64
	}
	build := func(n int) tradeRow {
		w := n / cfg.TradesPerWallet
		j := n % cfg.TradesPerWallet
		market := perfMarkets[(w+j)%len(perfMarkets)]
		side := "LONG"
		if (w+j)%2 == 1 {
			side = "SHORT"
		}
		dayOffset := (j*7 + w%7) % cfg.Days
		opened := today.AddDate(0, 0, -dayOffset).Add(-time.Duration(6+j*2) * time.Hour)
		closed := opened.Add(time.Duration(1+rng.Intn(8)) * time.Hour)
		entry := map[string]float64{"BTC": 60000, "ETH": 3000, "SOL": 150}[market]
		size := math.Max(0.01, bases[w]/entry*rng.Float64()*0.5)
		exit := entry * (1 + (rng.Float64()*0.1 - 0.05))
		volume := size * exit
		pnl := (exit - entry) * size
		if side == "SHORT" {
			pnl = -pnl
		}
		return tradeRow{market: market, side: side, openedAt: opened, closedAt: closed,
			statDate: time.Date(closed.Year(), closed.Month(), closed.Day(), 0, 0, 0, 0, time.UTC),
			volume:   volume, pnl: pnl, fees: volume * 0.00045, entry: entry, exit: exit, size: size}
	}
	if err := copyRows(ctx, pool, "trader_trades", tradeCols, total, func(n int) []any {
		tr := build(n)
		return []any{venueID, walletAddr(n / cfg.TradesPerWallet), tr.market, tr.side,
			tr.openedAt, tr.closedAt, tr.volume, tr.pnl, tr.fees, 2, tr.closedAt, tr.entry, tr.exit, tr.size}
	}); err != nil {
		return err
	}
	rng = rand.New(rand.NewSource(555))
	if err := copyRows(ctx, pool, "trader_market_daily_stats", mktCols, total, func(n int) []any {
		tr := build(n)
		win := int64(0)
		if tr.pnl > 0 {
			win = 1
		}
		longCount, shortCount := int64(0), int64(1)
		if tr.side == "LONG" {
			longCount, shortCount = 1, 0
		}
		return []any{venueID, tr.market, walletAddr(n / cfg.TradesPerWallet), tr.statDate,
			1, win, tr.pnl, tr.volume, longCount, shortCount, tr.closedAt, tr.closedAt}
	}); err != nil {
		return err
	}
	return nil
}

func seedWalletEvents(ctx context.Context, pool *pgxpool.Pool, venueID uuid.UUID, cfg seedConfig, now time.Time) error {
	limit := cfg.EventWallets
	if limit > cfg.OverviewWallets {
		limit = cfg.OverviewWallets
	}
	cols := []string{"venue_id", "wallet_address", "coin", "event_type", "size_delta", "price", "realized_pnl", "occurred_at", "dedup_key"}
	return copyRows(ctx, pool, "trader_wallet_event", cols, limit*2, func(n int) []any {
		w := n / 2
		eventType := "position_opened"
		pnl := 0.0
		delta := 0.1 + float64(w%9)*0.01
		if n%2 == 1 {
			eventType = "position_closed"
			pnl = 50 + float64(w%200)
			delta = -delta
		}
		at := now.Add(-time.Duration(2+(w%48)+n%2*3) * time.Hour)
		return []any{venueID, walletAddr(w), perfMarkets[w%len(perfMarkets)], eventType, delta, 60000.0, pnl, at,
			fmt.Sprintf("perf-seed:we:%d:%d", w, n%2)}
	})
}

func seedWatchlist(ctx context.Context, pool *pgxpool.Pool, venueID, userID uuid.UUID, cfg seedConfig, now time.Time) error {
	// The default account-level wallet cap (50) would reject the seeded groups
	// plus write-scenario spare wallets. Only the isolated perf DB is affected.
	if _, err := pool.Exec(ctx, `
		INSERT INTO app_settings (key, value) VALUES ('telegram_max_wallets_per_user', '1000')
		ON CONFLICT (key) DO UPDATE SET value = '1000', updated_at = NOW()`); err != nil {
		return fmt.Errorf("raise wallet cap: %w", err)
	}

	groupIDs := make([]uuid.UUID, cfg.Groups)
	for j := 0; j < cfg.Groups; j++ {
		name := fmt.Sprintf("Perf Group %02d", j+1)
		groupIDs[j] = deterministicUUID("group:" + name)
		desc := fmt.Sprintf("Perf watchlist group %d", j+1)
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_groups (id, user_id, name, description, notify_enabled, is_favorite, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
			groupIDs[j], userID, name, desc, j%4 == 0, j%3 == 0,
			now.Add(-time.Duration(cfg.Groups-j)*24*time.Hour)); err != nil {
			return fmt.Errorf("group %s: %w", name, err)
		}
	}

	memberCols := []string{"group_id", "venue_id", "wallet_address", "note", "added_at", "updated_at"}
	union := map[int]struct{}{}
	for j := 0; j < cfg.Groups; j++ {
		groupID := groupIDs[j]
		offset := j * 137
		for k := 0; k < cfg.MembersPerGroup; k++ {
			union[(offset+k)%cfg.OverviewWallets] = struct{}{}
		}
		if err := copyRows(ctx, pool, "trader_group_members", memberCols, cfg.MembersPerGroup, func(k int) []any {
			idx := (offset + k) % cfg.OverviewWallets
			note := ""
			if k%5 == 0 {
				note = fmt.Sprintf("perf member %d", idx)
			}
			return []any{groupID, venueID, walletAddr(idx), note,
				now.Add(-time.Duration(cfg.MembersPerGroup-k) * time.Minute), now}
		}); err != nil {
			return err
		}
	}

	// Follows are the union of group members plus optional extra wallets so
	// direct follow lists are never sparse relative to the groups.
	followIdx := make([]int, 0, len(union)+cfg.OverviewWallets)
	for idx := range union {
		followIdx = append(followIdx, idx)
	}
	for idx := 0; idx < cfg.OverviewWallets && len(followIdx) < cfg.Follows; idx++ {
		if _, ok := union[idx]; !ok {
			followIdx = append(followIdx, idx)
		}
	}
	followCols := []string{"user_id", "venue_id", "wallet_address", "notify_enabled", "created_at", "updated_at", "alias"}
	if err := copyRows(ctx, pool, "trader_follows", followCols, len(followIdx), func(n int) []any {
		idx := followIdx[n]
		var alias any
		if n%4 == 0 {
			alias = fmt.Sprintf("perf-%d", n)
		}
		return []any{userID, venueID, walletAddr(idx), n%3 != 0,
			now.Add(-time.Duration(len(followIdx)-n) * time.Minute), now, alias}
	}); err != nil {
		return err
	}

	// Membership events feed group activity.
	for j := 0; j < cfg.Groups && j < 3; j++ {
		for k := 0; k < 30 && k < cfg.MembersPerGroup; k++ {
			idx := (j*137 + cfg.MembersPerGroup - 1 - k) % cfg.OverviewWallets
			if _, err := pool.Exec(ctx, `
				INSERT INTO group_membership_events (group_id, venue_id, wallet_address, event_type, actor_user_id, created_at)
				VALUES ($1, $2, $3, 'added', $4, $5)`,
				groupIDs[j], venueID, walletAddr(idx), userID, now.Add(-time.Duration(k*3+1)*time.Hour)); err != nil {
				return fmt.Errorf("membership event: %w", err)
			}
		}
	}

	return seedAlerts(ctx, pool, groupIDs, userID, now)
}

func seedAlerts(ctx context.Context, pool *pgxpool.Pool, groupIDs []uuid.UUID, userID uuid.UUID, now time.Time) error {
	alertTypes := []string{"realized_pnl_reaches", "roi_reaches", "exposure_above", "unrealized_pnl_above", "wallet_added"}
	for j, groupID := range groupIDs {
		if j >= 5 {
			break
		}
		for a := 0; a < 2; a++ {
			alertID := deterministicUUID(fmt.Sprintf("alert:%s:%d", groupID, a))
			name := fmt.Sprintf("Perf alert %d-%d", j+1, a+1)
			params, _ := json.Marshal(map[string]any{"threshold": 1000 * (a + 1)})
			if _, err := pool.Exec(ctx, `
				INSERT INTO group_alerts (id, group_id, user_id, name, type, params, enabled, cooldown_seconds,
					notify_in_app, notify_telegram, created_at, updated_at, last_evaluated_at)
				VALUES ($1, $2, $3, $4, $5, $6, true, 300, true, false, $7, $7, $8)`,
				alertID, groupID, userID, name, alertTypes[(j+a)%len(alertTypes)], params,
				now.Add(-24*time.Hour), now.Add(-time.Duration(a+1)*time.Minute)); err != nil {
				return fmt.Errorf("alert %s: %w", name, err)
			}
			for e := 0; e < 12; e++ {
				eventID := deterministicUUID(fmt.Sprintf("alert-event:%s:%d", alertID, e))
				var readAt any
				if e >= 4 {
					readAt = now.Add(-time.Duration(e) * time.Minute)
				}
				payload, _ := json.Marshal(map[string]any{"value": 1000 + e*25, "threshold": 1000})
				if _, err := pool.Exec(ctx, `
					INSERT INTO group_alert_events (id, alert_id, group_id, type, payload, dedup_key, triggered_at, read_at)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
					eventID, alertID, groupID, alertTypes[(j+a)%len(alertTypes)], payload,
					fmt.Sprintf("perf-seed:alert-event:%s:%d", alertID, e),
					now.Add(-time.Duration(e*2+1)*time.Hour), readAt); err != nil {
					return fmt.Errorf("alert event %s/%d: %w", alertID, e, err)
				}
			}
		}
	}
	return nil
}
