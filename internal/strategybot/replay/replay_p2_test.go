package replay

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

type expectedIntentEntry struct {
	BarIndex int        `json:"bar_index"`
	TS       int64      `json:"ts"`
	Intent   abi.Intent `json:"intent"`
}

type expectedSequenceFile struct {
	Strategy        string                `json:"strategy"`
	Dataset         string                `json:"dataset"`
	Params          map[string]float64    `json:"params"`
	CompilerVersion string                `json:"compiler_version"`
	Intents         []expectedIntentEntry `json:"intents"`
}

func loadExpectedNamed(t *testing.T, name string) expectedSequenceFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var exp expectedSequenceFile
	if err := json.Unmarshal(raw, &exp); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	if len(exp.Intents) == 0 {
		t.Fatalf("%s has no expected intents", name)
	}
	return exp
}

func readWasm(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return raw
}

type replayFlow struct {
	book  *strategywasm.BookSnapshot
	tapes []abi.Tape
}

func (f replayFlow) Book(_ string, _ int64) *strategywasm.BookSnapshot { return f.book }
func (f replayFlow) Tape(_ string, _ int64, _ int64) []abi.Tape        { return f.tapes }

func TestReplay_ReferenceStrategies_ExpectedIntents(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wasm     string
		expected string
	}{
		{"rsi_meanrev", "rsi_meanrev.wasm", "rsi_meanrev_expected.json"},
		{"breakout", "breakout.wasm", "breakout_expected.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts, ds := baseOptions(t)
			opts.Wasm = readWasm(t, tc.wasm)
			exp := loadExpectedNamed(t, tc.expected)
			opts.Params = exp.Params
			var observed []abi.Intent
			opts.IntentObserver = func(i abi.Intent) { observed = append(observed, i) }
			res, err := Run(context.Background(), opts)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(observed) != len(exp.Intents) {
				t.Fatalf("intent count=%d want %d (observed=%+v)", len(observed), len(exp.Intents), observed)
			}
			expectedTrades := 0
			for i, want := range exp.Intents {
				if observed[i] != want.Intent {
					t.Fatalf("intent %d mismatch:\ngot  %+v\nwant %+v", i, observed[i], want.Intent)
				}
				if want.BarIndex < 0 || want.BarIndex >= len(ds.Candles) {
					t.Fatalf("expected bar index %d out of range", want.BarIndex)
				}
				if ds.Candles[want.BarIndex].TS != want.TS {
					t.Fatalf("expected ts %d != dataset ts %d", want.TS, ds.Candles[want.BarIndex].TS)
				}
				if want.BarIndex+1 < len(ds.Candles) {
					expectedTrades++
				}
			}
			if len(res.Trades) != expectedTrades {
				t.Fatalf("trades=%d want %d", len(res.Trades), expectedTrades)
			}
			for i := 0; i < expectedTrades; i++ {
				if res.Trades[i].Side != exp.Intents[i].Intent.Side || res.Trades[i].Qty != exp.Intents[i].Intent.Quantity {
					t.Fatalf("trade %d mismatch: %+v vs intent %+v", i, res.Trades[i], exp.Intents[i].Intent)
				}
			}
			if res.Bars != len(ds.Candles) {
				t.Fatalf("bars=%d want %d", res.Bars, len(ds.Candles))
			}
		})
	}
}

func TestReplay_ImpactModel_UsesBookAndFallback(t *testing.T) {
	opts, ds := baseOptions(t)
	opts.Fees = broker.MapFeeSchedule{}
	opts.OrderFlow = replayFlow{book: &strategywasm.BookSnapshot{
		TS:   ds.Candles[59].TS,
		Bids: []strategywasm.BookLevel{{Price: 120, Qty: 10}},
		Asks: []strategywasm.BookLevel{{Price: 121, Qty: 10}},
	}}
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run with book: %v", err)
	}
	if len(res.Trades) == 0 || res.Trades[0].Side != "sell" {
		t.Fatalf("expected first sell trade, got %+v", res.Trades)
	}
	wantBookPrice := 120 * (1 - 5.0/1e4)
	if math.Abs(res.Trades[0].Price-wantBookPrice) > 1e-9 {
		t.Fatalf("book fill price=%v want %v", res.Trades[0].Price, wantBookPrice)
	}

	opts, ds = baseOptions(t)
	opts.Fees = broker.MapFeeSchedule{}
	opts.OrderFlow = replayFlow{} // provider present but no book -> fallback
	resFallback, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run fallback: %v", err)
	}
	wantFallback := ds.Candles[59].O * (1 - 5.0/1e4)
	if math.Abs(resFallback.Trades[0].Price-wantFallback) > 1e-9 {
		t.Fatalf("fallback fill price=%v want %v", resFallback.Trades[0].Price, wantFallback)
	}
}

