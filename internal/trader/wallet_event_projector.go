package trader

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
)

// WalletEventInput is one row to be upserted into trader_wallet_event.
type WalletEventInput struct {
	VenueID     uuid.UUID
	Addr        string
	Market      string
	EventType   string
	SizeDelta   float64
	Price       float64
	RealizedPnl float64
	OccurredAt  time.Time
	DedupKey    string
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

func loadWalletBufferFills(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string) ([]Fill, error) {
	rows, err := repo.pool.Query(ctx, `
		SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE venue_id = $1 AND wallet_address = $2
		ORDER BY market ASC, filled_at ASC, exchange_tid ASC`,
		venueID, addr)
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
	fills, err := loadWalletBufferFills(ctx, repo, venueID, addr)
	if err != nil {
		return err
	}
	for _, ev := range ClassifyWalletEvents(fills, venueID, addr) {
		if err := repo.UpsertWalletEvent(ctx, venueID, addr, ev.Market, ev.EventType,
			ev.SizeDelta, ev.Price, ev.RealizedPnl, ev.OccurredAt, ev.DedupKey); err != nil {
			return err
		}
	}
	return nil
}

// BackfillWalletEvents is an alias for ProjectWalletEvents (full rebuild from buffer).
func BackfillWalletEvents(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string) error {
	return ProjectWalletEvents(ctx, repo, venueID, addr)
}

// ProjectWalletEventsIncremental projects wallet events for the given new fills
// using persisted per-market state, falling back to a full rebuild when state
// is missing or a late/out-of-order fill is detected.
func ProjectWalletEventsIncremental(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string, newFills []Fill) error {
	if len(newFills) == 0 {
		return nil
	}
	// group by market
	markets := map[string]bool{}
	for _, f := range newFills {
		markets[f.Market] = true
	}
	for market := range markets {
		marketFills := []Fill{}
		for _, f := range newFills {
			if f.Market == market {
				marketFills = append(marketFills, f)
			}
		}
		if err := projectWalletEventsMarketIncremental(ctx, repo, venueID, addr, market, marketFills); err != nil {
			return err
		}
	}
	return nil
}

func projectWalletEventsMarketIncremental(ctx context.Context, repo *Repository, venueID uuid.UUID, addr, market string, newFills []Fill) error {
	// load state
	st, err := repo.GetWalletEventState(ctx, venueID, addr, market)
	if err != nil {
		return err
	}
	// init state if missing
	if st == nil {
		// aggregate from events
		net, last, hasEvents, err := repo.WalletEventAggregates(ctx, venueID, addr, market)
		if err != nil {
			return err
		}
		if hasEvents {
			st = &WalletEventState{VenueID: venueID, WalletAddress: addr, Coin: market, NetPosition: net, LastFilledAt: &last}
			if err := repo.UpdateWalletEventState(ctx, st); err != nil {
				return err
			}
		} else {
			// fills exist? full rebuild market events
			fills, err := repo.LoadBufferFillsByMarket(ctx, venueID, addr, market)
			if err != nil {
				return err
			}
			if len(fills) > 0 {
				if err := rebuildWalletEventsMarket(ctx, repo, venueID, addr, market); err != nil {
					return err
				}
				// recompute state
				net, last, hasEvents, err := repo.WalletEventAggregates(ctx, venueID, addr, market)
				if err != nil {
					return err
				}
				if hasEvents {
					st = &WalletEventState{VenueID: venueID, WalletAddress: addr, Coin: market, NetPosition: net, LastFilledAt: &last}
					if err := repo.UpdateWalletEventState(ctx, st); err != nil {
						return err
					}
				} else {
					st = &WalletEventState{VenueID: venueID, WalletAddress: addr, Coin: market, NetPosition: 0}
					if err := repo.UpdateWalletEventState(ctx, st); err != nil {
						return err
					}
				}
			} else {
				st = &WalletEventState{VenueID: venueID, WalletAddress: addr, Coin: market, NetPosition: 0}
				if err := repo.UpdateWalletEventState(ctx, st); err != nil {
					return err
				}
			}
		}
	}

	// reload state
	st, err = repo.GetWalletEventState(ctx, venueID, addr, market)
	if err != nil {
		return err
	}
	if st == nil {
		st = &WalletEventState{VenueID: venueID, WalletAddress: addr, Coin: market, NetPosition: 0}
	}

	// check late/out-of-order
	late := false
	for _, f := range newFills {
		if st.LastFilledAt != nil && !f.FilledAt.After(*st.LastFilledAt) {
			// allow equal? cursor means <= rebuild
			if !f.FilledAt.After(*st.LastFilledAt) {
				late = true
			}
		}
	}
	if late {
		if err := rebuildWalletEventsMarket(ctx, repo, venueID, addr, market); err != nil {
			return err
		}
		// update state
		net, last, hasEvents, err := repo.WalletEventAggregates(ctx, venueID, addr, market)
		if err != nil {
			return err
		}
		newSt := &WalletEventState{VenueID: venueID, WalletAddress: addr, Coin: market}
		if hasEvents {
			newSt.NetPosition = net
			newSt.LastFilledAt = &last
		}
		// last tid from new fills
		_, tid := maxFillCursor(newFills)
		newSt.LastFilledTID = tid
		return repo.UpdateWalletEventState(ctx, newSt)
	}

	// classify from state start
	start := map[string]float64{market: st.NetPosition}
	events, endPos := ClassifyWalletEventsFrom(start, newFills, venueID, addr)
	// batch insert
	if len(events) > 0 {
		if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, events); err != nil {
			return err
		}
	}
	// update state
	newLast := st.LastFilledAt
	for _, f := range newFills {
		if newLast == nil || f.FilledAt.After(*newLast) {
			t := f.FilledAt.UTC()
			newLast = &t
		}
	}
	_, tid := maxFillCursor(newFills)
	newSt := &WalletEventState{
		VenueID: venueID, WalletAddress: addr, Coin: market,
		NetPosition: endPos[market], LastFilledAt: newLast, LastFilledTID: tid,
	}
	return repo.UpdateWalletEventState(ctx, newSt)
}

func rebuildWalletEventsMarket(ctx context.Context, repo *Repository, venueID uuid.UUID, addr, market string) error {
	if err := repo.DeleteWalletEventsForMarket(ctx, venueID, addr, market); err != nil {
		return err
	}
	fills, err := repo.LoadBufferFillsByMarket(ctx, venueID, addr, market)
	if err != nil {
		return err
	}
	events := ClassifyWalletEvents(fills, venueID, addr)
	// filter to market (ClassifyWalletEvents already market in event)
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, events); err != nil {
		return err
	}
	return nil
}
