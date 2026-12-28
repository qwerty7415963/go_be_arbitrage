package state

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

type stateFixtureCandle struct {
	TS int64   `json:"ts"`
	O  float64 `json:"o"`
	H  float64 `json:"h"`
	L  float64 `json:"l"`
	C  float64 `json:"c"`
	V  float64 `json:"v"`
}

type stateFixture struct {
	Symbol    string               `json:"symbol"`
	Timeframe string               `json:"timeframe"`
	Candles   []stateFixtureCandle `json:"candles"`
}

func loadStateFixture(t *testing.T) (stateFixture, []byte, []abi.Candle) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "ohlcv_btcusdt_1h.json"))
	if err != nil {
		t.Fatalf("read dataset: %v", err)
	}
	var ds stateFixture
	if err := json.Unmarshal(raw, &ds); err != nil {
		t.Fatalf("parse dataset: %v", err)
	}
	wasmBytes, err := os.ReadFile(filepath.Join("..", "testdata", "sma_cross.wasm"))
	if err != nil {
		t.Fatalf("read wasm: %v", err)
	}
	candles := make([]abi.Candle, len(ds.Candles))
	for i, c := range ds.Candles {
		candles[i] = abi.Candle{Open: c.O, High: c.H, Low: c.L, Close: c.C, Volume: c.V, TS: c.TS}
	}
	return ds, wasmBytes, candles
}

type stateHarness struct {
	ds      stateFixture
	wasm    []byte
	candles []abi.Candle
	clock   int64
	sess    *strategywasm.Session
	adapter *ReplayAdapter
}

func newStateHarness(t *testing.T, restore *Checkpoint, replayEvents []Event, mutate func(*strategywasm.Options)) *stateHarness {
	t.Helper()
	ds, wasmBytes, candles := loadStateFixture(t)
	h := &stateHarness{ds: ds, wasm: wasmBytes, candles: candles, adapter: &ReplayAdapter{}}
	engine := risk.NewEngine(risk.DefaultRiskConfig())
	opts := strategywasm.Options{
		Clock:   func() int64 { return h.clock },
		Candles: strategywasm.MapCandles{{Symbol: ds.Symbol, Timeframe: ds.Timeframe}: candles},
		Risk: &strategywasm.RiskContext{
			Evaluator: engine, Balance: 100000, CurrentLeverage: 1, MarketDepth: 1e6,
			MarketHealthy: true, VenueHealthy: true,
		},
		Broker: h.adapter,
	}
	if mutate != nil {
		mutate(&opts)
	}
	sess, err := strategywasm.NewSession(context.Background(), wasmBytes, opts)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	h.sess = sess
	if restore != nil {
		if err := RestoreCheckpoint(context.Background(), sess, restore); err != nil {
			_ = sess.Close(context.Background())
			t.Fatalf("RestoreCheckpoint: %v", err)
		}
	}
	if len(replayEvents) > 0 {
		if err := ReplayEvents(context.Background(), sess, replayEvents); err != nil {
			_ = sess.Close(context.Background())
			t.Fatalf("ReplayEvents: %v", err)
		}
	}
	t.Cleanup(func() { _ = sess.Close(context.Background()) })
	return h
}

func (h *stateHarness) runBar(t *testing.T, i int) {
	t.Helper()
	bar := h.candles[i]
	h.clock = bar.TS
	if err := h.sess.OnBar(context.Background(), h.ds.Symbol, h.ds.Timeframe, bar.TS); err != nil {
		t.Fatalf("OnBar(%d): %v", i, err)
	}
}

func (h *stateHarness) stateBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := h.sess.SerializeState(context.Background())
	if err != nil {
		t.Fatalf("SerializeState: %v", err)
	}
	return raw
}

