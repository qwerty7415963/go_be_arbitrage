package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
)

// BuildOutboxEntry creates a deterministic outbox entry for an intent:
// idempotency_key is session-scoped + client_order_id, payload is the canonical
// intent JSON (contract §6.2).
func BuildOutboxEntry(sessionID uuid.UUID, clientOrderID string, intent abi.Intent) (*OutboxEntry, error) {
	if sessionID == uuid.Nil {
		return nil, errors.New("state: outbox entry requires session_id")
	}
	if clientOrderID == "" {
		return nil, errors.New("state: outbox entry requires client_order_id")
	}
	payload, err := abi.MarshalIntent(intent)
	if err != nil {
		return nil, fmt.Errorf("state: marshal outbox intent: %w", err)
	}
	return &OutboxEntry{
		ID:             uuid.New(),
		SessionID:      sessionID,
		IdempotencyKey: sessionID.String() + ":" + clientOrderID,
		ClientOrderID:  clientOrderID,
		Payload:        payload,
		Status:         OutboxPending,
		Attempts:       0,
		CreatedAt:      time.Now().UTC(),
	}, nil
}

// DispatchResult summarizes one dispatcher pass.
type DispatchResult struct {
	Sent      int
	Retried   int
	Failed    int
	LastError error
}

// Dispatcher drains PENDING strategy_intent_outbox rows through an
// ExecutionAdapter. Retrying an entry reuses the same idempotency key and
// client order id; adapters implementing broker.IdempotentExecutionAdapter get
// both explicitly (SBOT-U-54/U-55).
type Dispatcher struct {
	Store       SessionStore
	Broker      broker.ExecutionAdapter
	MaxAttempts int
	Now         func() time.Time
	// OwnerID optionally scopes dispatch to one owner's sessions (nil = all
	// pending outbox rows for the background worker).
	OwnerID *uuid.UUID
}

// DispatchOnce sends up to limit pending outbox entries (optionally scoped to
// one session when sessionID is non-nil). Store failures return an error;
// per-entry broker failures increment attempts and are retried later.
func (d *Dispatcher) DispatchOnce(ctx context.Context, sessionID *uuid.UUID, limit int) (DispatchResult, error) {
	var res DispatchResult
	if d == nil || d.Store == nil || d.Broker == nil {
		return res, ErrNotConfigured
	}
	if limit <= 0 {
		limit = 100
	}
	maxAttempts := d.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	nowFn := d.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	entries, err := d.Store.ListPendingOutbox(ctx, d.OwnerID, sessionID, limit)
	if err != nil {
		return res, err
	}
	for _, entry := range entries {
		intent, perr := abi.ParseIntent(entry.Payload)
		if perr != nil {
			res.LastError = perr
			if ferr := d.recordFailure(ctx, entry, maxAttempts, &res, perr); ferr != nil {
				return res, ferr
			}
			continue
		}
		var submitRes broker.SubmitResult
		if idem, ok := d.Broker.(broker.IdempotentExecutionAdapter); ok {
			submitRes, err = idem.SubmitIntentWithIDs(ctx, intent, entry.ClientOrderID, entry.IdempotencyKey)
		} else {
			intent.ClientRef = entry.ClientOrderID
			submitRes, err = d.Broker.SubmitIntent(ctx, intent)
		}
		if err == nil && submitRes.Accepted {
			if markErr := d.Store.MarkOutboxSent(ctx, entry.ID, nowFn().UTC()); markErr != nil {
				res.LastError = markErr
				return res, markErr
			}
			res.Sent++
			continue
		}
		if err == nil {
			if submitRes.Reason != "" {
				err = errors.New(submitRes.Reason)
			} else {
				err = errors.New("state: execution adapter rejected intent")
			}
		}
		res.LastError = err
		if ferr := d.recordFailure(ctx, entry, maxAttempts, &res, err); ferr != nil {
			return res, ferr
		}
	}
	return res, nil
}

func (d *Dispatcher) recordFailure(ctx context.Context, entry OutboxEntry, maxAttempts int, res *DispatchResult, cause error) error {
	attempts, err := d.Store.IncrementOutboxAttempts(ctx, entry.ID)
	if err != nil {
		return err
	}
	if attempts >= maxAttempts {
		if err := d.Store.MarkOutboxFailed(ctx, entry.ID); err != nil {
			return err
		}
		res.Failed++
		return nil
	}
	res.Retried++
	if res.LastError == nil {
		res.LastError = cause
	}
	return nil
}
