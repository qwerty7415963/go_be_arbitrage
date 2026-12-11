package copytrade

import (
	"context"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type markPointProvider interface {
	Mark(ctx context.Context, coin string) (MarkPoint, bool)
}

func resolveMark(ctx context.Context, marks MarkPriceProvider, coin string) (MarkPoint, bool) {
	if marks == nil {
		return MarkPoint{}, false
	}
	if mp, ok := marks.(markPointProvider); ok {
		return mp.Mark(ctx, coin)
	}
	p, ok := marks.MarkPrice(ctx, coin)
	if !ok {
		return MarkPoint{}, false
	}
	return MarkPoint{Price: p, At: time.Now().UTC(), Source: "provider"}, true
}

func maxSignalCap(cfg *configRecord) float64 {
	if cfg.MaxNotionalPerSignal > 0 || cfg.MaxNotionalUSD == 0 {
		return cfg.MaxNotionalPerSignal
	}
	return cfg.MaxNotionalUSD
}

// orderBudgetLimit is the per-(config, source order) copied notional budget.
// RATIO sizing is exempt (contract D4 / section 5.4).
func orderBudgetLimit(cfg *configRecord, equity float64) float64 {
	switch cfg.SizingMode {
	case SizingFixed:
		return cfg.SizingValue
	case SizingPctEquity:
		return equity * cfg.SizingValue / 100
	default:
		return 0
	}
}

func orderBudgetUsed(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, epoch int, configID uuid.UUID, oid int64) (float64, error) {
	var used float64
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(f.notional), 0)
		FROM paper_fills f
		JOIN copy_signals s ON s.id=f.signal_id
		WHERE f.account_id=$1 AND f.epoch=$2 AND f.dir='open' AND f.kind='trade'
		  AND s.config_id=$3 AND s.source_oid=$4`,
		accountID, epoch, configID, oid).Scan(&used)
	return used, err
}

func feeRateFor(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) float64 {
	bps := 5
	_ = tx.QueryRow(ctx, `SELECT taker_bps FROM fee_schedule WHERE account_id=$1`, accountID).Scan(&bps)
	if bps < 0 || bps > 1000 {
		bps = 5
	}
	return float64(bps) / 1e4
}

func loadEpochPositions(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, epoch int) ([]*PaperPosition, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, coin, side, size, entry_price, leverage, margin, notional, liquidation_price,
		       status, opened_at, closed_at, realized_pnl
		FROM paper_positions
		WHERE account_id=$1 AND epoch=$2 AND status='OPEN' ORDER BY id FOR UPDATE`, accountID, epoch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*PaperPosition{}
	for rows.Next() {
		p := &PaperPosition{}
		if err := rows.Scan(&p.ID, &p.Coin, &p.Side, &p.Size, &p.EntryPrice, &p.Leverage, &p.Margin,
			&p.Notional, &p.LiquidationPrice, &p.Status, &p.OpenedAt, &p.ClosedAt, &p.RealizedPnL); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func insertFillV2(ctx context.Context, tx pgx.Tx, accountID, configID uuid.UUID, sig *CopySignal, cfg *configRecord,
	epoch int, qty, price, notional, fee, realized, traderPrice, mark float64, pvBps *float64, markStale bool, priceSource string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO paper_fills
			(account_id, config_id, signal_id, source_tid, source_wallet, coin, side, dir,
			 size, price, notional, fee, realized_pnl, created_at, epoch, kind,
			 trader_price, mark, price_vs_trader_bps, mark_stale, price_source)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,NOW(),$14,'trade',$15,$16,$17,$18,$19)`,
		accountID, configID, sig.ID, sig.SourceTid, cfg.WalletAddress, sig.Coin, sig.Side, sig.Dir,
		qty, price, notional, fee, realized, epoch, traderPrice, mark, pvBps, markStale, priceSource)
	return err
}

func applyOpenV2(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, epoch int, configID uuid.UUID, sig *CopySignal,
	side string, qty, price, leverage, mmr float64) error {
	liq := LiquidationPrice(side, price, leverage, mmr)
	notional := qty * price
	margin := Margin(notional, leverage)
	_, err := tx.Exec(ctx, `
		INSERT INTO paper_positions
			(account_id, epoch, source_config_id, coin, side, size, entry_price, leverage, margin, notional,
			 liquidation_price, status, opened_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'OPEN',NOW())
		ON CONFLICT (account_id, epoch, coin, side) WHERE status='OPEN' DO UPDATE
		SET size = paper_positions.size + EXCLUDED.size,
		    entry_price = (paper_positions.notional + EXCLUDED.notional) / (paper_positions.size + EXCLUDED.size),
		    leverage = EXCLUDED.leverage,
		    margin = (paper_positions.notional + EXCLUDED.notional) / EXCLUDED.leverage,
		    notional = paper_positions.notional + EXCLUDED.notional,
		    liquidation_price = EXCLUDED.liquidation_price,
		    source_config_id = COALESCE(paper_positions.source_config_id, EXCLUDED.source_config_id)`,
		accountID, epoch, configID, sig.Coin, side, qty, price, leverage, margin, notional, liq)
	return err
}

func upsertContribution(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, epoch int, configID uuid.UUID,
	coin, side string, qty, price float64) error {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT id FROM position_contributions
		WHERE account_id=$1 AND epoch=$2 AND config_id=$3 AND coin=$4 AND side=$5 AND closed_at IS NULL
		ORDER BY opened_at LIMIT 1 FOR UPDATE`, accountID, epoch, configID, coin, side).Scan(&id)
	if err == pgx.ErrNoRows {
		_, err = tx.Exec(ctx, `
			INSERT INTO position_contributions (account_id, epoch, config_id, coin, side, size, entry_price)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, accountID, epoch, configID, coin, side, qty, price)
		return err
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE position_contributions
		SET entry_price = (size*entry_price + $2*$3) / NULLIF(size+$2,0), size = size + $2
		WHERE id=$1`, id, qty, price)
	return err
}

type contributionSlice struct {
	ID       uuid.UUID
	Size     float64
	Realized float64
}

func executeSignalV2(ctx context.Context, r *Repository, tx pgx.Tx, sig *CopySignal, cfg *configRecord, acct *accountRecord, marks MarkPriceProvider, mmr float64) (*CopySignal, error) {
	epoch := acct.CurrentEpoch
	feeRate := feeRateFor(ctx, tx, acct.ID)
	positions, err := loadEpochPositions(ctx, tx, acct.ID, epoch)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	markMap := map[string]float64{}
	staleOpenMark := false
	for _, p := range positions {
		mp, ok := resolveMark(ctx, marks, p.Coin)
		if !ok || MarkStale(mp, now, MarkStaleAfter) {
			staleOpenMark = true
			continue
		}
		markMap[p.Coin] = mp.Price
	}
	equity := Equity(acct.CashBalance, positions, markMap)

	open, targetSide, ok := MapAction(sig.Dir, sig.Side)
	if !ok || sig.Size <= 0 || sig.Price <= 0 {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonInvalidSignal, false)
	}

	if open {
		if cfg.WindingDown {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonWindingDown, false)
		}
		if cfg.SourceState != nil && *cfg.SourceState == "source_unavailable" {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonSourceUnavailable, false)
		}
		if !acct.HedgeMode {
			for _, p := range positions {
				if p.Coin == sig.Coin && p.Side != targetSide && p.Size > epsilon {
					return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonOppositePositionOpen, false)
				}
			}
		}
		mp, ok := resolveMark(ctx, marks, sig.Coin)
		if !ok || MarkStale(mp, now, MarkStaleAfter) || staleOpenMark {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonRiskMarkStale, false)
		}
		if pass, code, _ := CheckEntryGuard(cfg.EntryGuard, targetSide, sig.Price, mp.Price); !pass {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, code, false)
		}
		leverage := acct.Leverage
		if cfg.LeverageOverride != nil {
			leverage = *cfg.LeverageOverride
		}
		fill := OpenFillPrice(cfg.EntryGuard, targetSide, sig.Price, mp.Price)
		target := TargetNotional(cfg.SizingMode, cfg.SizingValue, sig.Size, sig.Price, equity, maxSignalCap(cfg))
		qty := Qty(target, fill)
		if qty <= epsilon {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonInvalidSignal, false)
		}
		notional := qty * fill
		riskEval := evaluateOpenRisk(acct, equity, positions, markMap, sig.Coin, targetSide, notional, now)
		if err := persistRiskEvaluation(ctx, tx, acct.ID, acct, riskEval); err != nil {
			return nil, err
		}
		if riskEval.Reason != "" {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, riskEval.Reason, false)
		}
		var posNotional float64
		for _, p := range positions {
			if p.Coin == sig.Coin && p.Side == targetSide {
				posNotional += p.Notional
			}
		}
		if cfg.MaxNotionalPerPosition > 0 && posNotional+notional > cfg.MaxNotionalPerPosition+epsilon {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonRiskMaxPositionNtl, false)
		}
		var sourceOid *int64
		if err := tx.QueryRow(ctx, `SELECT source_oid FROM copy_signals WHERE id=$1`, sig.ID).Scan(&sourceOid); err != nil {
			return nil, err
		}
		if sourceOid != nil {
			budget := orderBudgetLimit(cfg, equity)
			if budget > 0 {
				used, err := orderBudgetUsed(ctx, tx, acct.ID, epoch, cfg.ID, *sourceOid)
				if err != nil {
					return nil, err
				}
				if used+notional > budget+epsilon {
					return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonOrderBudget, false)
				}
			}
		}
		margin := Margin(notional, leverage)
		if margin > FreeMargin(equity, positions)+epsilon {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonInsufficientMargin, false)
		}
		fee := Fee(notional, feeRate)
		if acct.CashBalance-fee < -epsilon {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonInsufficientMargin, false)
		}
		if err := applyOpenV2(ctx, tx, acct.ID, epoch, cfg.ID, sig, targetSide, qty, fill, leverage, mmr); err != nil {
			return nil, err
		}
		if err := upsertContribution(ctx, tx, acct.ID, epoch, cfg.ID, sig.Coin, targetSide, qty, fill); err != nil {
			return nil, err
		}
		pv := PriceVsTraderBps(targetSide, sig.Price, fill)
		if err := insertFillV2(ctx, tx, acct.ID, cfg.ID, sig, cfg, epoch, qty, fill, notional, fee, 0,
			sig.Price, mp.Price, &pv, false, mp.Source); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE paper_accounts SET cash_balance=$2, updated_at=NOW() WHERE id=$1`,
			acct.ID, acct.CashBalance-fee); err != nil {
			return nil, err
		}
		return r.finishSignal(ctx, tx, sig.ID, SignalExecuted, "", true)
	}

	// Close/reduce.
	var baseline *float64
	if err := tx.QueryRow(ctx, `SELECT trader_start_position FROM copy_signals WHERE id=$1`, sig.ID).Scan(&baseline); err != nil {
		return nil, err
	}
	if baseline == nil {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonNoPositionBaseline, false)
	}
	rows, err := tx.Query(ctx, `
		SELECT id, size, realized_pnl FROM position_contributions
		WHERE account_id=$1 AND epoch=$2 AND config_id=$3 AND coin=$4 AND side=$5 AND closed_at IS NULL
		  AND size > 0 ORDER BY opened_at, id FOR UPDATE`, acct.ID, epoch, cfg.ID, sig.Coin, targetSide)
	if err != nil {
		return nil, err
	}
	var contribs []contributionSlice
	totalContrib := 0.0
	for rows.Next() {
		var c contributionSlice
		if err := rows.Scan(&c.ID, &c.Size, &c.Realized); err != nil {
			rows.Close()
			return nil, err
		}
		contribs = append(contribs, c)
		totalContrib += c.Size
	}
	rows.Close()
	if totalContrib <= epsilon {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonNoMatchingPosition, false)
	}
	plan := PlanProportionalClose(totalContrib, sig.Size, *baseline, 0)
	if plan.Reason != "" {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, plan.Reason, false)
	}
	qty := math.Min(plan.Qty, totalContrib)
	var pos *PaperPosition
	for _, p := range positions {
		if p.Coin == sig.Coin && p.Side == targetSide {
			pos = p
			break
		}
	}
	if pos == nil {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonNoMatchingPosition, false)
	}
	if qty > pos.Size {
		qty = pos.Size
	}
	if qty <= epsilon {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonDustBelowStep, false)
	}
	mp, markOK := resolveMark(ctx, marks, sig.Coin)
	exit := sig.Price
	priceSource := "trader"
	stale := false
	if markOK {
		exit = CloseFillPrice(targetSide, mp.Price)
		priceSource = mp.Source
		stale = MarkStale(mp, time.Now().UTC(), MarkStaleAfter)
	}
	notional := qty * exit
	fee := Fee(notional, feeRate)
	realized := RealizedPnL(targetSide, pos.EntryPrice, exit, qty, fee)
	if qty >= pos.Size-epsilon {
		if err := closePosition(ctx, tx, pos.ID, realized); err != nil {
			return nil, err
		}
	} else {
		remaining := pos.Size - qty
		remainingNotional := remaining * pos.EntryPrice
		remainingMargin := Margin(remainingNotional, pos.Leverage)
		if _, err := tx.Exec(ctx, `
			UPDATE paper_positions SET size=$2, notional=$3, margin=$4, realized_pnl=realized_pnl+$5
			WHERE id=$1`, pos.ID, remaining, remainingNotional, remainingMargin, realized); err != nil {
			return nil, err
		}
	}
	// Reduce contributions FIFO and allocate realized proportionally.
	left := qty
	allocated := 0.0
	for i, c := range contribs {
		if left <= epsilon {
			break
		}
		take := math.Min(left, c.Size)
		share := realized * (take / qty)
		if i == len(contribs)-1 {
			share = realized - allocated
		}
		allocated += share
		newSize := c.Size - take
		if newSize <= epsilon {
			if _, err := tx.Exec(ctx, `
				UPDATE position_contributions SET size=0, realized_pnl=realized_pnl+$2, closed_at=NOW()
				WHERE id=$1`, c.ID, share); err != nil {
				return nil, err
			}
		} else if _, err := tx.Exec(ctx, `
			UPDATE position_contributions SET size=$2, realized_pnl=realized_pnl+$3 WHERE id=$1`,
			c.ID, newSize, share); err != nil {
			return nil, err
		}
		left -= take
	}
	if err := insertFillV2(ctx, tx, acct.ID, cfg.ID, sig, cfg, epoch, qty, exit, notional, fee, realized,
		sig.Price, exit, nil, stale, priceSource); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE paper_accounts SET cash_balance=$2, updated_at=NOW() WHERE id=$1`,
		acct.ID, acct.CashBalance+realized); err != nil {
		return nil, err
	}
	return r.finishSignal(ctx, tx, sig.ID, SignalExecuted, "", true)
}
