package wasm_test

import (
	"context"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/indicators"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

func TestRuntime_OnTickTradingIgnoredWithWarning(t *testing.T) {
	var logs []string
	sess, rec, eval := newCustomSession(t, "tick_emit.wasm", func(o *strategywasm.Options) {
		o.Logger = func(_ int, msg string) { logs = append(logs, msg) }
	})
	ctx := context.Background()
	tick := []byte(`{"type":"trade","ts":1,"symbol":"BTCUSDT","price":100,"qty":1,"side":"buy","aggressor":true}`)
	if err := sess.OnTick(ctx, tick); err != nil {
		t.Fatalf("OnTick: %v", err)
	}
	if rec.Count() != 0 || eval.calls != 0 || len(sess.IntentResults()) != 0 {
		t.Fatalf("on_tick emit must be ignored: broker=%d risk=%d results=%d", rec.Count(), eval.calls, len(sess.IntentResults()))
	}
	update := []byte(`{"type":"order_update","status":"FILLED","symbol":"BTCUSDT","side":"buy","qty":0.1,"price":100,"fee":0,"ts":2}`)
	if err := sess.OnOrderUpdate(ctx, update); err != nil {
		t.Fatalf("OnOrderUpdate: %v", err)
	}
	if rec.Count() != 0 || eval.calls != 0 {
		t.Fatalf("on_order_update emit must be ignored: broker=%d risk=%d", rec.Count(), eval.calls)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "emit_intent ignored") || !strings.Contains(joined, "on_tick") || !strings.Contains(joined, "on_order_update") {
		t.Fatalf("expected on_tick/on_order_update warnings, got:\n%s", joined)
	}

	if err := sess.OnBar(ctx, "BTCUSDT", "1h", 1000); err != nil {
		t.Fatalf("OnBar: %v", err)
	}
	if rec.Count() != 1 || eval.calls != 1 {
		t.Fatalf("on_bar emit should be allowed: broker=%d risk=%d", rec.Count(), eval.calls)
	}
	if got := rec.Intents()[0]; got.ClientRef != "bar-1" || got.Side != abi.SideBuy {
		t.Fatalf("unexpected on_bar intent: %+v", got)
	}
	if err := sess.OnTick(ctx, []byte("{not json")); err == nil {
		t.Fatalf("invalid event JSON should fail")
	}
}

func TestRuntime_MultiTF_NoLookahead(t *testing.T) {
	const hour = int64(3600 * 1000)
	primary := []abi.Candle{
		{Open: 99, High: 101, Low: 98, Close: 100, Volume: 1, TS: 0},
		{Open: 100, High: 102, Low: 99, Close: 101, Volume: 1, TS: hour},
		{Open: 101, High: 103, Low: 100, Close: 102, Volume: 1, TS: 2 * hour},
		{Open: 102, High: 104, Low: 101, Close: 103, Volume: 1, TS: 3 * hour},
		{Open: 103, High: 105, Low: 102, Close: 104, Volume: 1, TS: 4 * hour},
	}
	secondary := []abi.Candle{
		{Open: 199, High: 201, Low: 198, Close: 200, Volume: 1, TS: 0},
		{Open: 200, High: 205, Low: 199, Close: 204, Volume: 1, TS: 4 * hour},
		{Open: 204, High: 209, Low: 203, Close: 208, Volume: 1, TS: 8 * hour},
	}
	provider := strategywasm.MapCandles{
		{Symbol: "BTCUSDT", Timeframe: "1h"}: primary,
		{Symbol: "BTCUSDT", Timeframe: "4h"}: secondary,
	}
	sess, _, _ := newCustomSession(t, "mtf_probe.wasm", func(o *strategywasm.Options) {
		o.Candles = provider
	})
	ctx := context.Background()

	decode := func() (int32, int32, int64, float64) {
		t.Helper()
		state, err := sess.SerializeState(ctx)
		if err != nil {
			t.Fatalf("SerializeState: %v", err)
		}
		if len(state) != 24 {
			t.Fatalf("state len=%d want 24", len(state))
		}
		return int32(binary.LittleEndian.Uint32(state[0:4])),
			int32(binary.LittleEndian.Uint32(state[4:8])),
			int64(binary.LittleEndian.Uint64(state[8:16])),
			math.Float64frombits(binary.LittleEndian.Uint64(state[16:24]))
	}

	if err := sess.OnBar(ctx, "BTCUSDT", "1h", 0); err != nil {
		t.Fatalf("OnBar ts=0: %v", err)
	}
	pCount, sCount, sTS, sClose := decode()
	if pCount != 1 || sCount != 1 || sTS != 0 || sClose != 200 {
		t.Fatalf("at ts=0: primary=%d secondary=%d lastTS=%d lastClose=%v", pCount, sCount, sTS, sClose)
	}

	if err := sess.OnBar(ctx, "BTCUSDT", "1h", 4*hour); err != nil {
		t.Fatalf("OnBar ts=4h: %v", err)
	}
	pCount, sCount, sTS, sClose = decode()
	if pCount != 5 || sCount != 2 || sTS != 4*hour || sClose != 204 {
		t.Fatalf("at ts=4h: primary=%d secondary=%d lastTS=%d lastClose=%v (future 8h bar leaked?)", pCount, sCount, sTS, sClose)
	}
}

type staticOrderFlow struct {
	book  *strategywasm.BookSnapshot
	tapes []abi.Tape
}

func (p staticOrderFlow) Book(_ string, _ int64) *strategywasm.BookSnapshot { return p.book }
func (p staticOrderFlow) Tape(_ string, fromTS, toTS int64) []abi.Tape {
	out := []abi.Tape{}
	for _, tr := range p.tapes {
		if tr.TS >= fromTS && tr.TS <= toTS {
			out = append(out, tr)
		}
	}
	return out
}

type staticDerivatives struct{ funding, oi, mark float64 }

func (d staticDerivatives) FundingRate(string, string, int64) float64 { return d.funding }
func (d staticDerivatives) OpenInterest(string, int64) float64        { return d.oi }
func (d staticDerivatives) MarkPrice(string, int64) float64           { return d.mark }

type staticAccount struct{ qty, avg, unreal, equity, balance, leverage float64 }

func (a staticAccount) PositionQty(string) float64           { return a.qty }
func (a staticAccount) PositionAvgPrice(string) float64      { return a.avg }
func (a staticAccount) PositionUnrealizedPnL(string) float64 { return a.unreal }
func (a staticAccount) Equity() float64                      { return a.equity }
func (a staticAccount) Balance() float64                     { return a.balance }
func (a staticAccount) Leverage() float64                    { return a.leverage }

func TestRuntime_P2HostSurface_AllImports(t *testing.T) {
	candles := []abi.Candle{
		{Open: 9.5, High: 11, Low: 9, Close: 10, Volume: 1, TS: 0},
		{Open: 10, High: 21, Low: 19, Close: 20, Volume: 1, TS: 1000},
		{Open: 20, High: 31, Low: 29, Close: 30, Volume: 1, TS: 2000},
		{Open: 30, High: 41, Low: 39, Close: 40, Volume: 1, TS: 3000},
	}
	orderFlow := staticOrderFlow{
		book: &strategywasm.BookSnapshot{
			TS:   3000,
			Bids: []strategywasm.BookLevel{{Price: 100, Qty: 1}, {Price: 99, Qty: 2}, {Price: 98, Qty: 3}},
			Asks: []strategywasm.BookLevel{{Price: 101, Qty: 2}, {Price: 102, Qty: 4}, {Price: 103, Qty: 6}},
		},
		tapes: []abi.Tape{
			{Price: 100.5, Qty: 0.5, TS: 1000, Side: abi.TapeSideBuy, Aggressor: abi.TapeAggressorActive},
			{Price: 100.25, Qty: 0.25, TS: 2000, Side: abi.TapeSideSell, Aggressor: abi.TapeAggressorPassive},
		},
	}
	derivs := staticDerivatives{funding: 0.0001, oi: 12345.5, mark: 100.25}
	acct := staticAccount{qty: 0.5, avg: 90, unreal: 5.125, equity: 10005.125, balance: 9950, leverage: 1}

	engine := risk.NewEngine(risk.DefaultRiskConfig())
	eval := &countingEvaluator{engine: engine}
	rec := &recordingBroker{}
	opts := strategywasm.Options{
		Clock:       func() int64 { return 3000 },
		Candles:     strategywasm.MapCandles{{Symbol: "BTCUSDT", Timeframe: "1h"}: candles},
		OrderFlow:   orderFlow,
		Derivatives: derivs,
		Account:     acct,
		Risk:        approvingRiskContext(eval),
		Broker:      rec,
	}
	sess, err := strategywasm.NewSession(context.Background(), readTestdata(t, "p2_probe.wasm"), opts)
	if err != nil {
		t.Fatalf("NewSession(p2_probe): %v", err)
	}
	defer func() { _ = sess.Close(context.Background()) }()
	if err := sess.OnBar(context.Background(), "BTCUSDT", "1h", 3000); err != nil {
		t.Fatalf("OnBar(p2_probe): %v", err)
	}

	closes := []float64{10, 20, 30, 40}
	highs := []float64{11, 21, 31, 41}
	lows := []float64{9, 19, 29, 39}
	sma := indicators.SMA(closes, 2)
	ema := indicators.EMA(closes, 2)
	rsi := indicators.RSI(closes, 2)
	atr := indicators.ATR(highs, lows, closes, 2)
	macd, _, _ := indicators.MACD(closes, 2, 3, 2)
	mid, _, _ := indicators.Bollinger(closes, 2, 2.0)
	expected := 0.0
	expected += 3 + 100 + 1 + 101 + 2 + (3.0-6.0)/9.0
	expected += 2 + 2 + 0.25
	expected += derivs.funding + derivs.oi + derivs.mark
	expected += sma[1] + ema[1] + rsi[2] + atr[1] + macd[2] + mid[1]
	expected += acct.qty + acct.avg + acct.unreal + acct.equity + acct.balance + acct.leverage

	state, err := sess.SerializeState(context.Background())
	if err != nil || len(state) != 16 {
		t.Fatalf("SerializeState len=%d err=%v", len(state), err)
	}
	gotSum := math.Float64frombits(binary.LittleEndian.Uint64(state[0:8]))
	if math.Abs(gotSum-expected) > 1e-9 {
		t.Fatalf("p2 host sum=%v want %v (diff %v)", gotSum, expected, gotSum-expected)
	}
	if rc := int32(binary.LittleEndian.Uint32(state[8:12])); rc != abi.HostErrNotCancelable {
		t.Fatalf("cancel_intent(999) rc=%d want %d", rc, abi.HostErrNotCancelable)
	}
	if rc := int32(binary.LittleEndian.Uint32(state[12:16])); rc != 1 {
		t.Fatalf("close_position rc=%d want 1", rc)
	}
	if rec.Count() != 1 {
		t.Fatalf("close_position should submit one intent, broker=%d", rec.Count())
	}
	got := rec.Intents()[0]
	if got.Side != abi.SideSell || got.Quantity != 0.5 || got.Symbol != "BTCUSDT" || got.ClientRef != "close-1" {
		t.Fatalf("close_position intent=%+v", got)
	}
}

func TestRuntime_CancelIntentSuccess(t *testing.T) {
	engine := risk.NewEngine(risk.DefaultRiskConfig())
	eval := &countingEvaluator{engine: engine}
	sim := broker.NewSimulationBroker(broker.Config{VenueID: uuid.New(), InstrumentID: uuid.New()})
	opts := strategywasm.Options{
		Clock:  func() int64 { return 1000 },
		Risk:   approvingRiskContext(eval),
		Broker: sim,
	}
	sess, err := strategywasm.NewSession(context.Background(), readTestdata(t, "cancel_probe.wasm"), opts)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close(context.Background()) }()
	if err := sess.OnBar(context.Background(), "BTCUSDT", "1h", 1000); err != nil {
		t.Fatalf("OnBar: %v", err)
	}
	state, err := sess.SerializeState(context.Background())
	if err != nil || len(state) != 4 {
		t.Fatalf("SerializeState len=%d err=%v", len(state), err)
	}
	if rc := int32(binary.LittleEndian.Uint32(state[0:4])); rc != 0 {
		t.Fatalf("cancel_intent rc=%d want 0", rc)
	}
	if sim.PendingCount() != 0 {
		t.Fatalf("pending intents=%d want 0 after cancel", sim.PendingCount())
	}
	fills, err := sim.OnBar(context.Background(), abi.Candle{Open: 100, TS: 2000})
	if err != nil || len(fills) != 0 {
		t.Fatalf("canceled intent must not fill: fills=%d err=%v", len(fills), err)
	}
}
