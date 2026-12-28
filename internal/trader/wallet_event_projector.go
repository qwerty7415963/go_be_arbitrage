package trader

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// WalletEventInput is one row to be upserted into trader_wallet_event.
type WalletEventInput struct {
	VenueID      uuid.UUID
	Addr         string
	Market       string
	EventType    string
	SizeDelta    float64
	Price        float64
	RealizedPnl  float64
	PriceNull    bool
	RealizedNull bool
	OccurredAt   time.Time
	DedupKey     string
}

// ClassifyWalletEvents reads a sequence of fills (ideally ordered by
// (market, filled_at, exchange_tid)) and reconstructs the signed net position
// per market, classifying each fill's effect on that position.
func ClassifyWalletEventsFrom(start map[string]float64, fills []Fill, venueID uuid.UUID, addr string) ([]WalletEventInput, map[string]float64) {
	ordered := append([]Fill(nil), fills...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Market != ordered[j].Market {
			return ordered[i].Market < ordered[j].Market
		}
		if !ordered[i].FilledAt.Equal(ordered[j].FilledAt) {
			return ordered[i].FilledAt.Before(ordered[j].FilledAt)
		}
		return ordered[i].Tid < ordered[j].Tid
	})

	pos := map[string]float64{}
	if start != nil {
		for k, v := range start {
			pos[k] = v
		}
	}
	var out []WalletEventInput
	for _, f := range ordered {
		if f.Quantity == 0 {
			continue
		}
		q := f.Quantity
		if !f.Buy {
			q = -q
		}
		before := pos[f.Market]
		after := before + q

		var eventType string
		switch {
		case before == 0 && after != 0:
			eventType = "position_opened"
		case before != 0 && after == 0:
			eventType = "position_closed"
		case before != 0 && after != 0 && sgn(before) == sgn(after):
			if abs(after) > abs(before) {
				eventType = "position_increased"
			} else if abs(after) < abs(before) {
				eventType = "position_reduced"
			}
		}

		if eventType != "" {
			out = append(out, WalletEventInput{
				VenueID:     venueID,
				Addr:        addr,
				Market:      f.Market,
				EventType:   eventType,
				SizeDelta:   q,
				Price:       f.Price,
				RealizedPnl: f.ClosedPnL,
				OccurredAt:  f.FilledAt.UTC(),
				DedupKey:    fmt.Sprintf("%s|%s|%s|%d|%s", venueID, addr, f.Market, f.Tid, eventType),
			})
		}
		pos[f.Market] = after
	}
	endPos := map[string]float64{}
	for k, v := range pos {
		endPos[k] = v
	}
	return out, endPos
}

func ClassifyWalletEvents(fills []Fill, venueID uuid.UUID, addr string) []WalletEventInput {
	events, _ := ClassifyWalletEventsFrom(nil, fills, venueID, addr)
	return events
}

// Aliases for callers/tests that use a different name.
var (
	ClassifyFills         = ClassifyWalletEvents
	WalletEventsFromFills = ClassifyWalletEvents
)

