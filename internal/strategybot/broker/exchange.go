package broker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/execution"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

// Errors returned by ExchangeBroker.
var (
	ErrSymbolMismatch       = errors.New("broker: intent symbol does not match session binding")
	ErrGatewayNotConfigured = errors.New("broker: exchange gateway is not configured")
)

// ExchangeBinding is the session-level binding used to expand a symbol-level
// intent into internal/execution legs (contract v1.3 §6).
type ExchangeBinding struct {
	TenantID           uuid.UUID
	StrategyID         uuid.UUID
	StrategyInstanceID uuid.UUID
	SessionID          uuid.UUID
	VenueID            uuid.UUID
	InstrumentID       uuid.UUID
	VenueAccountID     uuid.UUID
	Symbol             string
	Mode               string // PAPER | LIVE_MANUAL | LIVE_AUTO
}

// LegRequest is one execution leg derived from the session binding.
type LegRequest struct {
	VenueAccountID uuid.UUID
	InstrumentID   uuid.UUID
	Side           string // BUY | SELL
	Quantity       float64
	Price          float64
}

// ExchangeOrderRequest is the gateway request for one strategy intent.
type ExchangeOrderRequest struct {
	TenantID           uuid.UUID
	StrategyID         uuid.UUID
	StrategyInstanceID uuid.UUID
	SessionID          uuid.UUID
	Mode               string
	Symbol             string
	ClientOrderID      string
	IdempotencyKey     string
	Legs               []LegRequest
}

// FillNotification is a live/simulated fill returned by the exchange gateway.
type FillNotification struct {
	ExecutionID   uuid.UUID `json:"execution_id,omitempty"`
	ClientOrderID string    `json:"client_order_id"`
	Symbol        string    `json:"symbol"`
	Side          string    `json:"side"`
	Qty           float64   `json:"qty"`
	Price         float64   `json:"price"`
	Fee           float64   `json:"fee"`
	TS            int64     `json:"ts"`
}

// ExchangeOrderResult is the gateway acknowledgement.
type ExchangeOrderResult struct {
	ExecutionID   uuid.UUID
	ClientOrderID string
	Status        string // ACCEPTED | FILLED | REJECTED
	Reason        string
	Fills         []FillNotification
}

// ExchangeGateway is the execution pipeline seam used by ExchangeBroker.
// *ExecutionServiceGateway is the production adapter over internal/execution;
// tests inject fakes without network/DB.
type ExchangeGateway interface {
	SubmitOrder(ctx context.Context, req ExchangeOrderRequest) (*ExchangeOrderResult, error)
}

// ExchangeCancelGateway is optionally implemented by gateways that can cancel
// an in-flight execution.
type ExchangeCancelGateway interface {
	CancelOrder(ctx context.Context, executionID uuid.UUID) error
}

// ExecutionService is the subset of *execution.Service used by
// ExecutionServiceGateway (testable with a fake).
type ExecutionService interface {
	CreateExecution(ctx context.Context, tenantID uuid.UUID, req *execution.CreateExecutionRequest) (*execution.Execution, error)
	SubmitExecution(ctx context.Context, id uuid.UUID) error
	GetExecution(ctx context.Context, id uuid.UUID) (*execution.Execution, error)
	CancelExecution(ctx context.Context, id uuid.UUID) error
}

// ExecutionServiceGateway adapts *execution.Service to ExchangeGateway,
// mapping symbol-level intents to execution.ExecutionIntent legs and driving
// the existing CREATED→…→FILLED/COMPLETED pipeline.
type ExecutionServiceGateway struct {
	Service ExecutionService
}

// NewExecutionServiceGateway wraps an execution service.
func NewExecutionServiceGateway(svc ExecutionService) *ExecutionServiceGateway {
	return &ExecutionServiceGateway{Service: svc}
}

