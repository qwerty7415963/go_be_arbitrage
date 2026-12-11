package copytrade

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CutoverReport summarizes the one-time D1 data cutover (contract v2 §9.3).
type CutoverReport struct {
	Applied         bool     `json:"applied"`
	Accounts        int      `json:"accounts"`
	Skipped         int      `json:"skipped"`
	PositionsClosed int      `json:"positions_closed"`
	FillsWritten    int      `json:"fills_written"`
	Details         []string `json:"details"`
}

type cutoverPosition struct {
	ID         uuid.UUID
	Coin       string
	Side       string
	Size       float64
	EntryPrice float64
	Realized   float64
}

// RunCutover performs the one-time epoch-1 -> epoch-2 cutover.
// It is idempotent per account via migration_state + paper_account_resets.
// apply=false only reports what would happen.
func RunCutover(ctx context.Context, pool *pgxpool.Pool, apply bool) (*CutoverReport, error) {
	rep := &CutoverReport{Applied: apply}
	rows, err := pool.Query(ctx, `
		SELECT id, name, starting_balance, cash_balance, current_epoch
		FROM paper_accounts ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	type account struct {
		ID       uuid.UUID
		Name     string
		StartBal float64
		Cash     float64
		Epoch    int
	}
	var accounts []account
	for rows.Next() {
		var a account
		if err := rows.Scan(&a.ID, &a.Name, &a.StartBal, &a.Cash, &a.Epoch); err != nil {
			rows.Close()
			return nil, err
		}
		accounts = append(accounts, a)
	}
	rows.Close()

	venueID := lookupVenueID(ctx, pool, "hyperliquid")
	for _, a := range accounts {
		rep.Accounts++
		stateID := "migration-d1-" + a.ID.String()
		var status string
		err := pool.QueryRow(ctx, `SELECT status FROM migration_state WHERE id=$1`, stateID).Scan(&status)
		if err == nil && status == "done" {
			rep.Skipped++
			rep.Details = append(rep.Details, a.ID.String()+": already done")
			continue
		}
		if err != nil && err != pgx.ErrNoRows {
			return nil, err
		}
		if !apply {
			rep.Details = append(rep.Details, a.ID.String()+": would cutover")
			continue
		}
		posClosed, fills, detail, err := cutoverAccount(ctx, pool, a.ID, stateID, a.StartBal, venueID)
		if err != nil {
			return nil, fmt.Errorf("account %s: %w", a.ID, err)
		}
		rep.PositionsClosed += posClosed
		rep.FillsWritten += fills
		rep.Details = append(rep.Details, a.ID.String()+": "+detail)
	}
	return rep, nil
}

func lookupVenueID(ctx context.Context, pool *pgxpool.Pool, code string) uuid.UUID {
	var id uuid.UUID
	_ = pool.QueryRow(ctx, `SELECT id FROM venues WHERE code=$1 LIMIT 1`, code).Scan(&id)
	return id
}

func cutoverAccount(ctx context.Context, pool *pgxpool.Pool, accountID uuid.UUID, stateID string, startBal float64, venueID uuid.UUID) (int, int, string, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var epoch int
	var cash float64
	if err := tx.QueryRow(ctx, `SELECT current_epoch, cash_balance FROM paper_accounts WHERE id=$1 FOR UPDATE`, accountID).Scan(&epoch, &cash); err != nil {
		return 0, 0, "", err
	}
	if epoch != 1 {
		return 0, 0, "already on epoch " + fmt.Sprint(epoch), nil
	}

	rows, err := tx.Query(ctx, `
		SELECT id, coin, side, size, entry_price, realized_pnl
		FROM paper_positions WHERE account_id=$1 AND status='OPEN' FOR UPDATE`, accountID)
	if err != nil {
		return 0, 0, "", err
	}
	var positions []cutoverPosition
	for rows.Next() {
		var p cutoverPosition
		if err := rows.Scan(&p.ID, &p.Coin, &p.Side, &p.Size, &p.EntryPrice, &p.Realized); err != nil {
			rows.Close()
			return 0, 0, "", err
		}
		positions = append(positions, p)
	}
	rows.Close()

	equityBefore := cash
	var oldRealized, openRealized float64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(sum(realized_pnl),0),
		       COALESCE(sum(realized_pnl) FILTER (WHERE status='OPEN'),0)
		FROM paper_positions WHERE account_id=$1`, accountID).Scan(&oldRealized, &openRealized); err != nil {
		return 0, 0, "", err
	}
	closed := 0
	fills := 0
	now := time.Now().UTC()
	for _, p := range positions {
		mark := p.EntryPrice
		priceSource := "entry_fallback"
		stale := false
		if venueID != uuid.Nil {
			var m float64
			var at time.Time
			if err := tx.QueryRow(ctx, `SELECT mark, at FROM mark_snapshot WHERE venue_id=$1 AND coin=$2`, venueID, p.Coin).Scan(&m, &at); err == nil {
				mark = m
				priceSource = "mark"
				stale = now.Sub(at) > 60*time.Second
			}
		}
		unrealized := 0.0
		if priceSource == "mark" {
			if p.Side == SideLong {
				unrealized = (mark - p.EntryPrice) * p.Size
			} else {
				unrealized = (p.EntryPrice - mark) * p.Size
			}
		}
		equityBefore += unrealized
		notional := mark * p.Size
		if _, err := tx.Exec(ctx, `
			INSERT INTO paper_fills
				(account_id, config_id, signal_id, source_tid, source_wallet, coin, side, dir,
				 size, price, notional, fee, realized_pnl, created_at, epoch, kind,
				 trader_price, mark, price_vs_trader_bps, mark_stale, price_source)
			VALUES ($1,NULL,NULL,NULL,NULL,$2,$3,'close',$4,$5,$6,0,$7,$8,1,'reset_close',
			        NULL,$5,NULL,$9,$10)`,
			accountID, p.Coin, p.Side, p.Size, mark, notional, unrealized, now, stale, priceSource); err != nil {
			return 0, 0, "", err
		}
		fills++
		if _, err := tx.Exec(ctx, `
			UPDATE paper_positions
			SET status='CLOSED', closed_at=$2, size=0, notional=0, margin=0,
			    liquidation_price=NULL, realized_pnl=realized_pnl+$3
			WHERE id=$1`, p.ID, now, unrealized); err != nil {
			return 0, 0, "", err
		}
		closed++
	}

	if _, err := tx.Exec(ctx, `
		UPDATE paper_accounts
		SET current_epoch=2, cash_balance=$2, reset_at=$3, updated_at=$3
		WHERE id=$1`, accountID, startBal, now); err != nil {
		return 0, 0, "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE copy_configs
		SET entry_guard='strict',
		    max_notional_per_signal = CASE WHEN max_notional_per_signal=0 THEN max_notional_usd ELSE max_notional_per_signal END,
		    updated_at=$2
		WHERE paper_account_id=$1`, accountID, now); err != nil {
		return 0, 0, "", err
	}

	var realizedEpoch1 float64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(realized_pnl),0) FROM paper_fills WHERE account_id=$1 AND epoch=1`, accountID).Scan(&realizedEpoch1); err != nil {
		return 0, 0, "", err
	}
	snapshot := map[string]any{
		"equity_before":          equityBefore,
		"cash_before":            cash,
		"starting_balance":       startBal,
		"open_positions_closed":  closed,
		"fills_written":          fills,
		"old_position_realized":  oldRealized,
		"open_position_realized": openRealized,
		"realized_epoch1_fills":  realizedEpoch1,
		"realized_delta":         realizedEpoch1 - oldRealized,
		"mark_source":            "mark_snapshot_or_entry_fallback",
	}
	snapJSON, _ := json.Marshal(snapshot)
	params, _ := json.Marshal(map[string]any{
		"kind": "migration_d1", "keep_configs": true, "keep_history": true,
	})
	if _, err := tx.Exec(ctx, `
		INSERT INTO paper_account_resets
			(account_id, epoch_from, epoch_to, at, params, snapshot, idempotency_key)
		VALUES ($1,1,2,$2,$3,$4,$5)
		ON CONFLICT (account_id, idempotency_key) DO NOTHING`,
		accountID, now, params, snapJSON, stateID); err != nil {
		return 0, 0, "", err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO migration_state (id, account_id, step, status, detail, updated_at)
		VALUES ($1,$2,'d1','done',$3,$4)
		ON CONFLICT (id) DO UPDATE SET status='done', detail=EXCLUDED.detail, updated_at=EXCLUDED.updated_at`,
		stateID, accountID, snapJSON, now); err != nil {
		return 0, 0, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, "", err
	}
	return closed, fills, fmt.Sprintf("closed=%d fills=%d realized_epoch1=%.8f delta=%.8f", closed, fills, realizedEpoch1, realizedEpoch1-oldRealized), nil
}