func TestCheckpoint_SerializeRestoreRoundtrip(t *testing.T) {
	obs := newStateHarness(t, nil, nil, nil)
	for i := 0; i < 60; i++ {
		obs.runBar(t, i)
	}
	before := obs.stateBytes(t)
	ckpt, err := CaptureCheckpoint(context.Background(), obs.sess, uuid.New(), 60)
	if err != nil {
		t.Fatalf("CaptureCheckpoint: %v", err)
	}
	if ckpt.SchemaVersion != obs.sess.SchemaVersion() || ckpt.EventCursor != 60 || len(ckpt.State) != len(before) {
		t.Fatalf("checkpoint metadata mismatch: %+v", ckpt)
	}
	restored := newStateHarness(t, ckpt, nil, nil)
	if got := restored.stateBytes(t); string(got) != string(before) {
		t.Fatalf("restored state differs from captured state")
	}
	// Continue both sessions identically: states stay identical.
	for i := 60; i < 85; i++ {
		obs.runBar(t, i)
		restored.runBar(t, i)
	}
	if string(obs.stateBytes(t)) != string(restored.stateBytes(t)) {
		t.Fatalf("post-restore continuation diverged")
	}
	if len(restored.adapter.Submitted) == 0 {
		t.Fatalf("expected continuation to emit intents after restore")
	}
}

func TestCheckpoint_SchemaVersionBumpRejected(t *testing.T) {
	obs := newStateHarness(t, nil, nil, nil)
	obs.runBar(t, 0)
	ckpt, err := CaptureCheckpoint(context.Background(), obs.sess, uuid.New(), 1)
	if err != nil {
		t.Fatalf("CaptureCheckpoint: %v", err)
	}
	old := *ckpt
	old.SchemaVersion = ckpt.SchemaVersion - 1
	newSess := newStateHarness(t, nil, nil, nil)
	err = RestoreCheckpoint(context.Background(), newSess.sess, &old)
	if !errors.Is(err, ErrSchemaVersionMismatch) {
		t.Fatalf("expected ErrSchemaVersionMismatch for old checkpoint, got %v", err)
	}
	if err := RestoreCheckpoint(context.Background(), newSess.sess, nil); !errors.Is(err, ErrCheckpointNotFound) {
		t.Fatalf("nil checkpoint should return ErrCheckpointNotFound, got %v", err)
	}
}

func TestReplay_RestoreCheckpointThenEventsMatchesUninterrupted(t *testing.T) {
	ctx := context.Background()
	split := 60
	end := 90
	original := newStateHarness(t, nil, nil, nil)
	for i := 0; i < split; i++ {
		original.runBar(t, i)
	}
	sessionID := uuid.New()
	ckpt, err := CaptureCheckpoint(ctx, original.sess, sessionID, int64(split))
	if err != nil {
		t.Fatalf("CaptureCheckpoint: %v", err)
	}
	var events []Event
	for i := split; i < end; i++ {
		bar := original.candles[i]
		ev, err := NewBarEvent(sessionID, int64(i+1), original.ds.Symbol, original.ds.Timeframe, bar.TS)
		if err != nil {
			t.Fatalf("NewBarEvent: %v", err)
		}
		events = append(events, ev)
	}
	uninterrupted := newStateHarness(t, nil, nil, nil)
	for i := 0; i < end; i++ {
		uninterrupted.runBar(t, i)
	}
	restarted := newStateHarness(t, ckpt, events, nil)
	if string(restarted.stateBytes(t)) != string(uninterrupted.stateBytes(t)) {
		t.Fatalf("checkpoint+replay state differs from uninterrupted run")
	}
	_ = ctx
}

func TestReconciliation_PositionMismatchAndClean(t *testing.T) {
	session := &Session{ID: uuid.New(), InstrumentID: uuid.New()}
	internal := InternalAccount{Symbol: "BTCUSDT", PositionQty: 0.5, Balance: 100000, Equity: 100010}
	mismatch := PositionReconciler{Source: fakePositionSource{qty: 0.25}}
	err := mismatch.Reconcile(context.Background(), session, internal)
	if !errors.Is(err, ErrReconciliationMismatch) {
		t.Fatalf("mismatch should return ErrReconciliationMismatch, got %v", err)
	}
	clean := PositionReconciler{Source: fakePositionSource{qty: 0.5}}
	if err := clean.Reconcile(context.Background(), session, internal); err != nil {
		t.Fatalf("clean reconcile failed: %v", err)
	}
	if err := (PositionReconciler{}).Reconcile(context.Background(), session, internal); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing source should be not configured: %v", err)
	}
}

