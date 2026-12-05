package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type RetentionService struct {
	db *pgxpool.Pool
}

func NewRetentionService(db *pgxpool.Pool) *RetentionService {
	return &RetentionService{db: db}
}

type RetentionResult struct {
	RawMarketEvents         int64 `json:"raw_market_events"`
	MarketTrades            int64 `json:"market_trades"`
	MarketTickers           int64 `json:"market_tickers"`
	FundingRates            int64 `json:"funding_rates"`
	Opportunities           int64 `json:"opportunities"`
	SystemEvents            int64 `json:"system_events"`
	TraderDaily             int64 `json:"trader_daily"`
	TraderMarketDaily       int64 `json:"trader_market_daily"`
	TraderEquity            int64 `json:"trader_equity"`
	TraderEquityIntraday    int64 `json:"trader_equity_intraday"`
	TraderFillBuffer        int64 `json:"trader_fill_buffer"`
	TraderTrades            int64 `json:"trader_trades"`
	TraderWalletEvent       int64 `json:"trader_wallet_event"`
	TraderWalletEvents      int64 `json:"trader_wallet_events"`
	GroupAlertEvent         int64 `json:"group_alert_event"`
	GroupAlertEvents        int64 `json:"group_alert_events"`
	TraderPositionSnapshots int64 `json:"trader_position_snapshots"`
	DeadTraders             int64 `json:"dead_traders"`
}

