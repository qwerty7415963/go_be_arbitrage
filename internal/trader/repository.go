package trader

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// Repository persists the v1.1 scanner read model. All grains are keyed by
// (venue, wallet address); addresses must be pre-normalized (NormalizeAddress).
type Repository struct {
	pool *pgxpool.Pool

	partitionMu    sync.Mutex
	partitionCache map[string]struct{}
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool, partitionCache: map[string]struct{}{}}
}

// VenueIDByCode resolves a venue code (e.g. "hyperliquid") to its id.
func (r *Repository) VenueIDByCode(ctx context.Context, code string) (uuid.UUID, error) {
	var id uuid.UUID
	if err := r.pool.QueryRow(ctx,
		`SELECT id FROM venues WHERE code = $1`, code).Scan(&id); err != nil {
		if err == pgx.ErrNoRows {
			return uuid.Nil, domain.NewError(domain.ErrCodeNotFound, "unknown venue")
		}
		return uuid.Nil, err
	}
	return id, nil
}

// UpsertRegistry inserts or refreshes a registry row (spec §6, BE-001/002).
// first_seen_at is set once; last_seen_at always bumps; display_name updates
// when the incoming value is non-null; discovery_source merges to "both" when
// a second distinct non-manual source appears; "manual" never overwrites.
// last_trade_at keeps the max. Returns created=true on insert.
func (r *Repository) UpsertRegistry(ctx context.Context, venueID uuid.UUID, addr string,
	source DiscoverySource, displayName *string, tradeAt *time.Time) (*RegistryEntry, bool, error) {
	var e RegistryEntry
	var created bool
	err := r.pool.QueryRow(ctx, `
		INSERT INTO trader_registry
			(venue_id, wallet_address, discovery_source, display_name, last_trade_at, leaderboard_seen_at)
		VALUES ($1, $2, $3, $4, $5,
			CASE WHEN $3 IN ('leaderboard', 'both') THEN NOW() ELSE NULL END)
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET
			last_seen_at = NOW(),
			updated_at = NOW(),
			last_trade_at = (SELECT MAX(t) FROM (VALUES
				(trader_registry.last_trade_at), (EXCLUDED.last_trade_at)) v(t)),
			leaderboard_seen_at = CASE
				WHEN EXCLUDED.discovery_source IN ('leaderboard', 'both') THEN NOW()
				ELSE trader_registry.leaderboard_seen_at END,
			display_name = COALESCE(EXCLUDED.display_name, trader_registry.display_name),
			discovery_source = CASE
				WHEN trader_registry.discovery_source = EXCLUDED.discovery_source
					THEN trader_registry.discovery_source
				WHEN EXCLUDED.discovery_source = 'manual' THEN trader_registry.discovery_source
				WHEN trader_registry.discovery_source = 'manual' THEN EXCLUDED.discovery_source
				ELSE 'both' END
		RETURNING venue_id, wallet_address, first_seen_at, last_seen_at, last_trade_at,
			discovery_source, leaderboard_seen_at, display_name, status, (xmax = 0)`,
		venueID, addr, string(source), displayName, tradeAt,
	).Scan(&e.VenueID, &e.WalletAddress, &e.FirstSeenAt, &e.LastSeenAt, &e.LastTradeAt,
		&e.DiscoverySource, &e.LeaderboardSeenAt, &e.DisplayName, &e.Status, &created)
	if err != nil {
		return nil, false, err
	}
	return &e, created, nil
}

// GetRegistry loads one registry row with its venue code.
func (r *Repository) GetRegistry(ctx context.Context, venueID uuid.UUID, addr string) (*RegistryEntry, error) {
	var e RegistryEntry
	err := r.pool.QueryRow(ctx, `
		SELECT r.venue_id, v.code, r.wallet_address, r.first_seen_at, r.last_seen_at,
			r.last_trade_at, r.discovery_source, r.leaderboard_seen_at, r.display_name, r.status
		FROM trader_registry r JOIN venues v ON v.id = r.venue_id
		WHERE r.venue_id = $1 AND r.wallet_address = $2`,
		venueID, addr,
	).Scan(&e.VenueID, &e.Venue, &e.WalletAddress, &e.FirstSeenAt, &e.LastSeenAt,
		&e.LastTradeAt, &e.DiscoverySource, &e.LeaderboardSeenAt, &e.DisplayName, &e.Status)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, domain.NewError(domain.ErrCodeNotFound, "trader not found")
		}
		return nil, err
	}
	return &e, nil
}

// EnsureSyncState creates a pending sync row if absent, then returns it.
func (r *Repository) EnsureSyncState(ctx context.Context, venueID uuid.UUID, addr string) (*SyncState, error) {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_sync_state (venue_id, wallet_address)
		VALUES ($1, $2) ON CONFLICT (venue_id, wallet_address) DO NOTHING`,
		venueID, addr)
	if err != nil {
		return nil, err
	}
	return r.GetSyncState(ctx, venueID, addr)
}

// GetSyncState loads the sync row (nil, nil when never initialized).
func (r *Repository) GetSyncState(ctx context.Context, venueID uuid.UUID, addr string) (*SyncState, error) {
	var s SyncState
	err := r.pool.QueryRow(ctx, `
		SELECT venue_id, wallet_address, fills_last_time, fills_last_tid,
			last_fills_sync_at, last_portfolio_sync_at, last_positions_sync_at, backfill_start_time,
			backfill_completed_at, sync_status, retry_count, last_error, updated_at, needs_reprocess
		FROM trader_sync_state WHERE venue_id = $1 AND wallet_address = $2`,
		venueID, addr,
	).Scan(&s.VenueID, &s.WalletAddress, &s.FillsLastTime, &s.FillsLastTID,
		&s.LastFillsSyncAt, &s.LastPortfolioSyncAt, &s.LastPositionsSyncAt, &s.BackfillStartTime,
		&s.BackfillCompletedAt, &s.SyncStatus, &s.RetryCount, &s.LastError, &s.UpdatedAt, &s.NeedsReprocess)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

// UpdateSyncProgress advances cursors/status. Empty status keeps the current
// one; non-nil lastErr sets (empty string clears); retryDelta adds to the
// retry counter (use negative to reset — caller clamps at zero via GREATEST).
func (r *Repository) UpdateSyncProgress(ctx context.Context, venueID uuid.UUID, addr string,
	fillsLastTime *time.Time, fillsLastTID *int64, status string, lastErr *string, retryDelta int) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE trader_sync_state SET
			fills_last_time = COALESCE($3::timestamptz, fills_last_time),
			fills_last_tid = COALESCE($4::bigint, fills_last_tid),
			sync_status = CASE WHEN $5 = '' THEN sync_status ELSE $5 END,
			last_error = CASE WHEN $6::text IS NULL THEN last_error ELSE NULLIF($6::text, '') END,
			retry_count = GREATEST(0, retry_count + $7),
			updated_at = NOW()
		WHERE venue_id = $1 AND wallet_address = $2`,
		venueID, addr, fillsLastTime, fillsLastTID, status, lastErr, retryDelta)
	return err
}

