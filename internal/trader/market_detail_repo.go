package trader

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// GetMarketHeader loads the latest funding rate + asset logo for a market.
func (r *Repository) GetMarketHeader(ctx context.Context, venueID uuid.UUID, market string) (*MarketDetailHeader, error) {
	h := &MarketDetailHeader{Venue: "", Market: market, Enabled: false}
	// venue code
	var venueCode string
	if err := r.pool.QueryRow(ctx, `SELECT code FROM venues WHERE id=$1`, venueID).Scan(&venueCode); err != nil {
		return nil, err
	}
	h.Venue = venueCode

	var markPrice, indexPrice, fundingRate, openInterest *string
	var nextFunding *time.Time
	var observedAt *time.Time
	var logoURL, category *string
	var enabled *bool

	q := `
		SELECT
		  fr.mark_price, fr.index_price, fr.funding_rate, fr.next_funding_at, fr.open_interest, fr.observed_at,
		  aa_logo.url, a.asset_class, wm.enabled
		FROM venues v
		LEFT JOIN venue_instruments vi ON vi.venue_id = v.id AND vi.venue_symbol = $2
		LEFT JOIN LATERAL (
		  SELECT mark_price, index_price, funding_rate, next_funding_at, open_interest, observed_at
		  FROM funding_rates
		  WHERE venue_id = v.id AND instrument_id = vi.instrument_id
		  ORDER BY observed_at DESC LIMIT 1
		) fr ON TRUE
		LEFT JOIN asset_aliases aa ON aa.venue_id = v.id AND aa.venue_symbol = $2
		LEFT JOIN assets a ON a.id = aa.asset_id
		LEFT JOIN asset_logos aa_logo ON aa_logo.asset_id = a.id
		LEFT JOIN watched_markets wm ON wm.venue_id = v.id AND wm.market = $2
		WHERE v.id = $1`
	row := r.pool.QueryRow(ctx, q, venueID, market)
	err := row.Scan(&markPrice, &indexPrice, &fundingRate, &nextFunding, &openInterest, &observedAt,
		&logoURL, &category, &enabled)
	if err != nil {
		if err == pgx.ErrNoRows {
			return h, nil
		}
		return nil, err
	}
	h.MarkPrice = parseFloatPtrPtr(markPrice)
	h.IndexPrice = parseFloatPtrPtr(indexPrice)
	h.FundingRate = parseFloatPtrPtr(fundingRate)
	h.NextFundingAt = nextFunding
	h.MarketOI = parseFloatPtrPtr(openInterest)
	if logoURL != nil {
		h.LogoURL = *logoURL
	}
	if category != nil {
		h.Category = *category
	}
	if enabled != nil {
		h.Enabled = *enabled
	}
	if observedAt != nil {
		h.AsOf = observedAt.UTC().Format(time.RFC3339)
	} else {
		h.AsOf = time.Now().UTC().Format(time.RFC3339)
	}
	return h, nil
}

