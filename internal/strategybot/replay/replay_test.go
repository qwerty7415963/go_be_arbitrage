package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
)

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

func loadFixture(t *testing.T) (fixtureDataset, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "ohlcv_btcusdt_1h.json"))
	if err != nil {
		t.Fatalf("read dataset: %v", err)
	}
	var ds fixtureDataset
	if err := json.Unmarshal(raw, &ds); err != nil {
		t.Fatalf("parse dataset: %v", err)
	}
	wasmBytes, err := os.ReadFile(filepath.Join("..", "testdata", "sma_cross.wasm"))
	if err != nil {
		t.Fatalf("read wasm: %v", err)
	}
	return ds, wasmBytes
}

func toCandles(ds fixtureDataset) []abi.Candle {
	out := make([]abi.Candle, len(ds.Candles))
	for i, b := range ds.Candles {
		out[i] = abi.Candle{Open: b.O, High: b.H, Low: b.L, Close: b.C, Volume: b.V, TS: b.TS}
	}
	return out
}

func baseOptions(t *testing.T) (Options, fixtureDataset) {
	t.Helper()
	ds, wasmBytes := loadFixture(t)
	return Options{
		Wasm:          wasmBytes,
		Symbol:        ds.Symbol,
		Timeframe:     ds.Timeframe,
		Candles:       toCandles(ds),
		Params:        map[string]float64{"qty": 0.1},
		InitialEquity: 10000,
		TenantID:      uuid.New(),
		StrategyID:    uuid.New(),
		VenueID:       uuid.New(),
		InstrumentID:  uuid.New(),
		Fees:          broker.MapFeeSchedule{},
	}, ds
}

func TestIterator_BarOrder(t *testing.T) {
	candles := []abi.Candle{{TS: 1000}, {TS: 2000}, {TS: 3000}}
	it, err := NewIterator(candles)
	if err != nil {
		t.Fatalf("NewIterator: %v", err)
	}
	if it.Len() != 3 || it.Index() != -1 {
		t.Fatalf("len=%d index=%d", it.Len(), it.Index())
	}
	if peek, ok := it.PeekNext(); !ok || peek.TS != 1000 {
		t.Fatalf("PeekNext=%+v ok=%v want 1000", peek, ok)
	}
	if it.Index() != -1 {
		t.Fatalf("PeekNext must not advance index: %d", it.Index())
	}
	var got []int64
	for {
		bar, ok := it.Next()
		if !ok {
			break
		}
		got = append(got, bar.TS)
	}
	if _, ok := it.PeekNext(); ok {
		t.Fatalf("PeekNext after exhaustion should be false")
	}
	if len(got) != 3 || got[0] != 1000 || got[1] != 2000 || got[2] != 3000 {
		t.Fatalf("bar order/skip mismatch: %v", got)
	}
	if it.Index() != 2 {
		t.Fatalf("final index=%d want 2", it.Index())
	}
	if _, err := NewIterator([]abi.Candle{{TS: 2000}, {TS: 1000}}); !errors.Is(err, ErrBarOrder) {
		t.Fatalf("out-of-order bars should fail: %v", err)
	}
	if _, err := NewIterator([]abi.Candle{{TS: 2000}, {TS: 2000}}); !errors.Is(err, ErrBarOrder) {
		t.Fatalf("duplicate ts should fail: %v", err)
	}
}

func TestReplay_SMACross_SyntheticDataset(t *testing.T) {
	opts, ds := baseOptions(t)
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != "COMPLETED" {
		t.Fatalf("status=%q", res.Status)
	}
	if res.Bars != len(ds.Candles) {
		t.Fatalf("bars=%d want %d", res.Bars, len(ds.Candles))
	}
	if len(res.Equity) != len(ds.Candles) {
		t.Fatalf("equity points=%d want %d", len(res.Equity), len(ds.Candles))
	}
	if len(res.Trades) != 8 {
		t.Fatalf("trades=%d want 8", len(res.Trades))
	}
	if res.Metrics.TradeCount != 8 {
		t.Fatalf("metrics.trade_count=%d want 8", res.Metrics.TradeCount)
	}
	first := res.Trades[0]
	if first.Seq != 1 || first.Side != "sell" {
		t.Fatalf("first trade: %+v", first)
	}
	if first.TS.UnixMilli() != ds.Candles[59].TS {
		t.Fatalf("first fill ts=%d want next bar %d", first.TS.UnixMilli(), ds.Candles[59].TS)
	}
	wantPrice := ds.Candles[59].O * (1 - 5.0/1e4)
	if math.Abs(first.Price-wantPrice) > 1e-9 {
		t.Fatalf("first fill price=%v want %v (default 5bps fee, 0 slip)", first.Price, wantPrice)
	}
	for _, tr := range res.Trades {
		if tr.TS.UnixMilli() < ds.Candles[0].TS || tr.TS.UnixMilli() > ds.Candles[len(ds.Candles)-1].TS {
			t.Fatalf("trade ts outside data range: %v", tr.TS)
		}
	}
	for _, f := range []float64{
		res.Metrics.TotalReturn, res.Metrics.WinRate, res.Metrics.ProfitFactor,
		res.Metrics.MaxDrawdown, res.Metrics.Sharpe,
	} {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			t.Fatalf("non-finite metric: %+v", res.Metrics)
		}
	}
	if res.Metrics.MaxDrawdown < 0 || res.Metrics.MaxDrawdown > 1 {
		t.Fatalf("max_drawdown=%v out of [0,1]", res.Metrics.MaxDrawdown)
	}
	if res.Metrics.WinRate < 0 || res.Metrics.WinRate > 1 {
		t.Fatalf("win_rate=%v out of [0,1]", res.Metrics.WinRate)
	}
}

