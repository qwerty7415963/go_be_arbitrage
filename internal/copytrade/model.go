package copytrade

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// Accounts.
const (
	AccountStatusActive   = "ACTIVE"
	AccountStatusArchived = "ARCHIVED"
)

// Trigger modes.
const (
	TriggerAuto   = "AUTO"
	TriggerManual = "MANUAL"
)

// Sizing modes.
const (
	SizingFixed     = "FIXED"
	SizingPctEquity = "PCT_EQUITY"
	SizingRatio     = "RATIO"
)

// Signal statuses.
const (
	SignalPending  = "PENDING"
	SignalExecuted = "EXECUTED"
	SignalSkipped  = "SKIPPED"
	SignalFailed   = "FAILED"
	SignalExpired  = "EXPIRED"
)

// Signal directions (contract §3: lowercase open/close).
const (
	DirOpen  = "open"
	DirClose = "close"
)

// Position sides.
const (
	SideLong  = "LONG"
	SideShort = "SHORT"

	PositionOpen   = "OPEN"
	PositionClosed = "CLOSED"
)

// Skip reasons (contract §4.4 / §5).
const (
	ReasonOppositePositionOpen = "opposite_position_open"
	ReasonNoMatchingPosition   = "no_matching_position"
	ReasonInsufficientMargin   = "insufficient_margin"
	ReasonInvalidSignal        = "invalid_signal"
	ReasonLiquidated           = "liquidated"
	ReasonAccountArchived      = "account_archived"
	ReasonConfigDisabled       = "config_disabled"

	// v2 structured reasons
	ReasonPriceWorse         = "PRICE_WORSE_THAN_TRADER"
	ReasonNoPositionBaseline = "NO_POSITION_BASELINE"
	ReasonDustBelowStep      = "DUST_BELOW_STEP"
	ReasonConfigContribution = "CONFIG_CONTRIBUTION_EXCEEDED"
	ReasonOrderBudget        = "ORDER_BUDGET_EXHAUSTED"
	ReasonCancelByReset      = "CANCELLED_BY_RESET"
	ReasonRejected           = "rejected"
	ReasonRiskExposure       = "RISK_EXPOSURE"
	ReasonRiskCoinNotional   = "RISK_COIN_NOTIONAL"
	ReasonRiskMaxPositions   = "RISK_MAX_POSITIONS"
	ReasonRiskMarkStale      = "RISK_MARK_STALE"
	ReasonRiskMaxNotional    = "MAX_NOTIONAL_PER_SIGNAL"
	ReasonRiskMaxPositionNtl = "MAX_NOTIONAL_PER_POSITION"
	ReasonRiskPaused         = "RISK_PAUSED"
	ReasonRiskDailyLoss      = "RISK_DAILY_LOSS"
	ReasonRiskDrawdown       = "RISK_DRAWDOWN"
	ReasonWindingDown        = "CONFIG_WINDING_DOWN"
	ReasonSourceUnavailable  = "SOURCE_UNAVAILABLE"
)

// PaperAccountSummary is the account overview row (contract §8).
type PaperAccountSummary struct {
	ID            uuid.UUID   `json:"id"`
	Name          string      `json:"name"`
	Equity        float64     `json:"equity"`
	CashBalance   float64     `json:"cash_balance"`
	UnrealizedPnL float64     `json:"unrealized_pnl"`
	RealizedPnL   float64     `json:"realized_pnl"`
	Leverage      float64     `json:"leverage"`
	HedgeMode     bool        `json:"hedge_mode"`
	Status        string      `json:"status"`
	OpenPositions int         `json:"open_positions"`
	CreatedAt     time.Time   `json:"created_at"`
	ResetAt       *time.Time  `json:"reset_at"`
	Risk          AccountRisk `json:"risk"`
}

