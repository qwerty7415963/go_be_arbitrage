package broker_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/execution"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
)

type fakeExchangeGateway struct {
	requests []broker.ExchangeOrderRequest
	result   *broker.ExchangeOrderResult
	err      error
	byClient map[string]*broker.ExchangeOrderResult
	calls    int
	canceled []uuid.UUID
}

func (g *fakeExchangeGateway) SubmitOrder(_ context.Context, req broker.ExchangeOrderRequest) (*broker.ExchangeOrderResult, error) {
	g.calls++
	g.requests = append(g.requests, req)
	if g.err != nil {
		return nil, g.err
	}
	if g.byClient != nil {
		if existing, ok := g.byClient[req.ClientOrderID]; ok {
			return existing, nil
		}
	}
	if g.result != nil {
		cp := *g.result
		if cp.ClientOrderID == "" {
			cp.ClientOrderID = req.ClientOrderID
		}
		if g.byClient != nil {
			g.byClient[req.ClientOrderID] = &cp
		}
		return &cp, nil
	}
	res := &broker.ExchangeOrderResult{ExecutionID: uuid.New(), ClientOrderID: req.ClientOrderID, Status: "ACCEPTED"}
	if g.byClient != nil {
		g.byClient[req.ClientOrderID] = res
	}
	return res, nil
}

func (g *fakeExchangeGateway) CancelOrder(_ context.Context, executionID uuid.UUID) error {
	g.canceled = append(g.canceled, executionID)
	return nil
}

func testExchangeBinding() broker.ExchangeBinding {
	return broker.ExchangeBinding{
		TenantID:       uuid.New(),
		StrategyID:     uuid.New(),
		SessionID:      uuid.New(),
		VenueID:        uuid.New(),
		InstrumentID:   uuid.New(),
		VenueAccountID: uuid.New(),
		Symbol:         "BTCUSDT",
		Mode:           "LIVE_AUTO",
	}
}

func TestExchangeBroker_MapsIntentToLegsAndDeliversFills(t *testing.T) {
	binding := testExchangeBinding()
	gw := &fakeExchangeGateway{result: &broker.ExchangeOrderResult{
		ExecutionID: uuid.New(),
		Status:      "FILLED",
		Fills: []broker.FillNotification{{
			ClientOrderID: "ignored", Symbol: "BTCUSDT", Side: "buy", Qty: 0.25, Price: 100.5, Fee: 0.05, TS: 1700000000000,
		}},
	}}
	b := broker.NewExchangeBroker(binding, gw)
	var fills []broker.FillNotification
	b.OnFill = func(_ context.Context, n broker.FillNotification) { fills = append(fills, n) }

	intent := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 0.25, ClientRef: "s-1"}
	res, err := b.SubmitIntent(context.Background(), intent)
	if err != nil || !res.Accepted {
		t.Fatalf("SubmitIntent: res=%+v err=%v", res, err)
	}
	wantCID := "sbot-" + binding.SessionID.String()[:8] + "-s-1"
	if res.ClientOrderID != wantCID {
		t.Fatalf("client order id=%q want %q", res.ClientOrderID, wantCID)
	}
	if len(gw.requests) != 1 {
		t.Fatalf("gateway requests=%d want 1", len(gw.requests))
	}
	req := gw.requests[0]
	if req.ClientOrderID != wantCID || req.IdempotencyKey != wantCID || req.Mode != "LIVE_AUTO" || req.SessionID != binding.SessionID {
		t.Fatalf("request metadata mismatch: %+v", req)
	}
	if len(req.Legs) != 1 {
		t.Fatalf("legs=%d want 1", len(req.Legs))
	}
	leg := req.Legs[0]
	if leg.VenueAccountID != binding.VenueAccountID || leg.InstrumentID != binding.InstrumentID ||
		leg.Side != "BUY" || leg.Quantity != 0.25 || leg.Price != 0 {
		t.Fatalf("leg mapping mismatch: %+v", leg)
	}
	if len(fills) != 1 || fills[0].Qty != 0.25 || fills[0].Price != 100.5 || fills[0].ClientOrderID != wantCID {
		t.Fatalf("OnFill notifications=%+v", fills)
	}

	// Limit sell maps side/price.
	sell := abi.Intent{Type: "limit", Side: "sell", Symbol: "BTCUSDT", Quantity: 1, LimitPrice: 105, ClientRef: "s-2"}
	if _, err := b.SubmitIntent(context.Background(), sell); err != nil {
		t.Fatalf("limit sell: %v", err)
	}
	last := gw.requests[len(gw.requests)-1].Legs[0]
	if last.Side != "SELL" || last.Price != 105 {
		t.Fatalf("limit leg=%+v", last)
	}

	// Symbol mismatch is rejected without calling the gateway.
	bad := abi.Intent{Type: "market", Side: "buy", Symbol: "ETHUSDT", Quantity: 1}
	res, err = b.SubmitIntent(context.Background(), bad)
	if err != nil || res.Accepted || !strings.Contains(res.Reason, "symbol") {
		t.Fatalf("symbol mismatch: res=%+v err=%v", res, err)
	}
}

