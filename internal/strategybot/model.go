package strategybot

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Contract v1.2 §4.8 enums.
const (
	StatusDraft    = "DRAFT"
	StatusCompiled = "COMPILED"
	StatusDisabled = "DISABLED"

	ModePaper      = "PAPER"
	ModeLiveManual = "LIVE_MANUAL"
	ModeLiveAuto   = "LIVE_AUTO"

	RunStatusPending   = "PENDING"
	RunStatusRunning   = "RUNNING"
	RunStatusCompleted = "COMPLETED"
	RunStatusFailed    = "FAILED"

	FeeModelVenue       = "venue"
	SlippageModelBps    = "bps"
	SlippageModelImpact = "impact"
)

// MaxBacktestBars bounds a synchronous P1 backtest (contract §4.8).
const MaxBacktestBars = 20000

// CreateStrategyRequest is the POST /v1/bot/strategies body.
type CreateStrategyRequest struct {
	Name   string             `json:"name" binding:"required"`
	Symbol string             `json:"symbol" binding:"required"`
	Source string             `json:"source" binding:"required"`
	Params map[string]float64 `json:"params,omitempty"`
}

// UpdateStrategyRequest is the PUT /v1/bot/strategies/:id body. All fields are
// optional; at least one must be provided.
type UpdateStrategyRequest struct {
	Name   *string             `json:"name,omitempty"`
	Symbol *string             `json:"symbol,omitempty"`
	Source *string             `json:"source,omitempty"`
	Params *map[string]float64 `json:"params,omitempty"`
}

// BacktestRequest is the POST /v1/bot/strategies/:id/backtest body
// (contract v1.2 §4.4).
type BacktestRequest struct {
	StrategyID    *uuid.UUID `json:"strategy_id,omitempty"`
	VenueID       uuid.UUID  `json:"venue_id"`
	InstrumentID  uuid.UUID  `json:"instrument_id"`
	Symbol        string     `json:"symbol"`
	Timeframe     string     `json:"timeframe"`
	From          time.Time  `json:"from"`
	To            time.Time  `json:"to"`
	InitialEquity float64    `json:"initial_equity"`
	FeeModel      string     `json:"fee_model,omitempty"`
	SlippageModel string     `json:"slippage_model,omitempty"`
	SlippageBps   *float64   `json:"slippage_bps,omitempty"`
}

// BacktestMetrics is the metrics block of BacktestResult (contract §4.4).
type BacktestMetrics struct {
	TotalReturn  float64 `json:"total_return"`
	WinRate      float64 `json:"win_rate"`
	ProfitFactor float64 `json:"profit_factor"`
	MaxDrawdown  float64 `json:"max_drawdown"`
	Sharpe       float64 `json:"sharpe"`
	TradeCount   int     `json:"trade_count"`
}

// BacktestTrade is one trade row in BacktestResult.
type BacktestTrade struct {
	Seq    int       `json:"seq"`
	TS     time.Time `json:"ts"`
	Symbol string    `json:"symbol"`
	Side   string    `json:"side"`
	Qty    float64   `json:"qty"`
	Price  float64   `json:"price"`
	Fee    float64   `json:"fee"`
	PnL    float64   `json:"pnl"`
}

// BacktestEquityPoint is one equity row in BacktestResult.
type BacktestEquityPoint struct {
	TS     time.Time `json:"ts"`
	Equity float64   `json:"equity"`
}

// BacktestResult is the backtest-run response DTO (contract §4.4).
type BacktestResult struct {
	RunID   uuid.UUID             `json:"run_id"`
	Status  string                `json:"status"`
	Metrics BacktestMetrics       `json:"metrics"`
	Equity  []BacktestEquityPoint `json:"equity"`
	Trades  []BacktestTrade       `json:"trades"`
}

// ArtifactMeta is the compiled artifact metadata returned with strategy detail
// and compile responses (wasm bytes are never returned over HTTP).
type ArtifactMeta struct {
	ID              uuid.UUID `json:"id"`
	StrategyID      uuid.UUID `json:"strategy_id"`
	SHA256          string    `json:"sha256"`
	CompilerVersion string    `json:"compiler_version"`
	SchemaVersion   int       `json:"schema_version"`
	CreatedAt       time.Time `json:"created_at"`
}