// SubmitOrder implements ExchangeGateway.
func (g *ExecutionServiceGateway) SubmitOrder(ctx context.Context, req ExchangeOrderRequest) (*ExchangeOrderResult, error) {
	if g == nil || g.Service == nil {
		return nil, ErrGatewayNotConfigured
	}
	mode := execution.ExecutionMode(strings.ToUpper(strings.TrimSpace(req.Mode)))
	if mode == "" {
		mode = execution.ExecutionModePaper
	}
	intent := execution.ExecutionIntent{StrategyID: req.StrategyID}
	for _, leg := range req.Legs {
		intent.Legs = append(intent.Legs, execution.IntentLeg{
			VenueAccountID: leg.VenueAccountID,
			InstrumentID:   leg.InstrumentID,
			Side:           execution.Side(leg.Side),
			Quantity:       leg.Quantity,
			Price:          leg.Price,
		})
	}
	exec, err := g.Service.CreateExecution(ctx, req.TenantID, &execution.CreateExecutionRequest{
		StrategyInstanceID: req.StrategyInstanceID,
		ExecutionMode:      mode,
		Intent:             intent,
		ClientOrderID:      req.ClientOrderID,
	})
	if err != nil {
		return nil, err
	}
	if err := g.Service.SubmitExecution(ctx, exec.ID); err != nil {
		return nil, err
	}
	status := "ACCEPTED"
	if updated, gerr := g.Service.GetExecution(ctx, exec.ID); gerr == nil && updated != nil {
		switch updated.Status {
		case execution.ExecutionStatusCompleted:
			status = "FILLED"
		case execution.ExecutionStatusFailed, execution.ExecutionStatusCanceled:
			status = "REJECTED"
		}
	}
	return &ExchangeOrderResult{
		ExecutionID:   exec.ID,
		ClientOrderID: req.ClientOrderID,
		Status:        status,
	}, nil
}

// CancelOrder implements ExchangeCancelGateway.
func (g *ExecutionServiceGateway) CancelOrder(ctx context.Context, executionID uuid.UUID) error {
	if g == nil || g.Service == nil {
		return ErrGatewayNotConfigured
	}
	return g.Service.CancelExecution(ctx, executionID)
}

// ExchangeBroker is the P3 ExecutionAdapter for live sessions. It expands a
// symbol-level intent into one execution leg using the session binding and
// enforces idempotency by idempotency key / client order id.
type ExchangeBroker struct {
	Binding ExchangeBinding
	Gateway ExchangeGateway
	OnFill  func(ctx context.Context, n FillNotification)

	mu          sync.Mutex
	byIdemKey   map[string]*ExchangeOrderResult
	byOrderID   map[string]*ExchangeOrderResult
	byClientRef map[string]*ExchangeOrderResult
	seq         int64
}

var (
	_ ExecutionAdapter           = (*ExchangeBroker)(nil)
	_ IdempotentExecutionAdapter = (*ExchangeBroker)(nil)
	_ CancellableAdapter         = (*ExchangeBroker)(nil)
)

// NewExchangeBroker creates a live exchange broker for one session binding.
func NewExchangeBroker(binding ExchangeBinding, gateway ExchangeGateway) *ExchangeBroker {
	return &ExchangeBroker{
		Binding:     binding,
		Gateway:     gateway,
		byIdemKey:   map[string]*ExchangeOrderResult{},
		byOrderID:   map[string]*ExchangeOrderResult{},
		byClientRef: map[string]*ExchangeOrderResult{},
	}
}

func (b *ExchangeBroker) bindingTag() string {
	switch {
	case b.Binding.SessionID != uuid.Nil:
		return b.Binding.SessionID.String()[:8]
	case b.Binding.StrategyID != uuid.Nil:
		return b.Binding.StrategyID.String()[:8]
	default:
		return "bot"
	}
}

// SubmitIntent implements ExecutionAdapter.
func (b *ExchangeBroker) SubmitIntent(ctx context.Context, intent abi.Intent) (SubmitResult, error) {
	return b.SubmitIntentWithIDs(ctx, intent, "", "")
}

