package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/qwerty7415963/go_be_arbitrage/internal/orderbook"
)

// Order-flow recorder defaults (contract v1.2 §5: top-N, 5–10s interval).
const (
	DefaultSnapshotDepth    = 10
	DefaultSnapshotInterval = 5 * time.Second
	MinSnapshotInterval     = 5 * time.Second
	MaxSnapshotInterval     = 10 * time.Second
)

// BookLevel is one snapshot price level. The JSON form matches ob_snapshots.levels.
type BookLevel struct {
	Price float64 `json:"price"`
	Qty   float64 `json:"qty"`
}

// BookSnapshotRecord is one ob_snapshots row.
type BookSnapshotRecord struct {
	VenueID uuid.UUID
	Symbol  string
	TS      time.Time
	Bids    []BookLevel
	Asks    []BookLevel
}

// TapeTrade is one trade_tape row.
type TapeTrade struct {
	VenueID   uuid.UUID
	Symbol    string
	TS        time.Time
	Price     float64
	Qty       float64
	Side      string
	Aggressor bool
}

type bookLevelsJSON struct {
	Bids []BookLevel `json:"bids"`
	Asks []BookLevel `json:"asks"`
}

// OrderFlowStore is the persistence seam for the order-flow recorder and
// retention helpers (Repository is the PostgreSQL implementation;
// MemoryOrderFlow is an in-memory implementation for tests/replay).
type OrderFlowStore interface {
	UpsertBookSnapshot(ctx context.Context, snap *BookSnapshotRecord) error
	LatestBookAt(ctx context.Context, venueID uuid.UUID, symbol string, at time.Time) (*BookSnapshotRecord, error)
	UpsertTape(ctx context.Context, rows []TapeTrade) (int, error)
	ListTapeRange(ctx context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]TapeTrade, error)
	DeleteOldOrderFlow(ctx context.Context, cutoff time.Time) (snapshots int64, tapes int64, err error)
}

