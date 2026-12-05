package trader

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Fill is one normalized venue fill (venue-agnostic). Buy adds to the signed
// position, sell subtracts; closedPnl is the venue-reported realized PnL of
// this fill (funding excluded upstream — tracked separately, never decides
// win/loss per spec §10). Raw payloads are never stored.
type Fill struct {
	Market    string
	Tid       int64
	FilledAt  time.Time
	Buy       bool
	Quantity  float64
	Price     float64
	ClosedPnL float64
	Fee       float64
}

// FillFetcher is the venue fill seam: normalized fills for an address in
// [startMs, endMs]; truncated means the venue capped the window (older data
// hidden) and downstream snapshots must be flagged partial.
type FillFetcher interface {
	FetchTraderFills(ctx context.Context, address string, startMs, endMs int64) ([]Fill, bool, error)
}

// UpsertBufferFills stages fills idempotently; returns only newly inserted fills.
func (r *Repository) UpsertBufferFills(ctx context.Context, venueID uuid.UUID, addr string, fills []Fill) ([]Fill, error) {
	if len(fills) == 0 {
		return nil, nil
	}
	// A historical backfill can target months that retention already pruned;
	// ensure each distinct month exists before inserting.
	seen := make(map[string]struct{})
	for _, f := range fills {
		key := f.FilledAt.UTC().Format("200601")
		if _, ok := seen[key]; ok {
			continue
		}
		if err := r.ensureTraderPartition(ctx, "trader_fill_buffer", f.FilledAt); err != nil {
			return nil, err
		}
		seen[key] = struct{}{}
	}
	var inserted []Fill
	for _, f := range fills {
		var tid int64
		err := r.pool.QueryRow(ctx, `
			INSERT INTO trader_fill_buffer
				(venue_id, wallet_address, market, exchange_tid, filled_at, side,
				 quantity, price, closed_pnl, fee)
			VALUES ($1,$2,$3,$4,$5, CASE WHEN $6 THEN 'BUY' ELSE 'SELL' END, $7,$8,$9,$10)
			ON CONFLICT (venue_id, wallet_address, market, exchange_tid, filled_at) DO NOTHING
			RETURNING exchange_tid`,
			venueID, addr, f.Market, f.Tid, f.FilledAt.UTC(), f.Buy,
			f.Quantity, f.Price, f.ClosedPnL, f.Fee).Scan(&tid)
		if err != nil {
			if err == pgx.ErrNoRows {
				// conflict, not inserted
				continue
			}
			return inserted, err
		}
		inserted = append(inserted, f)
	}
	return inserted, nil
}

// LoadBufferFills returns staged fills in [start, end] oldest-first.
func (r *Repository) LoadBufferFills(ctx context.Context, venueID uuid.UUID, addr string, start, end time.Time) ([]Fill, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE venue_id = $1 AND wallet_address = $2
		  AND filled_at >= $3 AND filled_at < $4
		ORDER BY filled_at ASC, exchange_tid ASC`,
		venueID, addr, start.UTC(), end.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fill
	for rows.Next() {
		var f Fill
		var side string
		if err := rows.Scan(&f.Market, &f.Tid, &f.FilledAt, &side,
			&f.Quantity, &f.Price, &f.ClosedPnL, &f.Fee); err != nil {
			return nil, err
		}
		f.Buy = side == "BUY"
		out = append(out, f)
	}
	return out, rows.Err()
}

// PurgeBuffer deletes staged fills older than cutoff (bounded retention:
// raw fills never persist permanently, spec non-goal). Returns deleted rows.
func (r *Repository) PurgeBuffer(ctx context.Context, venueID uuid.UUID, addr string, cutoff time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM trader_fill_buffer
		WHERE venue_id = $1 AND wallet_address = $2 AND filled_at < $3`,
		venueID, addr, cutoff.UTC())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// UpsertWalletEvent inserts a trader_wallet_event row, ignoring duplicates by
