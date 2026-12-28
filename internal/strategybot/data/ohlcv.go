package data

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

// OHLCV is one kline row.
type OHLCV struct {
	VenueID   uuid.UUID
	Symbol    string
	Timeframe string
	TS        time.Time
	O         float64
	H         float64
	L         float64
	C         float64
	V         float64
}

// Coverage is one (venue, symbol, timeframe) row of stored OHLCV data plus P2
// order-flow/derivatives availability.
type Coverage struct {
	VenueID     uuid.UUID `json:"venue_id"`
	Symbol      string    `json:"symbol"`
	Timeframe   string    `json:"timeframe"`
	Bars        int64     `json:"bars"`
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	OrderFlow   bool      `json:"order_flow"`
	Derivatives bool      `json:"derivatives"`
	Snapshots   int64     `json:"snapshots"`
	Tapes       int64     `json:"tapes"`
}

// Repository is the pgx OHLCV store (upsert, range query, coverage).
type Repository struct {
	pool *pgxpool.Pool
}

// NewRepository creates an OHLCV repository.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// Upsert inserts or updates OHLCV rows keyed by
// (venue_id, symbol, timeframe, ts) and returns the number of rows written.
func (r *Repository) Upsert(ctx context.Context, rows []OHLCV) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	batch := &pgx.Batch{}
	for _, row := range rows {
		batch.Queue(`
			INSERT INTO ohlcv (venue_id, symbol, timeframe, ts, o, h, l, c, v)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (venue_id, symbol, timeframe, ts) DO UPDATE
			SET o = EXCLUDED.o, h = EXCLUDED.h, l = EXCLUDED.l, c = EXCLUDED.c, v = EXCLUDED.v`,
			row.VenueID, row.Symbol, row.Timeframe, row.TS.UTC(),
			row.O, row.H, row.L, row.C, row.V)
	}
	br := r.pool.SendBatch(ctx, batch)
	defer br.Close()
	n := 0
	for range rows {
		if _, err := br.Exec(); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// QueryRange returns candles in [from, to] ordered by ts ascending, capped at
// limit rows when limit > 0.
func (r *Repository) QueryRange(ctx context.Context, venueID uuid.UUID, symbol, timeframe string, from, to time.Time, limit int) ([]abi.Candle, error) {
	query := `
		SELECT ts, o, h, l, c, v
		FROM ohlcv
		WHERE venue_id = $1 AND symbol = $2 AND timeframe = $3
		  AND ts >= $4 AND ts <= $5
		ORDER BY ts ASC`
	args := []any{venueID, symbol, timeframe, from.UTC(), to.UTC()}
	if limit > 0 {
		args = append(args, limit)
		query += " LIMIT $" + strconv.Itoa(len(args))
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []abi.Candle{}
	for rows.Next() {
		var ts time.Time
		var o, h, l, c, v float64
		if err := rows.Scan(&ts, &o, &h, &l, &c, &v); err != nil {
			return nil, err
		}
		out = append(out, abi.Candle{Open: o, High: h, Low: l, Close: c, Volume: v, TS: ts.UTC().UnixMilli()})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Coverage lists every (venue_id, symbol, timeframe) with stored OHLCV rows.
func (r *Repository) Coverage(ctx context.Context, venueID *uuid.UUID) ([]*Coverage, error) {
	query := `
		SELECT oc.venue_id, oc.symbol, oc.timeframe, COUNT(*)::bigint, MIN(oc.ts), MAX(oc.ts),
		       (SELECT COUNT(*) FROM ob_snapshots s
		         WHERE s.venue_id = oc.venue_id AND s.symbol = oc.symbol)::bigint,
		       (SELECT COUNT(*) FROM trade_tape t
		         WHERE t.venue_id = oc.venue_id AND t.symbol = oc.symbol)::bigint,
		       EXISTS (
		           SELECT 1 FROM funding_rates fr
		           JOIN instruments i ON i.id = fr.instrument_id
		           LEFT JOIN venue_instruments vi
		             ON vi.instrument_id = fr.instrument_id AND vi.venue_id = fr.venue_id
		           WHERE fr.venue_id = oc.venue_id
		             AND (i.canonical_symbol = oc.symbol OR vi.venue_symbol = oc.symbol)
		       )
		FROM ohlcv oc`
	args := []any{}
	if venueID != nil {
		query += " WHERE oc.venue_id = $1"
		args = append(args, *venueID)
	}
	query += " GROUP BY oc.venue_id, oc.symbol, oc.timeframe ORDER BY oc.venue_id, oc.symbol, oc.timeframe"
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Coverage{}
	for rows.Next() {
		var c Coverage
		if err := rows.Scan(&c.VenueID, &c.Symbol, &c.Timeframe, &c.Bars, &c.From, &c.To,
			&c.Snapshots, &c.Tapes, &c.Derivatives); err != nil {
			return nil, fmt.Errorf("scan coverage: %w", err)
		}
		c.OrderFlow = c.Snapshots > 0 || c.Tapes > 0
		c.From = c.From.UTC()
		c.To = c.To.UTC()
		out = append(out, &c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
