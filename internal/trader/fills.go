package trader

import (
	"context"
	"crypto/md5"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Fill is one normalized venue fill (venue-agnostic). Buy adds to the signed
// position, sell subtracts; closedPnl is the venue-reported realized PnL of
// this fill (funding excluded upstream Ã¢â‚¬â€ tracked separately, never decides
// win/loss per spec Ã‚Â§10). Raw payloads are never stored.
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

const batchChunkSize = 500

// sqlQueryer is satisfied by both *pgxpool.Pool and pgx.Tx.
type sqlQueryer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type bufferFillKey struct {
	market string
	tid    int64
	at     time.Time
}

func makeBufferFillKey(f Fill) bufferFillKey {
	return bufferFillKey{market: f.Market, tid: f.Tid, at: f.FilledAt.UTC().Truncate(time.Microsecond)}
}

// UpsertBufferFills stages fills idempotently; returns only newly inserted fills.
func (r *Repository) UpsertBufferFills(ctx context.Context, venueID uuid.UUID, addr string, fills []Fill) ([]Fill, error) {
	if len(fills) == 0 {
		return nil, nil
	}
	// A historical backfill can target months that retention already pruned;
	// ensure each distinct month exists before inserting (cached in-process).
	seen := make(map[string]struct{})
	for _, f := range fills {
		key := weekKey(f.FilledAt)
		if _, ok := seen[key]; ok {
			continue
		}
		if err := r.ensureTraderWeeklyPartition(ctx, "trader_fill_buffer", f.FilledAt); err != nil {
			return nil, err
		}
		seen[key] = struct{}{}
	}

	var inserted []Fill
	for start := 0; start < len(fills); start += batchChunkSize {
		end := start + batchChunkSize
		if end > len(fills) {
			end = len(fills)
		}
		chunk := fills[start:end]
		var chunkInserted []Fill
		err := retryDeadlock(ctx, 3, func() error {
			var e error
			chunkInserted, e = r.upsertBufferFillsChunk(ctx, venueID, addr, chunk)
			return e
		})
		if err != nil {
			return inserted, err
		}
		inserted = append(inserted, chunkInserted...)
	}
	return inserted, nil
}

func (r *Repository) upsertBufferFillsChunk(ctx context.Context, venueID uuid.UUID, addr string, chunk []Fill) ([]Fill, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	n := len(chunk)
	markets := make([]string, n)
	tids := make([]int64, n)
	filledAt := make([]time.Time, n)
	buys := make([]bool, n)
	quantities := make([]float64, n)
	prices := make([]float64, n)
	closedPnLs := make([]float64, n)
	fees := make([]float64, n)
	for i, f := range chunk {
		markets[i] = f.Market
		tids[i] = f.Tid
		filledAt[i] = f.FilledAt.UTC().Truncate(time.Microsecond)
		buys[i] = f.Buy
		quantities[i] = f.Quantity
		prices[i] = f.Price
		closedPnLs[i] = f.ClosedPnL
		fees[i] = f.Fee
	}

	rows, err := tx.Query(ctx, `
		INSERT INTO trader_fill_buffer
			(venue_id, wallet_address, market, exchange_tid, filled_at, side,
			 quantity, price, closed_pnl, fee)
		SELECT $1, $2, t.market, t.exchange_tid, t.filled_at,
		       CASE WHEN t.buy THEN 'BUY' ELSE 'SELL' END,
		       t.quantity::numeric, t.price::numeric, t.closed_pnl::numeric, t.fee::numeric
		FROM UNNEST($3::text[], $4::bigint[], $5::timestamptz[], $6::bool[],
		            $7::float8[], $8::float8[], $9::float8[], $10::float8[])
			AS t(market, exchange_tid, filled_at, buy, quantity, price, closed_pnl, fee)
		ON CONFLICT (venue_id, wallet_address, market, exchange_tid, filled_at) DO NOTHING
		RETURNING market, exchange_tid, filled_at`,
		venueID, addr, markets, tids, filledAt, buys,
		quantities, prices, closedPnLs, fees)
	if err != nil {
		return nil, err
	}
	returned := make(map[bufferFillKey]struct{}, n)
	for rows.Next() {
		var k bufferFillKey
		var at time.Time
		if err := rows.Scan(&k.market, &k.tid, &at); err != nil {
			rows.Close()
			return nil, err
		}
		k.at = at.UTC().Truncate(time.Microsecond)
		returned[k] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	var out []Fill
	used := make(map[bufferFillKey]struct{}, len(returned))
	for _, f := range chunk {
		k := makeBufferFillKey(f)
		if _, ok := returned[k]; !ok {
			continue
		}
		if _, ok := used[k]; ok {
			continue
		}
		used[k] = struct{}{}
		out = append(out, f)
	}
	return out, nil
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

// UpsertWalletEvent inserts a single trader_wallet_event row, ignoring
// duplicates by (dedup_key, occurred_at). price and realizedPnl may be nil.
func (r *Repository) UpsertWalletEvent(ctx context.Context, venueID uuid.UUID, addr, market, eventType string, sizeDelta, price, realizedPnl any, occurredAt time.Time, dedupKey string) error {
	sd, err := toFloat64(sizeDelta)
	if err != nil {
		return err
	}
	ev := WalletEventInput{
		VenueID: venueID, Addr: addr, Market: market, EventType: eventType,
		SizeDelta: sd, OccurredAt: occurredAt, DedupKey: dedupKey,
	}
	p, err := toOptionalFloatPtr(price)
	if err != nil {
		return err
	}
	if p == nil {
		ev.PriceNull = true
	} else {
		ev.Price = *p
	}
	rp, err := toOptionalFloatPtr(realizedPnl)
	if err != nil {
		return err
	}
	if rp == nil {
		ev.RealizedNull = true
	} else {
		ev.RealizedPnl = *rp
	}
	return r.UpsertWalletEventsBatch(ctx, venueID, addr, []WalletEventInput{ev})
}

func toOptionalFloatPtr(v any) (*float64, error) {
	if v == nil {
		return nil, nil
	}
	switch x := v.(type) {
	case *float64:
		if x == nil {
			return nil, nil
		}
		return x, nil
	case *float32:
		if x == nil {
			return nil, nil
		}
		f := float64(*x)
		return &f, nil
	case *int:
		if x == nil {
			return nil, nil
		}
		f := float64(*x)
		return &f, nil
	case *int64:
		if x == nil {
			return nil, nil
		}
		f := float64(*x)
		return &f, nil
	}
	f, err := toFloat64(v)
	if err != nil {
		return nil, err
	}
	return &f, nil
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
func (r *Repository) LoadBufferFillsByMarket(ctx context.Context, venueID uuid.UUID, addr, market string, from, to time.Time) ([]Fill, error) {
	var b strings.Builder
	b.WriteString(`venue_id = $1 AND wallet_address = $2 AND market = $3`)
	args := []any{venueID, addr, market}
	appendTimeBounds(&b, &args, "filled_at", from, to)
	q := `SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE ` + b.String() + `
		ORDER BY filled_at ASC, exchange_tid ASC`
	rows, err := r.pool.Query(ctx, q, args...)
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
// Full history is intentional here: no partition pruning on occurred_at.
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
			updated_at = NOW()
		WHERE trader_wallet_event_state.net_position IS DISTINCT FROM EXCLUDED.net_position
		   OR trader_wallet_event_state.last_filled_at IS DISTINCT FROM EXCLUDED.last_filled_at
		   OR trader_wallet_event_state.last_filled_tid IS DISTINCT FROM EXCLUDED.last_filled_tid`,
		st.VenueID, st.WalletAddress, st.Coin, st.NetPosition, st.LastFilledAt, st.LastFilledTID)
	return err
}

// UpsertWalletEventsBatch inserts events in chunks (max 500) with one
// multi-row UNNEST statement per chunk transaction, ignoring duplicates.
func (r *Repository) UpsertWalletEventsBatch(ctx context.Context, args ...any) error {
	venueID, addr, events := parseUpsertWalletEventsBatchArgs(args)
	// resolve venue/addr from events if not provided
	if venueID == uuid.Nil && len(events) > 0 {
		venueID = events[0].VenueID
	}
	if addr == "" && len(events) > 0 {
		addr = events[0].Addr
	}
	if len(events) == 0 {
		return nil
	}
	if err := r.ensureWalletEventPartitions(ctx, r.pool, events); err != nil {
		return err
	}
	for start := 0; start < len(events); start += batchChunkSize {
		end := start + batchChunkSize
		if end > len(events) {
			end = len(events)
		}
		if err := r.upsertWalletEventsChunkTx(ctx, venueID, addr, events[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) ensureWalletEventPartitions(ctx context.Context, q sqlQueryer, events []WalletEventInput) error {
	seen := make(map[string]struct{})
	for _, ev := range events {
		key := ev.OccurredAt.UTC().Format("200601")
		if _, ok := seen[key]; ok {
			continue
		}
		if err := r.ensureTraderPartitionWith(ctx, q, "trader_wallet_event", ev.OccurredAt); err != nil {
			return err
		}
		seen[key] = struct{}{}
	}
	return nil
}

func (r *Repository) upsertWalletEventsChunkTx(ctx context.Context, venueID uuid.UUID, addr string, events []WalletEventInput) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := r.upsertWalletEventsChunk(ctx, tx, venueID, addr, events); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// dedupWalletEventBatch drops later duplicates within one batch, keyed by
// md5(dedup_key) + occurred_at (UTC, microsecond) to mirror the DB conflict
// target. Keeps the first occurrence and input order; never mutates input.
func dedupWalletEventBatch(events []WalletEventInput) []WalletEventInput {
	if len(events) == 0 {
		return nil
	}
	type dedupKey struct {
		hash [16]byte
		at   int64
	}
	seen := make(map[dedupKey]struct{}, len(events))
	out := make([]WalletEventInput, 0, len(events))
	for _, ev := range events {
		k := dedupKey{
			hash: md5.Sum([]byte(ev.DedupKey)),
			at:   ev.OccurredAt.UTC().Truncate(time.Microsecond).UnixNano(),
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ev)
	}
	return out
}

func (r *Repository) upsertWalletEventsChunk(ctx context.Context, q sqlQueryer, venueID uuid.UUID, addr string, events []WalletEventInput) error {
	events = dedupWalletEventBatch(events)
	if len(events) == 0 {
		return nil
	}
	n := len(events)
	markets := make([]string, n)
	eventTypes := make([]string, n)
	sizeDeltas := make([]float64, n)
	prices := make([]*float64, n)
	realized := make([]*float64, n)
	occurredAt := make([]time.Time, n)
	dedupKeys := make([]string, n)
	for i, ev := range events {
		markets[i] = ev.Market
		eventTypes[i] = ev.EventType
		sizeDeltas[i] = ev.SizeDelta
		if !ev.PriceNull {
			v := ev.Price
			prices[i] = &v
		}
		if !ev.RealizedNull {
			v := ev.RealizedPnl
			realized[i] = &v
		}
		occurredAt[i] = ev.OccurredAt.UTC().Truncate(time.Microsecond)
		dedupKeys[i] = ev.DedupKey
	}
	_, err := q.Exec(ctx, `
		INSERT INTO trader_wallet_event
			(venue_id, wallet_address, coin, event_type, size_delta, price, realized_pnl, occurred_at, dedup_key)
		SELECT $1, $2, t.coin, t.event_type, t.size_delta::numeric,
		       t.price::numeric, t.realized_pnl::numeric, t.occurred_at, t.dedup_key
		FROM UNNEST($3::text[], $4::text[], $5::float8[], $6::float8[], $7::float8[],
		            $8::timestamptz[], $9::text[])
			AS t(coin, event_type, size_delta, price, realized_pnl, occurred_at, dedup_key)
		ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING`,
		venueID, addr, markets, eventTypes, sizeDeltas, prices, realized, occurredAt, dedupKeys)
	return err
}

// DeleteWalletEventsForMarket deletes events for a market.
func (r *Repository) DeleteWalletEventsForMarket(ctx context.Context, venueID uuid.UUID, addr, market string, from, to time.Time) error {
	var b strings.Builder
	b.WriteString(`venue_id = $1 AND wallet_address = $2 AND coin = $3`)
	args := []any{venueID, addr, market}
	appendTimeBounds(&b, &args, "occurred_at", from, to)
	q := `DELETE FROM trader_wallet_event WHERE ` + b.String()
	_, err := r.pool.Exec(ctx, q, args...)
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