// AccountRisk is the D8 account-level limit and pause state.
type AccountRisk struct {
	Enabled            bool       `json:"enabled"`
	MaxExposurePct     *float64   `json:"max_exposure_pct"`
	MaxCoinNotionalPct *float64   `json:"max_coin_notional_pct"`
	MaxOpenPositions   *int       `json:"max_open_positions"`
	DailyLossPct       *float64   `json:"daily_loss_pct"`
	DrawdownPct        *float64   `json:"drawdown_pct"`
	PausedBy           *string    `json:"paused_by"`
	PausedAt           *time.Time `json:"paused_at"`
	DayStartEquity     *float64   `json:"day_start_equity"`
	DayKey             *string    `json:"day_key"`
	PeakEquity         *float64   `json:"peak_equity"`
}

// UpdateRiskRequest is PATCH /v1/copy/accounts/:id/risk. A zero limit clears
// the limit (null); paused_by="" resumes the account.
type UpdateRiskRequest struct {
	Enabled            *bool    `json:"enabled"`
	MaxExposurePct     *float64 `json:"max_exposure_pct"`
	MaxCoinNotionalPct *float64 `json:"max_coin_notional_pct"`
	MaxOpenPositions   *int     `json:"max_open_positions"`
	DailyLossPct       *float64 `json:"daily_loss_pct"`
	DrawdownPct        *float64 `json:"drawdown_pct"`
	PausedBy           *string  `json:"paused_by"`
}

// ClosePositionRequest is POST /v1/copy/accounts/:id/positions/:positionId/close.
type ClosePositionRequest struct {
	Size *float64 `json:"size"`
}

// AccountEpochSummary is one row of GET /v1/copy/accounts/:id/history.
type AccountEpochSummary struct {
	Epoch           int        `json:"epoch"`
	StartedAt       *time.Time `json:"started_at"`
	EndedAt         *time.Time `json:"ended_at"`
	ResetAt         *time.Time `json:"reset_at"`
	StartingBalance *float64   `json:"starting_balance"`
	EquityBefore    *float64   `json:"equity_before"`
	RealizedPnL     float64    `json:"realized_pnl"`
	Fees            float64    `json:"fees"`
	Fills           int        `json:"fills"`
	IsCurrent       bool       `json:"is_current"`
}

// FeeSchedule is the account-scoped copy taker/maker fee (N10).
type FeeSchedule struct {
	TakerBps int `json:"taker_bps"`
	MakerBps int `json:"maker_bps"`
}

// UpdateFeeScheduleRequest is PATCH /v1/copy/accounts/:id/fees.
type UpdateFeeScheduleRequest struct {
	TakerBps *int `json:"taker_bps"`
	MakerBps *int `json:"maker_bps"`
}

// PaperAccountDetail embeds the summary plus the open/closed positions.
type PaperAccountDetail struct {
	PaperAccountSummary
	Positions []*PaperPosition `json:"positions"`
}

// PaperPosition is one paper ledger position (contract §8).
type PaperPosition struct {
	ID               uuid.UUID  `json:"id"`
	Coin             string     `json:"coin"`
	Side             string     `json:"side"`
	Size             float64    `json:"size"`
	EntryPrice       float64    `json:"entry_price"`
	Leverage         float64    `json:"leverage"`
	Margin           float64    `json:"margin"`
	Notional         float64    `json:"notional"`
	LiquidationPrice *float64   `json:"liquidation_price"`
	UnrealizedPnL    float64    `json:"unrealized_pnl"`
	RealizedPnL      float64    `json:"realized_pnl"`
	Status           string     `json:"status"`
	OpenedAt         time.Time  `json:"opened_at"`
	ClosedAt         *time.Time `json:"closed_at"`
}