func TestSelectBarTicks_AscendingAndFiltered(t *testing.T) {
	flow := replayFlow{tapes: []abi.Tape{
		{TS: 200, Price: 3, Qty: 1},
		{TS: 100, Price: 1, Qty: 1},
		{TS: 150, Price: 2, Qty: 1},
		{TS: 300, Price: 4, Qty: 1},
	}}
	got := selectBarTicks(flow, "BTCUSDT", 100, 200)
	if len(got) != 3 {
		t.Fatalf("ticks=%d want 3: %+v", len(got), got)
	}
	for i, want := range []int64{100, 150, 200} {
		if got[i].TS != want {
			t.Fatalf("tick %d ts=%d want %d", i, got[i].TS, want)
		}
	}
	if selectBarTicks(nil, "BTCUSDT", 0, 10) != nil {
		t.Fatalf("nil provider should yield nil ticks")
	}
	if selectBarTicks(flow, "BTCUSDT", 300, 200) != nil {
		t.Fatalf("inverted window should yield nil ticks")
	}
}

func TestReplay_OnTick_CalledAscendingWithTradingIgnored(t *testing.T) {
	opts, ds := baseOptions(t)
	opts.Wasm = readWasm(t, "tick_emit.wasm")
	all := toCandles(ds)
	opts.Candles = all[:2]
	opts.Params = map[string]float64{}
	opts.OrderFlow = replayFlow{tapes: []abi.Tape{
		{TS: all[0].TS + 1000, Price: 100, Qty: 1, Side: abi.TapeSideBuy, Aggressor: abi.TapeAggressorActive},
		{TS: all[0].TS + 500, Price: 99, Qty: 1, Side: abi.TapeSideSell},
		{TS: all[1].TS + 1000, Price: 101, Qty: 1, Side: abi.TapeSideBuy},
	}}
	var observed []abi.Intent
	opts.IntentObserver = func(i abi.Intent) { observed = append(observed, i) }
	var ticks []abi.TickEvent
	opts.TickObserver = func(ev abi.TickEvent) { ticks = append(ticks, ev) }
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantTicks := []int64{all[0].TS + 500, all[0].TS + 1000, all[1].TS + 1000}
	if len(ticks) != len(wantTicks) {
		t.Fatalf("ticks delivered=%d want %d: %+v", len(ticks), len(wantTicks), ticks)
	}
	for i, wantTS := range wantTicks {
		if ticks[i].TS != wantTS {
			t.Fatalf("tick %d ts=%d want %d (ascending intra-bar order)", i, ticks[i].TS, wantTS)
		}
		if i > 0 && ticks[i].TS <= ticks[i-1].TS {
			t.Fatalf("ticks not ascending: %+v", ticks)
		}
	}
	if len(res.Trades) != 1 {
		t.Fatalf("trades=%d want 1 (only bar emit fills next bar)", len(res.Trades))
	}
	if len(observed) != 2 {
		t.Fatalf("broker submissions=%d want 2 bar emits (tick emits ignored): %+v", len(observed), observed)
	}
	for i, in := range observed {
		if in.ClientRef != "bar-1" {
			t.Fatalf("submission %d client_ref=%q want bar-1", i, in.ClientRef)
		}
	}
	joined := strings.Join(res.Logs, "\n")
	if !strings.Contains(joined, "on_tick") || !strings.Contains(joined, "emit_intent ignored") {
		t.Fatalf("expected on_tick ignore warnings in logs:\n%s", joined)
	}
	if !strings.Contains(joined, "on_order_update") {
		t.Fatalf("expected on_order_update ignore warning when fill delivered:\n%s", joined)
	}
}

func TestReplay_MultiTF_NoLookahead(t *testing.T) {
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
	opts, _ := baseOptions(t)
	opts.Wasm = readWasm(t, "mtf_probe.wasm")
	opts.Symbol = "BTCUSDT"
	opts.Timeframe = "1h"
	opts.Candles = primary
	opts.Params = map[string]float64{}
	opts.CandleSets = map[strategywasm.CandleKey][]abi.Candle{
		{Symbol: "BTCUSDT", Timeframe: "4h"}: secondary,
	}
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run multi-TF: %v", err)
	}
	if res.Bars != len(primary) || len(res.Equity) != len(primary) {
		t.Fatalf("bars=%d equity=%d want %d (on_bar fires on primary TF)", res.Bars, len(res.Equity), len(primary))
	}
	state := res.FinalState
	if len(state) != 24 {
		t.Fatalf("final state len=%d want 24", len(state))
	}
	primaryCount := int32(binary.LittleEndian.Uint32(state[0:4]))
	secondaryCount := int32(binary.LittleEndian.Uint32(state[4:8]))
	lastTS := int64(binary.LittleEndian.Uint64(state[8:16]))
	lastClose := math.Float64frombits(binary.LittleEndian.Uint64(state[16:24]))
	if primaryCount != 5 || secondaryCount != 2 || lastTS != 4*hour || lastClose != 204 {
		t.Fatalf("final MTF state primary=%d secondary=%d lastTS=%d lastClose=%v", primaryCount, secondaryCount, lastTS, lastClose)
	}
}
