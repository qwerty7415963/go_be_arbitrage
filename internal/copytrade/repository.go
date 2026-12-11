package copytrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// MarkPriceProvider optionally supplies a live mark price per coin. When nil
// the ledger falls back to entry price (unrealized 0), keeping reads
// deterministic without a cross-module market-data dependency (contract §11).
type MarkPriceProvider interface {
	MarkPrice(ctx context.Context, coin string) (float64, bool)
}

// Repository is the pgx data layer for the copy-trade paper ledger.
type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

type accountRecord struct {
	ID              uuid.UUID
	UserID          uuid.UUID
	Name            string
	StartingBalance float64
	CashBalance     float64
	Leverage        float64
	HedgeMode       bool
	Status          string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	ResetAt         *time.Time
	CurrentEpoch    int

	RiskEnabled        bool
	MaxExposurePct     *float64
	MaxCoinNotionalPct *float64
	MaxOpenPositions   *int
	DailyLossPct       *float64
	DrawdownPct        *float64
	PausedBy           *string
	PausedAt           *time.Time
	DayStartEquity     *float64
	DayKey             *string
	PeakEquity         *float64
}

type configRecord struct {
	ID                     uuid.UUID
	UserID                 uuid.UUID
	PaperAccountID         uuid.UUID
	VenueID                uuid.UUID
	Venue                  string
	WalletAddress          string
	TriggerMode            string
	SizingMode             string
	SizingValue            float64
	MaxNotionalUSD         float64
	MaxNotionalPerSignal   float64
	MaxNotionalPerPosition float64
	LeverageOverride       *float64
	Enabled                bool
	EntryGuard             string
	ExistingPositionsMode  string
	GroupWindowMS          int
	OverCapacity           bool
	WindingDown            bool
	SourceState            *string
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

type signalRecord struct {
	CopySignal
	UserID uuid.UUID
}

const accountColumns = `id, user_id, name, starting_balance, cash_balance, leverage, hedge_mode, status, created_at, updated_at, reset_at, current_epoch,
	risk_enabled, max_exposure_pct, max_coin_notional_pct, max_open_positions, daily_loss_pct, drawdown_pct,
	paused_by, paused_at, day_start_equity, day_key, peak_equity`
const configColumns = `c.id, c.user_id, c.paper_account_id, c.venue_id, v.code, c.wallet_address, c.trigger_mode, c.sizing_mode, c.sizing_value, c.max_notional_usd, c.max_notional_per_signal, c.max_notional_per_position, c.leverage_override, c.enabled, c.entry_guard, c.existing_positions_mode, c.group_window_ms, c.over_capacity, c.winding_down, c.source_state, c.created_at, c.updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanAccount(row rowScanner) (*accountRecord, error) {
	var a accountRecord
	if err := row.Scan(&a.ID, &a.UserID, &a.Name, &a.StartingBalance, &a.CashBalance, &a.Leverage, &a.HedgeMode, &a.Status, &a.CreatedAt, &a.UpdatedAt, &a.ResetAt, &a.CurrentEpoch,
		&a.RiskEnabled, &a.MaxExposurePct, &a.MaxCoinNotionalPct, &a.MaxOpenPositions, &a.DailyLossPct, &a.DrawdownPct,
		&a.PausedBy, &a.PausedAt, &a.DayStartEquity, &a.DayKey, &a.PeakEquity); err != nil {
		return nil, err
	}
	return &a, nil
}

func scanConfig(row rowScanner) (*configRecord, error) {
	var c configRecord
	if err := row.Scan(&c.ID, &c.UserID, &c.PaperAccountID, &c.VenueID, &c.Venue, &c.WalletAddress, &c.TriggerMode, &c.SizingMode, &c.SizingValue, &c.MaxNotionalUSD,
		&c.MaxNotionalPerSignal, &c.MaxNotionalPerPosition, &c.LeverageOverride, &c.Enabled,
		&c.EntryGuard, &c.ExistingPositionsMode, &c.GroupWindowMS, &c.OverCapacity, &c.WindingDown, &c.SourceState,
		&c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	return &c, nil
}

// ---------------------------------------------------------------------------
// Accounts
// ---------------------------------------------------------------------------

func (r *Repository) CreateAccount(ctx context.Context, userID uuid.UUID, req CreateAccountRequest) (*accountRecord, error) {
	name := strings.TrimSpace(req.Name)
	row := r.pool.QueryRow(ctx, `
		INSERT INTO paper_accounts (user_id, name, starting_balance, cash_balance, leverage, hedge_mode, status)
		VALUES ($1, $2, $3, $3, $4, $5, 'ACTIVE')
		RETURNING `+accountColumns,
		userID, name, req.StartingBalance, req.Leverage, req.HedgeMode)
	a, err := scanAccount(row)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (r *Repository) ListAccounts(ctx context.Context, userID uuid.UUID, page, pageSize int) ([]*accountRecord, int, error) {
	offset := (page - 1) * pageSize
	rows, err := r.pool.Query(ctx, `
		SELECT `+accountColumns+`
		FROM paper_accounts WHERE user_id = $1
		ORDER BY created_at DESC, id ASC
		LIMIT $2 OFFSET $3`, userID, pageSize, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*accountRecord{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM paper_accounts WHERE user_id=$1`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (r *Repository) GetAccount(ctx context.Context, userID, accountID uuid.UUID) (*accountRecord, error) {
	row := r.pool.QueryRow(ctx, `SELECT `+accountColumns+` FROM paper_accounts WHERE id=$1`, accountID)
	a, err := scanAccount(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	if a.UserID != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your account")
	}
	return a, nil
}

func (r *Repository) UpdateAccount(ctx context.Context, userID, accountID uuid.UUID, req UpdateAccountRequest) (*accountRecord, error) {
	sets := []string{}
	args := []any{accountID, userID}
	if req.Name != nil {
		sets = append(sets, fmt.Sprintf("name=$%d", len(args)+1))
		args = append(args, strings.TrimSpace(*req.Name))
	}
	if req.Leverage != nil {
		sets = append(sets, fmt.Sprintf("leverage=$%d", len(args)+1))
		args = append(args, *req.Leverage)
	}
	if req.HedgeMode != nil {
		sets = append(sets, fmt.Sprintf("hedge_mode=$%d", len(args)+1))
		args = append(args, *req.HedgeMode)
	}
	if req.Status != nil {
		sets = append(sets, fmt.Sprintf("status=$%d", len(args)+1))
		args = append(args, *req.Status)
	}
	if len(sets) == 0 {
		return r.GetAccount(ctx, userID, accountID)
	}
	sets = append(sets, "updated_at=NOW()")
	row := r.pool.QueryRow(ctx, `
		UPDATE paper_accounts SET `+strings.Join(sets, ", ")+`
		WHERE id=$1 AND user_id=$2
		RETURNING `+accountColumns, args...)
	a, err := scanAccount(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Distinguish missing vs foreign for the caller.
			if _, gerr := r.GetAccount(ctx, userID, accountID); gerr != nil {
				return nil, gerr
			}
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	return a, nil
}

// UpdateAccountRisk applies a partial risk-limit patch. A zero numeric limit
// clears the limit; paused_by="" resumes the account.
func (r *Repository) UpdateAccountRisk(ctx context.Context, userID, accountID uuid.UUID, req UpdateRiskRequest) (*accountRecord, error) {
	if _, err := r.GetAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	sets := []string{}
	args := []any{accountID, userID}
	addLimit := func(column string, v *float64) {
		if v == nil {
			return
		}
		sets = append(sets, fmt.Sprintf("%s=$%d", column, len(args)+1))
		if *v == 0 {
			args = append(args, nil)
			return
		}
		args = append(args, *v)
	}
	if req.Enabled != nil {
		sets = append(sets, fmt.Sprintf("risk_enabled=$%d", len(args)+1))
		args = append(args, *req.Enabled)
	}
	addLimit("max_exposure_pct", req.MaxExposurePct)
	addLimit("max_coin_notional_pct", req.MaxCoinNotionalPct)
	addLimit("daily_loss_pct", req.DailyLossPct)
	addLimit("drawdown_pct", req.DrawdownPct)
	if req.MaxOpenPositions != nil {
		sets = append(sets, fmt.Sprintf("max_open_positions=$%d", len(args)+1))
		if *req.MaxOpenPositions == 0 {
			args = append(args, nil)
		} else {
			args = append(args, *req.MaxOpenPositions)
		}
	}
	if req.PausedBy != nil {
		idx := len(args) + 1
		sets = append(sets, fmt.Sprintf("paused_by=$%d", idx))
		if *req.PausedBy == "" {
			args = append(args, nil)
			sets = append(sets, "paused_at=NULL")
		} else {
			args = append(args, *req.PausedBy)
			sets = append(sets, fmt.Sprintf("paused_at=CASE WHEN paused_by IS DISTINCT FROM $%d THEN NOW() ELSE paused_at END", idx))
		}
	}
	if len(sets) == 0 {
		return r.GetAccount(ctx, userID, accountID)
	}
	sets = append(sets, "updated_at=NOW()")
	row := r.pool.QueryRow(ctx, `
		UPDATE paper_accounts SET `+strings.Join(sets, ", ")+`
		WHERE id=$1 AND user_id=$2
		RETURNING `+accountColumns, args...)
	a, err := scanAccount(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	return a, nil
}

// GetFeeSchedule returns the account fee schedule, defaulting to 5/2 bps when
// no row exists yet.
func (r *Repository) GetFeeSchedule(ctx context.Context, userID, accountID uuid.UUID) (*FeeSchedule, error) {
	if _, err := r.GetAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	f := &FeeSchedule{TakerBps: 5, MakerBps: 2}
	err := r.pool.QueryRow(ctx, `SELECT taker_bps, maker_bps FROM fee_schedule WHERE account_id=$1`, accountID).
		Scan(&f.TakerBps, &f.MakerBps)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return f, nil
}

func (r *Repository) UpdateFeeSchedule(ctx context.Context, userID, accountID uuid.UUID, req UpdateFeeScheduleRequest) (*FeeSchedule, error) {
	current, err := r.GetFeeSchedule(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if req.TakerBps != nil {
		current.TakerBps = *req.TakerBps
	}
	if req.MakerBps != nil {
		current.MakerBps = *req.MakerBps
	}
	row := r.pool.QueryRow(ctx, `
		INSERT INTO fee_schedule (account_id, taker_bps, maker_bps, updated_at)
		VALUES ($1,$2,$3,NOW())
		ON CONFLICT (account_id) DO UPDATE
		SET taker_bps=EXCLUDED.taker_bps, maker_bps=EXCLUDED.maker_bps, updated_at=NOW()
		RETURNING taker_bps, maker_bps`, accountID, current.TakerBps, current.MakerBps)
	f := &FeeSchedule{}
	if err := row.Scan(&f.TakerBps, &f.MakerBps); err != nil {
		return nil, err
	}
	return f, nil
}

// SetDefaultRisk enables contract D8 defaults for an account created while the
// feature flag is on. Existing/cutover accounts keep null limits.
func (r *Repository) SetDefaultRisk(ctx context.Context, userID, accountID uuid.UUID) (*accountRecord, error) {
	row := r.pool.QueryRow(ctx, `
		UPDATE paper_accounts
		SET risk_enabled=TRUE, max_exposure_pct=200, max_coin_notional_pct=25,
		    max_open_positions=10, daily_loss_pct=5, drawdown_pct=20, updated_at=NOW()
		WHERE id=$1 AND user_id=$2
		RETURNING `+accountColumns, accountID, userID)
	a, err := scanAccount(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	return a, nil
}

// ResetAccount clears open positions, zeroes realized PnL and restores the
// starting balance. Closed positions and fills remain as historical archive.
func (r *Repository) ResetAccount(ctx context.Context, userID, accountID uuid.UUID) (*accountRecord, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, err := scanAccount(tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM paper_accounts WHERE id=$1 FOR UPDATE`, accountID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	if a.UserID != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your account")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM paper_positions WHERE account_id=$1 AND status='OPEN'`, accountID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE paper_positions SET realized_pnl=0 WHERE account_id=$1`, accountID); err != nil {
		return nil, err
	}
	updated, err := scanAccount(tx.QueryRow(ctx, `
		UPDATE paper_accounts SET cash_balance=starting_balance, reset_at=NOW(), updated_at=NOW()
		WHERE id=$1
		RETURNING `+accountColumns, accountID))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return updated, nil
}

// ResetAccountV2 implements D10: close open positions into the old epoch at
// mark (reset_close, no fee/slippage), advance the epoch, preserve history by
// default, and write the reset ledger row idempotently.
func (r *Repository) ResetAccountV2(ctx context.Context, userID, accountID uuid.UUID, req ResetAccountRequest, marks MarkPriceProvider) (*accountRecord, error) {
	keepConfigs := true
	if req.KeepConfigs != nil {
		keepConfigs = *req.KeepConfigs
	}
	keepHistory := true
	if req.KeepHistory != nil {
		keepHistory = *req.KeepHistory
	}
	key := strings.TrimSpace(req.IdempotencyKey)
	if key == "" {
		key = uuid.NewString()
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, err := scanAccount(tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM paper_accounts WHERE id=$1 FOR UPDATE`, accountID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	if a.UserID != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your account")
	}
	var existing uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM paper_account_resets WHERE account_id=$1 AND idempotency_key=$2`,
		accountID, key).Scan(&existing)
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return a, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	oldEpoch := a.CurrentEpoch
	newEpoch := oldEpoch + 1
	starting := a.StartingBalance
	if req.StartingEquity != nil {
		starting = *req.StartingEquity
	}
	positions, err := loadEpochPositions(ctx, tx, accountID, oldEpoch)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	equityBefore := a.CashBalance
	closed := []map[string]any{}
	for _, p := range positions {
		mp, hasMark := resolveMark(ctx, marks, p.Coin)
		exit := p.EntryPrice
		stale := true
		source := "entry_fallback"
		if hasMark {
			exit = mp.Price
			stale = MarkStale(mp, now, MarkStaleAfter)
			source = mp.Source
			if source == "" {
				source = "mark"
			}
		}
		realized := 0.0
		if exit > 0 && p.EntryPrice > 0 {
			if p.Side == SideLong {
				realized = (exit - p.EntryPrice) * p.Size
			} else {
				realized = (p.EntryPrice - exit) * p.Size
			}
		}
		mark := exit
		if _, err := tx.Exec(ctx, `
			INSERT INTO paper_fills
				(account_id, config_id, signal_id, source_tid, source_wallet, coin, side, dir,
				 size, price, notional, fee, realized_pnl, created_at, epoch, kind,
				 trader_price, mark, price_vs_trader_bps, mark_stale, price_source)
			VALUES ($1,$2,NULL,NULL,NULL,$3,$4,'close',$5,$6,$7,0,$8,$9,$10,'reset_close',
			        NULL,$11,NULL,$12,$13)`,
			accountID, nil, p.Coin, p.Side, p.Size, exit, p.Size*exit, realized,
			now, oldEpoch, mark, stale, source); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE paper_positions
			SET status='CLOSED', closed_at=$2, size=0, notional=0, margin=0,
			    liquidation_price=NULL, realized_pnl=realized_pnl+$3
			WHERE id=$1`, p.ID, now, realized); err != nil {
			return nil, err
		}
		equityBefore += realized
		closed = append(closed, map[string]any{
			"coin": p.Coin, "side": p.Side, "size": p.Size, "entry_price": p.EntryPrice,
			"exit_price": exit, "mark_stale": stale, "price_source": source, "realized_pnl": realized,
		})
	}
	if _, err := tx.Exec(ctx, `
		UPDATE position_contributions SET size=0, closed_at=$2
		WHERE account_id=$1 AND epoch=$3 AND closed_at IS NULL`, accountID, now, oldEpoch); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE copy_signals SET status='CANCELLED_BY_RESET', reason='reset'
		WHERE account_id=$1 AND status='PENDING'`, accountID); err != nil {
		return nil, err
	}
	if !keepConfigs {
		if _, err := tx.Exec(ctx, `
			UPDATE copy_configs SET enabled=FALSE, deleted_at=NOW(), updated_at=NOW()
			WHERE paper_account_id=$1 AND deleted_at IS NULL`, accountID); err != nil {
			return nil, err
		}
	}
	if !keepHistory {
		if _, err := tx.Exec(ctx, `DELETE FROM paper_fills WHERE account_id=$1 AND epoch < $2`, accountID, newEpoch); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM copy_signals WHERE account_id=$1 AND epoch < $2`, accountID, newEpoch); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM paper_positions WHERE account_id=$1 AND epoch < $2`, accountID, newEpoch); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM position_contributions WHERE account_id=$1 AND epoch < $2`, accountID, newEpoch); err != nil {
			return nil, err
		}
	}
	params, _ := json.Marshal(map[string]any{
		"keep_configs": keepConfigs, "keep_history": keepHistory, "starting_equity": req.StartingEquity,
	})
	snapshot, _ := json.Marshal(map[string]any{
		"epoch_from": oldEpoch, "epoch_to": newEpoch, "equity_before": equityBefore,
		"cash_before": a.CashBalance, "starting_balance": starting, "closed_positions": closed,
	})
	if _, err := tx.Exec(ctx, `
		INSERT INTO paper_account_resets
			(account_id, epoch_from, epoch_to, at, actor, params, snapshot, idempotency_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		accountID, oldEpoch, newEpoch, now, userID, params, snapshot, key); err != nil {
		return nil, err
	}
	updated, err := scanAccount(tx.QueryRow(ctx, `
		UPDATE paper_accounts
		SET current_epoch=$2, starting_balance=$3, cash_balance=$3, reset_at=$4, updated_at=$4,
		    peak_equity=NULL, day_start_equity=NULL, day_key=NULL,
		    paused_by=CASE WHEN paused_by='manual' THEN 'manual' ELSE NULL END,
		    paused_at=CASE WHEN paused_by='manual' THEN paused_at ELSE NULL END
		WHERE id=$1
		RETURNING `+accountColumns, accountID, newEpoch, starting, now))
	if err != nil {
		return nil, err
	}
	wallets := []string{}
	rows, err := tx.Query(ctx, `SELECT DISTINCT wallet_address FROM copy_configs WHERE paper_account_id=$1`, accountID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var wallet string
		if err := rows.Scan(&wallet); err != nil {
			rows.Close()
			return nil, err
		}
		wallets = append(wallets, wallet)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, wallet := range wallets {
		if err := r.ReconcileWalletSlots(ctx, wallet); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

// ClosePaperPosition manually closes (or partially reduces) one open position
// at the adverse mark, with taker fee and FIFO contribution attribution.
func (r *Repository) ClosePaperPosition(ctx context.Context, userID, accountID, positionID uuid.UUID, size *float64, marks MarkPriceProvider) (*PaperPosition, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, err := scanAccount(tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM paper_accounts WHERE id=$1 FOR UPDATE`, accountID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	if a.UserID != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your account")
	}
	p := &PaperPosition{}
	err = tx.QueryRow(ctx, `
		SELECT id, coin, side, size, entry_price, leverage, margin, notional, liquidation_price,
		       status, opened_at, closed_at, realized_pnl
		FROM paper_positions
		WHERE id=$1 AND account_id=$2 AND epoch=$3 AND status='OPEN' FOR UPDATE`,
		positionID, accountID, a.CurrentEpoch).Scan(&p.ID, &p.Coin, &p.Side, &p.Size, &p.EntryPrice,
		&p.Leverage, &p.Margin, &p.Notional, &p.LiquidationPrice, &p.Status, &p.OpenedAt, &p.ClosedAt, &p.RealizedPnL)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "open position not found")
		}
		return nil, err
	}
	qty := p.Size
	if size != nil {
		qty = math.Min(*size, p.Size)
	}
	if qty <= epsilon {
		return nil, domain.NewError(domain.ErrCodeValidation, "close size must be > 0")
	}
	now := time.Now().UTC()
	mp, hasMark := resolveMark(ctx, marks, p.Coin)
	mark := p.EntryPrice
	stale := true
	source := "entry_fallback"
	if hasMark {
		mark = mp.Price
		stale = MarkStale(mp, now, MarkStaleAfter)
		source = mp.Source
		if source == "" {
			source = "mark"
		}
	}
	exit := mark
	if hasMark {
		exit = CloseFillPrice(p.Side, mark)
	}
	notional := qty * exit
	fee := Fee(notional, feeRateFor(ctx, tx, accountID))
	realized := RealizedPnL(p.Side, p.EntryPrice, exit, qty, fee)

	var configID *uuid.UUID
	rows, err := tx.Query(ctx, `
		SELECT id, config_id, size FROM position_contributions
		WHERE account_id=$1 AND epoch=$2 AND coin=$3 AND side=$4 AND closed_at IS NULL AND size > 0
		ORDER BY opened_at ASC, id ASC FOR UPDATE`, accountID, a.CurrentEpoch, p.Coin, p.Side)
	if err != nil {
		return nil, err
	}
	type contrib struct {
		id       uuid.UUID
		configID uuid.UUID
		size     float64
	}
	contribs := []contrib{}
	for rows.Next() {
		var c contrib
		if err := rows.Scan(&c.id, &c.configID, &c.size); err != nil {
			rows.Close()
			return nil, err
		}
		contribs = append(contribs, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	left := qty
	allocated := 0.0
	for i, c := range contribs {
		if left <= epsilon {
			break
		}
		take := math.Min(left, c.size)
		share := realized * (take / qty)
		if i == len(contribs)-1 {
			share = realized - allocated
		}
		allocated += share
		newSize := c.size - take
		if newSize <= epsilon {
			if _, err := tx.Exec(ctx, `
				UPDATE position_contributions SET size=0, realized_pnl=realized_pnl+$2, closed_at=$3
				WHERE id=$1`, c.id, share, now); err != nil {
				return nil, err
			}
		} else if _, err := tx.Exec(ctx, `
			UPDATE position_contributions SET size=$2, realized_pnl=realized_pnl+$3 WHERE id=$1`,
			c.id, newSize, share); err != nil {
			return nil, err
		}
		if configID == nil {
			cid := c.configID
			configID = &cid
		}
		left -= take
	}

	if qty >= p.Size-epsilon {
		if _, err := tx.Exec(ctx, `
			UPDATE paper_positions
			SET status='CLOSED', closed_at=$2, size=0, notional=0, margin=0,
			    liquidation_price=NULL, realized_pnl=realized_pnl+$3
			WHERE id=$1`, p.ID, now, realized); err != nil {
			return nil, err
		}
		p.Status = PositionClosed
		p.Size = 0
		p.Notional = 0
		p.Margin = 0
		p.LiquidationPrice = nil
		p.ClosedAt = &now
	} else {
		remaining := p.Size - qty
		remainingNotional := remaining * p.EntryPrice
		if _, err := tx.Exec(ctx, `
			UPDATE paper_positions SET size=$2, notional=$3, margin=$4, realized_pnl=realized_pnl+$5
			WHERE id=$1`, p.ID, remaining, remainingNotional, Margin(remainingNotional, p.Leverage), realized); err != nil {
			return nil, err
		}
		p.Size = remaining
		p.Notional = remainingNotional
		p.Margin = Margin(remainingNotional, p.Leverage)
	}
	p.RealizedPnL += realized

	if _, err := tx.Exec(ctx, `
		INSERT INTO paper_fills
			(account_id, config_id, signal_id, source_tid, source_wallet, coin, side, dir,
			 size, price, notional, fee, realized_pnl, created_at, epoch, kind,
			 trader_price, mark, price_vs_trader_bps, mark_stale, price_source)
		VALUES ($1,$2,NULL,NULL,NULL,$3,$4,'close',$5,$6,$7,$8,$9,$10,$11,'trade',
		        NULL,$12,NULL,$13,$14)`,
		accountID, configID, p.Coin, p.Side, qty, exit, notional, fee, realized, now,
		a.CurrentEpoch, mark, stale, source); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE paper_accounts SET cash_balance=cash_balance+$2, updated_at=NOW() WHERE id=$1`,
		accountID, realized); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func (r *Repository) AccountPositions(ctx context.Context, accountID uuid.UUID) ([]*PaperPosition, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, coin, side, size, entry_price, leverage, margin, notional, liquidation_price,
		       status, opened_at, closed_at, realized_pnl
		FROM paper_positions
		WHERE account_id=$1 AND epoch=(SELECT current_epoch FROM paper_accounts WHERE id=$1)
		ORDER BY opened_at DESC, id ASC`, accountID)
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

func (r *Repository) AccountFills(ctx context.Context, accountID uuid.UUID, page, pageSize int) ([]*PaperFill, int, error) {
	offset := (page - 1) * pageSize
	rows, err := r.pool.Query(ctx, `
		SELECT id, coin, side, dir, size, price, notional, fee, realized_pnl, source_wallet, source_tid, created_at
		FROM paper_fills
		WHERE account_id=$1 AND epoch=(SELECT current_epoch FROM paper_accounts WHERE id=$1)
		ORDER BY created_at DESC, id ASC
		LIMIT $2 OFFSET $3`, accountID, pageSize, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*PaperFill{}
	for rows.Next() {
		f := &PaperFill{}
		if err := rows.Scan(&f.ID, &f.Coin, &f.Side, &f.Dir, &f.Size, &f.Price, &f.Notional, &f.Fee,
			&f.RealizedPnL, &f.SourceWallet, &f.SourceTid, &f.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM paper_fills
		WHERE account_id=$1 AND epoch=(SELECT current_epoch FROM paper_accounts WHERE id=$1)`, accountID).Scan(&total); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// AccountHistory lists reset epochs plus the current epoch with ledger totals.
func (r *Repository) AccountHistory(ctx context.Context, accountID uuid.UUID) ([]*AccountEpochSummary, error) {
	var current int
	var created time.Time
	if err := r.pool.QueryRow(ctx, `SELECT current_epoch, created_at FROM paper_accounts WHERE id=$1`, accountID).
		Scan(&current, &created); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	ledger := map[int]*AccountEpochSummary{}
	rows, err := r.pool.Query(ctx, `
		SELECT epoch, COALESCE(SUM(realized_pnl),0), COALESCE(SUM(fee),0), COUNT(*)::int
		FROM paper_fills WHERE account_id=$1 GROUP BY epoch`, accountID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var epoch, fills int
		var realized, fees float64
		if err := rows.Scan(&epoch, &realized, &fees, &fills); err != nil {
			rows.Close()
			return nil, err
		}
		ledger[epoch] = &AccountEpochSummary{Epoch: epoch, RealizedPnL: realized, Fees: fees, Fills: fills}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := []*AccountEpochSummary{}
	prevEnd := created
	resets, err := r.pool.Query(ctx, `
		SELECT epoch_from, at,
		       NULLIF(snapshot->>'equity_before','')::numeric,
		       NULLIF(snapshot->>'starting_balance','')::numeric
		FROM paper_account_resets WHERE account_id=$1 ORDER BY at ASC`, accountID)
	if err != nil {
		return nil, err
	}
	for resets.Next() {
		var epoch int
		var at time.Time
		var equity, starting *float64
		if err := resets.Scan(&epoch, &at, &equity, &starting); err != nil {
			resets.Close()
			return nil, err
		}
		item := ledger[epoch]
		if item == nil {
			item = &AccountEpochSummary{Epoch: epoch}
		}
		start := prevEnd
		ended := at
		reset := at
		item.StartedAt = &start
		item.EndedAt = &ended
		item.ResetAt = &reset
		item.EquityBefore = equity
		item.StartingBalance = starting
		out = append(out, item)
		prevEnd = at
	}
	if err := resets.Err(); err != nil {
		return nil, err
	}
	resets.Close()
	currentItem := ledger[current]
	if currentItem == nil {
		currentItem = &AccountEpochSummary{Epoch: current}
	}
	start := prevEnd
	currentItem.StartedAt = &start
	currentItem.IsCurrent = true
	out = append(out, currentItem)
	return out, nil
}

// ---------------------------------------------------------------------------
// Configs
// ---------------------------------------------------------------------------

func (r *Repository) CreateConfig(ctx context.Context, userID uuid.UUID, req CreateConfigRequest) (*configRecord, error) {
	var owner uuid.UUID
	if err := r.pool.QueryRow(ctx, `SELECT user_id FROM paper_accounts WHERE id=$1`, req.PaperAccountID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	if owner != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your account")
	}
	var venueID uuid.UUID
	if err := r.pool.QueryRow(ctx, `SELECT id FROM venues WHERE code=$1`, strings.ToLower(strings.TrimSpace(req.Venue))).Scan(&venueID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeValidation, "unknown venue: "+req.Venue)
		}
		return nil, err
	}
	var followed bool
	if err := r.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM trader_follows WHERE user_id=$1 AND venue_id=$2 AND wallet_address=$3)`,
		userID, venueID, req.WalletAddress).Scan(&followed); err != nil {
		return nil, err
	}
	if !followed {
		return nil, domain.NewError(domain.ErrCodeCopyWalletNotFollowed, "wallet_address must be followed")
	}
	maxNotional := 0.0
	if req.MaxNotionalUSD != nil {
		maxNotional = *req.MaxNotionalUSD
	}
	maxSignal := maxNotional
	if req.MaxNotionalPerSignal != nil {
		maxSignal = *req.MaxNotionalPerSignal
	}
	maxPosition := 0.0
	if req.MaxNotionalPerPosition != nil {
		maxPosition = *req.MaxNotionalPerPosition
	}
	entryGuard := req.EntryGuard
	if entryGuard == "" {
		entryGuard = GuardStrictValue
	}
	existingMode := req.ExistingPositionsMode
	if existingMode == "" {
		existingMode = ExistingPositionsNewOnly
	}
	groupWindow := 250
	if req.GroupWindowMS != nil {
		groupWindow = *req.GroupWindowMS
	}
	row := r.pool.QueryRow(ctx, `
		INSERT INTO copy_configs (user_id, paper_account_id, venue_id, wallet_address, trigger_mode, sizing_mode, sizing_value,
			max_notional_usd, max_notional_per_signal, max_notional_per_position, leverage_override, enabled,
			entry_guard, existing_positions_mode, group_window_ms)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,TRUE,$12,$13,$14)
		ON CONFLICT (user_id, venue_id, wallet_address) WHERE deleted_at IS NULL DO NOTHING
		RETURNING id`, userID, req.PaperAccountID, venueID, req.WalletAddress, req.TriggerMode, req.SizingMode, req.SizingValue,
		maxNotional, maxSignal, maxPosition, req.LeverageOverride, entryGuard, existingMode, groupWindow)
	var id uuid.UUID
	if err := row.Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeConflict, "config already exists for this trader")
		}
		return nil, err
	}
	return r.getConfigByID(ctx, id)
}