// FinalizeSyncProgress writes the single success checkpoint for a wallet pass:
// cursors/status/retry/error plus last_fills_sync_at, backfill timestamps and
// needs_reprocess=false in one UPDATE.
func (r *Repository) FinalizeSyncProgress(ctx context.Context, venueID uuid.UUID, addr string,
	fillsLastTime *time.Time, fillsLastTID *int64, status string, lastErr *string, retryDelta int,
	lastFillsSyncAt time.Time, full bool) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE trader_sync_state SET
			fills_last_time = COALESCE($3::timestamptz, fills_last_time),
			fills_last_tid = COALESCE($4::bigint, fills_last_tid),
			sync_status = CASE WHEN $5 = '' THEN sync_status ELSE $5 END,
			last_error = CASE WHEN $6::text IS NULL THEN last_error ELSE NULLIF($6::text, '') END,
			retry_count = GREATEST(0, retry_count + $7),
			last_fills_sync_at = $8,
			backfill_start_time = COALESCE(backfill_start_time, CASE WHEN $9 THEN $8 ELSE backfill_start_time END),
			backfill_completed_at = CASE WHEN $9 THEN $8 ELSE backfill_completed_at END,
			needs_reprocess = FALSE,
			updated_at = NOW()
		WHERE venue_id = $1 AND wallet_address = $2`,
		venueID, addr, fillsLastTime, fillsLastTID, status, lastErr, retryDelta,
		lastFillsSyncAt.UTC(), full)
	return err
}

// SetNeedsReprocess updates the needs_reprocess flag.
func (r *Repository) SetNeedsReprocess(ctx context.Context, venueID uuid.UUID, addr string, v bool) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE trader_sync_state SET needs_reprocess = $3, updated_at = NOW()
		WHERE venue_id = $1 AND wallet_address = $2`, venueID, addr, v)
	return err
}

// UpsertDailyStats replaces the whole day row (idempotent recompute, BE-020:
// same input twice yields an identical row).
func (r *Repository) UpsertDailyStats(ctx context.Context, s *DailyStats) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_daily_stats
			(venue_id, wallet_address, stat_date, trade_count, win_count, loss_count,
			 breakeven_count, realized_pnl, fees, volume, gross_profit, gross_loss,
			 long_count, long_wins, short_count, short_wins,
			 holding_time_sec_sum, holding_time_sec_count, last_trade_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		ON CONFLICT (venue_id, wallet_address, stat_date) DO UPDATE SET
			trade_count = EXCLUDED.trade_count, win_count = EXCLUDED.win_count,
			loss_count = EXCLUDED.loss_count, breakeven_count = EXCLUDED.breakeven_count,
			realized_pnl = EXCLUDED.realized_pnl, fees = EXCLUDED.fees,
			volume = EXCLUDED.volume, gross_profit = EXCLUDED.gross_profit,
			gross_loss = EXCLUDED.gross_loss, long_count = EXCLUDED.long_count,
			long_wins = EXCLUDED.long_wins, short_count = EXCLUDED.short_count,
			short_wins = EXCLUDED.short_wins,
			holding_time_sec_sum = EXCLUDED.holding_time_sec_sum,
			holding_time_sec_count = EXCLUDED.holding_time_sec_count,
			last_trade_at = EXCLUDED.last_trade_at,
			updated_at = NOW()`,
		s.VenueID, s.WalletAddress, s.StatDate, s.TradeCount, s.WinCount, s.LossCount,
		s.BreakevenCount, s.RealizedPnL, s.Fees, s.Volume, s.GrossProfit, s.GrossLoss,
		s.LongCount, s.LongWins, s.ShortCount, s.ShortWins,
		s.HoldingTimeSecSum, s.HoldingTimeSecCount, s.LastTradeAt)
	return err
}

// GetDailyStats loads one day row (nil, nil when absent).
func (r *Repository) GetDailyStats(ctx context.Context, venueID uuid.UUID, addr string, day time.Time) (*DailyStats, error) {
	var s DailyStats
	err := r.pool.QueryRow(ctx, `
		SELECT venue_id, wallet_address, stat_date, trade_count, win_count, loss_count,
			breakeven_count, realized_pnl, fees, volume, gross_profit, gross_loss,
			long_count, long_wins, short_count, short_wins,
			holding_time_sec_sum, holding_time_sec_count, last_trade_at
		FROM trader_daily_stats
		WHERE venue_id = $1 AND wallet_address = $2 AND stat_date = $3`,
		venueID, addr, day.Format("2006-01-02"),
	).Scan(&s.VenueID, &s.WalletAddress, &s.StatDate, &s.TradeCount, &s.WinCount,
		&s.LossCount, &s.BreakevenCount, &s.RealizedPnL, &s.Fees, &s.Volume,
		&s.GrossProfit, &s.GrossLoss, &s.LongCount, &s.LongWins, &s.ShortCount,
		&s.ShortWins, &s.HoldingTimeSecSum, &s.HoldingTimeSecCount, &s.LastTradeAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

// UpsertPeriodMetrics replaces the whole period row (recalc after daily
// aggregates commit, spec §11).
func (r *Repository) UpsertPeriodMetrics(ctx context.Context, m *PeriodMetrics) error {
	if m != nil {
		if m.PnLSource == "" {
			m.PnLSource = "computed"
		}
		if m.ROISource == "" {
			m.ROISource = "fallback"
		}
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_period_metrics
			(venue_id, wallet_address, period, as_of, pnl, realized_pnl, pnl_source, roi, roi_source, win_rate, trade_count,
			 volume, gross_profit, gross_loss, profit_factor, avg_trade_pnl,
			 long_count, long_wins, short_count, short_wins, max_drawdown_pct,
			 avg_holding_time_sec, last_trade_at, data_status, is_partial, calculation_version)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26)
		ON CONFLICT (venue_id, wallet_address, period) DO UPDATE SET
			as_of = EXCLUDED.as_of, pnl = EXCLUDED.pnl, realized_pnl = EXCLUDED.realized_pnl,
			pnl_source = EXCLUDED.pnl_source, roi = EXCLUDED.roi, roi_source = EXCLUDED.roi_source,
			win_rate = EXCLUDED.win_rate, trade_count = EXCLUDED.trade_count,
			volume = EXCLUDED.volume, gross_profit = EXCLUDED.gross_profit,
			gross_loss = EXCLUDED.gross_loss, profit_factor = EXCLUDED.profit_factor,
			avg_trade_pnl = EXCLUDED.avg_trade_pnl, long_count = EXCLUDED.long_count,
			long_wins = EXCLUDED.long_wins, short_count = EXCLUDED.short_count,
			short_wins = EXCLUDED.short_wins, max_drawdown_pct = EXCLUDED.max_drawdown_pct,
			avg_holding_time_sec = EXCLUDED.avg_holding_time_sec,
			last_trade_at = EXCLUDED.last_trade_at, data_status = EXCLUDED.data_status,
			is_partial = EXCLUDED.is_partial,
			calculation_version = EXCLUDED.calculation_version, updated_at = NOW()`,
		m.VenueID, m.WalletAddress, m.Period, m.AsOf, m.PnL, m.RealizedPnL, m.PnLSource, m.ROI, m.ROISource, m.WinRate,
		m.TradeCount, m.Volume, m.GrossProfit, m.GrossLoss, m.ProfitFactor,
		m.AvgTradePnL, m.LongCount, m.LongWins, m.ShortCount, m.ShortWins,
		m.MaxDrawdownPct, m.AvgHoldingTimeSec, m.LastTradeAt, string(m.DataStatus),
		m.IsPartial, m.CalculationVersion)
	return err
}

