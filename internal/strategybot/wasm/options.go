package wasm

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
)

// Defaults for the sandbox runtime.
const (
	// DefaultCallTimeout is the per-export-call watchdog deadline.
	DefaultCallTimeout = 2 * time.Second
	// defaultScratchBytes is preallocated for on_intent_result payloads.
	defaultScratchBytes = 4096
)

// Errors returned by the wasm runtime.
var (
	ErrClockRequired            = errors.New("wasm: Options.Clock is required (inject a deterministic bar clock)")
	ErrRiskGateRequired         = errors.New("wasm: Options.Risk is required (risk gate is mandatory)")
	ErrBrokerRequired           = errors.New("wasm: Options.Broker is required")
	ErrInvalidOption            = errors.New("wasm: invalid option")
	ErrInvalidWasm              = errors.New("wasm: invalid wasm module")
	ErrMissingExport            = errors.New("wasm: missing required export")
	ErrMissingMemory            = errors.New("wasm: module exports no memory")
	ErrUnsupportedSchemaVersion = errors.New("wasm: unsupported schema version")
	ErrInitFailed               = errors.New("wasm: on_init failed")
	ErrExecution                = errors.New("wasm: guest execution failed")
	ErrStrategyError            = errors.New("wasm: strategy returned an error")
	ErrSessionAborted           = errors.New("wasm: session aborted")
	ErrSessionClosed            = errors.New("wasm: session closed")
	ErrWatchdogTimeout          = errors.New("wasm: watchdog timeout")
	ErrMemoryLimit              = errors.New("wasm: memory limit exceeded")
	ErrInvalidMemoryRange       = errors.New("wasm: memory range out of bounds")
	ErrGuestAllocFailed         = errors.New("wasm: guest allocation failed")
)

// CandleKey identifies an OHLCV series.
type CandleKey struct {
	Symbol    string
	Timeframe string
}

// CandleProvider supplies read-only, ordered OHLCV series. Host functions
// candles_count/get_candles are pure reads over this provider (I-2).
type CandleProvider interface {
	Candles(symbol, timeframe string) []abi.Candle
}

// MapCandles is an immutable in-memory CandleProvider.
type MapCandles map[CandleKey][]abi.Candle

// Candles implements CandleProvider.
func (m MapCandles) Candles(symbol, timeframe string) []abi.Candle {
	return m[CandleKey{Symbol: symbol, Timeframe: timeframe}]
}

// LogFunc receives guest log(level, ptr, len) calls.
type LogFunc func(level int, message string)

// PreTradeEvaluator wraps risk.Engine.EvaluatePreTrade semantics; *risk.Engine
// satisfies this interface directly.
type PreTradeEvaluator interface {
	EvaluatePreTrade(req *risk.PreTradeCheckRequest, balance, currentPosition, currentLeverage, marketDepth float64, marketHealthy, venueHealthy bool) *risk.PreTradeCheckResult
}

// RiskContext carries the pre-trade risk evaluation context for a session.
type RiskContext struct {
	Evaluator      PreTradeEvaluator
	TenantID       uuid.UUID
	StrategyID     uuid.UUID
	VenueAccountID uuid.UUID
	InstrumentID   uuid.UUID

	Balance         float64
	CurrentPosition float64
	CurrentLeverage float64
	MarketDepth     float64
	MarketHealthy   bool
	VenueHealthy    bool

	// Price resolves the mark price for market intents. When nil or
	// non-positive, the last close of the current bar's series is used.
	Price func(symbol string) float64
}

// BookLevel is one price level in an order-book snapshot.
type BookLevel struct {
	Price float64
	Qty   float64
}

// BookSnapshot is a top-N order-book snapshot visible at/before a timestamp.
type BookSnapshot struct {
	TS   int64
	Bids []BookLevel
	Asks []BookLevel
}

// OrderFlowProvider supplies P2 order-flow data. Book returns the latest
// snapshot with ts <= atTS (nil when none); Tape returns trades with
// fromTS <= ts <= toTS ordered ascending by ts. Both must be pure reads (I-2).
type OrderFlowProvider interface {
	Book(symbol string, atTS int64) *BookSnapshot
	Tape(symbol string, fromTS, toTS int64) []abi.Tape
}

// DerivativesProvider supplies funding/OI/mark values as of atTS (zero when
// unavailable). Implementations must not expose future observations.
type DerivativesProvider interface {
	FundingRate(symbol, timeframe string, atTS int64) float64
	OpenInterest(symbol string, atTS int64) float64
	MarkPrice(symbol string, atTS int64) float64
}

// AccountProvider exposes read-only account/position state to the strategy
// (in backtests, the replay ledger). Nil providers resolve to zero.
type AccountProvider interface {
	PositionQty(symbol string) float64
	PositionAvgPrice(symbol string) float64
	PositionUnrealizedPnL(symbol string) float64
	Equity() float64
	Balance() float64
	Leverage() float64
}

// Options configures a strategy wasm session.
type Options struct {
	// Clock backs the now_ms() import. Required; backtests inject the current
	// bar/tick timestamp (I-2).
	Clock func() int64
	// Candles backs candles_count/get_candles/indicators. Nil means an empty
	// data set. Host reads are trimmed to ts <= the current primary bar ts.
	Candles CandleProvider
	// OrderFlow backs P2 book_*/tape_*/cvd imports (nil = no data).
	OrderFlow OrderFlowProvider
	// Derivatives backs P2 funding_rate/open_interest/mark_price imports.
	Derivatives DerivativesProvider
	// Account backs P2 read-only account/position imports.
	Account AccountProvider
	// Params backs get_param; missing names resolve to 0.
	Params map[string]float64
	// Risk is the mandatory pre-trade risk gate (I-1).
	Risk *RiskContext
	// Broker is the sole execution path for approved intents (I-1).
	Broker broker.ExecutionAdapter
	// Logger receives guest log() calls; nil discards logs.
	Logger LogFunc
	// MemoryLimitPages caps linear memory. 0 defaults to 1024 pages (64 MiB);
	// values above 1024 are rejected because the contract caps memory at 64 MiB.
	MemoryLimitPages uint32
	// CallTimeout is the per-export-call watchdog deadline. 0 defaults to 2s.
	CallTimeout time.Duration
	// Warmup drops emit_intent calls while true (contract §4.5).
	Warmup bool
}

func (o *Options) normalize() error {
	if o.Clock == nil {
		return ErrClockRequired
	}
	if o.Risk == nil || o.Risk.Evaluator == nil {
		return ErrRiskGateRequired
	}
	if o.Broker == nil {
		return ErrBrokerRequired
	}
	if o.Candles == nil {
		o.Candles = MapCandles(nil)
	}
	if o.Params == nil {
		o.Params = map[string]float64{}
	} else {
		cp := make(map[string]float64, len(o.Params))
		for k, v := range o.Params {
			cp[k] = v
		}
		o.Params = cp
	}
	rc := *o.Risk
	o.Risk = &rc
	if o.MemoryLimitPages == 0 {
		o.MemoryLimitPages = abi.MaxMemoryPages
	}
	if o.MemoryLimitPages > abi.MaxMemoryPages {
		return fmt.Errorf("%w: MemoryLimitPages=%d exceeds 64 MiB cap (%d pages)", ErrInvalidOption, o.MemoryLimitPages, abi.MaxMemoryPages)
	}
	if o.CallTimeout <= 0 {
		o.CallTimeout = DefaultCallTimeout
	}
	return nil
}