// StrategySummary is one row of GET /v1/bot/strategies.
type StrategySummary struct {
	ID         uuid.UUID  `json:"id"`
	TenantID   uuid.UUID  `json:"-"`
	Name       string     `json:"name"`
	Symbol     string     `json:"symbol"`
	Status     string     `json:"status"`
	Mode       string     `json:"mode"`
	ArtifactID *uuid.UUID `json:"artifact_id"`
	CreatedBy  uuid.UUID  `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// StrategyDetail is the GET /v1/bot/strategies/:id response.
type StrategyDetail struct {
	ID         uuid.UUID          `json:"id"`
	TenantID   uuid.UUID          `json:"-"`
	Name       string             `json:"name"`
	Symbol     string             `json:"symbol"`
	Source     string             `json:"source"`
	Params     map[string]float64 `json:"params"`
	Status     string             `json:"status"`
	Mode       string             `json:"mode"`
	ArtifactID *uuid.UUID         `json:"artifact_id"`
	Artifact   *ArtifactMeta      `json:"artifact"`
	CreatedBy  uuid.UUID          `json:"created_by"`
	CreatedAt  time.Time          `json:"created_at"`
	UpdatedAt  time.Time          `json:"updated_at"`
}

// StartSessionRequest is the POST /v1/bot/strategies/:id/start body
// (contract v1.3 §6).
type StartSessionRequest struct {
	Mode           string     `json:"mode" binding:"required"`
	VenueID        uuid.UUID  `json:"venue_id" binding:"required"`
	InstrumentID   uuid.UUID  `json:"instrument_id" binding:"required"`
	VenueAccountID *uuid.UUID `json:"venue_account_id,omitempty"`
}

// SessionCheckpointInfo summarizes the latest persisted checkpoint.
type SessionCheckpointInfo struct {
	SchemaVersion int       `json:"schema_version"`
	EventCursor   int64     `json:"event_cursor"`
	CreatedAt     time.Time `json:"created_at"`
}

// SessionAccountInfo is the latest account/position snapshot of a session.
type SessionAccountInfo struct {
	PositionQty float64 `json:"position_qty"`
	AvgEntry    float64 `json:"avg_entry"`
	RealizedPnL float64 `json:"realized_pnl"`
	Equity      float64 `json:"equity"`
	Balance     float64 `json:"balance"`
	MarkPrice   float64 `json:"mark_price"`
}

// SessionDetail is the session start/stop/get response DTO.
type SessionDetail struct {
	ID             uuid.UUID              `json:"id"`
	StrategyID     uuid.UUID              `json:"strategy_id"`
	TenantID       uuid.UUID              `json:"-"`
	Mode           string                 `json:"mode"`
	Status         string                 `json:"status"`
	VenueID        uuid.UUID              `json:"venue_id"`
	InstrumentID   uuid.UUID              `json:"instrument_id"`
	VenueAccountID *uuid.UUID             `json:"venue_account_id,omitempty"`
	StartedAt      *time.Time             `json:"started_at,omitempty"`
	EndedAt        *time.Time             `json:"ended_at,omitempty"`
	Checkpoint     *SessionCheckpointInfo `json:"checkpoint,omitempty"`
	Account        *SessionAccountInfo    `json:"account,omitempty"`
}

// StrategyBot is the persisted strategy_bots row.
type StrategyBot struct {
	ID         uuid.UUID
	TenantID   uuid.UUID
	Name       string
	Symbol     string
	Source     string
	Params     map[string]float64
	Status     string
	Mode       string
	ArtifactID *uuid.UUID
	CreatedBy  uuid.UUID
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// StrategyArtifact is the persisted strategy_artifacts row.
type StrategyArtifact struct {
	ID              uuid.UUID
	StrategyID      uuid.UUID
	Source          string
	Wasm            []byte
	SHA256          string
	CompilerVersion string
	SchemaVersion   int
	CreatedAt       time.Time
}

// BacktestRun is the persisted backtest_runs row.
type BacktestRun struct {
	ID         uuid.UUID
	StrategyID uuid.UUID
	TenantID   uuid.UUID
	Status     string
	Params     json.RawMessage
	StartedAt  *time.Time
	FinishedAt *time.Time
	Metrics    json.RawMessage
}

func (s *StrategyBot) summary() *StrategySummary {
	if s == nil {
		return nil
	}
	return &StrategySummary{
		ID:         s.ID,
		TenantID:   s.TenantID,
		Name:       s.Name,
		Symbol:     s.Symbol,
		Status:     s.Status,
		Mode:       s.Mode,
		ArtifactID: s.ArtifactID,
		CreatedBy:  s.CreatedBy,
		CreatedAt:  s.CreatedAt,
		UpdatedAt:  s.UpdatedAt,
	}
}

func artifactMeta(a *StrategyArtifact) *ArtifactMeta {
	if a == nil {
		return nil
	}
	return &ArtifactMeta{
		ID:              a.ID,
		StrategyID:      a.StrategyID,
		SHA256:          a.SHA256,
		CompilerVersion: a.CompilerVersion,
		SchemaVersion:   a.SchemaVersion,
		CreatedAt:       a.CreatedAt,
	}
}