// dedup_key (ON CONFLICT DO NOTHING). price and realizedPnl may be nil.
func (r *Repository) UpsertWalletEvent(ctx context.Context, venueID uuid.UUID, addr, market, eventType string, sizeDelta, price, realizedPnl any, occurredAt time.Time, dedupKey string) error {
	sd, err := toFloat64(sizeDelta)
	if err != nil {
		return err
	}
	if err := r.ensureTraderPartition(ctx, "trader_wallet_event", occurredAt); err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO trader_wallet_event
			(venue_id, wallet_address, coin, event_type, size_delta, price, realized_pnl, occurred_at, dedup_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (dedup_key, occurred_at) DO NOTHING`,
		venueID, addr, market, eventType, sd, toNullableFloat(price), toNullableFloat(realizedPnl), occurredAt.UTC(), dedupKey)
	return err
}

func toFloat64(v any) (float64, error) {
	if v == nil {
		return 0, nil
	}
	switch x := v.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case *float64:
		if x == nil {
			return 0, nil
		}
		return *x, nil
	case *float32:
		if x == nil {
			return 0, nil
		}
		return float64(*x), nil
	case *int:
		if x == nil {
			return 0, nil
		}
		return float64(*x), nil
	case *int64:
		if x == nil {
			return 0, nil
		}
		return float64(*x), nil
	}
	return 0, fmt.Errorf("toFloat64: unsupported type %T", v)
}

func toNullableFloat(v any) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case *float64:
		if x == nil {
			return nil
		}
		return *x
	case *float32:
		if x == nil {
			return nil
		}
		return float64(*x)
	case *int:
		if x == nil {
			return nil
		}
		return float64(*x)
	case *int64:
		if x == nil {
			return nil
		}
		return float64(*x)
	}
	return v
}

// backoffDelay returns the wait before the next attempt after retry failures:
// 5min doubling per retry capped at 6h (spec BE-010: retries respect backoff).
func backoffDelay(retry int) time.Duration {
	d := 5 * time.Minute
	for i := 0; i < retry; i++ {
		d *= 2
		if d >= 6*time.Hour {
			return 6 * time.Hour
		}
	}
	return d
}

// LoadBufferFillsByMarket returns staged fills for one market oldest-first.
func (r *Repository) LoadBufferFillsByMarket(ctx context.Context, venueID uuid.UUID, addr, market string) ([]Fill, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE venue_id = $1 AND wallet_address = $2 AND market = $3
		ORDER BY filled_at ASC, exchange_tid ASC`,
		venueID, addr, market)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fill
	for rows.Next() {
		var f Fill
		var side string
		if err := rows.Scan(&f.Market, &f.Tid, &f.FilledAt, &side,
			&f.Quantity, &f.Price, &f.ClosedPnL, &f.Fee); err != nil {
			return nil, err
		}
		f.Buy = side == "BUY"
		out = append(out, f)
	}
	return out, rows.Err()
}

// WalletEventAggregates returns (net position, max occurred_at, has events).
func (r *Repository) WalletEventAggregates(ctx context.Context, venueID uuid.UUID, addr, market string) (float64, time.Time, bool, error) {
	var net *float64
	var last *time.Time
	var count int
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(size_delta),0), MAX(occurred_at), COUNT(*)
		FROM trader_wallet_event
		WHERE venue_id = $1 AND wallet_address = $2 AND coin = $3`,
		venueID, addr, market).Scan(&net, &last, &count)
	if err != nil {
		return 0, time.Time{}, false, err
	}
	if count == 0 {
		return 0, time.Time{}, false, nil
	}
	n := 0.0
	if net != nil {
		n = *net
	}
	l := time.Time{}
	if last != nil {
		l = *last
	}
	return n, l, true, nil
}

// GetWalletEventState loads state for a market.
func (r *Repository) GetWalletEventState(ctx context.Context, venueID uuid.UUID, addr, market string) (*WalletEventState, error) {
	var s WalletEventState
	var last *time.Time
	var tid *int64
	err := r.pool.QueryRow(ctx, `
		SELECT venue_id, wallet_address, coin, net_position, last_filled_at, last_filled_tid, updated_at
		FROM trader_wallet_event_state
		WHERE venue_id = $1 AND wallet_address = $2 AND coin = $3`,
		venueID, addr, market).Scan(&s.VenueID, &s.WalletAddress, &s.Coin, &s.NetPosition, &last, &tid, &s.UpdatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	s.LastFilledAt = last
	s.LastFilledTID = tid
	return &s, nil
}

// UpdateWalletEventState upserts state.
func (r *Repository) UpdateWalletEventState(ctx context.Context, args ...any) error {
	st := parseWalletEventStateArgs(args)
	if st == nil {
		return nil
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO trader_wallet_event_state
			(venue_id, wallet_address, coin, net_position, last_filled_at, last_filled_tid, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,NOW())
		ON CONFLICT (venue_id, wallet_address, coin) DO UPDATE SET
			net_position = EXCLUDED.net_position,
			last_filled_at = EXCLUDED.last_filled_at,
			last_filled_tid = EXCLUDED.last_filled_tid,
			updated_at = NOW()`,
		st.VenueID, st.WalletAddress, st.Coin, st.NetPosition, st.LastFilledAt, st.LastFilledTID)
	return err
}