type fakePositionSource struct {
	qty float64
	err error
}

func (f fakePositionSource) Position(context.Context, *Session) (float64, error) {
	return f.qty, f.err
}

func TestOutbox_CommitStepAtomicWithStateAndEvents(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	sessionID, ownerID := uuid.New(), uuid.New()
	seedStateSession(t, store, sessionID, ownerID)
	intent := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 0.1, ClientRef: "s-1"}
	entry, err := BuildOutboxEntry(sessionID, "cid-1", intent)
	if err != nil {
		t.Fatalf("BuildOutboxEntry: %v", err)
	}
	ckpt := &Checkpoint{SessionID: sessionID, SchemaVersion: 1, State: []byte{1, 2, 3}, EventCursor: 1, CreatedAt: time.Now().UTC()}
	ev, err := NewBarEvent(sessionID, 1, "BTCUSDT", "1h", 1000)
	if err != nil {
		t.Fatalf("NewBarEvent: %v", err)
	}

	store.FailNextCommit = errors.New("simulated tx failure")
	if err := store.CommitStep(ctx, ckpt, []Event{ev}, []OutboxEntry{*entry}); err == nil {
		t.Fatalf("expected commit error")
	}
	if got, _ := store.LatestCheckpoint(ctx, ownerID, sessionID); got != nil {
		t.Fatalf("failed tx must not persist checkpoint: %+v", got)
	}
	if events, _ := store.ListEventsAfter(ctx, ownerID, sessionID, 0, 10); len(events) != 0 {
		t.Fatalf("failed tx must not persist events: %+v", events)
	}
	if n, _ := store.CountOutbox(ctx, ownerID, sessionID); n != 0 {
		t.Fatalf("failed tx must not persist outbox: %d", n)
	}

	if err := store.CommitStep(ctx, ckpt, []Event{ev}, []OutboxEntry{*entry}); err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	if got, _ := store.LatestCheckpoint(ctx, ownerID, sessionID); got == nil || got.EventCursor != 1 {
		t.Fatalf("checkpoint not persisted: %+v", got)
	}
	if events, _ := store.ListEventsAfter(ctx, ownerID, sessionID, 0, 10); len(events) != 1 || events[0].Seq != 1 {
		t.Fatalf("events not persisted: %+v", events)
	}
	if n, _ := store.CountOutbox(ctx, ownerID, sessionID); n != 1 {
		t.Fatalf("outbox entries=%d want 1", n)
	}

	// Re-committing the same idempotency key or client_order_id is deduped.
	dup := *entry
	dup.ID = uuid.New()
	if err := store.CommitStep(ctx, nil, nil, []OutboxEntry{dup}); err != nil {
		t.Fatalf("duplicate commit: %v", err)
	}
	dupKey := *entry
	dupKey.ID = uuid.New()
	dupKey.IdempotencyKey = "other-key"
	if err := store.CommitStep(ctx, nil, nil, []OutboxEntry{dupKey}); err != nil {
		t.Fatalf("duplicate client order commit: %v", err)
	}
	if n, _ := store.CountOutbox(ctx, ownerID, sessionID); n != 1 {
		t.Fatalf("duplicate inserts created extra outbox rows: %d", n)
	}
	if entry.IdempotencyKey != sessionID.String()+":cid-1" {
		t.Fatalf("idempotency key=%q", entry.IdempotencyKey)
	}
}

type countingGateway struct {
	orders map[string]*broker.ExchangeOrderResult
	calls  int
	fail   error
}