func TestExchangeBroker_ClientOrderAndIdempotencyDedup(t *testing.T) {
	binding := testExchangeBinding()
	gw := &fakeExchangeGateway{result: &broker.ExchangeOrderResult{ExecutionID: uuid.New(), Status: "ACCEPTED"}}
	b := broker.NewExchangeBroker(binding, gw)
	fillCalls := 0
	b.OnFill = func(context.Context, broker.FillNotification) { fillCalls++ }
	intent := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 0.1, ClientRef: "s-1"}
	first, err := b.SubmitIntentWithIDs(context.Background(), intent, "cid-1", "idem-1")
	if err != nil || !first.Accepted {
		t.Fatalf("first submit: %+v err=%v", first, err)
	}
	second, err := b.SubmitIntentWithIDs(context.Background(), intent, "cid-1", "idem-1")
	if err != nil || !second.Accepted {
		t.Fatalf("retry submit: %+v err=%v", second, err)
	}
	// Same client order id under a different idempotency key is still deduped.
	third, err := b.SubmitIntentWithIDs(context.Background(), intent, "cid-1", "idem-other")
	if err != nil || !third.Accepted {
		t.Fatalf("duplicate client order id: %+v err=%v", third, err)
	}
	if gw.calls != 1 {
		t.Fatalf("gateway calls=%d want 1 (idempotent replay)", gw.calls)
	}
	if b.OrderCount() != 1 {
		t.Fatalf("order count=%d want 1", b.OrderCount())
	}
	if fillCalls != 0 {
		t.Fatalf("fill callback should only fire for actual fills")
	}
	if b.CancelIntent(context.Background(), "unknown-ref") {
		t.Fatalf("cancel unknown ref should be false")
	}
	if !b.CancelIntent(context.Background(), "s-1") {
		t.Fatalf("cancel linked ref should succeed")
	}
	if len(gw.canceled) != 1 {
		t.Fatalf("cancel calls=%d want 1", len(gw.canceled))
	}
}

func TestExchangeBroker_GatewayErrorNotCached(t *testing.T) {
	binding := testExchangeBinding()
	gw := &fakeExchangeGateway{err: errors.New("exchange down")}
	b := broker.NewExchangeBroker(binding, gw)
	intent := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 0.1, ClientRef: "s-1"}
	if _, err := b.SubmitIntent(context.Background(), intent); err == nil {
		t.Fatalf("expected gateway error")
	}
	if b.OrderCount() != 0 {
		t.Fatalf("failed submit must not be cached")
	}
	gw.err = nil
	gw.result = &broker.ExchangeOrderResult{ExecutionID: uuid.New(), Status: "ACCEPTED"}
	res, err := b.SubmitIntent(context.Background(), intent)
	if err != nil || !res.Accepted {
		t.Fatalf("retry after error: %+v err=%v", res, err)
	}
	if gw.calls != 2 {
		t.Fatalf("gateway calls=%d want 2", gw.calls)
	}
}

type fakeExecService struct {
	createdReq *execution.CreateExecutionRequest
	tenantID   uuid.UUID
	submitted  []uuid.UUID
	execs      map[uuid.UUID]*execution.Execution
}

func (f *fakeExecService) CreateExecution(_ context.Context, tenantID uuid.UUID, req *execution.CreateExecutionRequest) (*execution.Execution, error) {
	f.tenantID = tenantID
	f.createdReq = req
	exec := &execution.Execution{ID: uuid.New(), TenantID: tenantID, StrategyInstanceID: req.StrategyInstanceID, ExecutionMode: req.ExecutionMode, Status: execution.ExecutionStatusCreated}
	if f.execs == nil {
		f.execs = map[uuid.UUID]*execution.Execution{}
	}
	f.execs[exec.ID] = exec
	return exec, nil
}

func (f *fakeExecService) SubmitExecution(_ context.Context, id uuid.UUID) error {
	f.submitted = append(f.submitted, id)
	if exec := f.execs[id]; exec != nil {
		exec.Status = execution.ExecutionStatusCompleted
	}
	return nil
}

func (f *fakeExecService) GetExecution(_ context.Context, id uuid.UUID) (*execution.Execution, error) {
	return f.execs[id], nil
}

func (f *fakeExecService) CancelExecution(_ context.Context, id uuid.UUID) error { return nil }

func TestExecutionServiceGateway_MapsToExecutionIntent(t *testing.T) {
	svc := &fakeExecService{}
	gw := broker.NewExecutionServiceGateway(svc)
	binding := testExchangeBinding()
	binding.StrategyInstanceID = uuid.New()
	b := broker.NewExchangeBroker(binding, gw)
	intent := abi.Intent{Type: "limit", Side: "sell", Symbol: "BTCUSDT", Quantity: 0.5, LimitPrice: 102.5, ClientRef: "s-1"}
	res, err := b.SubmitIntent(context.Background(), intent)
	if err != nil || !res.Accepted {
		t.Fatalf("SubmitIntent via execution gateway: %+v err=%v", res, err)
	}
	if svc.createdReq == nil {
		t.Fatalf("execution service not called")
	}
	if svc.tenantID != binding.TenantID || svc.createdReq.StrategyInstanceID != binding.StrategyInstanceID || svc.createdReq.ExecutionMode != execution.ExecutionModeLiveAuto {
		t.Fatalf("execution request mapping mismatch: %+v", svc.createdReq)
	}
	if svc.createdReq.ClientOrderID != res.ClientOrderID {
		t.Fatalf("client order id not forwarded: %q vs %q", svc.createdReq.ClientOrderID, res.ClientOrderID)
	}
	if len(svc.createdReq.Intent.Legs) != 1 {
		t.Fatalf("execution legs=%d want 1", len(svc.createdReq.Intent.Legs))
	}
	leg := svc.createdReq.Intent.Legs[0]
	if leg.VenueAccountID != binding.VenueAccountID || leg.InstrumentID != binding.InstrumentID || leg.Side != execution.SideSell || leg.Quantity != 0.5 || leg.Price != 102.5 {
		t.Fatalf("execution leg mismatch: %+v", leg)
	}
	if len(svc.submitted) != 1 {
		t.Fatalf("SubmitExecution calls=%d want 1", len(svc.submitted))
	}
	if b.OrderCount() != 1 {
		t.Fatalf("order count=%d want 1", b.OrderCount())
	}
}
