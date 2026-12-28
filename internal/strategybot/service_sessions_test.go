package strategybot

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/state"
)

func seedCompiledWith(t *testing.T, wasmName string) (*fakeStore, *StrategyBot, uuid.UUID, uuid.UUID, uuid.UUID, fixtureData) {
	t.Helper()
	store := newFakeStore()
	tenantID, userID := uuid.New(), uuid.New()
	venueID, instrumentID := uuid.New(), uuid.New()
	ds, candles := loadFixtureData(t)
	now := time.Now().UTC()
	b := &StrategyBot{
		ID: uuid.New(), TenantID: tenantID, Name: "sess-" + wasmName, Symbol: ds.Symbol,
		Source: "export function on_init(): i32 { return 0; }", Params: map[string]float64{},
		Status: StatusDraft, Mode: ModePaper, CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
	}
	store.strategies[b.ID] = cloneStrategy(b)
	store.candles[fakeSeriesKey{venueID: venueID, symbol: ds.Symbol, timeframe: ds.Timeframe}] = candles
	svc := NewService(store, &fakeCompiler{artifact: fixtureArtifact(t, wasmName)})
	if _, err := svc.CompileStrategy(context.Background(), b.CreatedBy, b.ID); err != nil {
		t.Fatalf("compile seed: %v", err)
	}
	return store, b, tenantID, venueID, instrumentID, ds
}

type sessionReconciler struct {
	calls        int
	lastInternal state.InternalAccount
	err          error
}

func (r *sessionReconciler) Reconcile(_ context.Context, _ *state.Session, internal state.InternalAccount) error {
	r.calls++
	r.lastInternal = internal
	return r.err
}

type positionSourceFake struct {
	qty float64
	err error
}

func (p positionSourceFake) Position(context.Context, *state.Session) (float64, error) {
	return p.qty, p.err
}

type sessionGateway struct {
	requests   []broker.ExchangeOrderRequest
	orders     map[string]*broker.ExchangeOrderResult
	returnFill bool
	fillPrice  float64
	fillTS     int64
	err        error
}

func (g *sessionGateway) SubmitOrder(_ context.Context, req broker.ExchangeOrderRequest) (*broker.ExchangeOrderResult, error) {
	g.requests = append(g.requests, req)
	if g.err != nil {
		return nil, g.err
	}
	if g.orders == nil {
		g.orders = map[string]*broker.ExchangeOrderResult{}
	}
	if existing, ok := g.orders[req.ClientOrderID]; ok {
		return existing, nil
	}
	res := &broker.ExchangeOrderResult{ExecutionID: uuid.New(), ClientOrderID: req.ClientOrderID, Status: "ACCEPTED"}
	if g.returnFill && len(req.Legs) > 0 {
		res.Status = "FILLED"
		res.Fills = []broker.FillNotification{{
			ExecutionID: res.ExecutionID, ClientOrderID: req.ClientOrderID, Symbol: req.Symbol,
			Side: strings.ToLower(req.Legs[0].Side), Qty: req.Legs[0].Quantity,
			Price: g.fillPrice, Fee: 0, TS: g.fillTS,
		}}
	}
	g.orders[req.ClientOrderID] = res
	return res, nil
}