func (g *countingGateway) SubmitOrder(_ context.Context, req broker.ExchangeOrderRequest) (*broker.ExchangeOrderResult, error) {
	g.calls++
	if g.fail != nil {
		err := g.fail
		g.fail = nil
		return nil, err
	}
	if g.orders == nil {
		g.orders = map[string]*broker.ExchangeOrderResult{}
	}
	if existing, ok := g.orders[req.ClientOrderID]; ok {
		return existing, nil
	}
	res := &broker.ExchangeOrderResult{ExecutionID: uuid.New(), ClientOrderID: req.ClientOrderID, Status: "ACCEPTED"}
	g.orders[req.ClientOrderID] = res
	return res, nil
}

func TestOutbox_DispatcherRetryUsesSameIdempotencyAndClientOrderID(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	sessionID, ownerID := uuid.New(), uuid.New()
	seedStateSession(t, store, sessionID, ownerID)
	gateway := &countingGateway{}
	binding := broker.ExchangeBinding{
		TenantID: uuid.New(), StrategyID: uuid.New(), SessionID: sessionID,
		VenueID: uuid.New(), InstrumentID: uuid.New(), VenueAccountID: uuid.New(),
		Symbol: "BTCUSDT", Mode: ModeLiveAuto,
	}
	exchange := broker.NewExchangeBroker(binding, gateway)
	intent := abi.Intent{Type: "market", Side: "buy", Symbol: "BTCUSDT", Quantity: 0.1, ClientRef: "s-1"}
	entry, err := BuildOutboxEntry(sessionID, "cid-1", intent)
	if err != nil {
		t.Fatalf("BuildOutboxEntry: %v", err)
	}
	if err := store.CommitStep(ctx, &Checkpoint{SessionID: sessionID, SchemaVersion: 1, EventCursor: 1, CreatedAt: time.Now().UTC()}, nil, []OutboxEntry{*entry}); err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	dispatcher := &Dispatcher{Store: store, Broker: exchange, MaxAttempts: 3}

	// First dispatch: broker accepts, but ack persistence fails -> outbox stays
	// PENDING (simulates a lost ack / retry).
	store.FailNextMarkSent = errors.New("mark sent failed")
	if _, err := dispatcher.DispatchOnce(ctx, &sessionID, 10); err == nil {
		t.Fatalf("expected mark-sent error")
	}
	if gateway.calls != 1 {
		t.Fatalf("gateway calls=%d want 1", gateway.calls)
	}
	if pending, _ := store.ListPendingOutbox(ctx, nil, &sessionID, 10); len(pending) != 1 {
		t.Fatalf("entry should remain pending after lost ack: %+v", pending)
	}

	// Retry: same idempotency key + client order id; ExchangeBroker memoizes,
	// gateway is not called again, one order exists.
	res, err := dispatcher.DispatchOnce(ctx, &sessionID, 10)
	if err != nil {
		t.Fatalf("second dispatch: %v", err)
	}
	if res.Sent != 1 || res.Retried != 0 || res.Failed != 0 {
		t.Fatalf("dispatch result=%+v", res)
	}
	if gateway.calls != 1 {
		t.Fatalf("gateway calls=%d want 1 (memoized idempotent retry)", gateway.calls)
	}
	if exchange.OrderCount() != 1 || len(gateway.orders) != 1 {
		t.Fatalf("orders: broker=%d gateway=%d want 1", exchange.OrderCount(), len(gateway.orders))
	}
	outbox, _ := store.ListOutboxBySession(ctx, ownerID, sessionID, 10)
	if len(outbox) != 1 || outbox[0].Status != OutboxSent || outbox[0].SentAt == nil {
		t.Fatalf("outbox after retry=%+v", outbox)
	}
}