// PaperFill is one paper ledger fill (contract §8).
type PaperFill struct {
	ID           uuid.UUID `json:"id"`
	Coin         string    `json:"coin"`
	Side         string    `json:"side"`
	Dir          string    `json:"dir"`
	Size         float64   `json:"size"`
	Price        float64   `json:"price"`
	Notional     float64   `json:"notional"`
	Fee          float64   `json:"fee"`
	RealizedPnL  float64   `json:"realized_pnl"`
	SourceWallet *string   `json:"source_wallet"`
	SourceTid    *int64    `json:"source_tid"`
	Kind         string    `json:"kind"`
	CreatedAt    time.Time `json:"created_at"`
}

// CopyConfig is one trader→account copy configuration (contract §8).
type CopyConfig struct {
	ID                     uuid.UUID `json:"id"`
	PaperAccountID         uuid.UUID `json:"paper_account_id"`
	Venue                  string    `json:"venue"`
	WalletAddress          string    `json:"wallet_address"`
	TriggerMode            string    `json:"trigger_mode"`
	SizingMode             string    `json:"sizing_mode"`
	SizingValue            float64   `json:"sizing_value"`
	MaxNotionalUSD         float64   `json:"max_notional_usd"`
	MaxNotionalPerSignal   float64   `json:"max_notional_per_signal"`
	MaxNotionalPerPosition float64   `json:"max_notional_per_position"`
	LeverageOverride       *float64  `json:"leverage_override"`
	Enabled                bool      `json:"enabled"`
	EntryGuard             string    `json:"entry_guard"`
	ExistingPositionsMode  string    `json:"existing_positions_mode"`
	GroupWindowMS          int       `json:"group_window_ms"`
	OverCapacity           bool      `json:"over_capacity"`
	WindingDown            bool      `json:"winding_down"`
	SourceState            *string   `json:"source_state"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"updated_at"`
}

const (
	GuardStrictValue = "strict"
	GuardOffValue    = "off"

	ExistingPositionsNewOnly = "new_only"
)

// CopySignal is one copy attempt and doubles as the activity feed (contract §8).
type CopySignal struct {
	ID         uuid.UUID    `json:"id"`
	ConfigID   uuid.UUID    `json:"config_id"`
	AccountID  uuid.UUID    `json:"account_id"`
	SourceTid  int64        `json:"source_tid"`
	Coin       string       `json:"coin"`
	Side       string       `json:"side"`
	Size       float64      `json:"size"`
	Price      float64      `json:"price"`
	Dir        string       `json:"dir"`
	Status     string       `json:"status"`
	Reason     *string      `json:"reason"`
	CreatedAt  time.Time    `json:"created_at"`
	ExecutedAt *time.Time   `json:"executed_at"`
	Fills      []SignalFill `json:"fills,omitempty"`
}

// SignalFill is one component fill of a D9 grouped signal.
type SignalFill struct {
	TID   int64     `json:"tid"`
	Coin  string    `json:"coin"`
	Side  string    `json:"side"`
	Size  float64   `json:"size"`
	Price float64   `json:"price"`
	At    time.Time `json:"created_at"`
}

// CreateAccountRequest is POST /v1/copy/accounts.
type CreateAccountRequest struct {
	Name            string  `json:"name"`
	StartingBalance float64 `json:"starting_balance"`
	Leverage        float64 `json:"leverage"`
	HedgeMode       bool    `json:"hedge_mode"`
}

// ResetAccountRequest is the optional body for POST /v1/copy/accounts/:id/reset.
type ResetAccountRequest struct {
	IdempotencyKey string   `json:"idempotency_key"`
	KeepConfigs    *bool    `json:"keep_configs"`
	KeepHistory    *bool    `json:"keep_history"`
	StartingEquity *float64 `json:"starting_equity"`
	ConfirmName    string   `json:"confirm_name"`
}

// UpdateAccountRequest is PATCH /v1/copy/accounts/:id (all optional).
type UpdateAccountRequest struct {
	Name      *string  `json:"name"`
	Leverage  *float64 `json:"leverage"`
	HedgeMode *bool    `json:"hedge_mode"`
	Status    *string  `json:"status"`
}