func (r *Repository) getConfigByID(ctx context.Context, id uuid.UUID) (*configRecord, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT `+configColumns+`
		FROM copy_configs c JOIN venues v ON v.id=c.venue_id
		WHERE c.id=$1 AND c.deleted_at IS NULL`, id)
	c, err := scanConfig(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "config not found")
		}
		return nil, err
	}
	return c, nil
}

func (r *Repository) GetConfig(ctx context.Context, userID, configID uuid.UUID) (*configRecord, error) {
	c, err := r.getConfigByID(ctx, configID)
	if err != nil {
		return nil, err
	}
	if c.UserID != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your config")
	}
	return c, nil
}

func (r *Repository) ListConfigs(ctx context.Context, userID uuid.UUID) ([]*configRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+configColumns+`
		FROM copy_configs c JOIN venues v ON v.id=c.venue_id
		WHERE c.user_id=$1 AND c.deleted_at IS NULL
		ORDER BY c.created_at DESC, c.id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*configRecord{}
	for rows.Next() {
		c, err := scanConfig(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateConfig persists a fully-merged, pre-validated config.
func (r *Repository) UpdateConfig(ctx context.Context, userID, configID uuid.UUID, merged *configRecord) (*configRecord, error) {
	if _, err := r.GetConfig(ctx, userID, configID); err != nil {
		return nil, err
	}
	var owner uuid.UUID
	if err := r.pool.QueryRow(ctx, `SELECT user_id FROM paper_accounts WHERE id=$1`, merged.PaperAccountID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "account not found")
		}
		return nil, err
	}
	if owner != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your account")
	}
	row := r.pool.QueryRow(ctx, `
		UPDATE copy_configs SET paper_account_id=$3, trigger_mode=$4, sizing_mode=$5, sizing_value=$6,
		       max_notional_usd=$7, max_notional_per_signal=$8, max_notional_per_position=$9,
		       leverage_override=$10, enabled=$11, entry_guard=$12, existing_positions_mode=$13,
		       group_window_ms=$14, updated_at=NOW()
		WHERE id=$1 AND user_id=$2 AND deleted_at IS NULL
		RETURNING id`, configID, userID, merged.PaperAccountID, merged.TriggerMode, merged.SizingMode, merged.SizingValue,
		merged.MaxNotionalUSD, merged.MaxNotionalPerSignal, merged.MaxNotionalPerPosition,
		merged.LeverageOverride, merged.Enabled, merged.EntryGuard, merged.ExistingPositionsMode, merged.GroupWindowMS)
	var id uuid.UUID
	if err := row.Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := r.GetConfig(ctx, userID, configID); gerr != nil {
				return nil, gerr
			}
			return nil, domain.NewError(domain.ErrCodeNotFound, "config not found")
		}
		return nil, err
	}
	return r.getConfigByID(ctx, id)
}