func TestOutbox_DispatcherRetriesTransientBrokerFailure(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	sessionID, ownerID := uuid.New(), uuid.New()
	seedStateSession(t, store, sessionID, ownerID)
	gateway := &countingGateway{fail: errors.New("exchange timeout")}
	binding := broker.ExchangeBinding{
		TenantID: uuid.New(), SessionID: sessionID, VenueID: uuid.New(),
		InstrumentID: uuid.New(), VenueAccountID: uuid.New(), Symbol: "BTCUSDT", Mode: ModeLiveManual,
	}
	exchange := broker.NewExchangeBroker(binding, gateway)
	intent := abi.Intent{Type: "market", Side: "sell", Symbol: "BTCUSDT", Quantity: 0.2, ClientRef: "s-1"}
	entry, _ := BuildOutboxEntry(sessionID, "cid-2", intent)
	if err := store.CommitStep(ctx, nil, nil, []OutboxEntry{*entry}); err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	dispatcher := &Dispatcher{Store: store, Broker: exchange, MaxAttempts: 3}
	res, err := dispatcher.DispatchOnce(ctx, &sessionID, 10)
	if err != nil || res.Retried != 1 || res.Sent != 0 || res.LastError == nil {
		t.Fatalf("first dispatch should retry: res=%+v err=%v", res, err)
	}
	outbox, _ := store.ListOutboxBySession(ctx, ownerID, sessionID, 10)
	if outbox[0].Attempts != 1 || outbox[0].Status != OutboxPending {
		t.Fatalf("after transient failure: %+v", outbox[0])
	}
	res, err = dispatcher.DispatchOnce(ctx, &sessionID, 10)
	if err != nil || res.Sent != 1 {
		t.Fatalf("second dispatch should send: res=%+v err=%v", res, err)
	}
	if gateway.calls != 2 || len(gateway.orders) != 1 {
		t.Fatalf("gateway calls=%d orders=%d want 2/1", gateway.calls, len(gateway.orders))
	}
	if dispatcher, _ := (&Dispatcher{Store: store, Broker: exchange}).DispatchOnce(ctx, nil, 10); dispatcher.Sent != 0 {
		t.Fatalf("nothing left to dispatch: %+v", dispatcher)
	}
}

func TestOutbox_InvalidPayloadFailsAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	sessionID, ownerID := uuid.New(), uuid.New()
	seedStateSession(t, store, sessionID, ownerID)
	entry := OutboxEntry{
		ID: uuid.New(), SessionID: sessionID, IdempotencyKey: sessionID.String() + ":bad",
		ClientOrderID: "bad", Payload: json.RawMessage(`{"type":"market"}`), Status: OutboxPending, CreatedAt: time.Now().UTC(),
	}
	if err := store.CommitStep(ctx, nil, nil, []OutboxEntry{entry}); err != nil {
		t.Fatalf("CommitStep: %v", err)
	}
	gateway := &countingGateway{}
	binding := broker.ExchangeBinding{SessionID: sessionID, VenueID: uuid.New(), InstrumentID: uuid.New(), VenueAccountID: uuid.New(), Symbol: "BTCUSDT", Mode: ModeLiveManual}
	dispatcher := &Dispatcher{Store: store, Broker: broker.NewExchangeBroker(binding, gateway), MaxAttempts: 2}
	res, err := dispatcher.DispatchOnce(ctx, &sessionID, 10)
	if err != nil || res.Retried != 1 {
		t.Fatalf("first invalid payload dispatch: res=%+v err=%v", res, err)
	}
	res, err = dispatcher.DispatchOnce(ctx, &sessionID, 10)
	if err != nil || res.Failed != 1 {
		t.Fatalf("second invalid payload dispatch should fail: res=%+v err=%v", res, err)
	}
	outbox, _ := store.ListOutboxBySession(ctx, ownerID, sessionID, 10)
	if outbox[0].Status != OutboxFailed || outbox[0].Attempts != 2 {
		t.Fatalf("outbox=%+v", outbox[0])
	}
	if gateway.calls != 0 {
		t.Fatalf("gateway must not be called for invalid payload")
	}
	if _, err := (&Dispatcher{Store: store}).DispatchOnce(ctx, nil, 10); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing broker should be not configured: %v", err)
	}
}

func seedStateSession(t *testing.T, store *MemoryStore, sessionID, ownerID uuid.UUID) {
	t.Helper()
	if err := store.CreateSession(context.Background(), &Session{ID: sessionID, StrategyID: uuid.New(), TenantID: uuid.New(), OwnerID: ownerID, Mode: ModePaper, Status: StatusRunning}); err != nil {
		t.Fatalf("seed state session: %v", err)
	}
}
