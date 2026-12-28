// Package replay is the P1 backtest engine: deterministic bar iteration,
// injected bar clock, warmup drop window, SimulationBroker fills at next bar
// open, cash/position ledger and metrics (contract v1.2 §4.5, §4.8).
package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

// Errors returned by the replay engine.
var (
	ErrEmptyData      = errors.New("replay: no candles in range")
	ErrInvalidOptions = errors.New("replay: invalid options")
	ErrBarOrder       = errors.New("replay: candles are not strictly ordered by ts")
)

// Trade is one simulated fill (market order at next bar open).
type Trade struct {
	Seq    int       `json:"seq"`
	TS     time.Time `json:"ts"`
	Symbol string    `json:"symbol"`
	Side   string    `json:"side"`
	Qty    float64   `json:"qty"`
	Price  float64   `json:"price"`
	Fee    float64   `json:"fee"`
	PnL    float64   `json:"pnl"`
}

// EquityPoint is the mark-to-market equity at a bar close.
type EquityPoint struct {
	TS     time.Time `json:"ts"`
	Equity float64   `json:"equity"`
}

// Metrics are the P1 backtest metrics persisted on backtest_runs.metrics.
type Metrics struct {
	TotalReturn  float64 `json:"total_return"`
	WinRate      float64 `json:"win_rate"`
	ProfitFactor float64 `json:"profit_factor"`
	MaxDrawdown  float64 `json:"max_drawdown"`
	Sharpe       float64 `json:"sharpe"`
	TradeCount   int     `json:"trade_count"`
}

// Result is the deterministic output of Run (no wall-clock timestamps).
type Result struct {
	Status  string        `json:"status"`
	Metrics Metrics       `json:"metrics"`
	Trades  []Trade       `json:"trades"`
	Equity  []EquityPoint `json:"equity"`
	// Bars is the number of bars processed (on_bar called for every bar,
	// including warmup bars).
	Bars int `json:"-"`
	// Logs captures strategy/risk/broker log lines (not persisted).
	Logs []string `json:"-"`
	// FinalState is the serialized strategy state after the last bar (not
	// persisted; used by tests/P3 checkpoint groundwork).
	FinalState []byte `json:"-"`
}

// Options configures a backtest run.
type Options struct {
	Wasm          []byte
	Symbol        string
	Timeframe     string
	Candles       []abi.Candle
	Params        map[string]float64
	WarmupBars    int
	InitialEquity float64

	TenantID     uuid.UUID
	StrategyID   uuid.UUID
	VenueID      uuid.UUID
	InstrumentID uuid.UUID

	Fees        broker.FeeModel
	Slippage    broker.SlippageModel
	RiskEval    strategywasm.PreTradeEvaluator
	Logger      strategywasm.LogFunc
	CallTimeout time.Duration

	// P2 extensions (contract v1.2 §5).
	// CandleSets supplies extra timeframes for multi-TF strategies; the
	// primary (Symbol, Timeframe) series is always Candles. The runtime trims
	// every timeframe to ts <= current primary bar ts (no lookahead).
	CandleSets map[strategywasm.CandleKey][]abi.Candle
	// OrderFlow supplies intra-bar tape ticks (on_tick) and book snapshots for
	// ImpactModel fills. Nil disables tick replay and book impact.
	OrderFlow strategywasm.OrderFlowProvider
	// Derivatives supplies funding/OI/mark values to P2 host imports.
	Derivatives strategywasm.DerivativesProvider
	// IntentObserver, when set, is called for every accepted-submit attempt
	// (test/conformance hook; does not alter execution).
	IntentObserver func(abi.Intent)
	// TickObserver, when set, is called for every intra-bar tick delivered to
	// on_tick in delivery order (test/conformance hook).
	TickObserver func(abi.TickEvent)
}

type replayProvider struct {
	sets map[strategywasm.CandleKey][]abi.Candle
}

func (p *replayProvider) Candles(symbol, timeframe string) []abi.Candle {
	return p.sets[strategywasm.CandleKey{Symbol: symbol, Timeframe: timeframe}]
}

