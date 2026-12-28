// Package state implements P3 durable strategy state: checkpoints, event
// replay, transactional intent outbox and live-session reconciliation gates
// (contract v1.3 §6).
package state

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Session modes (contract §6 / §4.8).
const (
	ModePaper      = "PAPER"
	ModeLiveManual = "LIVE_MANUAL"
	ModeLiveAuto   = "LIVE_AUTO"
)

// Session statuses.
const (
	StatusStarting = "STARTING"
	StatusRunning  = "RUNNING"
	StatusStopped  = "STOPPED"
	StatusFailed   = "FAILED"
)

// Event types stored in strategy_events.
const (
	EventBar         = "bar"
	EventTick        = "tick"
	EventOrderUpdate = "order_update"
	EventAccount     = "account"
)

// Outbox statuses.
const (
	OutboxPending = "PENDING"
	OutboxSent    = "SENT"
	OutboxFailed  = "FAILED"
)

// Errors returned by state helpers.
var (
	ErrSessionNotFound        = errors.New("state: session not found")
	ErrCheckpointNotFound     = errors.New("state: checkpoint not found")
	ErrSchemaVersionMismatch  = errors.New("state: checkpoint schema version mismatch")
	ErrReconciliationMismatch = errors.New("state: reconciliation mismatch")
	ErrNotConfigured          = errors.New("state: not configured")
)

// Session is one strategy_sessions row plus its derived owner (the joining
// strategy_bots.created_by, contract v1.4 §4.9).
type Session struct {
	ID             uuid.UUID
	StrategyID     uuid.UUID
	TenantID       uuid.UUID
	OwnerID        uuid.UUID
	Mode           string
	Status         string
	VenueID        uuid.UUID
	InstrumentID   uuid.UUID
	VenueAccountID *uuid.UUID
	StartedAt      *time.Time
	EndedAt        *time.Time
}

// Checkpoint is one strategy_checkpoints row.
type Checkpoint struct {
	SessionID     uuid.UUID
	SchemaVersion int
	State         []byte
	EventCursor   int64
	CreatedAt     time.Time
}

// Event is one strategy_events row.
type Event struct {
	SessionID uuid.UUID
	Seq       int64
	Type      string
	Payload   json.RawMessage
}

// OutboxEntry is one strategy_intent_outbox row.
type OutboxEntry struct {
	ID             uuid.UUID
	SessionID      uuid.UUID
	IdempotencyKey string
	ClientOrderID  string
	Payload        json.RawMessage
	Status         string
	Attempts       int
	CreatedAt      time.Time
	SentAt         *time.Time
}

// BarPayload is the JSON payload of a "bar" event.
type BarPayload struct {
	Symbol    string `json:"symbol"`
	Timeframe string `json:"timeframe"`
	TS        int64  `json:"ts"`
}

// AccountSnapshot is the persisted mid/end-of-bar account state used for
// reconciliation and PnL/position reporting.
type AccountSnapshot struct {
	Cash        float64 `json:"cash"`
	PositionQty float64 `json:"position_qty"`
	AvgEntry    float64 `json:"avg_entry"`
	RealizedPnL float64 `json:"realized_pnl"`
	Equity      float64 `json:"equity"`
	MarkPrice   float64 `json:"mark_price"`
	LastPrice   float64 `json:"last_price,omitempty"`
}