// UpsertWalletEventsBatch inserts events ignoring duplicates.
func (r *Repository) UpsertWalletEventsBatch(ctx context.Context, args ...any) error {
	venueID, addr, events := parseUpsertWalletEventsBatchArgs(args)
	// resolve venue/addr from events if not provided
	if venueID == uuid.Nil && len(events) > 0 {
		venueID = events[0].VenueID
	}
	if addr == "" && len(events) > 0 {
		addr = events[0].Addr
	}
	for _, ev := range events {
		if err := r.UpsertWalletEvent(ctx, venueID, addr, ev.Market, ev.EventType,
			ev.SizeDelta, ev.Price, ev.RealizedPnl, ev.OccurredAt, ev.DedupKey); err != nil {
			return err
		}
	}
	return nil
}

// DeleteWalletEventsForMarket deletes events for a market.
func (r *Repository) DeleteWalletEventsForMarket(ctx context.Context, venueID uuid.UUID, addr, market string) error {
	_, err := r.pool.Exec(ctx, `
		DELETE FROM trader_wallet_event
		WHERE venue_id = $1 AND wallet_address = $2 AND coin = $3`,
		venueID, addr, market)
	return err
}
func parseWalletEventStateArgs(args []any) *WalletEventState {
	if len(args) == 0 {
		return nil
	}
	// struct passed directly
	if len(args) == 1 {
		switch v := args[0].(type) {
		case *WalletEventState:
			return v
		case WalletEventState:
			s := v
			return &s
		}
	}
	// last arg may be state
	last := args[len(args)-1]
	switch v := last.(type) {
	case *WalletEventState:
		return v
	case WalletEventState:
		s := v
		return &s
	}
	// try fields: venueID, addr, market, net, lastTime, tid
	if len(args) >= 3 {
		st := &WalletEventState{}
		if id, ok := args[0].(uuid.UUID); ok {
			st.VenueID = id
		}
		if s, ok := args[1].(string); ok {
			st.WalletAddress = s
		}
		if s, ok := args[2].(string); ok {
			st.Coin = s
		}
		if len(args) >= 4 {
			switch v := args[3].(type) {
			case float64:
				st.NetPosition = v
			case float32:
				st.NetPosition = float64(v)
			}
		}
		if len(args) >= 5 {
			switch v := args[4].(type) {
			case *time.Time:
				st.LastFilledAt = v
			case time.Time:
				t := v
				st.LastFilledAt = &t
			}
		}
		if len(args) >= 6 {
			switch v := args[5].(type) {
			case *int64:
				st.LastFilledTID = v
			case int64:
				t := v
				st.LastFilledTID = &t
			case int:
				t := int64(v)
				st.LastFilledTID = &t
			}
		}
		return st
	}
	return nil
}
func parseUpsertWalletEventsBatchArgs(args []any) (uuid.UUID, string, []WalletEventInput) {
	var venueID uuid.UUID
	var addr string
	var events []WalletEventInput
	for _, a := range args {
		switch v := a.(type) {
		case uuid.UUID:
			if venueID == uuid.Nil {
				venueID = v
			}
		case string:
			if addr == "" {
				addr = v
			}
		case []WalletEventInput:
			events = v
		case WalletEventInput:
			events = append(events, v)
		}
	}
	return venueID, addr, events
}