// UpsertPeriodMetricsBatch upserts multiple period rows in one UNNEST
// statement (one transaction). Later duplicate (wallet, period) rows win.
func (r *Repository) UpsertPeriodMetricsBatch(ctx context.Context, metrics []*PeriodMetrics) error {
	if len(metrics) == 0 {
		return nil
	}
	// Deduplicate by (venue, wallet, period), keeping the last occurrence.
	type key struct {
		venue  uuid.UUID
		addr   string
		period string
	}
	lastIdx := make(map[key]int, len(metrics))
	for i, m := range metrics {
		if m == nil {
			continue
		}
		lastIdx[key{m.VenueID, m.WalletAddress, m.Period}] = i
	}
	ordered := make([]*PeriodMetrics, 0, len(lastIdx))
	seen := make(map[key]bool, len(lastIdx))
	for i, m := range metrics {
		if m == nil {
			continue
		}
		k := key{m.VenueID, m.WalletAddress, m.Period}
		if lastIdx[k] != i || seen[k] {
			continue
		}
		seen[k] = true
		ordered = append(ordered, m)
	}
	if len(ordered) == 0 {
		return nil
	}
	n := len(ordered)
	venueIDs := make([]uuid.UUID, n)
	addrs := make([]string, n)
	periods := make([]string, n)
	asOfs := make([]time.Time, n)
	pnls := make([]*float64, n)
	realized := make([]*float64, n)
	pnlSources := make([]string, n)
	rois := make([]*float64, n)
	roiSources := make([]string, n)
	winRates := make([]*float64, n)
	tradeCounts := make([]*int64, n)
	volumes := make([]*float64, n)
	grossProfits := make([]*float64, n)
	grossLosses := make([]*float64, n)
	profitFactors := make([]*float64, n)
	avgTradePnls := make([]*float64, n)
	longCounts := make([]*int64, n)
	longWins := make([]*int64, n)
	shortCounts := make([]*int64, n)
	shortWins := make([]*int64, n)
	maxDDs := make([]*float64, n)
	avgHolds := make([]*float64, n)
	lastTrades := make([]*time.Time, n)
	statuses := make([]string, n)
	partials := make([]bool, n)
	versions := make([]int32, n)
	for i, m := range ordered {
		if m.PnLSource == "" {
			m.PnLSource = "computed"
		}
		if m.ROISource == "" {
			m.ROISource = "fallback"
		}
		venueIDs[i] = m.VenueID
		addrs[i] = m.WalletAddress
		periods[i] = m.Period
		asOfs[i] = m.AsOf
		pnls[i] = m.PnL
		realized[i] = m.RealizedPnL
		pnlSources[i] = m.PnLSource
		rois[i] = m.ROI
		roiSources[i] = m.ROISource
		winRates[i] = m.WinRate
		tradeCounts[i] = m.TradeCount
		volumes[i] = m.Volume
		grossProfits[i] = m.GrossProfit
		grossLosses[i] = m.GrossLoss
		profitFactors[i] = m.ProfitFactor
		avgTradePnls[i] = m.AvgTradePnL
		longCounts[i] = m.LongCount
		longWins[i] = m.LongWins
		shortCounts[i] = m.ShortCount
		shortWins[i] = m.ShortWins
		maxDDs[i] = m.MaxDrawdownPct
		avgHolds[i] = m.AvgHoldingTimeSec
		lastTrades[i] = m.LastTradeAt
		statuses[i] = string(m.DataStatus)
		partials[i] = m.IsPartial
		versions[i] = int32(m.CalculationVersion)
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_period_metrics
			(venue_id, wallet_address, period, as_of, pnl, realized_pnl, pnl_source, roi, roi_source, win_rate, trade_count,
			 volume, gross_profit, gross_loss, profit_factor, avg_trade_pnl,
			 long_count, long_wins, short_count, short_wins, max_drawdown_pct,
			 avg_holding_time_sec, last_trade_at, data_status, is_partial, calculation_version)
		SELECT t.venue_id, t.wallet_address, t.period, t.as_of,
		       t.pnl::numeric, t.realized_pnl::numeric, t.pnl_source, t.roi::numeric, t.roi_source,
		       t.win_rate::numeric, t.trade_count, t.volume::numeric, t.gross_profit::numeric,
		       t.gross_loss::numeric, t.profit_factor::numeric, t.avg_trade_pnl::numeric,
		       t.long_count, t.long_wins, t.short_count, t.short_wins, t.max_drawdown_pct::numeric,
		       t.avg_holding_time_sec::numeric, t.last_trade_at, t.data_status, t.is_partial, t.calculation_version
		FROM UNNEST($1::uuid[], $2::text[], $3::text[], $4::timestamptz[],
		            $5::float8[], $6::float8[], $7::text[], $8::float8[], $9::text[],
		            $10::float8[], $11::bigint[], $12::float8[], $13::float8[], $14::float8[],
		            $15::float8[], $16::float8[], $17::bigint[], $18::bigint[], $19::bigint[],
		            $20::bigint[], $21::float8[], $22::float8[], $23::timestamptz[],
		            $24::text[], $25::bool[], $26::int4[])
			AS t(venue_id, wallet_address, period, as_of, pnl, realized_pnl, pnl_source,
			     roi, roi_source, win_rate, trade_count, volume, gross_profit, gross_loss,
			     profit_factor, avg_trade_pnl, long_count, long_wins, short_count, short_wins,
			     max_drawdown_pct, avg_holding_time_sec, last_trade_at, data_status,
			     is_partial, calculation_version)
		ON CONFLICT (venue_id, wallet_address, period) DO UPDATE SET
			as_of = EXCLUDED.as_of, pnl = EXCLUDED.pnl, realized_pnl = EXCLUDED.realized_pnl,
			pnl_source = EXCLUDED.pnl_source, roi = EXCLUDED.roi, roi_source = EXCLUDED.roi_source,
			win_rate = EXCLUDED.win_rate, trade_count = EXCLUDED.trade_count,
			volume = EXCLUDED.volume, gross_profit = EXCLUDED.gross_profit,
			gross_loss = EXCLUDED.gross_loss, profit_factor = EXCLUDED.profit_factor,
			avg_trade_pnl = EXCLUDED.avg_trade_pnl, long_count = EXCLUDED.long_count,
			long_wins = EXCLUDED.long_wins, short_count = EXCLUDED.short_count,
			short_wins = EXCLUDED.short_wins, max_drawdown_pct = EXCLUDED.max_drawdown_pct,
			avg_holding_time_sec = EXCLUDED.avg_holding_time_sec,
			last_trade_at = EXCLUDED.last_trade_at, data_status = EXCLUDED.data_status,
			is_partial = EXCLUDED.is_partial,
			calculation_version = EXCLUDED.calculation_version, updated_at = NOW()`,
		venueIDs, addrs, periods, asOfs, pnls, realized, pnlSources, rois, roiSources,
		winRates, tradeCounts, volumes, grossProfits, grossLosses, profitFactors,
		avgTradePnls, longCounts, longWins, shortCounts, shortWins, maxDDs, avgHolds,
		lastTrades, statuses, partials, versions)
	return err
}

// GetPeriodMetrics loads one period row with venue code (nil, nil when absent).
func (r *Repository) GetPeriodMetrics(ctx context.Context, venueID uuid.UUID, addr, period string) (*PeriodMetrics, error) {
	var m PeriodMetrics
	var status string
	var pnlSource, roiSource *string
	err := r.pool.QueryRow(ctx, `
		SELECT p.venue_id, v.code, p.wallet_address, p.period, p.as_of, p.pnl, p.realized_pnl, p.pnl_source, p.roi, p.roi_source,
			p.win_rate, p.trade_count, p.volume, p.gross_profit, p.gross_loss,
			p.profit_factor, p.avg_trade_pnl, p.long_count, p.long_wins,
			p.short_count, p.short_wins, p.max_drawdown_pct, p.avg_holding_time_sec,
			p.last_trade_at, p.data_status, p.is_partial, p.calculation_version,
			p.updated_at
		FROM trader_period_metrics p JOIN venues v ON v.id = p.venue_id
		WHERE p.venue_id = $1 AND p.wallet_address = $2 AND p.period = $3`,
		venueID, addr, period,
	).Scan(&m.VenueID, &m.Venue, &m.WalletAddress, &m.Period, &m.AsOf, &m.PnL, &m.RealizedPnL, &pnlSource, &m.ROI, &roiSource,
		&m.WinRate, &m.TradeCount, &m.Volume, &m.GrossProfit, &m.GrossLoss,
		&m.ProfitFactor, &m.AvgTradePnL, &m.LongCount, &m.LongWins, &m.ShortCount,
		&m.ShortWins, &m.MaxDrawdownPct, &m.AvgHoldingTimeSec, &m.LastTradeAt,
		&status, &m.IsPartial, &m.CalculationVersion, &m.UpdatedAt)
	if pnlSource != nil {
		m.PnLSource = *pnlSource
	}
	if roiSource != nil {
		m.ROISource = *roiSource
	}
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	m.DataStatus = DataStatus(status)
	return &m, nil
}

// UpsertLeaderboardRef stores the latest upstream window aggregates (3 numbers
// per window; raw payloads never stored). ROI passthrough source (spec D4).
func (r *Repository) UpsertLeaderboardRef(ctx context.Context, ref *LeaderboardRef) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_leaderboard_ref
			(venue_id, wallet_address, lb_window, pnl, roi, volume, account_value, fetched_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (venue_id, wallet_address, lb_window) DO UPDATE SET
			pnl = EXCLUDED.pnl, roi = EXCLUDED.roi, volume = EXCLUDED.volume,
			account_value = EXCLUDED.account_value, fetched_at = EXCLUDED.fetched_at`,
		ref.VenueID, ref.WalletAddress, ref.Window, ref.PnL, ref.ROI,
		ref.Volume, ref.AccountValue, ref.FetchedAt)
	return err
}