func (r *Repository) DeleteConfig(ctx context.Context, userID, configID uuid.UUID) error {
	var open bool
	if err := r.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM position_contributions
			WHERE config_id=$1 AND closed_at IS NULL AND size > 0
		)`, configID).Scan(&open); err != nil {
		return err
	}
	if open {
		return domain.NewError(domain.ErrCodeConflict, "config has open positions; close them first")
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE copy_configs SET enabled=FALSE, deleted_at=NOW(), updated_at=NOW()
		WHERE id=$1 AND user_id=$2 AND deleted_at IS NULL`, configID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, gerr := r.GetConfig(ctx, userID, configID); gerr != nil {
			return gerr
		}
		return domain.NewError(domain.ErrCodeNotFound, "config not found")
	}
	return nil
}

// EnabledConfigsForWallet returns enabled configs for signal ingest lookup
// keyed by (venue_id, wallet_address) (contract §4.2).
func (r *Repository) EnabledConfigsForWallet(ctx context.Context, venueID uuid.UUID, wallet string) ([]*configRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+configColumns+`
		FROM copy_configs c JOIN venues v ON v.id=c.venue_id
		WHERE c.venue_id=$1 AND c.wallet_address=$2 AND c.enabled=TRUE AND c.deleted_at IS NULL
		ORDER BY c.created_at ASC`, venueID, wallet)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*configRecord{}
	for rows.Next() {
		c, err := scanConfig(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Signals
// ---------------------------------------------------------------------------

func (r *Repository) CreateSignalIfAbsent(ctx context.Context, cfg *configRecord, in FillIntent, dir string) (*CopySignal, bool, error) {
	row := r.pool.QueryRow(ctx, `
		INSERT INTO copy_signals (config_id, account_id, source_tid, source_oid, coin, side, size, price, dir, status,
			epoch, trader_vwap, trader_start_position, trader_fill_size)
		VALUES ($1,$2,$3,NULL,$4,$5,$6,$7,$8,'PENDING',
			(SELECT current_epoch FROM paper_accounts WHERE id=$2),$7,$9,$6)
		ON CONFLICT (config_id, source_tid, coin) DO NOTHING
		RETURNING id, config_id, account_id, source_tid, coin, side, size, price, dir, status, reason, created_at, executed_at`,
		cfg.ID, cfg.PaperAccountID, in.Tid, strings.ToUpper(strings.TrimSpace(in.Coin)), strings.ToUpper(strings.TrimSpace(in.Side)), in.Size, in.Price, dir, in.StartPosition)
	sig, err := scanSignal(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return sig, true, nil
}

// SignalFills loads component fills for a page of grouped signals.
func (r *Repository) SignalFills(ctx context.Context, signalIDs []uuid.UUID) (map[uuid.UUID][]SignalFill, error) {
	out := make(map[uuid.UUID][]SignalFill, len(signalIDs))
	if len(signalIDs) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT signal_id, tid, coin, side, size, price, created_at
		FROM copy_signal_fills WHERE signal_id = ANY($1)
		ORDER BY created_at ASC, tid ASC`, signalIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var signalID uuid.UUID
		var f SignalFill
		if err := rows.Scan(&signalID, &f.TID, &f.Coin, &f.Side, &f.Size, &f.Price, &f.At); err != nil {
			return nil, err
		}
		out[signalID] = append(out[signalID], f)
	}
	return out, rows.Err()
}

// CreateGroupedSignal persists one signal built from all fills of a D9 group.
// Fills already stored for this config are ignored (per-fill idempotency);
// when every fill is a duplicate no signal is created. Group sequence is
// allocated under a config row lock so late fills always append a new signal.
func (r *Repository) CreateGroupedSignal(ctx context.Context, cfg *configRecord, wallet, coin, side, dir string, oid int64, fills []FillIntent) (*CopySignal, bool, error) {
	if cfg == nil || oid <= 0 || len(fills) == 0 {
		return nil, false, nil
	}
	coin = strings.ToUpper(strings.TrimSpace(coin))
	side = strings.ToUpper(strings.TrimSpace(side))
	dir, ok := NormalizeDir(dir)
	if !ok || coin == "" || side == "" {
		return nil, false, nil
	}

	tids := make([]int64, 0, len(fills))
	seen := make(map[int64]bool, len(fills))
	for _, f := range fills {
		if f.Tid <= 0 || seen[f.Tid] {
			continue
		}
		seen[f.Tid] = true
		tids = append(tids, f.Tid)
	}
	if len(tids) == 0 {
		return nil, false, nil
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM copy_configs WHERE id=$1 FOR UPDATE`, cfg.ID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, domain.NewError(domain.ErrCodeNotFound, "config not found")
		}
		return nil, false, err
	}

	existing := map[int64]bool{}
	rows, err := tx.Query(ctx, `SELECT tid FROM copy_signal_fills WHERE config_id=$1 AND tid = ANY($2)`, cfg.ID, tids)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var tid int64
		if err := rows.Scan(&tid); err != nil {
			rows.Close()
			return nil, false, err
		}
		existing[tid] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	newFills := make([]FillIntent, 0, len(fills))
	added := make(map[int64]bool, len(fills))
	var totalSize, totalNotional float64
	var startPosition float64
	first := true
	for _, f := range fills {
		if f.Tid <= 0 || existing[f.Tid] || added[f.Tid] {
			continue
		}
		added[f.Tid] = true
		if first {
			startPosition = f.StartPosition
			first = false
		}
		newFills = append(newFills, f)
		totalSize += f.Size
		totalNotional += f.Size * f.Price
	}
	if len(newFills) == 0 || totalSize <= 0 || totalNotional <= 0 {
		return nil, false, nil
	}
	vwap := totalNotional / totalSize

	var epoch, groupSeq int
	if err := tx.QueryRow(ctx, `SELECT current_epoch FROM paper_accounts WHERE id=$1`, cfg.PaperAccountID).Scan(&epoch); err != nil {
		return nil, false, err
	}
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(group_seq), -1) + 1
		FROM copy_signals WHERE config_id=$1 AND source_oid=$2`, cfg.ID, oid).Scan(&groupSeq); err != nil {
		return nil, false, err
	}

	var sig *CopySignal
	for _, f := range newFills {
		row := tx.QueryRow(ctx, `
			INSERT INTO copy_signals (config_id, account_id, source_tid, source_oid, coin, side, size, price, dir,
				status, epoch, group_seq, trader_vwap, trader_start_position, trader_fill_size)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'PENDING',$10,$11,$12,$13,$14)
			ON CONFLICT (config_id, source_tid, coin) DO NOTHING
			RETURNING id, config_id, account_id, source_tid, coin, side, size, price, dir, status, reason, created_at, executed_at`,
			cfg.ID, cfg.PaperAccountID, f.Tid, oid, coin, side, totalSize, vwap, dir,
			epoch, groupSeq, vwap, startPosition, totalSize)
		var scanErr error
		sig, scanErr = scanSignal(row)
		if scanErr == nil {
			break
		}
		if !errors.Is(scanErr, pgx.ErrNoRows) {
			return nil, false, scanErr
		}
		sig = nil
	}
	if sig == nil {
		return nil, false, nil
	}
	for _, f := range newFills {
		if _, err := tx.Exec(ctx, `
			INSERT INTO copy_signal_fills (signal_id, config_id, tid, coin, side, size, price)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (config_id, tid) DO NOTHING`,
			sig.ID, cfg.ID, f.Tid, coin, side, f.Size, f.Price); err != nil {
			return nil, false, err
		}
	}
	_ = wallet // Group identity is fully carried by config/coin/side/oid.
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}
	return sig, true, nil
}

func scanSignal(row rowScanner) (*CopySignal, error) {
	s := &CopySignal{}
	if err := row.Scan(&s.ID, &s.ConfigID, &s.AccountID, &s.SourceTid, &s.Coin, &s.Side, &s.Size, &s.Price,
		&s.Dir, &s.Status, &s.Reason, &s.CreatedAt, &s.ExecutedAt); err != nil {
		return nil, err
	}
	return s, nil
}

func (r *Repository) GetSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT s.id, s.config_id, s.account_id, s.source_tid, s.coin, s.side, s.size, s.price,
		       s.dir, s.status, s.reason, s.created_at, s.executed_at, c.user_id
		FROM copy_signals s JOIN copy_configs c ON c.id=s.config_id
		WHERE s.id=$1`, signalID)
	s := &signalRecord{}
	if err := row.Scan(&s.ID, &s.ConfigID, &s.AccountID, &s.SourceTid, &s.Coin, &s.Side, &s.Size, &s.Price,
		&s.Dir, &s.Status, &s.Reason, &s.CreatedAt, &s.ExecutedAt, &s.UserID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "signal not found")
		}
		return nil, err
	}
	if s.UserID != userID {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not your signal")
	}
	return &s.CopySignal, nil
}