// CreateConfigRequest is POST /v1/copy/configs.
type CreateConfigRequest struct {
	PaperAccountID         uuid.UUID `json:"paper_account_id"`
	Venue                  string    `json:"venue"`
	WalletAddress          string    `json:"wallet_address"`
	TriggerMode            string    `json:"trigger_mode"`
	SizingMode             string    `json:"sizing_mode"`
	SizingValue            float64   `json:"sizing_value"`
	MaxNotionalUSD         *float64  `json:"max_notional_usd"`
	MaxNotionalPerSignal   *float64  `json:"max_notional_per_signal"`
	MaxNotionalPerPosition *float64  `json:"max_notional_per_position"`
	LeverageOverride       *float64  `json:"leverage_override"`
	EntryGuard             string    `json:"entry_guard"`
	ExistingPositionsMode  string    `json:"existing_positions_mode"`
	GroupWindowMS          *int      `json:"group_window_ms"`
}

// UpdateConfigRequest is PATCH /v1/copy/configs/:id (all optional).
type UpdateConfigRequest struct {
	PaperAccountID         *uuid.UUID `json:"paper_account_id"`
	TriggerMode            *string    `json:"trigger_mode"`
	SizingMode             *string    `json:"sizing_mode"`
	SizingValue            *float64   `json:"sizing_value"`
	MaxNotionalUSD         *float64   `json:"max_notional_usd"`
	MaxNotionalPerSignal   *float64   `json:"max_notional_per_signal"`
	MaxNotionalPerPosition *float64   `json:"max_notional_per_position"`
	LeverageOverride       *float64   `json:"leverage_override"`
	Enabled                *bool      `json:"enabled"`
	EntryGuard             *string    `json:"entry_guard"`
	ExistingPositionsMode  *string    `json:"existing_positions_mode"`
	GroupWindowMS          *int       `json:"group_window_ms"`
}

// FillIntent is a normalized notify fill intent (position_opened/closed).
type FillIntent struct {
	Wallet        string
	Coin          string
	Side          string
	Dir           string
	Size          float64
	Price         float64
	Tid           int64
	Oid           int64
	StartPosition float64
}

// CallbackRequest is POST /v1/copy/telegram/callback.
type CallbackRequest struct {
	SignalID string `json:"signal_id"`
	Token    string `json:"token"`
}

func (r CreateAccountRequest) Validate() error {
	name := strings.TrimSpace(r.Name)
	if name == "" {
		return domain.NewError(domain.ErrCodeValidation, "name is required")
	}
	if r.StartingBalance <= 0 {
		return domain.NewError(domain.ErrCodeValidation, "starting_balance must be > 0")
	}
	if r.Leverage < 1 || r.Leverage > 50 {
		return domain.NewError(domain.ErrCodeValidation, "leverage must be in [1, 50]")
	}
	return nil
}

func (r UpdateAccountRequest) Validate() error {
	if r.Name != nil && strings.TrimSpace(*r.Name) == "" {
		return domain.NewError(domain.ErrCodeValidation, "name must not be empty")
	}
	if r.Leverage != nil && (*r.Leverage < 1 || *r.Leverage > 50) {
		return domain.NewError(domain.ErrCodeValidation, "leverage must be in [1, 50]")
	}
	if r.Status != nil && *r.Status != AccountStatusActive && *r.Status != AccountStatusArchived {
		return domain.NewError(domain.ErrCodeValidation, "invalid status")
	}
	return nil
}