// GetLeaderboardRef loads one window reference (nil, nil when absent).
func (r *Repository) GetLeaderboardRef(ctx context.Context, venueID uuid.UUID, addr, window string) (*LeaderboardRef, error) {
	var ref LeaderboardRef
	err := r.pool.QueryRow(ctx, `
		SELECT venue_id, wallet_address, lb_window, pnl, roi, volume, account_value, fetched_at
		FROM trader_leaderboard_ref
		WHERE venue_id = $1 AND wallet_address = $2 AND lb_window = $3`,
		venueID, addr, window,
	).Scan(&ref.VenueID, &ref.WalletAddress, &ref.Window, &ref.PnL, &ref.ROI,
		&ref.Volume, &ref.AccountValue, &ref.FetchedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &ref, nil
}

// ListDailyStats returns day rows in [from, to] (inclusive dates) oldest-first
// for period aggregation.
func (r *Repository) ListDailyStats(ctx context.Context, venueID uuid.UUID, addr string, from, to time.Time) ([]*DailyStats, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT venue_id, wallet_address, stat_date, trade_count, win_count, loss_count,
			breakeven_count, realized_pnl, fees, volume, gross_profit, gross_loss,
			long_count, long_wins, short_count, short_wins,
			holding_time_sec_sum, holding_time_sec_count, last_trade_at
		FROM trader_daily_stats
		WHERE venue_id = $1 AND wallet_address = $2
		  AND stat_date >= $3 AND stat_date <= $4
		ORDER BY stat_date ASC`,
		venueID, addr, from.Format("2006-01-02"), to.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DailyStats
	for rows.Next() {
		var s DailyStats
		if err := rows.Scan(&s.VenueID, &s.WalletAddress, &s.StatDate, &s.TradeCount,
			&s.WinCount, &s.LossCount, &s.BreakevenCount, &s.RealizedPnL, &s.Fees,
			&s.Volume, &s.GrossProfit, &s.GrossLoss, &s.LongCount, &s.LongWins,
			&s.ShortCount, &s.ShortWins, &s.HoldingTimeSecSum, &s.HoldingTimeSecCount,
			&s.LastTradeAt); err != nil {
			return nil, err
		}
		out = append(out, &s)
	}
	return out, rows.Err()
}

// UpsertRegistryWS bulk-upserts WS-harvested addresses in ONE statement (no
// per-event transactions, spec §6/§11): insert source=ws_trade, refresh
// last_seen_at, keep max last_trade_at, merge leaderboard→both, manual stays.
// Returns touched row count.
func (r *Repository) UpsertRegistryWS(ctx context.Context, venueID uuid.UUID, addrs []string, times []time.Time) (int64, error) {
	if len(addrs) == 0 {
		return 0, nil
	}
	tag, err := r.pool.Exec(ctx, `
		INSERT INTO trader_registry
			(venue_id, wallet_address, discovery_source, last_trade_at, last_seen_at)
		SELECT $1, addr, 'ws_trade', t, NOW()
		FROM UNNEST($2::text[], $3::timestamptz[]) AS v(addr, t)
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET
			last_seen_at = NOW(),
			updated_at = NOW(),
			last_trade_at = (SELECT MAX(t) FROM (VALUES
				(trader_registry.last_trade_at), (EXCLUDED.last_trade_at)) v(t)),
			discovery_source = CASE
				WHEN trader_registry.discovery_source = 'leaderboard' THEN 'both'
				ELSE trader_registry.discovery_source END`,
		venueID, addrs, times)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SyncItem is one schedulable wallet: identity plus the tier/backoff inputs.
type SyncItem struct {
	Address     string
	LastTradeAt *time.Time
	LastSuccess *time.Time
	Status      string
	UpdatedAt   time.Time
	RetryCount  int
	HasSyncRow  bool
}

// ListSyncBatch returns a bounded candidate window of active registry wallets
// with scheduling inputs (contract sync-batch-priority v1.0 §4.1).
//
// Ordering (highest priority first):
//  1. follows/groups wallets that are due (data vintage past hotInterval),
//  2. oldest data vintage (null last_fills_sync_at first),
//  3. errored wallets before pending/ready,
//  4. oldest scheduling timestamp, then address (deterministic tie-break).
//
// candidateLimit is a window only; the caller applies walletDue and caps the
// final batch. now/hotInterval are passed explicitly (not SQL NOW()) so callers
// and tests share one clock.
func (r *Repository) ListSyncBatch(ctx context.Context, venueID uuid.UUID, now time.Time,
	hotInterval time.Duration, candidateLimit int) ([]SyncItem, error) {
	if candidateLimit < 0 {
		candidateLimit = 0
	}
	rows, err := r.pool.Query(ctx, `
		SELECT r.wallet_address, r.last_trade_at, s.last_fills_sync_at,
			COALESCE(s.sync_status, 'pending'), COALESCE(s.updated_at, r.first_seen_at),
			COALESCE(s.retry_count, 0), s.wallet_address IS NOT NULL
		FROM trader_registry r
		LEFT JOIN trader_sync_state s ON s.venue_id = r.venue_id
			AND s.wallet_address = r.wallet_address
		WHERE r.venue_id = $1 AND r.status = 'active'
		ORDER BY
			(
				EXISTS (SELECT 1 FROM trader_follows f
					WHERE f.venue_id = r.venue_id AND f.wallet_address = r.wallet_address)
				OR EXISTS (SELECT 1 FROM trader_group_members m
					WHERE m.venue_id = r.venue_id AND m.wallet_address = r.wallet_address)
			)
			AND (s.last_fills_sync_at IS NULL
				OR s.last_fills_sync_at <= $2::timestamptz - ($3::double precision * interval '1 second')) DESC,
			COALESCE(s.last_fills_sync_at, 'epoch'::timestamptz) ASC,
			CASE WHEN COALESCE(s.sync_status, 'pending') = 'error' THEN 0 ELSE 1 END ASC,
			COALESCE(s.updated_at, r.first_seen_at) ASC,
			r.wallet_address ASC
		LIMIT $4`,
		venueID, now.UTC(), hotInterval.Seconds(), candidateLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SyncItem
	for rows.Next() {
		var it SyncItem
		if err := rows.Scan(&it.Address, &it.LastTradeAt, &it.LastSuccess,
			&it.Status, &it.UpdatedAt, &it.RetryCount, &it.HasSyncRow); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ReplacePositions replaces the whole open-position snapshot for one wallet
// in ONE transaction (DETAIL-PLAN A4): UPSERT the margin summary, UPSERT
// each position coin, DELETE coins absent from the snapshot. Empty snapshots
// still persist the summary and delete all coins (flat account).
func (r *Repository) ReplacePositions(ctx context.Context, venueID uuid.UUID, addr string, snap *PositionSnapshot) error {
	if snap == nil {
		return domain.NewError(domain.ErrCodeValidation, "nil position snapshot")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	asOf := snap.AsOf.UTC()
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO trader_position_summary
			(venue_id, wallet_address, account_value, total_ntl_pos,
			 total_margin_used, as_of, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,NOW())
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET
			account_value = EXCLUDED.account_value,
			total_ntl_pos = EXCLUDED.total_ntl_pos,
			total_margin_used = EXCLUDED.total_margin_used,
			as_of = EXCLUDED.as_of, updated_at = NOW()
		WHERE trader_position_summary.account_value IS DISTINCT FROM EXCLUDED.account_value
		   OR trader_position_summary.total_ntl_pos IS DISTINCT FROM EXCLUDED.total_ntl_pos
		   OR trader_position_summary.total_margin_used IS DISTINCT FROM EXCLUDED.total_margin_used
		   OR trader_position_summary.as_of IS DISTINCT FROM EXCLUDED.as_of`,
		venueID, addr, snap.AccountValue, snap.TotalNtlPos,
		snap.TotalMarginUsed, asOf); err != nil {
		return err
	}
	type normPos struct {
		coin string
		pos  Position
	}
	byCoin := make(map[string]int, len(snap.Positions))
	norm := make([]normPos, 0, len(snap.Positions))
	for _, p := range snap.Positions {
		coin := strings.ToUpper(strings.TrimSpace(p.Coin))
		if coin == "" {
			return domain.NewError(domain.ErrCodeValidation, "position coin is required")
		}
		if p.Side != "LONG" && p.Side != "SHORT" {
			return domain.NewError(domain.ErrCodeValidation, "invalid position side "+p.Side+": want LONG|SHORT")
		}
		if idx, ok := byCoin[coin]; ok {
			norm[idx].pos = p
			continue
		}
		byCoin[coin] = len(norm)
		norm = append(norm, normPos{coin: coin, pos: p})
	}
	coins := make([]string, len(norm))
	if len(norm) > 0 {
		n := len(norm)
		coinArr := make([]string, n)
		sideArr := make([]string, n)
		sizeArr := make([]float64, n)
		entryArr := make([]*float64, n)
		markArr := make([]*float64, n)
		posValArr := make([]*float64, n)
		upnlArr := make([]*float64, n)
		roeArr := make([]*float64, n)
		liqArr := make([]*float64, n)
		levArr := make([]*float64, n)
		maxLevArr := make([]*float64, n)
		marginArr := make([]*float64, n)
		for i, np := range norm {
			p := np.pos
			coinArr[i] = np.coin
			coins[i] = np.coin
			sideArr[i] = p.Side
			sizeArr[i] = p.Size
			entryArr[i] = p.EntryPrice
			markArr[i] = p.MarkPrice
			posValArr[i] = p.PositionValue
			upnlArr[i] = p.UnrealizedPnl
			roeArr[i] = p.ReturnOnEquity
			liqArr[i] = p.LiquidationPrice
			levArr[i] = p.Leverage
			maxLevArr[i] = p.MaxLeverage
			marginArr[i] = p.MarginUsed
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO trader_positions
				(venue_id, wallet_address, coin, side, size, entry_price,
				 mark_price, position_value, unrealized_pnl, return_on_equity,
				 liquidation_price, leverage, max_leverage, margin_used,
				 as_of, updated_at)
			SELECT $1, $2, t.coin, t.side, t.size::numeric, t.entry_price::numeric,
			       t.mark_price::numeric, t.position_value::numeric, t.unrealized_pnl::numeric,
			       t.return_on_equity::numeric, t.liquidation_price::numeric,
			       t.leverage::numeric, t.max_leverage::numeric, t.margin_used::numeric,
			       $3, NOW()
			FROM UNNEST($4::text[], $5::text[], $6::float8[], $7::float8[], $8::float8[],
			            $9::float8[], $10::float8[], $11::float8[], $12::float8[],
			            $13::float8[], $14::float8[], $15::float8[])
				AS t(coin, side, size, entry_price, mark_price, position_value,
				     unrealized_pnl, return_on_equity, liquidation_price, leverage,
				     max_leverage, margin_used)
			ON CONFLICT (venue_id, wallet_address, coin) DO UPDATE SET
				side = EXCLUDED.side, size = EXCLUDED.size,
				entry_price = EXCLUDED.entry_price, mark_price = EXCLUDED.mark_price,
				position_value = EXCLUDED.position_value,
				unrealized_pnl = EXCLUDED.unrealized_pnl,
				return_on_equity = EXCLUDED.return_on_equity,
				liquidation_price = EXCLUDED.liquidation_price,
				leverage = EXCLUDED.leverage, max_leverage = EXCLUDED.max_leverage,
				margin_used = EXCLUDED.margin_used, as_of = EXCLUDED.as_of,
				updated_at = NOW()`,
			venueID, addr, asOf, coinArr, sideArr, sizeArr, entryArr, markArr,
			posValArr, upnlArr, roeArr, liqArr, levArr, maxLevArr, marginArr); err != nil {
			return err
		}
	}
	if len(coins) == 0 {
		if _, err := tx.Exec(ctx, `
			DELETE FROM trader_positions
			WHERE venue_id = $1 AND wallet_address = $2`,
			venueID, addr); err != nil {
			return err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			DELETE FROM trader_positions
			WHERE venue_id = $1 AND wallet_address = $2
			  AND coin <> ALL($3)`,
			venueID, addr, coins); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// GetPositions returns the latest snapshot coins oldest-coin-first
// (deterministic for the REST DTO). Empty (never empty-nil) when none.
func (r *Repository) GetPositions(ctx context.Context, venueID uuid.UUID, addr string) ([]Position, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT coin, side, size, entry_price, mark_price, position_value,
			unrealized_pnl, return_on_equity, liquidation_price, leverage,
			max_leverage, margin_used
		FROM trader_positions
		WHERE venue_id = $1 AND wallet_address = $2
		ORDER BY coin ASC`,
		venueID, addr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Position{}
	for rows.Next() {
		var p Position
		if err := rows.Scan(&p.Coin, &p.Side, &p.Size, &p.EntryPrice,
			&p.MarkPrice, &p.PositionValue, &p.UnrealizedPnl, &p.ReturnOnEquity,
			&p.LiquidationPrice, &p.Leverage, &p.MaxLeverage, &p.MarginUsed); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPositionSummary loads the account margin summary (nil, nil when never
// synced).
func (r *Repository) GetPositionSummary(ctx context.Context, venueID uuid.UUID, addr string) (*PositionSummary, error) {
	var s PositionSummary
	err := r.pool.QueryRow(ctx, `
		SELECT account_value, total_ntl_pos, total_margin_used, as_of
		FROM trader_position_summary
		WHERE venue_id = $1 AND wallet_address = $2`,
		venueID, addr,
	).Scan(&s.AccountValue, &s.TotalNtlPos, &s.TotalMarginUsed, &s.AsOf)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

// ReplaceTradesForDay replaces all durable closed trades whose close time
// falls on day (UTC) in ONE transaction: UPSERT the recomputed list (skipping
// rows whose data columns are unchanged), then DELETE day-window rows whose
// key (market, opened_at, closed_at) is no longer present. Empty lists still
// delete the whole day window (a recompute that closed the cycle must clear
// stale rows). Crash-safe recompute (DETAIL-PLAN A4).
// Entry/exit/size (migration 000032) are written when present; pre-000032
// rows keep NULL after the backfill window ages out.
func (r *Repository) ReplaceTradesForDay(ctx context.Context, venueID uuid.UUID, addr string, day time.Time, trades []CompletedTrade) error {
	day = day.UTC().Truncate(24 * time.Hour)
	next := day.Add(24 * time.Hour)
	if err := r.ensureTraderPartition(ctx, "trader_trades", day); err != nil {
		return err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	type tradeKey struct {
		market string
		open   time.Time
		close  time.Time
	}
	lastIdx := make(map[tradeKey]int, len(trades))
	for i, t := range trades {
		k := tradeKey{t.Market, t.OpenTime.UTC().Truncate(time.Microsecond), t.CloseTime.UTC().Truncate(time.Microsecond)}
		lastIdx[k] = i
	}
	uniqueTrades := make([]CompletedTrade, 0, len(lastIdx))
	for i, t := range trades {
		k := tradeKey{t.Market, t.OpenTime.UTC().Truncate(time.Microsecond), t.CloseTime.UTC().Truncate(time.Microsecond)}
		if lastIdx[k] == i {
			uniqueTrades = append(uniqueTrades, t)
		}
	}
	if len(uniqueTrades) == 0 {
		if _, err := tx.Exec(ctx, `
			DELETE FROM trader_trades
			WHERE venue_id = $1 AND wallet_address = $2
			  AND closed_at >= $3 AND closed_at < $4`,
			venueID, addr, day, next); err != nil {
			return err
		}
	} else {
		for start := 0; start < len(uniqueTrades); start += batchChunkSize {
			end := start + batchChunkSize
			if end > len(uniqueTrades) {
				end = len(uniqueTrades)
			}
			chunk := uniqueTrades[start:end]
			n := len(chunk)
			markets := make([]string, n)
			sides := make([]string, n)
			opens := make([]time.Time, n)
			closes := make([]time.Time, n)
			volumes := make([]float64, n)
			pnls := make([]float64, n)
			fees := make([]float64, n)
			fills := make([]int32, n)
			entries := make([]*float64, n)
			exits := make([]*float64, n)
			sizes := make([]*float64, n)
			for i, t := range chunk {
				side := "SHORT"
				if t.Long {
					side = "LONG"
				}
				markets[i] = t.Market
				sides[i] = side
				opens[i] = t.OpenTime.UTC().Truncate(time.Microsecond)
				closes[i] = t.CloseTime.UTC().Truncate(time.Microsecond)
				volumes[i] = t.Volume
				pnls[i] = t.PnL
				fees[i] = t.Fees
				fills[i] = int32(t.Fills)
				entries[i] = t.EntryPrice
				exits[i] = t.ExitPrice
				sizes[i] = t.Size
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO trader_trades AS tt
					(venue_id, wallet_address, market, side, opened_at, closed_at,
					 volume, pnl, fees, fills, entry_price, exit_price, size, updated_at)
				SELECT $1, $2, t.market, t.side, t.opened_at, t.closed_at,
				       t.volume::numeric, t.pnl::numeric, t.fees::numeric, t.fills,
				       t.entry_price::numeric, t.exit_price::numeric, t.size::numeric, NOW()
				FROM UNNEST($3::text[], $4::text[], $5::timestamptz[], $6::timestamptz[],
				            $7::float8[], $8::float8[], $9::float8[], $10::int4[],
				            $11::float8[], $12::float8[], $13::float8[])
					AS t(market, side, opened_at, closed_at, volume, pnl, fees, fills,
					     entry_price, exit_price, size)
				ON CONFLICT (venue_id, wallet_address, market, opened_at, closed_at)
				DO UPDATE SET volume = EXCLUDED.volume, pnl = EXCLUDED.pnl,
					fees = EXCLUDED.fees, fills = EXCLUDED.fills,
					side = EXCLUDED.side,
					entry_price = EXCLUDED.entry_price, exit_price = EXCLUDED.exit_price,
					size = EXCLUDED.size, updated_at = NOW()
				WHERE tt.side IS DISTINCT FROM EXCLUDED.side
				   OR tt.volume IS DISTINCT FROM EXCLUDED.volume
				   OR tt.pnl IS DISTINCT FROM EXCLUDED.pnl
				   OR tt.fees IS DISTINCT FROM EXCLUDED.fees
				   OR tt.fills IS DISTINCT FROM EXCLUDED.fills
				   OR tt.entry_price IS DISTINCT FROM EXCLUDED.entry_price
				   OR tt.exit_price IS DISTINCT FROM EXCLUDED.exit_price
				   OR tt.size IS DISTINCT FROM EXCLUDED.size`,
				venueID, addr, markets, sides, opens, closes, volumes, pnls, fees, fills,
				entries, exits, sizes); err != nil {
				return err
			}
		}
		// Delete day-window rows whose key (market, opened_at, closed_at) is
		// absent from the recomputed set. Keys are matched via UNNEST so no
		// per-row placeholders are needed.
		n := len(uniqueTrades)
		keepMarkets := make([]string, n)
		keepOpens := make([]time.Time, n)
		keepCloses := make([]time.Time, n)
		for i, t := range uniqueTrades {
			keepMarkets[i] = t.Market
			keepOpens[i] = t.OpenTime.UTC().Truncate(time.Microsecond)
			keepCloses[i] = t.CloseTime.UTC().Truncate(time.Microsecond)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM trader_trades AS tt
			WHERE tt.venue_id = $1 AND tt.wallet_address = $2
			  AND tt.closed_at >= $3 AND tt.closed_at < $4
			  AND NOT EXISTS (
				SELECT 1
				FROM UNNEST($5::text[], $6::timestamptz[], $7::timestamptz[])
					AS k(market, opened_at, closed_at)
				WHERE k.market = tt.market
				  AND k.opened_at = tt.opened_at
				  AND k.closed_at = tt.closed_at
			  )`,
			venueID, addr, day, next, keepMarkets, keepOpens, keepCloses); err != nil {
			return err
		}
	}
	// Maintain the market-day rollup in the same transaction (D5): delete the
	// wallet's day, then recompute it from the just-replaced trades grouped by
	// market. Removing stale markets of the day is automatic via the delete.
	if _, err := tx.Exec(ctx, `
		DELETE FROM trader_market_daily_stats
		WHERE venue_id = $1 AND wallet_address = $2
		  AND stat_date = ($3::timestamptz AT TIME ZONE 'UTC')::date`,
		venueID, addr, day); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO trader_market_daily_stats
			(venue_id, market, wallet_address, stat_date, trade_count, win_count,
			 realized_pnl, volume, long_count, short_count, last_trade_at, updated_at)
		SELECT venue_id, market, wallet_address,
		       (closed_at AT TIME ZONE 'UTC')::date AS stat_date,
		       COUNT(*)::bigint,
		       COUNT(*) FILTER (WHERE pnl > 0)::bigint,
		       COALESCE(SUM(pnl), 0),
		       COALESCE(SUM(volume), 0),
		       COUNT(*) FILTER (WHERE side = 'LONG')::bigint,
		       COUNT(*) FILTER (WHERE side = 'SHORT')::bigint,
		       MAX(closed_at),
		       NOW()
		FROM trader_trades
		WHERE venue_id = $1 AND wallet_address = $2
		  AND closed_at >= $3 AND closed_at < $4
		GROUP BY venue_id, market, wallet_address, (closed_at AT TIME ZONE 'UTC')::date
		ON CONFLICT (venue_id, market, wallet_address, stat_date) DO UPDATE SET
			trade_count   = EXCLUDED.trade_count,
			win_count     = EXCLUDED.win_count,
			realized_pnl  = EXCLUDED.realized_pnl,
			volume        = EXCLUDED.volume,
			long_count    = EXCLUDED.long_count,
			short_count   = EXCLUDED.short_count,
			last_trade_at = EXCLUDED.last_trade_at,
			updated_at    = NOW()`,
		venueID, addr, day, next); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListTrades returns closed trades newest-first with keyset pagination on
// (closed_at DESC, market ASC, opened_at ASC). Pass afterClosedAt == nil for
// the first page; otherwise the cursor triple from the previous page's last
// row. The caller fetches limit+1 to detect has_more (DETAIL-PLAN A4).
// Entry/exit/size added by migration 000032 (NULL for old rows).
func (r *Repository) ListTrades(ctx context.Context, venueID uuid.UUID, addr string, limit int, afterClosedAt *time.Time, afterMarket string, afterOpenedAt *time.Time) ([]CompletedTradeRow, error) {
	if limit <= 0 {
		limit = 20
	}
	var afterOpened time.Time
	if afterOpenedAt != nil {
		afterOpened = afterOpenedAt.UTC()
	}
	rows, err := r.pool.Query(ctx, `
		SELECT market, side, opened_at, closed_at, volume, pnl, fees, fills,
			entry_price, exit_price, size
		FROM trader_trades
		WHERE venue_id = $1 AND wallet_address = $2
		  AND ($3::timestamptz IS NULL
			OR closed_at < $3
			OR (closed_at = $3 AND market > $4)
			OR (closed_at = $3 AND market = $4 AND opened_at > $5))
		ORDER BY closed_at DESC, market ASC, opened_at ASC
		LIMIT $6`,
		venueID, addr, afterClosedAt, afterMarket, afterOpened, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CompletedTradeRow{}
	for rows.Next() {
		var row CompletedTradeRow
		if err := rows.Scan(&row.Market, &row.Side, &row.OpenedAt, &row.ClosedAt,
			&row.Volume, &row.PnL, &row.Fees, &row.Fills,
			&row.EntryPrice, &row.ExitPrice, &row.Size); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ListAllTrades returns every retained closed trade for the wallet (15-day
// window) with entry/exit/size. The service sorts/filters/paginates in memory
// so any §1.2 sort key gets a stable keyset cursor without 18 SQL variants.
// Bounded by retention, so the full scan stays small (hundreds of rows).
func (r *Repository) ListAllTrades(ctx context.Context, venueID uuid.UUID, addr string) ([]CompletedTradeRow, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT market, side, opened_at, closed_at, volume, pnl, fees, fills,
			entry_price, exit_price, size
		FROM trader_trades
		WHERE venue_id = $1 AND wallet_address = $2`,
		venueID, addr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CompletedTradeRow{}
	for rows.Next() {
		var row CompletedTradeRow
		if err := rows.Scan(&row.Market, &row.Side, &row.OpenedAt, &row.ClosedAt,
			&row.Volume, &row.PnL, &row.Fees, &row.Fills,
			&row.EntryPrice, &row.ExitPrice, &row.Size); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// PruneTrades deletes durable closed trades with closed_at before cutoff
// (15-day retention, DETAIL-PLAN D5). Returns deleted rows.
func (r *Repository) PruneTrades(ctx context.Context, venueID uuid.UUID, addr string, before time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM trader_trades
		WHERE venue_id = $1 AND wallet_address = $2 AND closed_at < $3`,
		venueID, addr, before.UTC())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// countSearch executes a COUNT(*) built by buildSearchCountQuery over the
// identical filters as the data query (CONTRACT.md B2).
func (r *Repository) countSearch(ctx context.Context, query string, args []any) (int64, error) {
	var total int64
	if err := r.pool.QueryRow(ctx, query, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

// searchRaw executes a query built by buildSearchQuery and scans period rows
// with venue code + registry display name.
func (r *Repository) searchRaw(ctx context.Context, query string, args []any) ([]*PeriodMetrics, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PeriodMetrics, 0)
	for rows.Next() {
		var m PeriodMetrics
		var status string
		var pnlSource, roiSource *string
		if err := rows.Scan(&m.VenueID, &m.Venue, &m.WalletAddress, &m.DisplayName,
			&m.Period, &m.AsOf, &m.PnL, &m.RealizedPnL, &pnlSource, &m.ROI, &roiSource, &m.WinRate, &m.TradeCount, &m.Volume,
			&m.GrossProfit, &m.GrossLoss, &m.ProfitFactor, &m.AvgTradePnL,
			&m.LongCount, &m.LongWins, &m.ShortCount, &m.ShortWins, &m.MaxDrawdownPct,
			&m.AvgHoldingTimeSec, &m.LastTradeAt, &status, &m.IsPartial,
			&m.CalculationVersion); err != nil {
			return nil, err
		}
		if pnlSource != nil {
			m.PnLSource = *pnlSource
		}
		if roiSource != nil {
			m.ROISource = *roiSource
		}
		m.DataStatus = DataStatus(status)
		out = append(out, &m)
	}
	return out, rows.Err()
}

// GetWalletCycleState loads state for a market.
func (r *Repository) GetWalletCycleState(ctx context.Context, venueID uuid.UUID, addr, market string) (*WalletCycleState, error) {
	var s WalletCycleState
	var last *time.Time
	var tid *int64
	var openTime *time.Time
	err := r.pool.QueryRow(ctx, `
		SELECT venue_id, wallet_address, market, net_position, has_open, open_long, open_time,
			volume, pnl, fees, fills, open_qty, open_notional, close_qty, close_notional,
			last_filled_at, last_filled_tid, updated_at
		FROM trader_wallet_cycle_state
		WHERE venue_id = $1 AND wallet_address = $2 AND market = $3`,
		venueID, addr, market).Scan(&s.VenueID, &s.WalletAddress, &s.Market, &s.NetPosition, &s.HasOpen, &s.OpenLong, &openTime,
		&s.Volume, &s.PnL, &s.Fees, &s.Fills, &s.OpenQty, &s.OpenNotional, &s.CloseQty, &s.CloseNotional,
		&last, &tid, &s.UpdatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	s.LastFilledAt = last
	s.LastFilledTID = tid
	if openTime != nil {
		s.OpenTime = *openTime
	}
	return &s, nil
}

// UpdateWalletCycleState upserts state.
func (r *Repository) UpdateWalletCycleState(ctx context.Context, args ...any) error {
	st := parseWalletCycleStateArgs(args)
	if st == nil {
		return nil
	}
	var openTime *time.Time
	if st.HasOpen {
		t := st.OpenTime
		openTime = &t
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_wallet_cycle_state
			(venue_id, wallet_address, market, net_position, has_open, open_long, open_time,
			 volume, pnl, fees, fills, open_qty, open_notional, close_qty, close_notional,
			 last_filled_at, last_filled_tid, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,NOW())
		ON CONFLICT (venue_id, wallet_address, market) DO UPDATE SET
			net_position = EXCLUDED.net_position,
			has_open = EXCLUDED.has_open,
			open_long = EXCLUDED.open_long,
			open_time = EXCLUDED.open_time,
			volume = EXCLUDED.volume,
			pnl = EXCLUDED.pnl,
			fees = EXCLUDED.fees,
			fills = EXCLUDED.fills,
			open_qty = EXCLUDED.open_qty,
			open_notional = EXCLUDED.open_notional,
			close_qty = EXCLUDED.close_qty,
			close_notional = EXCLUDED.close_notional,
			last_filled_at = EXCLUDED.last_filled_at,
			last_filled_tid = EXCLUDED.last_filled_tid,
			updated_at = NOW()`,
		st.VenueID, st.WalletAddress, st.Market, st.NetPosition, st.HasOpen, st.OpenLong, openTime,
		st.Volume, st.PnL, st.Fees, st.Fills, st.OpenQty, st.OpenNotional, st.CloseQty, st.CloseNotional,
		st.LastFilledAt, st.LastFilledTID)
	return err
}

// DeleteTradesForMarket deletes durable trades for a market.
func (r *Repository) DeleteTradesForMarket(ctx context.Context, venueID uuid.UUID, addr, market string) error {
	_, err := r.pool.Exec(ctx, `
		DELETE FROM trader_trades
		WHERE venue_id = $1 AND wallet_address = $2 AND market = $3`,
		venueID, addr, market)
	return err
}

// LoadTradesForDay returns completed trades closed on the given UTC day.
func (r *Repository) LoadTradesForDay(ctx context.Context, venueID uuid.UUID, addr string, day time.Time) ([]CompletedTrade, error) {
	day = day.UTC().Truncate(24 * time.Hour)
	next := day.Add(24 * time.Hour)
	rows, err := r.pool.Query(ctx, `
		SELECT market, side, opened_at, closed_at, volume, pnl, fees, fills, entry_price, exit_price, size
		FROM trader_trades
		WHERE venue_id = $1 AND wallet_address = $2 AND closed_at >= $3 AND closed_at < $4`,
		venueID, addr, day, next)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CompletedTrade
	for rows.Next() {
		var t CompletedTrade
		var side string
		var opened, closed time.Time
		var volume, pnl, fees float64
		var fills int
		var entry, exit, size *float64
		if err := rows.Scan(&t.Market, &side, &opened, &closed, &volume, &pnl, &fees, &fills, &entry, &exit, &size); err != nil {
			return nil, err
		}
		t.Long = side == "LONG"
		t.OpenTime = opened
		t.CloseTime = closed
		t.Volume = volume
		t.PnL = pnl
		t.Fees = fees
		t.Fills = fills
		t.EntryPrice = entry
		t.ExitPrice = exit
		t.Size = size
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteWalletCycleState deletes cycle state for a market.
func (r *Repository) DeleteWalletCycleState(ctx context.Context, venueID uuid.UUID, addr, market string) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM trader_wallet_cycle_state WHERE venue_id=$1 AND wallet_address=$2 AND market=$3`, venueID, addr, market)
	return err
}
func parseWalletCycleStateArgs(args []any) *WalletCycleState {
	if len(args) == 0 {
		return nil
	}
	if len(args) == 1 {
		switch v := args[0].(type) {
		case *WalletCycleState:
			return v
		case WalletCycleState:
			s := v
			return &s
		}
	}
	last := args[len(args)-1]
	switch v := last.(type) {
	case *WalletCycleState:
		return v
	case WalletCycleState:
		s := v
		return &s
	}
	if len(args) >= 3 {
		st := &WalletCycleState{}
		if id, ok := args[0].(uuid.UUID); ok {
			st.VenueID = id
		}
		if s, ok := args[1].(string); ok {
			st.WalletAddress = s
		}
		if s, ok := args[2].(string); ok {
			st.Market = s
		}
		return st
	}
	return nil
}
