package state

import (
	"context"
	"fmt"
	"math"
)

// InternalAccount is the strategy-side account snapshot compared during the
// mandatory live reconciliation gate (contract §6.1/§6.3).
type InternalAccount struct {
	Symbol      string
	PositionQty float64
	Balance     float64
	Equity      float64
}

// Reconciler must pass before a live session may trade/resume. Returning an
// error (see ErrReconciliationMismatch) fails the session.
type Reconciler interface {
	Reconcile(ctx context.Context, session *Session, internal InternalAccount) error
}

// ExchangePositionSource returns the exchange-side signed position quantity
// for the session's instrument. Tests inject fakes; no real network is used.
type ExchangePositionSource interface {
	Position(ctx context.Context, session *Session) (float64, error)
}

// PositionReconciler compares the internal strategy position with the
// exchange position (reconciliation mismatch test SBOT-U-52 / clean SBOT-U-53).
type PositionReconciler struct {
	Source    ExchangePositionSource
	Tolerance float64
}

// Reconcile implements Reconciler.
func (r PositionReconciler) Reconcile(ctx context.Context, session *Session, internal InternalAccount) error {
	if r.Source == nil {
		return fmt.Errorf("%w: exchange position source not configured", ErrNotConfigured)
	}
	extQty, err := r.Source.Position(ctx, session)
	if err != nil {
		return fmt.Errorf("state: fetch exchange position: %w", err)
	}
	tol := r.Tolerance
	if tol == 0 {
		tol = 1e-9
	}
	if math.IsNaN(extQty) || math.Abs(extQty-internal.PositionQty) > tol {
		return fmt.Errorf("%w: internal position %g != exchange position %g",
			ErrReconciliationMismatch, internal.PositionQty, extQty)
	}
	return nil
}