func TestService_Sessions_PaperLifecycleAndDurableState(t *testing.T) {
	store, b, tenantID, venueID, instrumentID, ds := seedCompiledWith(t, "sma_cross.wasm")
	mem := state.NewMemoryStore()
	svc := NewService(store, &fakeCompiler{}).WithSessionStore(mem)
	ctx := context.Background()

	detail, err := svc.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "PAPER", VenueID: venueID, InstrumentID: instrumentID,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if detail.Status != state.StatusRunning || detail.Checkpoint == nil || detail.Checkpoint.EventCursor != 0 {
		t.Fatalf("started session detail=%+v", detail)
	}
	sessionID := detail.ID

	var lastResult *SessionStepResult
	for i := 0; i <= 80; i++ {
		bar := abi.Candle{
			Open: ds.Candles[i].O, High: ds.Candles[i].H, Low: ds.Candles[i].L,
			Close: ds.Candles[i].C, Volume: ds.Candles[i].V, TS: ds.Candles[i].TS,
		}
		res, err := svc.ProcessSessionBar(ctx, sessionID, ds.Symbol, ds.Timeframe, bar, nil)
		if err != nil {
			t.Fatalf("ProcessSessionBar(%d): %v", i, err)
		}
		// Accounting invariant: equity == balance + position*mark.
		if math.Abs(res.Account.Equity-(res.Account.Balance+res.Account.PositionQty*res.Account.MarkPrice)) > 1e-6 {
			t.Fatalf("bar %d equity invariant broken: %+v", i, res.Account)
		}
		if i == 58 && len(res.Outbox) != 1 {
			t.Fatalf("bar 58 should emit one paper intent, got %d", len(res.Outbox))
		}
		if i == 59 && math.Abs(res.Account.PositionQty+0.1) > 1e-12 {
			t.Fatalf("bar 59 paper fill should open short -0.1, got %v", res.Account.PositionQty)
		}
		if i == 74 && math.Abs(res.Account.PositionQty) > 1e-12 {
			t.Fatalf("bar 74 paper fill should close position, got %v", res.Account.PositionQty)
		}
		lastResult = res
	}
	if lastResult == nil {
		t.Fatalf("no step results")
	}
	if math.Abs(lastResult.Account.PositionQty) > 1e-12 {
		t.Fatalf("final position=%v want 0", lastResult.Account.PositionQty)
	}
	if math.Abs(lastResult.Account.Balance-(DefaultSessionBalance+lastResult.Account.RealizedPnL)) > 1e-6 {
		t.Fatalf("flat balance should equal initial+realized: %+v", lastResult.Account)
	}

	stopped, err := svc.StopSession(ctx, b.CreatedBy, b.ID)
	if err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if stopped.Status != state.StatusStopped || stopped.EndedAt == nil {
		t.Fatalf("stopped detail=%+v", stopped)
	}
	got, err := svc.GetSession(ctx, b.CreatedBy, sessionID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.Status != state.StatusStopped || got.Checkpoint == nil || got.Checkpoint.EventCursor == 0 {
		t.Fatalf("persisted session detail=%+v", got)
	}
	if got.Account == nil || math.Abs(got.Account.PositionQty) > 1e-12 || math.Abs(got.Account.RealizedPnL-lastResult.Account.RealizedPnL) > 1e-9 {
		t.Fatalf("persisted account=%+v want %+v", got.Account, lastResult.Account)
	}
	crossTenant, err := svc.GetSession(ctx, uuid.New(), sessionID)
	if appCode(t, err) != domain.ErrCodeNotFound || crossTenant != nil {
		t.Fatalf("cross-tenant GetSession should be not found: %v", err)
	}
	if _, err := svc.StopSession(ctx, b.CreatedBy, b.ID); err == nil {
		t.Fatalf("second stop should fail (no active session)")
	}

	// Events and outbox persisted; outbox entries marked SENT after paper queueing.
	events, err := mem.ListEventsAfter(ctx, b.CreatedBy, sessionID, 0, 0)
	if err != nil {
		t.Fatalf("ListEventsAfter: %v", err)
	}
	types := map[string]int{}
	for _, ev := range events {
		types[ev.Type]++
	}
	if types[state.EventBar] != 81 || types[state.EventAccount] == 0 || types[state.EventOrderUpdate] == 0 {
		t.Fatalf("event mix unexpected: %v", types)
	}
	outbox, err := mem.ListOutboxBySession(ctx, b.CreatedBy, sessionID, 0)
	if err != nil || len(outbox) != 2 {
		t.Fatalf("outbox=%d err=%v want 2", len(outbox), err)
	}
	for _, o := range outbox {
		if o.Status != state.OutboxSent || o.SentAt == nil {
			t.Fatalf("paper outbox entry not sent: %+v", o)
		}
	}
	ckpt, err := mem.LatestCheckpoint(ctx, b.CreatedBy, sessionID)
	if err != nil || ckpt == nil || len(ckpt.State) == 0 || ckpt.EventCursor != int64(len(events)) {
		t.Fatalf("checkpoint mismatch: %+v err=%v (events=%d)", ckpt, err, len(events))
	}
}

func TestService_Sessions_KillSwitchBlocksAllIntents(t *testing.T) {
	store, b, tenantID, venueID, instrumentID, ds := seedCompiledWith(t, "sma_cross.wasm")
	mem := state.NewMemoryStore()
	engine := risk.NewEngine(risk.DefaultRiskConfig())
	engine.EnableKillSwitch("p3 test")
	svc := NewService(store, &fakeCompiler{}).WithSessionStore(mem).WithRiskEngine(engine)
	ctx := context.Background()
	detail, err := svc.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "PAPER", VenueID: venueID, InstrumentID: instrumentID,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	for i := 0; i <= 80; i++ {
		bar := abi.Candle{Open: ds.Candles[i].O, High: ds.Candles[i].H, Low: ds.Candles[i].L, Close: ds.Candles[i].C, TS: ds.Candles[i].TS}
		res, err := svc.ProcessSessionBar(ctx, detail.ID, ds.Symbol, ds.Timeframe, bar, nil)
		if err != nil {
			t.Fatalf("ProcessSessionBar(%d): %v", i, err)
		}
		if len(res.Outbox) != 0 || res.Account.PositionQty != 0 {
			t.Fatalf("kill switch must block intents at bar %d: outbox=%d pos=%v", i, len(res.Outbox), res.Account.PositionQty)
		}
	}
	n, err := mem.CountOutbox(ctx, b.CreatedBy, detail.ID)
	if err != nil || n != 0 {
		t.Fatalf("kill switch outbox count=%d err=%v want 0", n, err)
	}
	if _, err := svc.StopSession(ctx, b.CreatedBy, b.ID); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
}

func TestService_Sessions_LiveStartReconciliationGate(t *testing.T) {
	store, b, tenantID, venueID, instrumentID, _ := seedCompiledWith(t, "ack_probe.wasm")
	accountID := uuid.New()
	ctx := context.Background()

	// Mismatch reconciler -> session FAILED, never RUNNING.
	bad := &sessionReconciler{err: fmt.Errorf("%w: position differs", state.ErrReconciliationMismatch)}
	var failedID uuid.UUID
	badRec := &captureSessionReconciler{inner: bad, onSession: func(id uuid.UUID) { failedID = id }}
	mem := state.NewMemoryStore()
	svc := NewService(store, &fakeCompiler{}).WithSessionStore(mem).
		WithReconciler(badRec).WithExecutionGateway(&sessionGateway{})
	_, err := svc.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "LIVE_AUTO", VenueID: venueID, InstrumentID: instrumentID, VenueAccountID: &accountID,
	})
	if appCode(t, err) != domain.ErrCodeBotReconciliationFailed {
		t.Fatalf("live start mismatch code=%v want BOT-008", err)
	}
	if failedID == uuid.Nil {
		t.Fatalf("reconciler did not see session")
	}
	sess, err := mem.GetSession(ctx, b.CreatedBy, failedID)
	if err != nil || sess.Status != state.StatusFailed || sess.EndedAt == nil {
		t.Fatalf("mismatch session should be FAILED: %+v err=%v", sess, err)
	}

	// Clean reconciler -> session RUNNING.
	cleanMem := state.NewMemoryStore()
	clean := &sessionReconciler{}
	svc2 := NewService(store, &fakeCompiler{}).WithSessionStore(cleanMem).
		WithReconciler(clean).WithExecutionGateway(&sessionGateway{})
	detail, err := svc2.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "LIVE_MANUAL", VenueID: venueID, InstrumentID: instrumentID, VenueAccountID: &accountID,
	})
	if err != nil {
		t.Fatalf("clean live start: %v", err)
	}
	if detail.Status != state.StatusRunning || clean.calls != 1 {
		t.Fatalf("clean start detail=%+v reconciler calls=%d", detail, clean.calls)
	}

	// Live modes require venue_account_id, reconciler and gateway.
	if _, err := svc2.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "LIVE_MANUAL", VenueID: venueID, InstrumentID: instrumentID,
	}); appCode(t, err) != domain.ErrCodeValidation {
		t.Fatalf("live missing venue_account_id: %v", err)
	}
	noRecon := NewService(store, &fakeCompiler{}).WithSessionStore(state.NewMemoryStore()).WithExecutionGateway(&sessionGateway{})
	if _, err := noRecon.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "LIVE_MANUAL", VenueID: venueID, InstrumentID: instrumentID, VenueAccountID: &accountID,
	}); appCode(t, err) != domain.ErrCodeBotSessionFailed {
		t.Fatalf("live without reconciler: %v", err)
	}
	if _, err := svc.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "BOGUS", VenueID: venueID, InstrumentID: instrumentID,
	}); appCode(t, err) != domain.ErrCodeValidation {
		t.Fatalf("invalid mode: %v", err)
	}
}