func (r *Repository) ConfigSignals(ctx context.Context, userID, configID uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error) {
	if _, err := r.GetConfig(ctx, userID, configID); err != nil {
		return nil, 0, err
	}
	where := "config_id=$1"
	args := []any{configID}
	if status != "" {
		where += fmt.Sprintf(" AND status=$%d", len(args)+1)
		args = append(args, status)
	}
	offset := (page - 1) * pageSize
	query := fmt.Sprintf(`
		SELECT id, config_id, account_id, source_tid, coin, side, size, price, dir, status, reason, created_at, executed_at
		FROM copy_signals WHERE %s
		ORDER BY created_at DESC, id ASC
		LIMIT $%d OFFSET $%d`, where, len(args)+1, len(args)+2)
	args = append(args, pageSize, offset)
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*CopySignal{}
	for rows.Next() {
		sig, err := scanSignal(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, sig)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	countArgs := []any{configID}
	countWhere := "config_id=$1"
	if status != "" {
		countWhere += " AND status=$2"
		countArgs = append(countArgs, status)
	}
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM copy_signals WHERE `+countWhere, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (r *Repository) ListSignals(ctx context.Context, userID uuid.UUID, accountID *uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error) {
	where := "c.user_id=$1"
	args := []any{userID}
	if accountID != nil {
		where += fmt.Sprintf(" AND s.account_id=$%d", len(args)+1)
		args = append(args, *accountID)
	}
	if status != "" {
		where += fmt.Sprintf(" AND s.status=$%d", len(args)+1)
		args = append(args, status)
	}
	offset := (page - 1) * pageSize
	query := fmt.Sprintf(`
		SELECT s.id, s.config_id, s.account_id, s.source_tid, s.coin, s.side, s.size, s.price,
		       s.dir, s.status, s.reason, s.created_at, s.executed_at
		FROM copy_signals s JOIN copy_configs c ON c.id=s.config_id
		WHERE %s ORDER BY s.created_at DESC, s.id ASC
		LIMIT $%d OFFSET $%d`, where, len(args)+1, len(args)+2)
	args = append(args, pageSize, offset)
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*CopySignal{}
	for rows.Next() {
		sig, err := scanSignal(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, sig)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	countArgs := []any{userID}
	countWhere := "c.user_id=$1"
	if accountID != nil {
		countWhere += " AND s.account_id=$2"
		countArgs = append(countArgs, *accountID)
	}
	if status != "" {
		countWhere += fmt.Sprintf(" AND s.status=$%d", len(countArgs)+1)
		countArgs = append(countArgs, status)
	}
	var total int
	if err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM copy_signals s JOIN copy_configs c ON c.id=s.config_id
		WHERE `+countWhere, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (r *Repository) ExpirePendingSignals(ctx context.Context, olderThan time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
		UPDATE copy_signals SET status='EXPIRED', reason='expired'
		WHERE status='PENDING' AND created_at < $1`, olderThan)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// GetSignalForCallback loads a signal without user scoping (callback auth is
// HMAC, not JWT).
func (r *Repository) GetSignalForCallback(ctx context.Context, signalID uuid.UUID) (*CopySignal, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, config_id, account_id, source_tid, coin, side, size, price, dir, status, reason, created_at, executed_at
		FROM copy_signals WHERE id=$1`, signalID)
	sig, err := scanSignal(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "signal not found")
		}
		return nil, err
	}
	return sig, nil
}

