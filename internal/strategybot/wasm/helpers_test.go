package wasm_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatalf("read testdata %s: %v", name, err)
	}
	return b
}

type fixtureBar struct {
	TS int64   `json:"ts"`
	O  float64 `json:"o"`
	H  float64 `json:"h"`
	L  float64 `json:"l"`
	C  float64 `json:"c"`
	V  float64 `json:"v"`
}

type fixtureDataset struct {
	Symbol    string       `json:"symbol"`
	Timeframe string       `json:"timeframe"`
	Candles   []fixtureBar `json:"candles"`
}

func (d fixtureDataset) abiCandles() []abi.Candle {
	out := make([]abi.Candle, len(d.Candles))
	for i, b := range d.Candles {
		out[i] = abi.Candle{Open: b.O, High: b.H, Low: b.L, Close: b.C, Volume: b.V, TS: b.TS}
	}
	return out
}

type expectedIntent struct {
	BarIndex int        `json:"bar_index"`
	TS       int64      `json:"ts"`
	Intent   abi.Intent `json:"intent"`
}

type expectedFixture struct {
	Strategy        string             `json:"strategy"`
	Dataset         string             `json:"dataset"`
	Params          map[string]float64 `json:"params"`
	CompilerVersion string             `json:"compiler_version"`
	Intents         []expectedIntent   `json:"intents"`
}

func loadDataset(t *testing.T) fixtureDataset {
	t.Helper()
	var d fixtureDataset
	if err := json.Unmarshal(readTestdata(t, "ohlcv_btcusdt_1h.json"), &d); err != nil {
		t.Fatalf("parse dataset: %v", err)
	}
	if len(d.Candles) == 0 {
		t.Fatalf("empty dataset")
	}
	return d
}

func loadExpected(t *testing.T) expectedFixture {
	t.Helper()
	var e expectedFixture
	if err := json.Unmarshal(readTestdata(t, "sma_cross_expected.json"), &e); err != nil {
		t.Fatalf("parse expected intents: %v", err)
	}
	if len(e.Intents) == 0 {
		t.Fatalf("expected fixture has no intents")
	}
	return e
}

type advancingCandles struct {
	key    strategywasm.CandleKey
	series []abi.Candle
	prefix int
}

func (p *advancingCandles) Candles(symbol, timeframe string) []abi.Candle {
	if symbol != p.key.Symbol || timeframe != p.key.Timeframe {
		return nil
	}
	n := p.prefix
	if n < 0 {
		n = 0
	}
	if n > len(p.series) {
		n = len(p.series)
	}
	return p.series[:n]
}

func (p *advancingCandles) setPrefix(n int) { p.prefix = n }

type recordingBroker struct {
	mu           sync.Mutex
	intents      []abi.Intent
	reject       bool
	rejectReason string
	err          error
}

func (b *recordingBroker) SubmitIntent(_ context.Context, intent abi.Intent) (broker.SubmitResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.intents = append(b.intents, intent)
	if b.err != nil {
		return broker.SubmitResult{}, b.err
	}
	if b.reject {
		r := b.rejectReason
		if r == "" {
			r = "rejected by test broker"
		}
		return broker.SubmitResult{Accepted: false, Reason: r}, nil
	}
	return broker.SubmitResult{Accepted: true}, nil
}

func (b *recordingBroker) Intents() []abi.Intent {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]abi.Intent, len(b.intents))
	copy(out, b.intents)
	return out
}

func (b *recordingBroker) Count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.intents)
}

type countingEvaluator struct {
	engine  *risk.Engine
	calls   int
	lastReq *risk.PreTradeCheckRequest
	force   *risk.PreTradeCheckResult
}

func (e *countingEvaluator) EvaluatePreTrade(req *risk.PreTradeCheckRequest, balance, currentPosition, currentLeverage, marketDepth float64, marketHealthy, venueHealthy bool) *risk.PreTradeCheckResult {
	e.calls++
	if req != nil {
		cp := *req
		e.lastReq = &cp
	}
	if e.force != nil {
		return e.force
	}
	return e.engine.EvaluatePreTrade(req, balance, currentPosition, currentLeverage, marketDepth, marketHealthy, venueHealthy)
}