func TestReplay_Determinism_RunTwiceIdentical(t *testing.T) {
	opts, _ := baseOptions(t)
	first, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	second, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	raw1, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal first: %v", err)
	}
	raw2, err := json.Marshal(second)
	if err != nil {
		t.Fatalf("marshal second: %v", err)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("backtest runs are not byte-identical\na=%s\nb=%s", raw1, raw2)
	}
}

func TestReplay_WarmupDropsIntents(t *testing.T) {
	opts, ds := baseOptions(t)
	opts.WarmupBars = 60
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Bars != len(ds.Candles) {
		t.Fatalf("bars=%d want %d (on_bar must run in warmup too)", res.Bars, len(ds.Candles))
	}
	if len(res.Trades) != 7 {
		t.Fatalf("trades=%d want 7 (first cross at bar 58 must be dropped in warmup)", len(res.Trades))
	}
	if res.Trades[0].TS.UnixMilli() != ds.Candles[74].TS {
		t.Fatalf("first live trade ts=%d want fill after bar 73 at bar 74", res.Trades[0].TS.UnixMilli())
	}

	allWarmup := opts
	allWarmup.WarmupBars = len(ds.Candles)
	resAll, err := Run(context.Background(), allWarmup)
	if err != nil {
		t.Fatalf("all-warmup Run: %v", err)
	}
	if len(resAll.Trades) != 0 || resAll.Metrics.TradeCount != 0 {
		t.Fatalf("warmup intents must be dropped without trades: %+v", resAll.Trades)
	}
	if resAll.Bars != len(ds.Candles) {
		t.Fatalf("all-warmup bars=%d want %d", resAll.Bars, len(ds.Candles))
	}
	lastEquity := resAll.Equity[len(resAll.Equity)-1].Equity
	if lastEquity != opts.InitialEquity {
		t.Fatalf("equity changed during all-warmup run: %v vs %v", lastEquity, opts.InitialEquity)
	}
}

func TestReplay_EmptyDataRange(t *testing.T) {
	opts, _ := baseOptions(t)
	opts.Candles = nil
	if _, err := Run(context.Background(), opts); !errors.Is(err, ErrEmptyData) {
		t.Fatalf("expected ErrEmptyData, got %v", err)
	}
	opts.Candles = []abi.Candle{}
	if _, err := Run(context.Background(), opts); !errors.Is(err, ErrEmptyData) {
		t.Fatalf("expected ErrEmptyData for empty slice, got %v", err)
	}
	opts, _ = baseOptions(t)
	opts.InitialEquity = 0
	if _, err := Run(context.Background(), opts); !errors.Is(err, ErrInvalidOptions) {
		t.Fatalf("expected ErrInvalidOptions, got %v", err)
	}
	opts, _ = baseOptions(t)
	opts.WarmupBars = -1
	if _, err := Run(context.Background(), opts); !errors.Is(err, ErrInvalidOptions) {
		t.Fatalf("negative warmup: %v", err)
	}
}

func TestReplay_RiskFail_NoTradesDecisionLogged(t *testing.T) {
	opts, ds := baseOptions(t)
	opts.InitialEquity = 1_000_000
	opts.Params = map[string]float64{"qty": 1000}
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Trades) != 0 {
		t.Fatalf("risk-failed intents must not fill: %+v", res.Trades)
	}
	if res.Metrics.TradeCount != 0 {
		t.Fatalf("trade_count=%d want 0", res.Metrics.TradeCount)
	}
	if len(res.Equity) != len(ds.Candles) {
		t.Fatalf("equity points=%d want %d", len(res.Equity), len(ds.Candles))
	}
	for _, p := range res.Equity {
		if p.Equity != 1_000_000 {
			t.Fatalf("equity should stay flat on rejected intents: %v", p.Equity)
		}
	}
	found := false
	for _, line := range res.Logs {
		if strings.Contains(line, "rejected by risk") && strings.Contains(line, "notional limit exceeded") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("risk rejection decision not logged: %v", res.Logs)
	}
}