// SubmitIntentWithIDs implements IdempotentExecutionAdapter. Empty ids are
// derived deterministically from the intent's client_ref (or a sequence).
func (b *ExchangeBroker) SubmitIntentWithIDs(ctx context.Context, intent abi.Intent, clientOrderID, idempotencyKey string) (SubmitResult, error) {
	if err := intent.Validate(); err != nil {
		return SubmitResult{}, err
	}
	if b.Gateway == nil {
		return SubmitResult{}, ErrGatewayNotConfigured
	}
	if b.Binding.VenueAccountID == uuid.Nil || b.Binding.InstrumentID == uuid.Nil {
		return SubmitResult{}, errors.New("broker: exchange binding requires venue_account_id and instrument_id")
	}
	if b.Binding.Symbol != "" && intent.Symbol != b.Binding.Symbol {
		return SubmitResult{Accepted: false, Reason: ErrSymbolMismatch.Error()}, nil
	}

	b.mu.Lock()
	if clientOrderID == "" {
		if intent.ClientRef != "" {
			clientOrderID = fmt.Sprintf("sbot-%s-%s", b.bindingTag(), intent.ClientRef)
		} else {
			b.seq++
			clientOrderID = fmt.Sprintf("sbot-%s-%06d", b.bindingTag(), b.seq)
		}
	}
	if idempotencyKey == "" {
		idempotencyKey = clientOrderID
	}
	if existing := b.lookupLocked(clientOrderID, idempotencyKey); existing != nil {
		b.mu.Unlock()
		return SubmitResult{Accepted: existing.Status != "REJECTED", Reason: existing.Reason, ClientOrderID: existing.ClientOrderID}, nil
	}
	b.mu.Unlock()

	execSide := "BUY"
	if intent.Side == abi.SideSell {
		execSide = "SELL"
	}
	price := 0.0
	if intent.Type == abi.IntentTypeLimit {
		price = intent.LimitPrice
	}
	req := ExchangeOrderRequest{
		TenantID:           b.Binding.TenantID,
		StrategyID:         b.Binding.StrategyID,
		StrategyInstanceID: b.Binding.StrategyInstanceID,
		SessionID:          b.Binding.SessionID,
		Mode:               b.Binding.Mode,
		Symbol:             intent.Symbol,
		ClientOrderID:      clientOrderID,
		IdempotencyKey:     idempotencyKey,
		Legs: []LegRequest{{
			VenueAccountID: b.Binding.VenueAccountID,
			InstrumentID:   b.Binding.InstrumentID,
			Side:           execSide,
			Quantity:       intent.Quantity,
			Price:          price,
		}},
	}
	res, err := b.Gateway.SubmitOrder(ctx, req)
	if err != nil {
		return SubmitResult{}, err
	}
	if res == nil {
		return SubmitResult{}, errors.New("broker: exchange gateway returned nil result")
	}
	if res.ClientOrderID == "" {
		res.ClientOrderID = clientOrderID
	}
	if res.Status == "REJECTED" {
		return SubmitResult{Accepted: false, Reason: res.Reason, ClientOrderID: res.ClientOrderID}, nil
	}
	stored := *res
	b.mu.Lock()
	b.byIdemKey[idempotencyKey] = &stored
	b.byOrderID[clientOrderID] = &stored
	if res.ClientOrderID != "" {
		b.byOrderID[res.ClientOrderID] = &stored
	}
	if intent.ClientRef != "" {
		b.byClientRef[intent.ClientRef] = &stored
	}
	b.mu.Unlock()

	for i := range res.Fills {
		if res.Fills[i].ClientOrderID == "" || res.Fills[i].ClientOrderID != res.ClientOrderID {
			res.Fills[i].ClientOrderID = res.ClientOrderID
		}
		if res.Fills[i].ExecutionID == uuid.Nil {
			res.Fills[i].ExecutionID = res.ExecutionID
		}
		b.HandleFill(ctx, res.Fills[i])
	}
	return SubmitResult{Accepted: true, ClientOrderID: res.ClientOrderID}, nil
}

func (b *ExchangeBroker) lookupLocked(clientOrderID, idempotencyKey string) *ExchangeOrderResult {
	if res, ok := b.byIdemKey[idempotencyKey]; ok {
		return res
	}
	if res, ok := b.byOrderID[clientOrderID]; ok {
		return res
	}
	return nil
}

// HandleFill forwards a live fill notification to OnFill (when configured).
func (b *ExchangeBroker) HandleFill(ctx context.Context, fill FillNotification) {
	if fill.ClientOrderID == "" {
		b.mu.Lock()
		for _, res := range b.byOrderID {
			if res.ExecutionID == fill.ExecutionID && fill.ExecutionID != uuid.Nil {
				fill.ClientOrderID = res.ClientOrderID
				break
			}
		}
		b.mu.Unlock()
	}
	if fill.Symbol == "" {
		fill.Symbol = b.Binding.Symbol
	}
	if b.OnFill != nil {
		b.OnFill(ctx, fill)
	}
}

// CancelIntent implements CancellableAdapter using the last execution linked
// to clientRef.
func (b *ExchangeBroker) CancelIntent(ctx context.Context, clientRef string) bool {
	if clientRef == "" {
		return false
	}
	cancelGateway, ok := b.Gateway.(ExchangeCancelGateway)
	if !ok {
		return false
	}
	b.mu.Lock()
	res := b.byClientRef[clientRef]
	if res == nil {
		res = b.byOrderID[clientRef]
	}
	b.mu.Unlock()
	if res == nil || res.ExecutionID == uuid.Nil {
		return false
	}
	return cancelGateway.CancelOrder(ctx, res.ExecutionID) == nil
}

// OrderCount returns the number of distinct accepted idempotency keys tracked
// by the broker (test/idempotency observability).
func (b *ExchangeBroker) OrderCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.byIdemKey)
}
