package trader

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
)

// BackfillIncrementalState populates trader_wallet_event_state and
// trader_wallet_cycle_state from existing data. batchSize/workers tune throughput.
func BackfillIncrementalState(ctx context.Context, repo *Repository, batchSize, workers int) error {
	if batchSize <= 0 {
		batchSize = 100
	}
	if workers <= 0 {
		workers = 1
	}
	rows, err := repo.pool.Query(ctx, `SELECT venue_id, wallet_address FROM trader_registry`)
	if err != nil {
		return err
	}
	type w struct {
		venue uuid.UUID
		addr  string
	}
	var wallets []w
	for rows.Next() {
		var v w
		if err := rows.Scan(&v.venue, &v.addr); err != nil {
			rows.Close()
			return err
		}
		wallets = append(wallets, v)
	}
	rows.Close()

	processed := int64(0)
	for i := 0; i < len(wallets); i += batchSize {
		end := i + batchSize
		if end > len(wallets) {
			end = len(wallets)
		}
		for j := i; j < end; j++ {
			wl := wallets[j]
			if err := backfillOneWallet(ctx, repo, wl.venue, wl.addr, time.Time{}, time.Time{}); err != nil {
				return err
			}
			processed++
			_, _ = repo.pool.Exec(ctx, `
				INSERT INTO trader_incremental_backfill_progress (task_name, venue_id, wallet_address, rows_processed, status, last_processed_at, updated_at)
				VALUES ('incremental_state', $1, $2, $3, 'running', NOW(), NOW())`,
				wl.venue, wl.addr, processed)
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, _ = repo.pool.Exec(ctx, `
		INSERT INTO trader_incremental_backfill_progress (task_name, rows_processed, status, last_processed_at, updated_at)
		VALUES ('incremental_state', $1, 'completed', NOW(), NOW())`, processed)
	return nil
}

func backfillOneWallet(ctx context.Context, repo *Repository, venueID uuid.UUID, addr string, from, to time.Time) error {
	var evWhere strings.Builder
	evWhere.WriteString(`venue_id = $1 AND wallet_address = $2`)
	evArgs := []any{venueID, addr}
	appendTimeBounds(&evWhere, &evArgs, "occurred_at", from, to)
	evQuery := `SELECT coin, COALESCE(SUM(size_delta),0), MAX(occurred_at)
		FROM trader_wallet_event
		WHERE ` + evWhere.String() + `
		GROUP BY coin`
	evRows, err := repo.pool.Query(ctx, evQuery, evArgs...)
	if err != nil {
		return err
	}
	type evAgg struct {
		coin string
		net  float64
		last time.Time
		has  bool
	}
	var evs []evAgg
	for evRows.Next() {
		var e evAgg
		var last *time.Time
		if err := evRows.Scan(&e.coin, &e.net, &last); err != nil {
			evRows.Close()
			return err
		}
		if last != nil {
			e.last = *last
			e.has = true
		}
		evs = append(evs, e)
	}
	evRows.Close()
	for _, e := range evs {
		st := &WalletEventState{VenueID: venueID, WalletAddress: addr, Coin: e.coin, NetPosition: e.net}
		if e.has {
			t := e.last
			st.LastFilledAt = &t
		}
		if err := retryDeadlock(ctx, 3, func() error {
			return repo.UpdateWalletEventState(ctx, st)
		}); err != nil {
			return err
		}
	}

	var fillWhere strings.Builder
	fillWhere.WriteString(`venue_id = $1 AND wallet_address = $2`)
	fillArgs := []any{venueID, addr}
	appendTimeBounds(&fillWhere, &fillArgs, "filled_at", from, to)
	fillQuery := `SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE ` + fillWhere.String() + `
		ORDER BY filled_at ASC, exchange_tid ASC`
	rows, err := repo.pool.Query(ctx, fillQuery, fillArgs...)
	if err != nil {
		return err
	}
	var all []Fill
	for rows.Next() {
		var f Fill
		var side string
		if err := rows.Scan(&f.Market, &f.Tid, &f.FilledAt, &side, &f.Quantity, &f.Price, &f.ClosedPnL, &f.Fee); err != nil {
			rows.Close()
			return err
		}
		f.Buy = side == "BUY"
		all = append(all, f)
	}
	rows.Close()

	_, next := ApplyTradeFills(nil, all)
	for market, cs := range next {
		st := &WalletCycleState{VenueID: venueID, WalletAddress: addr, Market: market, NetPosition: cs.Pos}
		if cs.Open != nil {
			st.HasOpen = true
			st.OpenLong = cs.Open.Long
			st.OpenTime = cs.Open.Open
			st.Volume = cs.Open.Volume
			st.PnL = cs.Open.PnL
			st.Fees = cs.Open.Fees
			st.Fills = cs.Open.Fills
			st.OpenQty = cs.Open.OpenQty
			st.OpenNotional = cs.Open.OpenNotional
			st.CloseQty = cs.Open.CloseQty
			st.CloseNotional = cs.Open.CloseNotional
		}
		if err := repo.UpdateWalletCycleState(ctx, st); err != nil {
			return err
		}
	}
	return nil
}