type captureSessionReconciler struct {
	inner     state.Reconciler
	onSession func(uuid.UUID)
}

func (c *captureSessionReconciler) Reconcile(ctx context.Context, s *state.Session, internal state.InternalAccount) error {
	if c.onSession != nil {
		c.onSession(s.ID)
	}
	return c.inner.Reconcile(ctx, s, internal)
}

func TestService_Sessions_LiveFillDeliveredToStrategyAndResumeGate(t *testing.T) {
	store, b, tenantID, venueID, instrumentID, ds := seedCompiledWith(t, "ack_probe.wasm")
	accountID := uuid.New()
	ctx := context.Background()
	gw := &sessionGateway{returnFill: true, fillPrice: 100, fillTS: ds.Candles[0].TS}
	reconciler := &sessionReconciler{}
	mem := state.NewMemoryStore()
	svc := NewService(store, &fakeCompiler{}).WithSessionStore(mem).
		WithReconciler(reconciler).WithExecutionGateway(gw)

	detail, err := svc.StartSession(ctx, b.CreatedBy, tenantID, b.ID, StartSessionRequest{
		Mode: "LIVE_AUTO", VenueID: venueID, InstrumentID: instrumentID, VenueAccountID: &accountID,
	})
	if err != nil {
		t.Fatalf("StartSession live: %v", err)
	}
	bar0 := abi.Candle{Open: 100, High: 101, Low: 99, Close: 100, TS: ds.Candles[0].TS}
	res0, err := svc.ProcessSessionBar(ctx, detail.ID, ds.Symbol, ds.Timeframe, bar0, nil)
	if err != nil {
		t.Fatalf("ProcessSessionBar live bar0: %v", err)
	}
	if len(res0.Outbox) != 1 {
		t.Fatalf("expected one live intent outbox entry, got %d", len(res0.Outbox))
	}
	if len(gw.requests) != 1 {
		t.Fatalf("execution gateway requests=%d want 1", len(gw.requests))
	}
	req := gw.requests[0]
	if req.ClientOrderID != res0.Outbox[0].ClientOrderID || req.IdempotencyKey != res0.Outbox[0].IdempotencyKey {
		t.Fatalf("outbox/broker ids mismatch: req=%+v outbox=%+v", req, res0.Outbox[0])
	}
	if len(req.Legs) != 1 || req.Legs[0].VenueAccountID != accountID || req.Legs[0].InstrumentID != instrumentID || req.Legs[0].Side != "BUY" || req.Legs[0].Quantity != 0.1 {
		t.Fatalf("exchange leg mapping mismatch: %+v", req.Legs)
	}
	if math.Abs(res0.Account.PositionQty-0.1) > 1e-12 {
		t.Fatalf("live fill should update ledger position to 0.1, got %v", res0.Account.PositionQty)
	}

	// Next bar commits the pending order_update event; durable wasm state shows
	// on_order_update was delivered to the strategy.
	bar1 := abi.Candle{Open: 100, High: 101, Low: 99, Close: 101, TS: ds.Candles[0].TS + 3600000}
	res1, err := svc.ProcessSessionBar(ctx, detail.ID, ds.Symbol, ds.Timeframe, bar1, nil)
	if err != nil {
		t.Fatalf("ProcessSessionBar live bar1: %v", err)
	}
	if res1.CheckpointCursor <= res0.CheckpointCursor {
		t.Fatalf("cursor did not advance: %d -> %d", res0.CheckpointCursor, res1.CheckpointCursor)
	}
	rt := svc.runtimes[detail.ID]
	if rt == nil {
		t.Fatalf("runtime missing")
	}
	stateBytes, err := rt.wasm.SerializeState(ctx)
	if err != nil || len(stateBytes) != 8 {
		t.Fatalf("SerializeState len=%d err=%v", len(stateBytes), err)
	}
	if intents, updates := int32(binary.LittleEndian.Uint32(stateBytes[0:4])), int32(binary.LittleEndian.Uint32(stateBytes[4:8])); intents != 1 || updates != 1 {
		t.Fatalf("strategy state intents=%d orderUpdates=%d want 1/1", intents, updates)
	}

	// Stop persists the account snapshot and pending events.
	stopped, err := svc.StopSession(ctx, b.CreatedBy, b.ID)
	if err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if stopped.Status != state.StatusStopped || stopped.Account == nil || math.Abs(stopped.Account.PositionQty-0.1) > 1e-12 {
		t.Fatalf("stopped session account=%+v", stopped.Account)
	}
	events, _ := mem.ListEventsAfter(ctx, b.CreatedBy, detail.ID, 0, 0)
	foundOrderUpdate := false
	for _, ev := range events {
		if ev.Type == state.EventOrderUpdate {
			foundOrderUpdate = true
		}
	}
	if !foundOrderUpdate {
		t.Fatalf("order_update event not persisted")
	}

	// --- Resume gate tests (U-52/U-53/U-56) ---
	// Simulate a crash after bar1 for a fresh live session, then resume with a
	// mismatching exchange position -> FAILED, not resumed.
	store2, b2, tenantID2, venueID2, inst2, ds2 := seedCompiledWith(t, "ack_probe.wasm")
	mem2 := state.NewMemoryStore()
	gw2 := &sessionGateway{returnFill: true, fillPrice: 100, fillTS: ds2.Candles[0].TS}
	recon2 := &sessionReconciler{}
	svc2 := NewService(store2, &fakeCompiler{}).WithSessionStore(mem2).
		WithReconciler(recon2).WithExecutionGateway(gw2)
	det2, err := svc2.StartSession(ctx, b2.CreatedBy, tenantID2, b2.ID, StartSessionRequest{
		Mode: "LIVE_AUTO", VenueID: venueID2, InstrumentID: inst2, VenueAccountID: &accountID,
	})
	if err != nil {
		t.Fatalf("start session 2: %v", err)
	}
	barA := abi.Candle{Open: 100, High: 101, Low: 99, Close: 100, TS: ds2.Candles[0].TS}
	if _, err := svc2.ProcessSessionBar(ctx, det2.ID, ds2.Symbol, ds2.Timeframe, barA, nil); err != nil {
		t.Fatalf("bar A: %v", err)
	}
	barB := abi.Candle{Open: 100, High: 101, Low: 99, Close: 101, TS: ds2.Candles[0].TS + 3600000}
	if _, err := svc2.ProcessSessionBar(ctx, det2.ID, ds2.Symbol, ds2.Timeframe, barB, nil); err != nil {
		t.Fatalf("bar B: %v", err)
	}
	// Crash: drop active runtime without stopping.
	svc2.runtimes[det2.ID].close()
	delete(svc2.runtimes, det2.ID)
	svc2.WithReconciler(state.PositionReconciler{Source: positionSourceFake{qty: 0.0}})
	_, err = svc2.ResumeSession(ctx, b2.CreatedBy, det2.ID)
	if appCode(t, err) != domain.ErrCodeBotReconciliationFailed {
		t.Fatalf("resume mismatch code=%v want BOT-008", err)
	}
	failed, err := mem2.GetSession(ctx, b2.CreatedBy, det2.ID)
	if err != nil || failed.Status != state.StatusFailed || failed.EndedAt == nil {
		t.Fatalf("resume mismatch session=%+v err=%v", failed, err)
	}
	if svc2.runtimes[det2.ID] != nil {
		t.Fatalf("mismatched session must NOT be resumed (runtime active)")
	}

	// Clean resume path on another crashed session with matching position.
	store3, b3, tenantID3, venueID3, inst3, ds3 := seedCompiledWith(t, "ack_probe.wasm")
	mem3 := state.NewMemoryStore()
	gw3 := &sessionGateway{returnFill: true, fillPrice: 100, fillTS: ds3.Candles[0].TS}
	svc3 := NewService(store3, &fakeCompiler{}).WithSessionStore(mem3).
		WithReconciler(&sessionReconciler{}).WithExecutionGateway(gw3)
	det3, err := svc3.StartSession(ctx, b3.CreatedBy, tenantID3, b3.ID, StartSessionRequest{
		Mode: "LIVE_AUTO", VenueID: venueID3, InstrumentID: inst3, VenueAccountID: &accountID,
	})
	if err != nil {
		t.Fatalf("start session 3: %v", err)
	}
	barC := abi.Candle{Open: 100, High: 101, Low: 99, Close: 100, TS: ds3.Candles[0].TS}
	if _, err := svc3.ProcessSessionBar(ctx, det3.ID, ds3.Symbol, ds3.Timeframe, barC, nil); err != nil {
		t.Fatalf("bar C: %v", err)
	}
	barD := abi.Candle{Open: 100, High: 101, Low: 99, Close: 101, TS: ds3.Candles[0].TS + 3600000}
	if _, err := svc3.ProcessSessionBar(ctx, det3.ID, ds3.Symbol, ds3.Timeframe, barD, nil); err != nil {
		t.Fatalf("bar D: %v", err)
	}
	svc3.runtimes[det3.ID].close()
	delete(svc3.runtimes, det3.ID)
	posRecon := state.PositionReconciler{Source: positionSourceFake{qty: 0.1}}
	svc3.WithReconciler(posRecon)
	resumed, err := svc3.ResumeSession(ctx, b3.CreatedBy, det3.ID)
	if err != nil {
		t.Fatalf("clean resume: %v", err)
	}
	if resumed.Status != state.StatusRunning || svc3.runtimes[det3.ID] == nil {
		t.Fatalf("clean resume detail=%+v runtime=%v", resumed, svc3.runtimes[det3.ID] != nil)
	}

	// Schema bump: an old-schema checkpoint rejects resume (BOT-009) and FAILS
	// the session.
	oldCkpt := &state.Checkpoint{
		SessionID: det3.ID, SchemaVersion: 1, State: []byte{}, EventCursor: 9999, CreatedAt: time.Now().UTC(),
	}
	oldCkpt.SchemaVersion = 0
	if err := mem3.CommitStep(ctx, oldCkpt, nil, nil); err != nil {
		t.Fatalf("seed old checkpoint: %v", err)
	}
	svc3.runtimes[det3.ID].close()
	delete(svc3.runtimes, det3.ID)
	_, err = svc3.ResumeSession(ctx, b3.CreatedBy, det3.ID)
	if appCode(t, err) != domain.ErrCodeBotStateSchemaMismatch {
		t.Fatalf("schema bump resume code=%v want BOT-009", err)
	}
	stateSess, _ := mem3.GetSession(ctx, b3.CreatedBy, det3.ID)
	if stateSess.Status != state.StatusFailed {
		t.Fatalf("schema mismatch session status=%s want FAILED", stateSess.Status)
	}
}
