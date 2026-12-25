package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

// CaptureCheckpoint serializes the wasm durable state into a checkpoint row
// (SBOT-U-50).
func CaptureCheckpoint(ctx context.Context, sess *strategywasm.Session, sessionID uuid.UUID, cursor int64) (*Checkpoint, error) {
	if sess == nil {
		return nil, fmt.Errorf("state: nil wasm session")
	}
	raw, err := sess.SerializeState(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: serialize_state: %w", err)
	}
	return &Checkpoint{
		SessionID:     sessionID,
		SchemaVersion: sess.SchemaVersion(),
		State:         raw,
		EventCursor:   cursor,
		CreatedAt:     time.Now().UTC(),
	}, nil
}

// RestoreCheckpoint validates the checkpoint state schema version and restores
// the wasm state. Schema bumps reject old checkpoints (SBOT-U-56).
func RestoreCheckpoint(ctx context.Context, sess *strategywasm.Session, ckpt *Checkpoint) error {
	if sess == nil {
		return fmt.Errorf("state: nil wasm session")
	}
	if ckpt == nil {
		return ErrCheckpointNotFound
	}
	if ckpt.SchemaVersion != sess.SchemaVersion() {
		return fmt.Errorf("%w: checkpoint schema %d != current schema %d",
			ErrSchemaVersionMismatch, ckpt.SchemaVersion, sess.SchemaVersion())
	}
	if err := sess.RestoreState(ctx, ckpt.State); err != nil {
		return fmt.Errorf("state: restore_state: %w", err)
	}
	return nil
}

// NewBarEvent builds a "bar" strategy event.
func NewBarEvent(sessionID uuid.UUID, seq int64, symbol, timeframe string, tsMS int64) (Event, error) {
	payload, err := json.Marshal(BarPayload{Symbol: symbol, Timeframe: timeframe, TS: tsMS})
	if err != nil {
		return Event{}, err
	}
	return Event{SessionID: sessionID, Seq: seq, Type: EventBar, Payload: payload}, nil
}

// NewTickEvent builds a "tick" strategy event from a tick event JSON payload.
func NewTickEvent(sessionID uuid.UUID, seq int64, payload []byte) (Event, error) {
	if !json.Valid(payload) {
		return Event{}, fmt.Errorf("state: tick event payload is not valid JSON")
	}
	return Event{SessionID: sessionID, Seq: seq, Type: EventTick, Payload: append([]byte(nil), payload...)}, nil
}

// NewOrderUpdateEvent builds an "order_update" strategy event.
func NewOrderUpdateEvent(sessionID uuid.UUID, seq int64, payload []byte) (Event, error) {
	if !json.Valid(payload) {
		return Event{}, fmt.Errorf("state: order_update payload is not valid JSON")
	}
	return Event{SessionID: sessionID, Seq: seq, Type: EventOrderUpdate, Payload: append([]byte(nil), payload...)}, nil
}

// NewAccountEvent builds an "account" event carrying the account snapshot.
func NewAccountEvent(sessionID uuid.UUID, seq int64, snap AccountSnapshot) (Event, error) {
	payload, err := json.Marshal(snap)
	if err != nil {
		return Event{}, err
	}
	return Event{SessionID: sessionID, Seq: seq, Type: EventAccount, Payload: payload}, nil
}

// ReplayEvents re-delivers persisted strategy input events (bars, ticks,
// order updates) to a restored wasm session (SBOT-U-51). Account bookkeeping
// events are skipped. Callers must configure the replay session with a
// non-forwarding adapter (see ReplayAdapter) so replay does not duplicate
// orders.
func ReplayEvents(ctx context.Context, sess *strategywasm.Session, events []Event) error {
	if sess == nil {
		return fmt.Errorf("state: nil wasm session")
	}
	for _, ev := range events {
		switch ev.Type {
		case EventBar:
			var p BarPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return fmt.Errorf("state: decode bar event seq %d: %w", ev.Seq, err)
			}
			if err := sess.OnBar(ctx, p.Symbol, p.Timeframe, p.TS); err != nil {
				return fmt.Errorf("state: replay bar seq %d: %w", ev.Seq, err)
			}
		case EventTick:
			if err := sess.OnTick(ctx, ev.Payload); err != nil {
				return fmt.Errorf("state: replay tick seq %d: %w", ev.Seq, err)
			}
		case EventOrderUpdate:
			if err := sess.OnOrderUpdate(ctx, ev.Payload); err != nil {
				return fmt.Errorf("state: replay order_update seq %d: %w", ev.Seq, err)
			}
		case EventAccount:
			// Non-strategy bookkeeping event; state was already restored.
		default:
			return fmt.Errorf("state: unknown event type %q at seq %d", ev.Type, ev.Seq)
		}
	}
	return nil
}

// LatestAccountSnapshot scans events backwards for the newest "account" event.
func LatestAccountSnapshot(events []Event) (AccountSnapshot, bool, error) {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != EventAccount {
			continue
		}
		var snap AccountSnapshot
		if err := json.Unmarshal(events[i].Payload, &snap); err != nil {
			return AccountSnapshot{}, false, fmt.Errorf("state: decode account event seq %d: %w", events[i].Seq, err)
		}
		return snap, true, nil
	}
	return AccountSnapshot{}, false, nil
}

// ReplayAdapter is a non-forwarding broker.ExecutionAdapter used while
// rebuilding state from a checkpoint + events so replayed bars never submit
// duplicate intents. It accepts intents (so client_ref sequences match the
// original run) and records them for optional inspection.
type ReplayAdapter struct {
	Submitted []abi.Intent
}

// ReplayAdapter implements broker.ExecutionAdapter.
var _ broker.ExecutionAdapter = (*ReplayAdapter)(nil)

// SubmitIntent implements broker.ExecutionAdapter.
func (r *ReplayAdapter) SubmitIntent(_ context.Context, intent abi.Intent) (broker.SubmitResult, error) {
	r.Submitted = append(r.Submitted, intent)
	return broker.SubmitResult{Accepted: true}, nil
}