func loadWalletBufferFills(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string, from, to time.Time) ([]Fill, error) {
	var b strings.Builder
	b.WriteString(`venue_id = $1 AND wallet_address = $2`)
	args := []any{venueID, addr}
	appendTimeBounds(&b, &args, "filled_at", from, to)
	q := `SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE ` + b.String() + `
		ORDER BY market ASC, filled_at ASC, exchange_tid ASC`
	rows, err := repo.pool.Query(ctx, q, args...)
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

// ProjectWalletEvents rebuilds wallet events for a wallet from its buffered fills.
func ProjectWalletEvents(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string) error {
	fills, err := loadWalletBufferFills(ctx, repo, venueID, addr, time.Time{}, time.Time{})
	if err != nil {
		return err
	}
	events := ClassifyWalletEvents(fills, venueID, addr)
	if len(events) == 0 {
		return nil
	}
	return repo.UpsertWalletEventsBatch(ctx, venueID, addr, events)
}

// BackfillWalletEvents is an alias for ProjectWalletEvents (full rebuild from buffer).
func BackfillWalletEvents(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string) error {
	return ProjectWalletEvents(ctx, repo, venueID, addr)
}

// ProjectWalletEventsIncremental projects wallet events for the given new fills
// using persisted per-market state. Each market is processed in one
// transaction (advisory lock + state read/write + event batch). When state is
// missing or a late/out-of-order fill is detected, the market is rebuilt
// atomically (DELETE + classify all buffered fills + batch insert + state).
func ProjectWalletEventsIncremental(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string, newFills []Fill) error {
	if len(newFills) == 0 {
		return nil
	}
	byMarket := map[string][]Fill{}
	for _, f := range newFills {
		byMarket[f.Market] = append(byMarket[f.Market], f)
	}
	markets := make([]string, 0, len(byMarket))
	for market := range byMarket {
		markets = append(markets, market)
	}
	sort.Strings(markets)
	for _, market := range markets {
		if err := projectWalletEventsMarketIncremental(ctx, repo, venueID, addr, market, byMarket[market]); err != nil {
			return err
		}
	}
	return nil
}

func projectWalletEventsMarketIncremental(ctx context.Context, repo *Repository, venueID uuid.UUID, addr, market string, newFills []Fill) error {
	tx, err := repo.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	lockKey := fmt.Sprintf("wallet_event|%s|%s|%s", venueID, addr, market)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return err
	}

	st, err := repo.getWalletEventStateQ(ctx, tx, venueID, addr, market)
	if err != nil {
		return err
	}
	needRebuild := st == nil
	if !needRebuild {
		for _, f := range newFills {
			if st.LastFilledAt != nil && !f.FilledAt.After(*st.LastFilledAt) {
				needRebuild = true
				break
			}
		}
	}

	if needRebuild {
		buffered, err := repo.loadBufferFillsByMarketQ(ctx, tx, venueID, addr, market, time.Time{}, time.Time{})
		if err != nil {
			return err
		}
		allFills := mergeTraderEventFills(buffered, newFills)
		events, endPos := ClassifyWalletEventsFrom(nil, allFills, venueID, addr)
		if err := repo.ensureWalletEventPartitions(ctx, tx, events); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM trader_wallet_event
			WHERE venue_id = $1 AND wallet_address = $2 AND coin = $3`,
			venueID, addr, market); err != nil {
			return err
		}
		if err := repo.upsertWalletEventsInTx(ctx, tx, venueID, addr, events); err != nil {
			return err
		}
		lastTime, tid := maxFillCursor(allFills)
		var lastPtr *time.Time
		if !lastTime.IsZero() {
			t := lastTime.UTC()
			lastPtr = &t
		}
		newSt := &WalletEventState{
			VenueID: venueID, WalletAddress: addr, Coin: market,
			NetPosition: endPos[market], LastFilledAt: lastPtr, LastFilledTID: tid,
		}
		if err := repo.updateWalletEventStateQ(ctx, tx, newSt); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}

	start := map[string]float64{market: st.NetPosition}
	events, endPos := ClassifyWalletEventsFrom(start, newFills, venueID, addr)
	if err := repo.ensureWalletEventPartitions(ctx, tx, events); err != nil {
		return err
	}
	if err := repo.upsertWalletEventsInTx(ctx, tx, venueID, addr, events); err != nil {
		return err
	}
	newLast := st.LastFilledAt
	for _, f := range newFills {
		t := f.FilledAt.UTC()
		if newLast == nil || t.After(*newLast) {
			tt := t
			newLast = &tt
		}
	}
	_, tid := maxFillCursor(newFills)
	newSt := &WalletEventState{
		VenueID: venueID, WalletAddress: addr, Coin: market,
		NetPosition: endPos[market], LastFilledAt: newLast, LastFilledTID: tid,
	}
	if err := repo.updateWalletEventStateQ(ctx, tx, newSt); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func mergeTraderEventFills(base, extra []Fill) []Fill {
	out := make([]Fill, 0, len(base)+len(extra))
	seen := make(map[bufferFillKey]struct{}, len(base)+len(extra))
	add := func(f Fill) {
		k := makeBufferFillKey(f)
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, f)
	}
	for _, f := range base {
		add(f)
	}
	for _, f := range extra {
		add(f)
	}
	return out
}

func (r *Repository) upsertWalletEventsInTx(ctx context.Context, tx pgx.Tx, venueID uuid.UUID, addr string, events []WalletEventInput) error {
	for start := 0; start < len(events); start += batchChunkSize {
		end := start + batchChunkSize
		if end > len(events) {
			end = len(events)
		}
		if err := r.upsertWalletEventsChunk(ctx, tx, venueID, addr, events[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) getWalletEventStateQ(ctx context.Context, q sqlQueryer, venueID uuid.UUID, addr, market string) (*WalletEventState, error) {
	var s WalletEventState
	var last *time.Time
	var tid *int64
	err := q.QueryRow(ctx, `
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

func (r *Repository) updateWalletEventStateQ(ctx context.Context, q sqlQueryer, st *WalletEventState) error {
	if st == nil {
		return nil
	}
	_, err := q.Exec(ctx, `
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

func (r *Repository) loadBufferFillsByMarketQ(ctx context.Context, q sqlQueryer, venueID uuid.UUID, addr, market string, from, to time.Time) ([]Fill, error) {
	var b strings.Builder
	b.WriteString(`venue_id = $1 AND wallet_address = $2 AND market = $3`)
	args := []any{venueID, addr, market}
	appendTimeBounds(&b, &args, "filled_at", from, to)
	qq := `SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE ` + b.String() + `
		ORDER BY filled_at ASC, exchange_tid ASC`
	rows, err := q.Query(ctx, qq, args...)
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