func (r CreateConfigRequest) Validate() error {
	if r.PaperAccountID == uuid.Nil {
		return domain.NewError(domain.ErrCodeValidation, "paper_account_id is required")
	}
	if strings.TrimSpace(r.Venue) == "" {
		return domain.NewError(domain.ErrCodeValidation, "venue is required")
	}
	wallet := strings.TrimSpace(r.WalletAddress)
	if wallet == "" {
		return domain.NewError(domain.ErrCodeValidation, "wallet_address is required")
	}
	if wallet != strings.ToLower(wallet) {
		return domain.NewError(domain.ErrCodeValidation, "wallet_address must be lowercase")
	}
	if r.TriggerMode != TriggerAuto && r.TriggerMode != TriggerManual {
		return domain.NewError(domain.ErrCodeValidation, "trigger_mode must be AUTO or MANUAL")
	}
	if !validSizingMode(r.SizingMode) {
		return domain.NewError(domain.ErrCodeValidation, "sizing_mode must be FIXED, PCT_EQUITY, or RATIO")
	}
	if err := validateSizingValue(r.SizingMode, r.SizingValue); err != nil {
		return err
	}
	if r.MaxNotionalUSD != nil && *r.MaxNotionalUSD < 0 {
		return domain.NewError(domain.ErrCodeValidation, "max_notional_usd must be >= 0")
	}
	if r.MaxNotionalPerSignal != nil && *r.MaxNotionalPerSignal < 0 {
		return domain.NewError(domain.ErrCodeValidation, "max_notional_per_signal must be >= 0")
	}
	if r.MaxNotionalPerPosition != nil && *r.MaxNotionalPerPosition < 0 {
		return domain.NewError(domain.ErrCodeValidation, "max_notional_per_position must be >= 0")
	}
	if r.EntryGuard != "" && r.EntryGuard != GuardStrictValue && r.EntryGuard != GuardOffValue {
		return domain.NewError(domain.ErrCodeValidation, "entry_guard must be strict or off")
	}
	if r.ExistingPositionsMode != "" && r.ExistingPositionsMode != ExistingPositionsNewOnly {
		return domain.NewError(domain.ErrCodeValidation, "existing_positions_mode must be new_only")
	}
	if r.GroupWindowMS != nil && !validGroupWindow(*r.GroupWindowMS) {
		return domain.NewError(domain.ErrCodeValidation, "group_window_ms must be 0, 250, 500 or 1000")
	}
	if r.LeverageOverride != nil && (*r.LeverageOverride < 1 || *r.LeverageOverride > 50) {
		return domain.NewError(domain.ErrCodeValidation, "leverage_override must be in [1, 50]")
	}
	return nil
}

func validGroupWindow(ms int) bool {
	return ms == 0 || ms == 250 || ms == 500 || ms == 1000
}

func (r ClosePositionRequest) Validate() error {
	if r.Size != nil && (*r.Size <= 0 || math.IsNaN(*r.Size) || math.IsInf(*r.Size, 0)) {
		return domain.NewError(domain.ErrCodeValidation, "size must be > 0")
	}
	return nil
}

func (r UpdateFeeScheduleRequest) Validate() error {
	if r.TakerBps != nil && (*r.TakerBps < 0 || *r.TakerBps > 1000) {
		return domain.NewError(domain.ErrCodeValidation, "taker_bps must be in [0,1000]")
	}
	if r.MakerBps != nil && (*r.MakerBps < 0 || *r.MakerBps > 1000) {
		return domain.NewError(domain.ErrCodeValidation, "maker_bps must be in [0,1000]")
	}
	return nil
}

func (r ResetAccountRequest) Validate() error {
	if r.StartingEquity != nil && *r.StartingEquity <= 0 {
		return domain.NewError(domain.ErrCodeValidation, "starting_equity must be > 0")
	}
	return nil
}