// GetMarketSnapshot aggregates trader_positions for a market.
func (r *Repository) GetMarketSnapshot(ctx context.Context, venueID uuid.UUID, market string) (*MarketSnapshot, error) {
	snap := &MarketSnapshot{SyncedAt: ""}
	// aggregate by side
	rows, err := r.pool.Query(ctx, `
		SELECT side,
		  COALESCE(SUM(position_value), 0) AS notional,
		  COALESCE(SUM(unrealized_pnl), 0) AS upnl,
		  COUNT(*)::int AS traders,
		  COALESCE(SUM(margin_used), 0) AS margin,
		  AVG(leverage) AS avg_lev,
		  MAX(updated_at) AS max_updated
		FROM trader_positions
		WHERE venue_id = $1 AND coin = $2
		GROUP BY side`, venueID, market)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var longNotional, shortNotional float64
	var longUpnl, shortUpnl float64
	var longTraders, shortTraders int
	var longMargin, shortMargin float64
	var longLev, shortLev *float64
	var totalMargin float64
	var synced *time.Time
	hasMargin := false
	for rows.Next() {
		var side string
		var notional, upnl, margin float64
		var traders int
		var avgLev *float64
		var rowMax *time.Time
		if err := rows.Scan(&side, &notional, &upnl, &traders, &margin, &avgLev, &rowMax); err != nil {
			return nil, err
		}
		if rowMax != nil && (synced == nil || rowMax.After(*synced)) {
			synced = rowMax
		}
		if side == "LONG" {
			longNotional = notional
			longUpnl = upnl
			longTraders = traders
			longMargin = margin
			longLev = avgLev
		} else {
			shortNotional = notional
			shortUpnl = upnl
			shortTraders = traders
			shortMargin = margin
			shortLev = avgLev
		}
		totalMargin += margin
		hasMargin = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	snap.OpenNotionalLong = longNotional
	snap.OpenNotionalShort = shortNotional
	if shortNotional != 0 {
		snap.LongShortRatio = longNotional / shortNotional
	} else if longNotional != 0 {
		snap.LongShortRatio = longNotional
	} else {
		snap.LongShortRatio = 0
	}
	snap.UnrealizedPnlLong = longUpnl
	snap.UnrealizedPnlShort = shortUpnl
	net := longUpnl + shortUpnl
	snap.NetUnrealizedPnl = &net
	snap.TradersLong = longTraders
	snap.TradersShort = shortTraders
	snap.TradersTotal = longTraders + shortTraders
	snap.MarginUsedLong = longMargin
	snap.MarginUsedShort = shortMargin
	snap.MarginUsedTotal = &totalMargin
	snap.AvgLeverageLong = longLev
	snap.AvgLeverageShort = shortLev

	// market OI from latest funding_rates
	var oi *string
	err = r.pool.QueryRow(ctx, `
		SELECT fr.open_interest
		FROM funding_rates fr
		JOIN venue_instruments vi ON vi.instrument_id = fr.instrument_id AND vi.venue_id = fr.venue_id
		WHERE fr.venue_id = $1 AND vi.venue_symbol = $2
		ORDER BY fr.observed_at DESC LIMIT 1`, venueID, market).Scan(&oi)
	if err != nil && err != pgx.ErrNoRows {
		return nil, err
	}
	snap.MarketOI = parseFloatPtrPtr(oi)

	// synced_at: max updated_at of trader_positions for market (from the side
	// aggregate above — same value, one fewer round trip).
	if synced != nil {
		snap.SyncedAt = synced.UTC().Format(time.RFC3339)
	}
	_ = hasMargin
	return snap, nil
}

// normalizeUTCDate truncates t to its UTC calendar day (midnight). Zero is
// passed through unchanged.
func normalizeUTCDate(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

// GetMarketWallets aggregates the pre-computed market-day rollup by wallet.
// from/to are normalized to UTC days and the day range is inclusive (D2).
// Total is computed in the same pass via COUNT(*) OVER(); only the returned
// page is enriched with the latest equity (positions are joined for sorting).
func (r *Repository) GetMarketWallets(ctx context.Context, venueID uuid.UUID, market string, from, to time.Time, winRateMin *float64, tradesMin *int, lastTradeAfter *time.Time, groups []uuid.UUID, sort, dir string, page, limit int) ([]MarketWalletRow, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	offset := (page - 1) * limit

	fromDate := normalizeUTCDate(from)
	toDate := normalizeUTCDate(to)
	if !fromDate.IsZero() && !toDate.IsZero() && toDate.Before(fromDate) {
		return []MarketWalletRow{}, 0, nil
	}

	args := []any{venueID, market, fromDate.Format("2006-01-02"), toDate.Format("2006-01-02")}
	clauses := ""
	if winRateMin != nil {
		args = append(args, *winRateMin)
		clauses += fmt.Sprintf(" AND (CASE WHEN a.trades > 0 THEN 100.0 * a.wins / a.trades ELSE 0 END) >= $%d", len(args))
	}
	if tradesMin != nil {
		args = append(args, *tradesMin)
		clauses += fmt.Sprintf(" AND a.trades >= $%d", len(args))
	}
	if lastTradeAfter != nil {
		args = append(args, lastTradeAfter.UTC())
		clauses += fmt.Sprintf(" AND a.last_trade_at >= $%d", len(args))
	}
	if len(groups) > 0 {
		args = append(args, groups)
		clauses += fmt.Sprintf(" AND EXISTS (SELECT 1 FROM trader_group_members m WHERE m.venue_id = $1 AND m.wallet_address = a.wallet_address AND m.group_id = ANY($%d))", len(args))
	}

	// sort mapping
	sortCol := "volume"
	switch sort {
	case "pnl":
		sortCol = "realized_pnl"
	case "trades":
		sortCol = "trades"
	case "win_rate":
		sortCol = "CASE WHEN trades > 0 THEN 100.0 * wins / trades ELSE 0 END"
	case "last_trade":
		sortCol = "last_trade_at"
	case "open_notional":
		sortCol = "position_notional"
	case "open_upnl":
		sortCol = "position_upnl"
	case "leverage":
		sortCol = "position_leverage"
	case "volume":
		sortCol = "volume"
	}
	dirSQL := "DESC"
	if strings.ToLower(dir) == "asc" {
		dirSQL = "ASC"
	}

	dataQuery := fmt.Sprintf(`
		WITH agg AS (
		  SELECT d.wallet_address,
		    COALESCE(SUM(d.volume), 0) AS volume,
		    COALESCE(SUM(d.trade_count), 0)::int AS trades,
		    COALESCE(SUM(d.realized_pnl), 0) AS realized_pnl,
		    COALESCE(SUM(d.win_count), 0)::int AS wins,
		    COALESCE(SUM(d.long_count), 0)::bigint AS long_count,
		    COALESCE(SUM(d.short_count), 0)::bigint AS short_count,
		    MAX(d.last_trade_at) AS last_trade_at
		  FROM trader_market_daily_stats d
		  WHERE d.venue_id = $1 AND d.market = $2
		    AND d.stat_date BETWEEN $3::date AND $4::date
		  GROUP BY d.wallet_address
		),
		filtered AS (
		  SELECT a.wallet_address, a.volume, a.trades, a.realized_pnl, a.wins,
		    a.long_count, a.short_count, a.last_trade_at,
		    r.display_name,
		    tp.side AS position_side, tp.position_value AS position_notional,
		    tp.unrealized_pnl AS position_upnl, tp.leverage AS position_leverage,
		    tp.margin_used
		  FROM agg a
		  JOIN trader_registry r ON r.venue_id = $1 AND r.wallet_address = a.wallet_address
		  LEFT JOIN trader_positions tp ON tp.venue_id = $1 AND tp.wallet_address = a.wallet_address AND tp.coin = $2
		  WHERE TRUE %s
		)
		SELECT wallet_address, display_name, volume, trades, realized_pnl, wins,
		  long_count, short_count, last_trade_at, position_side, position_notional,
		  position_upnl, position_leverage, margin_used,
		  COUNT(*) OVER() AS total
		FROM filtered
		ORDER BY %s %s NULLS LAST, wallet_address ASC
		LIMIT $%d OFFSET $%d`, clauses, sortCol, dirSQL, len(args)+1, len(args)+2)

	countArgs := append([]any(nil), args...)
	args = append(args, limit, offset)
	rows, err := r.pool.Query(ctx, dataQuery, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []MarketWalletRow{}
	total := 0
	for rows.Next() {
		var row MarketWalletRow
		var displayName *string
		var wins int
		var longCount, shortCount int64
		var lastTrade *time.Time
		var posSide *string
		var posNotional, posUpnl, posLev, marginUsed *float64
		if err := rows.Scan(
			&row.Address, &displayName, &row.Volume, &row.Trades, &row.RealizedPnl, &wins,
			&longCount, &shortCount, &lastTrade, &posSide, &posNotional,
			&posUpnl, &posLev, &marginUsed, &total,
		); err != nil {
			return nil, 0, err
		}
		row.DisplayName = displayName
		row.LongCount = longCount
		row.ShortCount = shortCount
		row.LastTradeAt = lastTrade
		if posSide != nil {
			row.PositionSide = *posSide
		} else {
			row.PositionSide = ""
		}
		row.PositionNotional = posNotional
		row.PositionUpnl = posUpnl
		row.PositionLeverage = posLev
		row.MarginUsed = marginUsed
		if row.Trades > 0 {
			v := 100.0 * float64(wins) / float64(row.Trades)
			row.WinRate = &v
		}
		row.Bias = Sentiment(row.LongCount, row.ShortCount)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// COUNT(*) OVER() only reaches us on returned rows: when OFFSET skips past
	// the last row the page is empty and total would read 0. Preserve the true
	// filtered count with one cheap rollup-only count over the same filters.
	if len(out) == 0 && offset > 0 {
		rows.Close()
		countQuery := fmt.Sprintf(`
			WITH agg AS (
			  SELECT d.wallet_address,
			    COALESCE(SUM(d.trade_count), 0)::int AS trades,
			    COALESCE(SUM(d.win_count), 0)::int AS wins,
			    MAX(d.last_trade_at) AS last_trade_at
			  FROM trader_market_daily_stats d
			  WHERE d.venue_id = $1 AND d.market = $2
			    AND d.stat_date BETWEEN $3::date AND $4::date
			  GROUP BY d.wallet_address
			)
			SELECT COUNT(*)::int
			FROM agg a
			JOIN trader_registry r ON r.venue_id = $1 AND r.wallet_address = a.wallet_address
			WHERE TRUE %s`, clauses)
		if err := r.pool.QueryRow(ctx, countQuery, countArgs...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	if len(out) > 0 {
		addrs := make([]string, len(out))
		for i := range out {
			addrs[i] = out[i].Address
		}
		equity, err := r.latestEquityByWallet(ctx, venueID, addrs)
		if err != nil {
			return nil, 0, err
		}
		for i := range out {
			if e, ok := equity[out[i].Address]; ok {
				out[i].Cohort = AccountBucketFor(e)
			} else {
				out[i].Cohort = ""
			}
		}
	}
	return out, total, nil
}

// latestEquityByWallet returns the latest end_equity per wallet using the
// trader_equity_daily PK index (venue, wallet, stat_date). Page-scoped only.
func (r *Repository) latestEquityByWallet(ctx context.Context, venueID uuid.UUID, addrs []string) (map[string]float64, error) {
	out := make(map[string]float64, len(addrs))
	if len(addrs) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT wallet_address, end_equity FROM (
		  SELECT e.wallet_address, e.end_equity,
		    ROW_NUMBER() OVER (PARTITION BY e.wallet_address ORDER BY e.stat_date DESC) AS rn
		  FROM trader_equity_daily e
		  WHERE e.venue_id = $1 AND e.wallet_address = ANY($2)
		) x
		WHERE rn = 1`, venueID, addrs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var addr string
		var equity *float64
		if err := rows.Scan(&addr, &equity); err != nil {
			return nil, err
		}
		if equity != nil {
			out[addr] = *equity
		}
	}
	return out, rows.Err()
}

// GetMarketTrades returns paginated market trades.
func (r *Repository) GetMarketTrades(ctx context.Context, venueID uuid.UUID, market string, from, to time.Time, side string, page, limit int) ([]MarketTradeRow, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	offset := (page - 1) * limit

	sideFilter := ""
	args := []any{venueID, market, from, to}
	if side != "" && strings.ToLower(side) != "all" {
		sideFilter = " AND t.side = $5"
		args = append(args, strings.ToUpper(side))
	}

	countQuery := fmt.Sprintf(`
		SELECT COUNT(*)::int FROM trader_trades t
		WHERE t.venue_id=$1 AND t.market=$2 AND t.closed_at >= $3 AND t.closed_at <= $4 %s`, sideFilter)
	var total int
	if err := r.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	dataQuery := fmt.Sprintf(`
		SELECT t.closed_at, t.wallet_address, r.display_name, t.side, t.size,
		  t.entry_price, t.exit_price, t.volume, t.pnl, t.fees, t.fills
		FROM trader_trades t
		JOIN trader_registry r ON r.venue_id=t.venue_id AND r.wallet_address=t.wallet_address
		WHERE t.venue_id=$1 AND t.market=$2 AND t.closed_at >= $3 AND t.closed_at <= $4 %s
		ORDER BY t.closed_at DESC
		LIMIT $%d OFFSET $%d`, sideFilter, len(args)+1, len(args)+2)
	args = append(args, limit, offset)
	rows, err := r.pool.Query(ctx, dataQuery, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []MarketTradeRow
	for rows.Next() {
		var row MarketTradeRow
		var size *float64
		// size may be null in old rows; default 0
		if err := rows.Scan(&row.ClosedAt, &row.WalletAddress, &row.DisplayName, &row.Side, &size,
			&row.EntryPrice, &row.ExitPrice, &row.Volume, &row.Pnl, &row.Fees, &row.Fills); err != nil {
			return nil, 0, err
		}
		if size != nil {
			row.Size = *size
		}
		out = append(out, row)
	}
	if out == nil {
		out = []MarketTradeRow{}
	}
	return out, total, rows.Err()
}

// WatchedMarkets CRUD
func (r *Repository) ListWatchedMarkets(ctx context.Context) ([]WatchedMarket, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT w.venue_id, v.code, w.market, w.enabled, w.sort_order, w.created_at, w.updated_at
		FROM watched_markets w JOIN venues v ON v.id = w.venue_id
		ORDER BY v.code, w.sort_order, w.market`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WatchedMarket
	for rows.Next() {
		var w WatchedMarket
		if err := rows.Scan(&w.VenueID, &w.Venue, &w.Market, &w.Enabled, &w.SortOrder, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if out == nil {
		out = []WatchedMarket{}
	}
	return out, rows.Err()
}

func (r *Repository) CreateWatchedMarket(ctx context.Context, venueID uuid.UUID, market string, enabled bool, sortOrder int) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO watched_markets (venue_id, market, enabled, sort_order)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (venue_id, market) DO UPDATE SET
		  enabled = EXCLUDED.enabled,
		  sort_order = EXCLUDED.sort_order,
		  updated_at = NOW()`, venueID, market, enabled, sortOrder)
	return err
}

func (r *Repository) UpdateWatchedMarket(ctx context.Context, venueID uuid.UUID, market string, enabled *bool, sortOrder *int) error {
	// build dynamic
	sets := []string{"updated_at = NOW()"}
	args := []any{venueID, market}
	idx := 3
	if enabled != nil {
		sets = append(sets, fmt.Sprintf("enabled = $%d", idx))
		args = append(args, *enabled)
		idx++
	}
	if sortOrder != nil {
		sets = append(sets, fmt.Sprintf("sort_order = $%d", idx))
		args = append(args, *sortOrder)
		idx++
	}
	q := fmt.Sprintf("UPDATE watched_markets SET %s WHERE venue_id=$1 AND market=$2", strings.Join(sets, ", "))
	tag, err := r.pool.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NewError(domain.ErrCodeNotFound, "watched market not found")
	}
	return nil
}

func (r *Repository) DeleteWatchedMarket(ctx context.Context, venueID uuid.UUID, market string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM watched_markets WHERE venue_id=$1 AND market=$2`, venueID, market)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NewError(domain.ErrCodeNotFound, "watched market not found")
	}
	return nil
}

func parseFloatPtrPtr(s *string) *float64 {
	if s == nil {
		return nil
	}
	v, err := strconv.ParseFloat(*s, 64)
	if err != nil {
		return nil
	}
	return &v
}