type observingAdapter struct {
	sim      *broker.SimulationBroker
	observer func(abi.Intent)
}

func (a *observingAdapter) SubmitIntent(ctx context.Context, intent abi.Intent) (broker.SubmitResult, error) {
	if a.observer != nil {
		a.observer(intent)
	}
	return a.sim.SubmitIntent(ctx, intent)
}

type replayBookSource struct {
	provider strategywasm.OrderFlowProvider
	atTS     *int64
}

func (s *replayBookSource) Book(symbol string) *broker.OrderBook {
	if s.provider == nil {
		return nil
	}
	snap := s.provider.Book(symbol, *s.atTS)
	if snap == nil {
		return nil
	}
	toLevels := func(in []strategywasm.BookLevel) []broker.PriceLevel {
		out := make([]broker.PriceLevel, len(in))
		for i, lvl := range in {
			out[i] = broker.PriceLevel{Price: lvl.Price, Qty: lvl.Qty}
		}
		return out
	}
	return &broker.OrderBook{Bids: toLevels(snap.Bids), Asks: toLevels(snap.Asks)}
}

type replayAccount struct {
	book   *ledger
	symbol string
	mark   *float64
}

func (a *replayAccount) PositionQty(symbol string) float64 {
	if symbol != a.symbol {
		return 0
	}
	return a.book.position
}

func (a *replayAccount) PositionAvgPrice(symbol string) float64 {
	if symbol != a.symbol {
		return 0
	}
	return a.book.avgEntry
}

func (a *replayAccount) PositionUnrealizedPnL(symbol string) float64 {
	if symbol != a.symbol {
		return 0
	}
	return a.book.unrealized(*a.mark)
}

func (a *replayAccount) Equity() float64 {
	return a.book.equity(*a.mark)
}

func (a *replayAccount) Balance() float64 {
	return a.book.cash
}

func (a *replayAccount) Leverage() float64 {
	return 1
}