// ExecuteSignal runs one copy in a single transaction with row locks
// (contract §4.5 / §6). Idempotent: a non-PENDING signal is returned as-is.
func (r *Repository) ExecuteSignal(ctx context.Context, signalID uuid.UUID, feeRate, mmr float64, marks MarkPriceProvider) (*CopySignal, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Lock the signal row and short-circuit non-pending states.
	sig, err := scanSignal(tx.QueryRow(ctx, `
		SELECT id, config_id, account_id, source_tid, coin, side, size, price, dir, status, reason, created_at, executed_at
		FROM copy_signals WHERE id=$1 FOR UPDATE`, signalID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "signal not found")
		}
		return nil, err
	}
	if sig.Status != SignalPending {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return sig, nil
	}

	// 2. Lock the config + account.
	cfg, err := scanConfig(tx.QueryRow(ctx, `
		SELECT `+configColumns+`
		FROM copy_configs c JOIN venues v ON v.id=c.venue_id
		WHERE c.id=$1 FOR UPDATE`, sig.ConfigID))
	if err != nil {
		return nil, err
	}
	acct, err := scanAccount(tx.QueryRow(ctx, `SELECT `+accountColumns+` FROM paper_accounts WHERE id=$1 FOR UPDATE`, sig.AccountID))
	if err != nil {
		return nil, err
	}

	if !cfg.Enabled {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonConfigDisabled, false)
	}
	if acct.Status != AccountStatusActive {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonAccountArchived, false)
	}
	if acct.CurrentEpoch >= 2 {
		return executeSignalV2(ctx, r, tx, sig, cfg, acct, marks, mmr)
	}

	// 3. Lock open positions.
	positions, err := loadOpenPositions(ctx, tx, acct.ID)
	if err != nil {
		return nil, err
	}

	// 3a. Best-effort lazy liquidation against an available mark source.
	cash := acct.CashBalance
	if marks != nil {
		for _, p := range positions {
			if p.LiquidationPrice == nil {
				continue
			}
			mark, ok := marks.MarkPrice(ctx, p.Coin)
			if !ok {
				continue
			}
			breached := (p.Side == SideLong && mark <= *p.LiquidationPrice) || (p.Side == SideShort && mark >= *p.LiquidationPrice)
			if !breached {
				continue
			}
			exit := *p.LiquidationPrice
			notional := exit * p.Size
			fee := Fee(notional, feeRate)
			realized := RealizedPnL(p.Side, p.EntryPrice, exit, p.Size, fee)
			cash += realized
			if err := closePosition(ctx, tx, p.ID, realized); err != nil {
				return nil, err
			}
		}
		positions, err = loadOpenPositions(ctx, tx, acct.ID)
		if err != nil {
			return nil, err
		}
	}

	// 4. Hedge decision.
	decision := DecideHedge(sig.Dir, sig.Side, sig.Size, positions, acct.HedgeMode)
	if decision.Skip {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, decision.Reason, false)
	}

	markMap := map[string]float64{}
	if marks != nil {
		for _, p := range positions {
			if m, ok := marks.MarkPrice(ctx, p.Coin); ok {
				markMap[p.Coin] = m
			}
		}
	}
	equity := Equity(cash, positions, markMap)

	if decision.Open {
		leverage := acct.Leverage
		if cfg.LeverageOverride != nil {
			leverage = *cfg.LeverageOverride
		}
		target := TargetNotional(cfg.SizingMode, cfg.SizingValue, sig.Size, sig.Price, equity, cfg.MaxNotionalUSD)
		qty := Qty(target, sig.Price)
		if qty <= epsilon {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonInvalidSignal, false)
		}
		notional := qty * sig.Price
		margin := Margin(notional, leverage)
		if margin > FreeMargin(equity, positions)+epsilon {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonInsufficientMargin, false)
		}
		fee := Fee(notional, feeRate)
		if cash-fee < -epsilon {
			return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonInsufficientMargin, false)
		}
		if err := applyOpen(ctx, tx, acct.ID, sig, decision.TargetSide, qty, sig.Price, leverage, mmr, positions); err != nil {
			return nil, err
		}
		if err := insertFill(ctx, tx, acct.ID, cfg.ID, sig, qty, sig.Price, notional, fee, 0); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE paper_accounts SET cash_balance=$2, updated_at=NOW() WHERE id=$1`, acct.ID, cash-fee); err != nil {
			return nil, err
		}
		return r.finishSignal(ctx, tx, sig.ID, SignalExecuted, "", true)
	}

	// Reduce.
	var pos *PaperPosition
	for _, p := range positions {
		if p.Side == decision.TargetSide && p.Status == PositionOpen {
			pos = p
			break
		}
	}
	if pos == nil {
		return r.finishSignal(ctx, tx, sig.ID, SignalSkipped, ReasonNoMatchingPosition, false)
	}
	qty := decision.ReduceSize
	exit := sig.Price
	reduceNotional := qty * exit
	fee := Fee(reduceNotional, feeRate)
	realized := RealizedPnL(pos.Side, pos.EntryPrice, exit, qty, fee)
	cash += realized
	if qty >= pos.Size-epsilon {
		if err := closePosition(ctx, tx, pos.ID, realized); err != nil {
			return nil, err
		}
	} else {
		remaining := pos.Size - qty
		remainingNotional := pos.Notional - reduceNotional
		remainingMargin := Margin(remainingNotional, pos.Leverage)
		if _, err := tx.Exec(ctx, `
			UPDATE paper_positions SET size=$2, notional=$3, margin=$4, realized_pnl=realized_pnl+$5
			WHERE id=$1`, pos.ID, remaining, remainingNotional, remainingMargin, realized); err != nil {
			return nil, err
		}
	}
	if err := insertFill(ctx, tx, acct.ID, cfg.ID, sig, qty, exit, reduceNotional, fee, realized); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE paper_accounts SET cash_balance=$2, updated_at=NOW() WHERE id=$1`, acct.ID, cash); err != nil {
		return nil, err
	}
	return r.finishSignal(ctx, tx, sig.ID, SignalExecuted, "", true)
}