func TestAccounting_CashPlusUnrealizedInvariant(t *testing.T) {
	book := newLedger(1000)
	mark := 110.0
	check := func(label string) {
		t.Helper()
		eq := book.equity(mark)
		unrealized := book.unrealized(mark)
		if math.Abs(eq-(book.cash+book.position*book.avgEntry+unrealized)) > 1e-9 {
			t.Fatalf("%s: equity invariant broken: eq=%v cash=%v pos=%v avg=%v unreal=%v",
				label, eq, book.cash, book.position, book.avgEntry, unrealized)
		}
		if math.Abs(book.cash+book.position*book.avgEntry-(book.initial+book.realized)) > 1e-9 {
			t.Fatalf("%s: realized invariant broken: cash=%v pos=%v avg=%v initial=%v realized=%v",
				label, book.cash, book.position, book.avgEntry, book.initial, book.realized)
		}
	}

	realized := book.applyFill(broker.Fill{Side: abi.SideBuy, Qty: 1, Price: 100})
	if realized != 0 {
		t.Fatalf("open buy realized=%v", realized)
	}
	check("after buy 1@100")
	if math.Abs(book.equity(mark)-1010) > 1e-9 {
		t.Fatalf("equity after buy=%v want 1010", book.equity(mark))
	}

	realized = book.applyFill(broker.Fill{Side: abi.SideBuy, Qty: 0.5, Price: 110})
	if realized != 0 {
		t.Fatalf("add buy realized=%v", realized)
	}
	check("after buy 0.5@110")
	if math.Abs(book.avgEntry-(1*100+0.5*110)/1.5) > 1e-9 {
		t.Fatalf("avgEntry=%v", book.avgEntry)
	}

	realized = book.applyFill(broker.Fill{Side: abi.SideSell, Qty: 1, Price: 120})
	wantRealized := (120 - (1*100+0.5*110)/1.5) * 1
	if math.Abs(realized-wantRealized) > 1e-9 {
		t.Fatalf("partial close realized=%v want %v", realized, wantRealized)
	}
	mark = 120
	check("after sell 1@120")

	realized = book.applyFill(broker.Fill{Side: abi.SideSell, Qty: 1, Price: 90})
	wantRealized = (90 - (1*100+0.5*110)/1.5) * 0.5
	if math.Abs(realized-wantRealized) > 1e-9 {
		t.Fatalf("flip realized=%v want %v", realized, wantRealized)
	}
	if math.Abs(book.position+0.5) > 1e-9 || math.Abs(book.avgEntry-90) > 1e-9 {
		t.Fatalf("flip position=%v avg=%v want -0.5/90", book.position, book.avgEntry)
	}
	mark = 80
	check("after flip sell 1@90")
	if math.Abs(book.unrealized(mark)-5) > 1e-9 {
		t.Fatalf("short unrealized=%v want 5", book.unrealized(mark))
	}
}

func TestReplay_AccountingInvariantHoldsOnResult(t *testing.T) {
	opts, ds := baseOptions(t)
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	book := newLedger(opts.InitialEquity)
	for _, tr := range res.Trades {
		book.applyFill(broker.Fill{Side: tr.Side, Qty: tr.Qty, Price: tr.Price})
	}
	lastClose := ds.Candles[len(ds.Candles)-1].C
	finalEquity := res.Equity[len(res.Equity)-1].Equity
	if math.Abs(finalEquity-book.equity(lastClose)) > 1e-9 {
		t.Fatalf("final equity=%v ledger=%v", finalEquity, book.equity(lastClose))
	}
	if math.Abs(finalEquity-(book.cash+book.position*book.avgEntry+book.unrealized(lastClose))) > 1e-9 {
		t.Fatalf("cash+unrealized invariant broken on replay result")
	}
}

func TestComputeMetrics(t *testing.T) {
	base := time.UnixMilli(1_700_000_000_000).UTC()
	equity := []EquityPoint{
		{TS: base, Equity: 1000},
		{TS: base.Add(time.Hour), Equity: 1100},
		{TS: base.Add(2 * time.Hour), Equity: 990},
		{TS: base.Add(3 * time.Hour), Equity: 1200},
	}
	trades := []Trade{
		{Seq: 1, PnL: 100},
		{Seq: 2, PnL: -110},
		{Seq: 3, PnL: 210},
		{Seq: 4, PnL: 0},
	}
	m := computeMetrics(1000, equity, trades, "1h")
	if m.TradeCount != 4 {
		t.Fatalf("trade_count=%d", m.TradeCount)
	}
	if math.Abs(m.TotalReturn-0.2) > 1e-12 {
		t.Fatalf("total_return=%v want 0.2", m.TotalReturn)
	}
	if math.Abs(m.WinRate-2.0/3.0) > 1e-12 {
		t.Fatalf("win_rate=%v want 2/3", m.WinRate)
	}
	if math.Abs(m.ProfitFactor-310.0/110.0) > 1e-12 {
		t.Fatalf("profit_factor=%v want 310/110", m.ProfitFactor)
	}
	if math.Abs(m.MaxDrawdown-0.1) > 1e-12 {
		t.Fatalf("max_drawdown=%v want 0.1", m.MaxDrawdown)
	}
	if math.IsNaN(m.Sharpe) || math.IsInf(m.Sharpe, 0) {
		t.Fatalf("sharpe non-finite: %v", m.Sharpe)
	}
	empty := computeMetrics(1000, nil, nil, "unknown")
	if empty != (Metrics{}) {
		t.Fatalf("empty metrics should be zero: %+v", empty)
	}
}