func approvingRiskContext(ev strategywasm.PreTradeEvaluator) *strategywasm.RiskContext {
	return &strategywasm.RiskContext{
		Evaluator:       ev,
		TenantID:        uuid.New(),
		StrategyID:      uuid.New(),
		VenueAccountID:  uuid.New(),
		InstrumentID:    uuid.New(),
		Balance:         100000,
		CurrentPosition: 0,
		CurrentLeverage: 1,
		MarketDepth:     1_000_000,
		MarketHealthy:   true,
		VenueHealthy:    true,
	}
}

type smaHarness struct {
	t         *testing.T
	dataset   fixtureDataset
	expected  expectedFixture
	provider  *advancingCandles
	broker    *recordingBroker
	evaluator *countingEvaluator
	session   *strategywasm.Session
	opts      strategywasm.Options
	clock     int64
	logs      []string
}

func newSmaHarness(t *testing.T, tune func(*strategywasm.Options, *strategywasm.RiskContext)) *smaHarness {
	t.Helper()
	dataset := loadDataset(t)
	expected := loadExpected(t)
	engine := risk.NewEngine(risk.DefaultRiskConfig())
	eval := &countingEvaluator{engine: engine}
	rec := &recordingBroker{}
	provider := &advancingCandles{
		key:    strategywasm.CandleKey{Symbol: dataset.Symbol, Timeframe: dataset.Timeframe},
		series: dataset.abiCandles(),
	}
	h := &smaHarness{
		t:         t,
		dataset:   dataset,
		expected:  expected,
		provider:  provider,
		broker:    rec,
		evaluator: eval,
	}
	riskCtx := approvingRiskContext(eval)
	opts := strategywasm.Options{
		Clock:   func() int64 { return h.clock },
		Candles: provider,
		Params:  expected.Params,
		Risk:    riskCtx,
		Broker:  rec,
		Logger:  func(_ int, msg string) { h.logs = append(h.logs, msg) },
	}
	if tune != nil {
		tune(&opts, opts.Risk)
	}
	h.opts = opts
	return h
}

func (h *smaHarness) start() *smaHarness {
	h.t.Helper()
	sess, err := strategywasm.NewSession(context.Background(), readTestdata(h.t, "sma_cross.wasm"), h.opts)
	if err != nil {
		h.t.Fatalf("NewSession: %v", err)
	}
	h.session = sess
	h.t.Cleanup(h.close)
	return h
}

func (h *smaHarness) close() {
	if h.session != nil {
		if err := h.session.Close(context.Background()); err != nil {
			h.t.Fatalf("Close: %v", err)
		}
		h.session = nil
	}
}

func (h *smaHarness) runBar(i int) error {
	bar := h.dataset.Candles[i]
	h.provider.setPrefix(i + 1)
	h.clock = bar.TS
	return h.session.OnBar(context.Background(), h.dataset.Symbol, h.dataset.Timeframe, bar.TS)
}

func (h *smaHarness) runAll() {
	h.t.Helper()
	for i := range h.dataset.Candles {
		if err := h.runBar(i); err != nil {
			h.t.Fatalf("bar %d: %v", i, err)
		}
	}
}

func newCustomSession(t *testing.T, wasmName string, mutate func(*strategywasm.Options)) (*strategywasm.Session, *recordingBroker, *countingEvaluator) {
	t.Helper()
	engine := risk.NewEngine(risk.DefaultRiskConfig())
	eval := &countingEvaluator{engine: engine}
	rec := &recordingBroker{}
	opts := strategywasm.Options{
		Clock:  func() int64 { return 0 },
		Risk:   approvingRiskContext(eval),
		Broker: rec,
	}
	if mutate != nil {
		mutate(&opts)
	}
	sess, err := strategywasm.NewSession(context.Background(), readTestdata(t, wasmName), opts)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close(context.Background()) })
	return sess, rec, eval
}