// selectBarTicks filters provider tape rows to [fromTS, toTS] and sorts them
// ascending by ts (stable, deterministic).
func selectBarTicks(provider strategywasm.OrderFlowProvider, symbol string, fromTS, toTS int64) []abi.Tape {
	if provider == nil || toTS < fromTS {
		return nil
	}
	raw := provider.Tape(symbol, fromTS, toTS)
	if len(raw) == 0 {
		return nil
	}
	out := make([]abi.Tape, 0, len(raw))
	for _, tr := range raw {
		if tr.TS < fromTS || tr.TS > toTS {
			continue
		}
		out = append(out, tr)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

func tapeSideString(side int32) string {
	if side == abi.TapeSideSell {
		return abi.SideSell
	}
	return abi.SideBuy
}

func timeframeMillis(tf string) int64 {
	seconds, ok := timeframeSeconds(tf)
	if !ok || seconds <= 0 {
		return 0
	}
	return int64(seconds * 1000)
}

// Iterator walks bars in strict timestamp order (no skip/gap).
type Iterator struct {
	candles []abi.Candle
	index   int
}

// NewIterator validates that bars are strictly ordered by ts ascending.
func NewIterator(candles []abi.Candle) (*Iterator, error) {
	for i := 1; i < len(candles); i++ {
		if candles[i].TS <= candles[i-1].TS {
			return nil, fmt.Errorf("%w: bar %d ts %d <= previous ts %d", ErrBarOrder, i, candles[i].TS, candles[i-1].TS)
		}
	}
	return &Iterator{candles: candles, index: -1}, nil
}

// Next advances to the next bar; ok is false when the iterator is exhausted.
func (it *Iterator) Next() (bar abi.Candle, ok bool) {
	next := it.index + 1
	if next < 0 || next >= len(it.candles) {
		return abi.Candle{}, false
	}
	it.index = next
	return it.candles[next], true
}

// Len returns the total number of bars.
func (it *Iterator) Len() int { return len(it.candles) }

// Index returns the index of the most recently returned bar (-1 before Next).
func (it *Iterator) Index() int { return it.index }

// PeekNext returns the next bar without advancing, if any.
func (it *Iterator) PeekNext() (abi.Candle, bool) {
	next := it.index + 1
	if next < 0 || next >= len(it.candles) {
		return abi.Candle{}, false
	}
	return it.candles[next], true
}

// ledger tracks cash, signed position, VWAP entry, realized PnL and equity.
// Fill prices are all-in (slippage + fee embedded per contract §4.5), so the
// fee must not be deducted a second time.
type ledger struct {
	initial  float64
	cash     float64
	position float64
	avgEntry float64
	realized float64
}

func newLedger(initial float64) *ledger {
	return &ledger{initial: initial, cash: initial}
}

func (l *ledger) applyFill(f broker.Fill) float64 {
	signed := f.Qty
	if f.Side == abi.SideSell {
		signed = -f.Qty
	}
	price := f.Price
	realized := 0.0
	if l.position == 0 || (l.position > 0) == (signed > 0) {
		newPos := l.position + signed
		if newPos != 0 {
			l.avgEntry = (l.position*l.avgEntry + signed*price) / newPos
		} else {
			l.avgEntry = 0
		}
		l.position = newPos
	} else {
		closeQty := math.Min(math.Abs(l.position), math.Abs(signed))
		if l.position > 0 {
			realized = (price - l.avgEntry) * closeQty
		} else {
			realized = (l.avgEntry - price) * closeQty
		}
		l.position += signed
		if l.position == 0 {
			l.avgEntry = 0
		} else if (l.position > 0 && signed > 0) || (l.position < 0 && signed < 0) {
			l.avgEntry = price
		}
	}
	l.cash -= signed * price
	l.realized += realized
	return realized
}

func (l *ledger) equity(mark float64) float64 {
	return l.cash + l.position*mark
}

func (l *ledger) unrealized(mark float64) float64 {
	return l.position * (mark - l.avgEntry)
}

// Run executes the strategy over the candle series synchronously.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if len(opts.Candles) == 0 {
		return nil, ErrEmptyData
	}
	if opts.Symbol == "" || opts.Timeframe == "" {
		return nil, fmt.Errorf("%w: symbol and timeframe are required", ErrInvalidOptions)
	}
	if math.IsNaN(opts.InitialEquity) || math.IsInf(opts.InitialEquity, 0) || opts.InitialEquity <= 0 {
		return nil, fmt.Errorf("%w: initial_equity must be positive and finite", ErrInvalidOptions)
	}
	if opts.WarmupBars < 0 {
		return nil, fmt.Errorf("%w: warmup_bars must be >= 0", ErrInvalidOptions)
	}
	iter, err := NewIterator(opts.Candles)
	if err != nil {
		return nil, err
	}

	var evaluator strategywasm.PreTradeEvaluator = risk.NewEngine(risk.DefaultRiskConfig())
	if opts.RiskEval != nil {
		evaluator = opts.RiskEval
	}
	var logs []string
	logger := func(level int, msg string) {
		logs = append(logs, msg)
		if opts.Logger != nil {
			opts.Logger(level, msg)
		}
	}

	currentTS := int64(0)
	bookTS := int64(0)
	mark := 0.0
	providerSets := map[strategywasm.CandleKey][]abi.Candle{}
	for key, series := range opts.CandleSets {
		providerSets[key] = series
	}
	providerSets[strategywasm.CandleKey{Symbol: opts.Symbol, Timeframe: opts.Timeframe}] = opts.Candles
	provider := &replayProvider{sets: providerSets}
	simCfg := broker.Config{
		VenueID:      opts.VenueID,
		InstrumentID: opts.InstrumentID,
		Fees:         opts.Fees,
		Slippage:     opts.Slippage,
	}
	if opts.OrderFlow != nil {
		simCfg.Impact = &broker.ImpactModel{Source: &replayBookSource{provider: opts.OrderFlow, atTS: &bookTS}}
	}
	sim := broker.NewSimulationBroker(simCfg)
	var adapter broker.ExecutionAdapter = sim
	if opts.IntentObserver != nil {
		adapter = &observingAdapter{sim: sim, observer: opts.IntentObserver}
	}
	book := newLedger(opts.InitialEquity)
	acct := &replayAccount{book: book, symbol: opts.Symbol, mark: &mark}
	riskCtx := &strategywasm.RiskContext{
		Evaluator:       evaluator,
		TenantID:        opts.TenantID,
		StrategyID:      opts.StrategyID,
		VenueAccountID:  opts.VenueID,
		InstrumentID:    opts.InstrumentID,
		Balance:         opts.InitialEquity,
		CurrentPosition: 0,
		CurrentLeverage: 1,
		MarketDepth:     1_000_000_000,
		MarketHealthy:   true,
		VenueHealthy:    true,
	}
	wsOpts := strategywasm.Options{
		Clock:       func() int64 { return currentTS },
		Candles:     provider,
		OrderFlow:   opts.OrderFlow,
		Derivatives: opts.Derivatives,
		Account:     acct,
		Params:      opts.Params,
		Risk:        riskCtx,
		Broker:      adapter,
		Logger:      logger,
		CallTimeout: opts.CallTimeout,
	}
	session, err := strategywasm.NewSession(ctx, opts.Wasm, wsOpts)
	if err != nil {
		return nil, fmt.Errorf("replay: create session: %w", err)
	}
	defer func() { _ = session.Close(context.Background()) }()

	trades := make([]Trade, 0)
	equity := make([]EquityPoint, 0, len(opts.Candles))
	seq := 0
	bars := 0
	for {
		bar, ok := iter.Next()
		if !ok {
			break
		}
		idx := bars
		bars++
		currentTS = bar.TS
		bookTS = bar.TS
		mark = bar.Close

		fills, err := sim.OnBar(ctx, bar)
		if err != nil {
			return nil, fmt.Errorf("replay: broker fill at bar %d: %w", idx, err)
		}
		for _, f := range fills {
			seq++
			realized := book.applyFill(f)
			trades = append(trades, Trade{
				Seq:    seq,
				TS:     time.UnixMilli(bar.TS).UTC(),
				Symbol: f.Symbol,
				Side:   f.Side,
				Qty:    f.Qty,
				Price:  f.Price,
				Fee:    f.Fee,
				PnL:    realized,
			})
			updatePayload, mErr := json.Marshal(abi.OrderUpdateEvent{
				Type:      "order_update",
				Status:    "FILLED",
				Symbol:    f.Symbol,
				Side:      f.Side,
				Qty:       f.Qty,
				Price:     f.Price,
				Fee:       f.Fee,
				TS:        bar.TS,
				ClientRef: f.Intent.ClientRef,
			})
			if mErr != nil {
				return nil, fmt.Errorf("replay: marshal order_update: %w", mErr)
			}
			if err := session.OnOrderUpdate(ctx, updatePayload); err != nil {
				return nil, fmt.Errorf("replay: on_order_update at bar %d: %w", idx, err)
			}
		}

		session.SetWarmup(idx < opts.WarmupBars)
		if err := session.OnBar(ctx, opts.Symbol, opts.Timeframe, bar.TS); err != nil {
			return nil, fmt.Errorf("replay: on_bar at bar %d: %w", idx, err)
		}

		if opts.OrderFlow != nil {
			fromTS := bar.TS
			var toTS int64
			if next, hasNext := iter.PeekNext(); hasNext {
				toTS = next.TS - 1
			} else if dur := timeframeMillis(opts.Timeframe); dur > 0 {
				toTS = bar.TS + dur - 1
			} else {
				toTS = bar.TS
			}
			for _, tick := range selectBarTicks(opts.OrderFlow, opts.Symbol, fromTS, toTS) {
				currentTS = tick.TS
				mark = tick.Price
				ev := abi.TickEvent{
					Type:      "trade",
					TS:        tick.TS,
					Symbol:    opts.Symbol,
					Price:     tick.Price,
					Qty:       tick.Qty,
					Side:      tapeSideString(tick.Side),
					Aggressor: tick.Aggressor != 0,
				}
				if opts.TickObserver != nil {
					opts.TickObserver(ev)
				}
				tickPayload, mErr := json.Marshal(ev)
				if mErr != nil {
					return nil, fmt.Errorf("replay: marshal tick: %w", mErr)
				}
				if err := session.OnTick(ctx, tickPayload); err != nil {
					return nil, fmt.Errorf("replay: on_tick at bar %d: %w", idx, err)
				}
			}
		}

		currentTS = bar.TS
		mark = bar.Close
		equity = append(equity, EquityPoint{
			TS:     time.UnixMilli(bar.TS).UTC(),
			Equity: sanitize(book.equity(bar.Close)),
		})
	}

	var finalState []byte
	if st, stateErr := session.SerializeState(ctx); stateErr == nil {
		finalState = st
	}
	metrics := computeMetrics(opts.InitialEquity, equity, trades, opts.Timeframe)
	return &Result{
		Status:     "COMPLETED",
		Metrics:    metrics,
		Trades:     trades,
		Equity:     equity,
		Bars:       bars,
		Logs:       logs,
		FinalState: finalState,
	}, nil
}