func (s *RetentionService) CleanupRawMarketEvents(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM raw_market_events WHERE receive_timestamp < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (s *RetentionService) CleanupMarketTrades(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM market_trades WHERE receive_timestamp < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (s *RetentionService) CleanupMarketTickers(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM market_tickers WHERE receive_timestamp < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (s *RetentionService) CleanupFundingRates(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM funding_rates WHERE observed_at < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (s *RetentionService) CleanupExpiredOpportunities(ctx context.Context) (int64, error) {
	query := `DELETE FROM opportunities WHERE expires_at < NOW()`
	result, err := s.db.Exec(ctx, query)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (s *RetentionService) CleanupOldSystemEvents(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM system_events WHERE occurred_at < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupDeadTraders prunes registry wallets that proved empty AND went
// quiet: fully backfilled, no staged fills, no traded days, no group, and
// last seen before the threshold. Children cascade via FK; memberships are
// deleted first (no FK to registry — avoids orphans). A pruned wallet that
// trades again re-enters via discovery (self-healing; source restarts fresh).
func (s *RetentionService) CleanupDeadTraders(ctx context.Context, staleAfter time.Duration) (int64, error) {
	var n int64
	err := s.db.QueryRow(ctx, `
		WITH pruned AS (
			DELETE FROM trader_registry r
			WHERE r.status = 'active'
			  AND r.last_seen_at < NOW() - $1::interval
			  AND EXISTS (SELECT 1 FROM trader_sync_state s
				WHERE s.venue_id = r.venue_id AND s.wallet_address = r.wallet_address
				  AND s.backfill_completed_at IS NOT NULL)
			  AND NOT EXISTS (SELECT 1 FROM trader_fill_buffer f
				WHERE f.venue_id = r.venue_id AND f.wallet_address = r.wallet_address)
			  AND NOT EXISTS (SELECT 1 FROM trader_daily_stats d
				WHERE d.venue_id = r.venue_id AND d.wallet_address = r.wallet_address
				  AND d.trade_count > 0)
			  AND NOT EXISTS (SELECT 1 FROM trader_group_members m
				WHERE m.venue_id = r.venue_id AND m.wallet_address = r.wallet_address)
			  AND NOT EXISTS (SELECT 1 FROM trader_follows f
				WHERE f.venue_id = r.venue_id AND f.wallet_address = r.wallet_address)
			RETURNING venue_id, wallet_address
		),
		del_members AS (
			DELETE FROM trader_group_members m USING pruned p
			WHERE m.venue_id = p.venue_id AND m.wallet_address = p.wallet_address
		)
		SELECT COUNT(*) FROM pruned`,
		staleAfter.String()).Scan(&n)
	return n, err
}

// CleanupTraderDaily deletes daily aggregates older than maxAge. Periods only
// read the last 365d (ALL), so anything older is never queried (RET).
func (s *RetentionService) CleanupTraderDaily(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM trader_daily_stats WHERE stat_date < CURRENT_DATE - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupTraderMarketDaily deletes market-day rollup rows older than maxAge.
// It shares the trader_daily retention basis; dead-trader prune relies on the
// rollup's FK cascade instead.
func (s *RetentionService) CleanupTraderMarketDaily(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM trader_market_daily_stats WHERE stat_date < CURRENT_DATE - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupTraderEquity deletes equity-curve days older than maxAge (drawdown is
// computed per period from the in-window curve only).
func (s *RetentionService) CleanupTraderEquity(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM trader_equity_daily WHERE stat_date < CURRENT_DATE - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

const cleanupTraderFillBufferSQL = `DELETE FROM trader_fill_buffer WHERE filled_at < NOW() - $1::interval`

// CleanupTraderFillBuffer deletes staged fills older than maxAge.
func (s *RetentionService) CleanupTraderFillBuffer(ctx context.Context, maxAge time.Duration) (int64, error) {
	result, err := s.db.Exec(ctx, cleanupTraderFillBufferSQL, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupTraderTrades deletes durable closed trades older than maxAge.
func (s *RetentionService) CleanupTraderTrades(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM trader_trades WHERE closed_at < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupTraderPositionSnapshotDaily deletes daily snapshots older than maxAge.
func (s *RetentionService) CleanupTraderPositionSnapshotDaily(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM trader_position_snapshot_daily WHERE snapshot_date < CURRENT_DATE - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupTraderEquityIntraday deletes intraday equity samples older than maxAge.
func (s *RetentionService) CleanupTraderEquityIntraday(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM trader_equity_intraday WHERE sampled_at < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupTraderWalletEvent deletes wallet events older than maxAge.
func (s *RetentionService) CleanupTraderWalletEvent(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM trader_wallet_event WHERE occurred_at < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// CleanupGroupAlertEvents deletes group alert events older than maxAge.
func (s *RetentionService) CleanupGroupAlertEvents(ctx context.Context, maxAge time.Duration) (int64, error) {
	query := `DELETE FROM group_alert_events WHERE triggered_at < NOW() - $1::interval`
	result, err := s.db.Exec(ctx, query, maxAge.String())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

// RunFullCleanup runs every table cleanup, continuing past per-table
// failures (a missing/unavailable table must not block the rest). Returns
// partial counts plus the joined errors, if any.
func (s *RetentionService) RunFullCleanup(ctx context.Context, config RetentionConfig) (*RetentionResult, error) {
	result := &RetentionResult{}
	var errs []error
	run := func(name string, set func(int64), fn func() (int64, error)) {
		n, err := fn()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return
		}
		set(n)
	}

	// Partitioned trader tables: make sure the current + next month exist,
	// then drop whole partitions that are fully older than the window. Counts
	// are not folded into RetentionResult (which tracks deleted rows); any
	// boundary rows are still removed by the row-level cleanups below (D7).
	if err := s.EnsureTraderPartitions(ctx, time.Now()); err != nil {
		errs = append(errs, fmt.Errorf("ensure_trader_partitions: %w", err))
	}
	dropPartitions := func(table, timeCol string, maxAge time.Duration) {
		if _, err := s.DropTraderPartitionsOlderThan(ctx, table, timeCol, time.Now().Add(-maxAge)); err != nil {
			errs = append(errs, fmt.Errorf("%s partition drop: %w", table, err))
		}
	}
	dropPartitions("trader_fill_buffer", "filled_at", config.TraderFillBufferMaxAge)
	dropPartitions("trader_trades", "closed_at", config.TraderTradesMaxAge)
	dropPartitions("trader_wallet_event", "occurred_at", config.TraderWalletEventMaxAge)

	run("raw_market_events", func(n int64) { result.RawMarketEvents = n },
		func() (int64, error) { return s.CleanupRawMarketEvents(ctx, config.RawMarketEventsMaxAge) })
	run("market_trades", func(n int64) { result.MarketTrades = n },
		func() (int64, error) { return s.CleanupMarketTrades(ctx, config.MarketTradesMaxAge) })
	run("market_tickers", func(n int64) { result.MarketTickers = n },
		func() (int64, error) { return s.CleanupMarketTickers(ctx, config.MarketTickersMaxAge) })
	run("funding_rates", func(n int64) { result.FundingRates = n },
		func() (int64, error) { return s.CleanupFundingRates(ctx, config.FundingRatesMaxAge) })
	run("opportunities", func(n int64) { result.Opportunities = n },
		func() (int64, error) { return s.CleanupExpiredOpportunities(ctx) })
	run("system_events", func(n int64) { result.SystemEvents = n },
		func() (int64, error) { return s.CleanupOldSystemEvents(ctx, config.SystemEventsMaxAge) })
	run("trader_daily", func(n int64) { result.TraderDaily = n },
		func() (int64, error) { return s.CleanupTraderDaily(ctx, config.TraderDailyMaxAge) })
	run("trader_market_daily", func(n int64) { result.TraderMarketDaily = n },
		func() (int64, error) { return s.CleanupTraderMarketDaily(ctx, config.TraderDailyMaxAge) })
	run("trader_equity", func(n int64) { result.TraderEquity = n },
		func() (int64, error) { return s.CleanupTraderEquity(ctx, config.TraderEquityMaxAge) })
	run("trader_equity_intraday", func(n int64) { result.TraderEquityIntraday = n },
		func() (int64, error) { return s.CleanupTraderEquityIntraday(ctx, config.TraderEquityIntradayMaxAge) })
	run("trader_fill_buffer", func(n int64) { result.TraderFillBuffer = n },
		func() (int64, error) { return s.CleanupTraderFillBuffer(ctx, config.TraderFillBufferMaxAge) })
	run("trader_trades", func(n int64) { result.TraderTrades = n },
		func() (int64, error) { return s.CleanupTraderTrades(ctx, config.TraderTradesMaxAge) })
	run("trader_wallet_event", func(n int64) {
		result.TraderWalletEvent = n
		result.TraderWalletEvents = n
	}, func() (int64, error) { return s.CleanupTraderWalletEvent(ctx, config.TraderWalletEventMaxAge) })
	run("trader_position_snapshots", func(n int64) { result.TraderPositionSnapshots = n },
		func() (int64, error) {
			return s.CleanupTraderPositionSnapshotDaily(ctx, config.TraderPositionSnapshotDailyMaxAge)
		})
	run("group_alert_events", func(n int64) {
		result.GroupAlertEvent = n
		result.GroupAlertEvents = n
	}, func() (int64, error) { return s.CleanupGroupAlertEvents(ctx, config.GroupAlertEventMaxAge) })
	if config.TraderPruneEnabled {
		run("dead_traders", func(n int64) { result.DeadTraders = n },
			func() (int64, error) { return s.CleanupDeadTraders(ctx, config.TraderPruneStaleAfter) })
	}

	return result, errors.Join(errs...)
}

type RetentionConfig struct {
	RawMarketEventsMaxAge             time.Duration
	MarketTradesMaxAge                time.Duration
	MarketTickersMaxAge               time.Duration
	FundingRatesMaxAge                time.Duration
	SystemEventsMaxAge                time.Duration
	TraderDailyMaxAge                 time.Duration
	TraderEquityMaxAge                time.Duration
	TraderEquityIntradayMaxAge        time.Duration
	TraderFillBufferMaxAge            time.Duration
	TraderTradesMaxAge                time.Duration
	TraderWalletEventMaxAge           time.Duration
	GroupAlertEventMaxAge             time.Duration
	TraderPositionSnapshotDailyMaxAge time.Duration
	TraderPruneEnabled                bool
	TraderPruneStaleAfter             time.Duration
}

func DefaultRetentionConfig() RetentionConfig {
	return RetentionConfig{
		RawMarketEventsMaxAge:             7 * 24 * time.Hour,
		MarketTradesMaxAge:                30 * 24 * time.Hour,
		MarketTickersMaxAge:               30 * 24 * time.Hour,
		FundingRatesMaxAge:                90 * 24 * time.Hour,
		SystemEventsMaxAge:                90 * 24 * time.Hour,
		TraderDailyMaxAge:                 400 * 24 * time.Hour,
		TraderEquityMaxAge:                400 * 24 * time.Hour,
		TraderEquityIntradayMaxAge:        14 * 24 * time.Hour,
		TraderFillBufferMaxAge:            14 * 24 * time.Hour,
		TraderTradesMaxAge:                30 * 24 * time.Hour,
		TraderWalletEventMaxAge:           30 * 24 * time.Hour,
		GroupAlertEventMaxAge:             365 * 24 * time.Hour,
		TraderPositionSnapshotDailyMaxAge: 400 * 24 * time.Hour,
		TraderPruneEnabled:                true,
		TraderPruneStaleAfter:             30 * 24 * time.Hour,
	}
}