// UpsertBookSnapshot inserts/updates one ob_snapshots row.
func (r *Repository) UpsertBookSnapshot(ctx context.Context, snap *BookSnapshotRecord) error {
	payload := bookLevelsJSON{Bids: snap.Bids, Asks: snap.Asks}
	if payload.Bids == nil {
		payload.Bids = []BookLevel{}
	}
	if payload.Asks == nil {
		payload.Asks = []BookLevel{}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO ob_snapshots (venue_id, symbol, ts, levels)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (venue_id, symbol, ts) DO UPDATE SET levels = EXCLUDED.levels`,
		snap.VenueID, snap.Symbol, snap.TS.UTC(), raw)
	return err
}

// LatestBookAt returns the latest snapshot with ts <= at, or (nil, nil).
func (r *Repository) LatestBookAt(ctx context.Context, venueID uuid.UUID, symbol string, at time.Time) (*BookSnapshotRecord, error) {
	var ts time.Time
	var raw []byte
	err := r.pool.QueryRow(ctx, `
		SELECT ts, levels FROM ob_snapshots
		WHERE venue_id = $1 AND symbol = $2 AND ts <= $3
		ORDER BY ts DESC
		LIMIT 1`, venueID, symbol, at.UTC()).Scan(&ts, &raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var levels bookLevelsJSON
	if err := json.Unmarshal(raw, &levels); err != nil {
		return nil, fmt.Errorf("decode ob_snapshots levels: %w", err)
	}
	return &BookSnapshotRecord{
		VenueID: venueID, Symbol: symbol, TS: ts.UTC(),
		Bids: levels.Bids, Asks: levels.Asks,
	}, nil
}

// ListBookSnapshotsRange returns snapshots with from <= ts <= to ordered by ts asc.
func (r *Repository) ListBookSnapshotsRange(ctx context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]*BookSnapshotRecord, error) {
	query := `
		SELECT ts, levels FROM ob_snapshots
		WHERE venue_id = $1 AND symbol = $2 AND ts >= $3 AND ts <= $4
		ORDER BY ts ASC`
	args := []any{venueID, symbol, from.UTC(), to.UTC()}
	if limit > 0 {
		args = append(args, limit)
		query += " LIMIT $" + strconv.Itoa(len(args))
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*BookSnapshotRecord{}
	for rows.Next() {
		var ts time.Time
		var raw []byte
		if err := rows.Scan(&ts, &raw); err != nil {
			return nil, err
		}
		var levels bookLevelsJSON
		if err := json.Unmarshal(raw, &levels); err != nil {
			return nil, fmt.Errorf("decode ob_snapshots levels: %w", err)
		}
		out = append(out, &BookSnapshotRecord{
			VenueID: venueID, Symbol: symbol, TS: ts.UTC(),
			Bids: levels.Bids, Asks: levels.Asks,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// UpsertTape inserts/updates trade_tape rows keyed by (venue_id, symbol, ts).
func (r *Repository) UpsertTape(ctx context.Context, rows []TapeTrade) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	batch := &pgx.Batch{}
	for _, row := range rows {
		batch.Queue(`
			INSERT INTO trade_tape (venue_id, symbol, ts, price, qty, side, aggressor)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (venue_id, symbol, ts) DO UPDATE
			SET price = EXCLUDED.price, qty = EXCLUDED.qty, side = EXCLUDED.side, aggressor = EXCLUDED.aggressor`,
			row.VenueID, row.Symbol, row.TS.UTC(), row.Price, row.Qty, row.Side, row.Aggressor)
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

// ListTapeRange returns tape trades with from <= ts <= to ordered by ts asc.
func (r *Repository) ListTapeRange(ctx context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]TapeTrade, error) {
	query := `
		SELECT ts, price, qty, side, aggressor
		FROM trade_tape
		WHERE venue_id = $1 AND symbol = $2 AND ts >= $3 AND ts <= $4
		ORDER BY ts ASC`
	args := []any{venueID, symbol, from.UTC(), to.UTC()}
	if limit > 0 {
		args = append(args, limit)
		query += " LIMIT $" + strconv.Itoa(len(args))
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TapeTrade{}
	for rows.Next() {
		var tr TapeTrade
		if err := rows.Scan(&tr.TS, &tr.Price, &tr.Qty, &tr.Side, &tr.Aggressor); err != nil {
			return nil, err
		}
		tr.VenueID = venueID
		tr.Symbol = symbol
		tr.TS = tr.TS.UTC()
		out = append(out, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteOldOrderFlow removes snapshots and tape rows older than cutoff.
func (r *Repository) DeleteOldOrderFlow(ctx context.Context, cutoff time.Time) (int64, int64, error) {
	snapTag, err := r.pool.Exec(ctx, `DELETE FROM ob_snapshots WHERE ts < $1`, cutoff.UTC())
	if err != nil {
		return 0, 0, err
	}
	tapeTag, err := r.pool.Exec(ctx, `DELETE FROM trade_tape WHERE ts < $1`, cutoff.UTC())
	if err != nil {
		return snapTag.RowsAffected(), 0, err
	}
	return snapTag.RowsAffected(), tapeTag.RowsAffected(), nil
}

// MemoryOrderFlow is an in-memory OrderFlowStore for tests and offline replay.
type MemoryOrderFlow struct {
	mu        sync.Mutex
	snapshots map[uuid.UUID]map[string][]*BookSnapshotRecord
	tape      map[uuid.UUID]map[string][]TapeTrade
}

// NewMemoryOrderFlow creates an empty in-memory order-flow store.
func NewMemoryOrderFlow() *MemoryOrderFlow {
	return &MemoryOrderFlow{
		snapshots: map[uuid.UUID]map[string][]*BookSnapshotRecord{},
		tape:      map[uuid.UUID]map[string][]TapeTrade{},
	}
}

func copyLevels(in []BookLevel) []BookLevel {
	out := make([]BookLevel, len(in))
	copy(out, in)
	return out
}

// UpsertBookSnapshot implements OrderFlowStore.
func (m *MemoryOrderFlow) UpsertBookSnapshot(_ context.Context, snap *BookSnapshotRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	bySym := m.snapshots[snap.VenueID]
	if bySym == nil {
		bySym = map[string][]*BookSnapshotRecord{}
		m.snapshots[snap.VenueID] = bySym
	}
	cp := &BookSnapshotRecord{
		VenueID: snap.VenueID, Symbol: snap.Symbol, TS: snap.TS.UTC(),
		Bids: copyLevels(snap.Bids), Asks: copyLevels(snap.Asks),
	}
	list := bySym[snap.Symbol]
	for i, existing := range list {
		if existing.TS.Equal(cp.TS) {
			list[i] = cp
			bySym[snap.Symbol] = list
			return nil
		}
		if existing.TS.After(cp.TS) {
			list = append(list, nil)
			copy(list[i+1:], list[i:])
			list[i] = cp
			bySym[snap.Symbol] = list
			return nil
		}
	}
	bySym[snap.Symbol] = append(list, cp)
	return nil
}

// LatestBookAt implements OrderFlowStore.
func (m *MemoryOrderFlow) LatestBookAt(_ context.Context, venueID uuid.UUID, symbol string, at time.Time) (*BookSnapshotRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.snapshots[venueID][symbol]
	var latest *BookSnapshotRecord
	for _, s := range list {
		if !s.TS.After(at) {
			latest = s
		}
	}
	if latest == nil {
		return nil, nil
	}
	return &BookSnapshotRecord{
		VenueID: latest.VenueID, Symbol: latest.Symbol, TS: latest.TS,
		Bids: copyLevels(latest.Bids), Asks: copyLevels(latest.Asks),
	}, nil
}

// UpsertTape implements OrderFlowStore.
func (m *MemoryOrderFlow) UpsertTape(_ context.Context, rows []TapeTrade) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, row := range rows {
		bySym := m.tape[row.VenueID]
		if bySym == nil {
			bySym = map[string][]TapeTrade{}
			m.tape[row.VenueID] = bySym
		}
		row.TS = row.TS.UTC()
		list := bySym[row.Symbol]
		replaced := false
		for i := range list {
			if list[i].TS.Equal(row.TS) {
				list[i] = row
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, row)
		}
		sortTape(list)
		bySym[row.Symbol] = list
	}
	return len(rows), nil
}

func sortTape(list []TapeTrade) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].TS.Before(list[j-1].TS); j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

// ListTapeRange implements OrderFlowStore.
func (m *MemoryOrderFlow) ListTapeRange(_ context.Context, venueID uuid.UUID, symbol string, from, to time.Time, limit int) ([]TapeTrade, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []TapeTrade{}
	for _, tr := range m.tape[venueID][symbol] {
		if tr.TS.Before(from) || tr.TS.After(to) {
			continue
		}
		out = append(out, tr)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// DeleteOldOrderFlow implements OrderFlowStore.
func (m *MemoryOrderFlow) DeleteOldOrderFlow(_ context.Context, cutoff time.Time) (int64, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var snaps, tapes int64
	for v, bySym := range m.snapshots {
		for sym, list := range bySym {
			kept := list[:0]
			for _, s := range list {
				if s.TS.Before(cutoff) {
					snaps++
					continue
				}
				kept = append(kept, s)
			}
			bySym[sym] = kept
		}
		m.snapshots[v] = bySym
	}
	for v, bySym := range m.tape {
		for sym, list := range bySym {
			kept := list[:0]
			for _, tr := range list {
				if tr.TS.Before(cutoff) {
					tapes++
					continue
				}
				kept = append(kept, tr)
			}
			bySym[sym] = kept
		}
		m.tape[v] = bySym
	}
	return snaps, tapes, nil
}

// SnapshotFromOrderBook converts an internal/orderbook.OrderBook snapshot into
// recorder level slices truncated to depth (reuses the existing orderbook
// model's string price/quantity representation).
func SnapshotFromOrderBook(book *orderbook.OrderBook, depth int) (bids, asks []BookLevel, err error) {
	if book == nil {
		return nil, nil, errors.New("data: nil order book")
	}
	if depth <= 0 {
		depth = DefaultSnapshotDepth
	}
	convert := func(levels []orderbook.PriceLevel) ([]BookLevel, error) {
		out := make([]BookLevel, 0, depth)
		for i := 0; i < len(levels) && len(out) < depth; i++ {
			price, perr := strconv.ParseFloat(strings.TrimSpace(levels[i].Price), 64)
			if perr != nil {
				return nil, fmt.Errorf("data: invalid book price %q: %w", levels[i].Price, perr)
			}
			qty, qerr := strconv.ParseFloat(strings.TrimSpace(levels[i].Quantity), 64)
			if qerr != nil {
				return nil, fmt.Errorf("data: invalid book quantity %q: %w", levels[i].Quantity, qerr)
			}
			if price <= 0 || qty < 0 || math.IsNaN(price) || math.IsNaN(qty) {
				return nil, fmt.Errorf("data: invalid book level price=%v qty=%v", price, qty)
			}
			out = append(out, BookLevel{Price: price, Qty: qty})
		}
		return out, nil
	}
	if bids, err = convert(book.Bids); err != nil {
		return nil, nil, err
	}
	if asks, err = convert(book.Asks); err != nil {
		return nil, nil, err
	}
	return bids, asks, nil
}

// RecorderConfig configures an OrderFlowRecorder.
type RecorderConfig struct {
	VenueID  uuid.UUID
	Symbol   string
	Depth    int           // top-N levels per side; 0 -> DefaultSnapshotDepth
	Interval time.Duration // snapshot throttle; 0 -> DefaultSnapshotInterval; must be 5s..10s
	Now      func() time.Time
	Store    OrderFlowStore
}

// OrderFlowRecorder records top-N ob_snapshots (throttled to a 5–10s interval)
// and trade_tape rows into an OrderFlowStore (contract v1.2 §5).
type OrderFlowRecorder struct {
	cfg          RecorderConfig
	lastSnapshot time.Time
	hasSnapshot  bool
}

// NewOrderFlowRecorder validates cfg and creates a recorder.
func NewOrderFlowRecorder(cfg RecorderConfig) (*OrderFlowRecorder, error) {
	if cfg.Store == nil {
		return nil, errors.New("data: recorder store is required")
	}
	if strings.TrimSpace(cfg.Symbol) == "" {
		return nil, errors.New("data: recorder symbol is required")
	}
	if cfg.Depth == 0 {
		cfg.Depth = DefaultSnapshotDepth
	}
	if cfg.Depth < 0 {
		return nil, errors.New("data: recorder depth must be > 0")
	}
	if cfg.Interval == 0 {
		cfg.Interval = DefaultSnapshotInterval
	}
	if cfg.Interval < MinSnapshotInterval || cfg.Interval > MaxSnapshotInterval {
		return nil, fmt.Errorf("data: recorder interval %s outside [%s, %s]", cfg.Interval, MinSnapshotInterval, MaxSnapshotInterval)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &OrderFlowRecorder{cfg: cfg}, nil
}

// RecordSnapshot stores a top-N snapshot unless the interval since the last
// stored snapshot is below cfg.Interval. Returns true when stored.
func (r *OrderFlowRecorder) RecordSnapshot(ctx context.Context, ts time.Time, bids, asks []BookLevel) (bool, error) {
	if ts.IsZero() {
		ts = r.cfg.Now()
	}
	ts = ts.UTC()
	if r.hasSnapshot && ts.Sub(r.lastSnapshot) < r.cfg.Interval {
		return false, nil
	}
	snap := &BookSnapshotRecord{
		VenueID: r.cfg.VenueID,
		Symbol:  r.cfg.Symbol,
		TS:      ts,
		Bids:    truncateLevels(bids, r.cfg.Depth),
		Asks:    truncateLevels(asks, r.cfg.Depth),
	}
	if err := r.cfg.Store.UpsertBookSnapshot(ctx, snap); err != nil {
		return false, err
	}
	r.lastSnapshot = ts
	r.hasSnapshot = true
	return true, nil
}

// RecordSnapshotFromBook converts an internal/orderbook book and records it.
func (r *OrderFlowRecorder) RecordSnapshotFromBook(ctx context.Context, book *orderbook.OrderBook) (bool, error) {
	ts := r.cfg.Now()
	if book != nil && !book.LastUpdate.IsZero() {
		ts = book.LastUpdate
	}
	bids, asks, err := SnapshotFromOrderBook(book, r.cfg.Depth)
	if err != nil {
		return false, err
	}
	return r.RecordSnapshot(ctx, ts, bids, asks)
}

func truncateLevels(levels []BookLevel, depth int) []BookLevel {
	if len(levels) > depth {
		levels = levels[:depth]
	}
	out := make([]BookLevel, len(levels))
	copy(out, levels)
	return out
}

// RecordTrades validates/normalizes trades and upserts them into trade_tape.
func (r *OrderFlowRecorder) RecordTrades(ctx context.Context, trades []TapeTrade) (int, error) {
	if len(trades) == 0 {
		return 0, nil
	}
	rows := make([]TapeTrade, len(trades))
	for i, tr := range trades {
		if tr.VenueID == uuid.Nil {
			tr.VenueID = r.cfg.VenueID
		}
		if tr.Symbol == "" {
			tr.Symbol = r.cfg.Symbol
		}
		if tr.VenueID == uuid.Nil || tr.Symbol == "" {
			return 0, fmt.Errorf("data: trade %d missing venue/symbol", i)
		}
		rows[i] = tr
	}
	return normalizeAndStoreTrades(ctx, r.cfg.Store, rows)
}

// RunRetention deletes order-flow rows older than now-maxAge.
func RunRetention(ctx context.Context, store OrderFlowStore, now time.Time, maxAge time.Duration) (snapshots int64, tapes int64, err error) {
	if store == nil {
		return 0, 0, errors.New("data: retention store is required")
	}
	if maxAge <= 0 {
		return 0, 0, errors.New("data: retention maxAge must be positive")
	}
	return store.DeleteOldOrderFlow(ctx, now.UTC().Add(-maxAge))
}

// LatestFundingAt returns the latest funding_rates row with observed_at <= at
// for (venueID, instrumentID), or (nil, nil) when none exists.
func (r *Repository) LatestFundingAt(ctx context.Context, venueID, instrumentID uuid.UUID, at time.Time) (*FundingSnapshot, error) {
	var observed time.Time
	var rateRaw string
	var oiRaw, markRaw *string
	err := r.pool.QueryRow(ctx, `
		SELECT observed_at, funding_rate, open_interest, mark_price
		FROM funding_rates
		WHERE venue_id = $1 AND instrument_id = $2 AND observed_at <= $3
		ORDER BY observed_at DESC
		LIMIT 1`, venueID, instrumentID, at.UTC()).Scan(&observed, &rateRaw, &oiRaw, &markRaw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	snap := &FundingSnapshot{ObservedAt: observed.UTC()}
	if v, perr := strconv.ParseFloat(strings.TrimSpace(rateRaw), 64); perr == nil {
		snap.FundingRate = v
	}
	if oiRaw != nil {
		if v, perr := strconv.ParseFloat(strings.TrimSpace(*oiRaw), 64); perr == nil {
			snap.OpenInterest = v
		}
	}
	if markRaw != nil {
		if v, perr := strconv.ParseFloat(strings.TrimSpace(*markRaw), 64); perr == nil {
			snap.MarkPrice = v
		}
	}
	return snap, nil
}

// FundingSnapshot is the latest derivatives observation for an instrument.
type FundingSnapshot struct {
	ObservedAt   time.Time
	FundingRate  float64
	OpenInterest float64
	MarkPrice    float64
}