func computeMetrics(initial float64, equity []EquityPoint, trades []Trade, timeframe string) Metrics {
	m := Metrics{TradeCount: len(trades)}
	final := initial
	if len(equity) > 0 {
		final = equity[len(equity)-1].Equity
	}
	if initial != 0 {
		m.TotalReturn = sanitize((final - initial) / initial)
	}

	wins, losses := 0, 0
	grossProfit, grossLoss := 0.0, 0.0
	for _, t := range trades {
		switch {
		case t.PnL > 0:
			wins++
			grossProfit += t.PnL
		case t.PnL < 0:
			losses++
			grossLoss += -t.PnL
		}
	}
	closed := wins + losses
	if closed > 0 {
		m.WinRate = sanitize(float64(wins) / float64(closed))
	}
	if grossLoss > 0 {
		m.ProfitFactor = sanitize(grossProfit / grossLoss)
	}

	peak := initial
	maxDD := 0.0
	for _, p := range equity {
		if p.Equity > peak {
			peak = p.Equity
		}
		if peak > 0 {
			dd := (peak - p.Equity) / peak
			if dd > maxDD {
				maxDD = dd
			}
		}
	}
	m.MaxDrawdown = sanitize(maxDD)

	if len(equity) > 1 {
		returns := make([]float64, 0, len(equity))
		prev := initial
		for _, p := range equity {
			if prev > 0 {
				returns = append(returns, (p.Equity-prev)/prev)
			} else {
				returns = append(returns, 0)
			}
			prev = p.Equity
		}
		if len(returns) > 1 {
			mean := 0.0
			for _, r := range returns {
				mean += r
			}
			mean /= float64(len(returns))
			variance := 0.0
			for _, r := range returns {
				d := r - mean
				variance += d * d
			}
			variance /= float64(len(returns) - 1)
			std := math.Sqrt(variance)
			if std > 0 && !math.IsNaN(std) && !math.IsInf(std, 0) {
				m.Sharpe = sanitize((mean / std) * math.Sqrt(periodsPerYear(timeframe)))
			}
		}
	}
	return m
}

func periodsPerYear(timeframe string) float64 {
	seconds, ok := timeframeSeconds(timeframe)
	if !ok || seconds <= 0 {
		return 1
	}
	return (365 * 24 * 60 * 60) / seconds
}

func timeframeSeconds(tf string) (float64, bool) {
	if len(tf) < 2 {
		return 0, false
	}
	unit := tf[len(tf)-1]
	n, err := strconv.ParseFloat(tf[:len(tf)-1], 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	switch unit {
	case 's':
		return n, true
	case 'm':
		return n * 60, true
	case 'h':
		return n * 3600, true
	case 'd':
		return n * 86400, true
	case 'w':
		return n * 7 * 86400, true
	default:
		return 0, false
	}
}

func sanitize(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