func (r UpdateRiskRequest) Validate() error {
	limits := map[string]struct {
		value *float64
		max   float64
	}{
		"max_exposure_pct":      {r.MaxExposurePct, 1000},
		"max_coin_notional_pct": {r.MaxCoinNotionalPct, 1000},
		"daily_loss_pct":        {r.DailyLossPct, 100},
		"drawdown_pct":          {r.DrawdownPct, 100},
	}
	for name, limit := range limits {
		if limit.value == nil {
			continue
		}
		if *limit.value < 0 || *limit.value > limit.max {
			return domain.NewError(domain.ErrCodeValidation,
				fmt.Sprintf("%s must be between 0 and %g", name, limit.max))
		}
	}
	if r.MaxOpenPositions != nil && (*r.MaxOpenPositions < 0 || *r.MaxOpenPositions > 1000) {
		return domain.NewError(domain.ErrCodeValidation, "max_open_positions must be between 0 and 1000")
	}
	if r.PausedBy != nil {
		switch *r.PausedBy {
		case "", "manual", "daily_loss", "drawdown":
		default:
			return domain.NewError(domain.ErrCodeValidation, "invalid paused_by")
		}
	}
	return nil
}

func (r UpdateConfigRequest) Validate() error {
	if r.TriggerMode != nil && *r.TriggerMode != TriggerAuto && *r.TriggerMode != TriggerManual {
		return domain.NewError(domain.ErrCodeValidation, "trigger_mode must be AUTO or MANUAL")
	}
	if r.SizingMode != nil && !validSizingMode(*r.SizingMode) {
		return domain.NewError(domain.ErrCodeValidation, "sizing_mode must be FIXED, PCT_EQUITY, or RATIO")
	}
	if r.SizingValue != nil {
		mode := ""
		if r.SizingMode != nil {
			mode = *r.SizingMode
		}
		if mode == "" {
			// Mode unknown here; only the generic > 0 guard applies. When
			// mode is unchanged the service re-validates against the stored
			// mode before persisting.
			if *r.SizingValue <= 0 {
				return domain.NewError(domain.ErrCodeValidation, "sizing_value must be > 0")
			}
		} else if err := validateSizingValue(mode, *r.SizingValue); err != nil {
			return err
		}
	}
	if r.MaxNotionalUSD != nil && *r.MaxNotionalUSD < 0 {
		return domain.NewError(domain.ErrCodeValidation, "max_notional_usd must be >= 0")
	}
	if r.MaxNotionalPerSignal != nil && *r.MaxNotionalPerSignal < 0 {
		return domain.NewError(domain.ErrCodeValidation, "max_notional_per_signal must be >= 0")
	}
	if r.MaxNotionalPerPosition != nil && *r.MaxNotionalPerPosition < 0 {
		return domain.NewError(domain.ErrCodeValidation, "max_notional_per_position must be >= 0")
	}
	if r.EntryGuard != nil && *r.EntryGuard != GuardStrictValue && *r.EntryGuard != GuardOffValue {
		return domain.NewError(domain.ErrCodeValidation, "entry_guard must be strict or off")
	}
	if r.ExistingPositionsMode != nil && *r.ExistingPositionsMode != ExistingPositionsNewOnly {
		return domain.NewError(domain.ErrCodeValidation, "existing_positions_mode must be new_only")
	}
	if r.GroupWindowMS != nil && !validGroupWindow(*r.GroupWindowMS) {
		return domain.NewError(domain.ErrCodeValidation, "group_window_ms must be 0, 250, 500 or 1000")
	}
	if r.LeverageOverride != nil && (*r.LeverageOverride < 1 || *r.LeverageOverride > 50) {
		return domain.NewError(domain.ErrCodeValidation, "leverage_override must be in [1, 50]")
	}
	return nil
}

func validSizingMode(mode string) bool {
	return mode == SizingFixed || mode == SizingPctEquity || mode == SizingRatio
}

func validateSizingValue(mode string, value float64) error {
	switch mode {
	case SizingFixed, SizingRatio:
		if value <= 0 {
			return domain.NewError(domain.ErrCodeValidation, "sizing_value must be > 0")
		}
	case SizingPctEquity:
		if value <= 0 || value > 100 {
			return domain.NewError(domain.ErrCodeValidation, "sizing_value must be in (0, 100] for PCT_EQUITY")
		}
	}
	return nil
}