// RejectSignal marks a pending manual signal as rejected and records the actor.
func (r *Repository) RejectSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error) {
	row := r.pool.QueryRow(ctx, `
		UPDATE copy_signals s
		SET status='SKIPPED', reason=$3, action_by=$2, action_at=NOW()
		WHERE s.id=$1 AND s.status='PENDING'
		  AND EXISTS (SELECT 1 FROM copy_configs c WHERE c.id=s.config_id AND c.user_id=$2)
		RETURNING id, config_id, account_id, source_tid, coin, side, size, price, dir, status, reason, created_at, executed_at`,
		signalID, userID, ReasonRejected)
	sig, err := scanSignal(row)
	if err == nil {
		return sig, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return r.GetSignal(ctx, userID, signalID)
}

// RecordSignalAction audits the user who approved/executed a manual signal.
func (r *Repository) RecordSignalAction(ctx context.Context, userID, signalID uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE copy_signals s SET action_by=$2, action_at=NOW()
		WHERE s.id=$1
		  AND EXISTS (SELECT 1 FROM copy_configs c WHERE c.id=s.config_id AND c.user_id=$2)`,
		signalID, userID)
	return err
}

func (r *Repository) finishSignal(ctx context.Context, tx pgx.Tx, signalID uuid.UUID, status, reason string, executed bool) (*CopySignal, error) {
	row := tx.QueryRow(ctx, `
		UPDATE copy_signals
		SET status=$2, reason=NULLIF($3,''), executed_at=CASE WHEN $4 THEN NOW() ELSE NULL END
		WHERE id=$1
		RETURNING id, config_id, account_id, source_tid, coin, side, size, price, dir, status, reason, created_at, executed_at`,
		signalID, status, reason, executed)
	sig, err := scanSignal(row)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return sig, nil
}

func loadOpenPositions(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) ([]*PaperPosition, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, coin, side, size, entry_price, leverage, margin, notional, liquidation_price,
		       status, opened_at, closed_at, realized_pnl
		FROM paper_positions WHERE account_id=$1 AND status='OPEN' ORDER BY id FOR UPDATE`, accountID)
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

func closePosition(ctx context.Context, tx pgx.Tx, id uuid.UUID, realized float64) error {
	_, err := tx.Exec(ctx, `
		UPDATE paper_positions
		SET status='CLOSED', closed_at=NOW(), size=0, notional=0, margin=0,
		    liquidation_price=NULL, realized_pnl=realized_pnl+$2
		WHERE id=$1`, id, realized)
	return err
}

func applyOpen(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, sig *CopySignal, side string, qty, price, leverage, mmr float64, positions []*PaperPosition) error {
	for _, p := range positions {
		if p.Side != side || p.Status != PositionOpen {
			continue
		}
		newSize := p.Size + qty
		newNotional := p.Notional + qty*price
		newEntry := newNotional / newSize
		newMargin := Margin(newNotional, leverage)
		liq := LiquidationPrice(side, newEntry, leverage, mmr)
		_, err := tx.Exec(ctx, `
			UPDATE paper_positions
			SET size=$2, entry_price=$3, leverage=$4, margin=$5, notional=$6, liquidation_price=$7
			WHERE id=$1`, p.ID, newSize, newEntry, leverage, newMargin, newNotional, liq)
		return err
	}
	liq := LiquidationPrice(side, price, leverage, mmr)
	_, err := tx.Exec(ctx, `
		INSERT INTO paper_positions (account_id, coin, side, size, entry_price, leverage, margin, notional, liquidation_price, status, opened_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'OPEN',NOW())
		ON CONFLICT (account_id, epoch, coin, side) WHERE status='OPEN' DO UPDATE SET
		    size=EXCLUDED.size, entry_price=EXCLUDED.entry_price, leverage=EXCLUDED.leverage,
		    margin=EXCLUDED.margin, notional=EXCLUDED.notional, liquidation_price=EXCLUDED.liquidation_price,
		    status='OPEN', opened_at=NOW(), closed_at=NULL, realized_pnl=0`,
		accountID, sig.Coin, side, qty, price, leverage, Margin(qty*price, leverage), qty*price, liq)
	return err
}

func insertFill(ctx context.Context, tx pgx.Tx, accountID, configID uuid.UUID, sig *CopySignal, qty, price, notional, fee, realized float64) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO paper_fills (account_id, config_id, signal_id, source_tid, source_wallet, coin, side, dir, size, price, notional, fee, realized_pnl)
		VALUES ($1,$2,$3,$4,(SELECT wallet_address FROM copy_configs WHERE id=$2),$5,$6,$7,$8,$9,$10,$11,$12)`,
		accountID, configID, sig.ID, sig.SourceTid, sig.Coin, sig.Side, sig.Dir, qty, price, notional, fee, realized)
	return err
}

// TelegramChatForUser resolves the active Telegram chat for a user so the
// manual-copy button can be delivered (no-op when not linked).
func (r *Repository) TelegramChatForUser(ctx context.Context, userID uuid.UUID) (int64, string, bool, error) {
	var chatID int64
	var locale string
	err := r.pool.QueryRow(ctx, `
		SELECT chat_id, COALESCE(locale,'vi') FROM telegram_bindings
		WHERE user_id=$1 AND status='active' LIMIT 1`, userID).Scan(&chatID, &locale)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, "", false, nil
		}
		return 0, "", false, err
	}
	return chatID, locale, true, nil
}
