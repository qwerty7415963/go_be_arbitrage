// Package abi defines the frozen Go/AssemblyScript boundary for strategy-bot
// (contract v1.1 §2): module names, memory layouts, string helpers and the
// intent JSON schema.
//
// The exact wasm-level signatures are documented in ABI.md next to this file.
package abi

import (
	"errors"
	"sort"
)

const (
	// HostModule is the wasm import module name provided by the Go host.
	HostModule = "env"

	// SchemaVersion is the current strategy state/ABI schema version. The
	// strategy exports get_schema_version() which must return this value for
	// artifacts produced by the P1 toolchain.
	SchemaVersion = 1

	// CandleSize is the packed Candle layout size in bytes (contract §2.4).
	CandleSize = 48
	// CandleCloseOffset is the byte offset of the Close field in a Candle.
	CandleCloseOffset = 24

	// TapeSize is the packed Tape layout size in bytes (contract §2.4).
	TapeSize = 40

	// MaxMemoryPages is the 64 MiB linear-memory cap (1024 * 64 KiB) mandated
	// by contract §1.1 I-4 / §2.
	MaxMemoryPages = 1024
)

// P1 host import function names (contract §2.2 + compiler runtime hook).
const (
	ImportNowMS        = "now_ms"
	ImportCandlesCount = "candles_count"
	ImportGetCandles   = "get_candles"
	ImportEmitIntent   = "emit_intent"
	ImportLog          = "log"
	ImportGetParam     = "get_param"

	// ImportAbort is emitted by the AssemblyScript runtime (--runtime stub)
	// for unreachable/abort paths. It is runtime plumbing, not a data or
	// trading function, and never touches the broker.
	ImportAbort = "abort"
)

// P2 host import function names (contract v1.2 §2.2).
const (
	ImportBookDepth       = "book_depth"
	ImportBookBid         = "book_bid"
	ImportBookBidQty      = "book_bid_qty"
	ImportBookAsk         = "book_ask"
	ImportBookAskQty      = "book_ask_qty"
	ImportBookImbalance   = "book_imbalance"
	ImportTapeCount       = "tape_count"
	ImportGetTape         = "get_tape"
	ImportCVD             = "cvd"
	ImportFundingRate     = "funding_rate"
	ImportOpenInterest    = "open_interest"
	ImportMarkPrice       = "mark_price"
	ImportIndSMA          = "ind_sma"
	ImportIndEMA          = "ind_ema"
	ImportIndRSI          = "ind_rsi"
	ImportIndMACD         = "ind_macd"
	ImportIndATR          = "ind_atr"
	ImportIndBollinger    = "ind_bollinger"
	ImportPositionQty     = "position_qty"
	ImportPositionAvg     = "position_avg_price"
	ImportPositionUnreal  = "position_unrealized_pnl"
	ImportAccountEquity   = "account_equity"
	ImportAccountBalance  = "account_balance"
	ImportAccountLeverage = "account_leverage"
	ImportCancelIntent    = "cancel_intent"
	ImportClosePosition   = "close_position"
)

// Export function names (contract §2.3 + AssemblyScript runtime helper).
const (
	ExportOnInit           = "on_init"
	ExportOnBar            = "on_bar"
	ExportOnTick           = "on_tick"
	ExportOnOrderUpdate    = "on_order_update"
	ExportOnIntentResult   = "on_intent_result"
	ExportGetStateSize     = "get_state_size"
	ExportSerializeState   = "serialize_state"
	ExportRestoreState     = "restore_state"
	ExportGetSchemaVersion = "get_schema_version"
	ExportGuestAlloc       = "__new" // exported by asc when --exportRuntime is set
)

// HostReturnOK is the success return code for host functions.
const HostReturnOK = 0

// Host error return codes. Negative values are errors (contract §2.2:
// emit_intent "trả intent id (dương) hoặc lỗi (âm)").
const (
	// HostReturnDropped means emit_intent was dropped (e.g. warmup window):
	// not an error, not a trade.
	HostReturnDropped = 0
	// HostErrMemory means a guest memory range was invalid or out of bounds.
	HostErrMemory = -1
	// HostErrArgs means string arguments were invalid (UTF-8/bounds) or an
	// integer range argument was negative.
	HostErrArgs = -2
	// HostErrInvalidIntent means the intent payload was not valid JSON or
	// failed schema validation.
	HostErrInvalidIntent = -3
	// HostErrCallback means delivering on_intent_result failed.
	HostErrCallback = -4
	// HostErrDenied is a fail-closed denial when the risk gate or execution
	// adapter is not configured.
	HostErrDenied = -5
	// HostErrNotCancelable is returned by cancel_intent when the intent id is
	// unknown, already terminal, or the adapter cannot cancel it.
	HostErrNotCancelable = -6
)

// Log levels for the log(level, ptr, len) host import.
const (
	LogDebug = 0
	LogInfo  = 1
	LogWarn  = 2
	LogError = 3
)

// P2 Tape enum values (contract §2.4 freezes the byte layout; values are P2
// semantics documented in ABI.md).
const (
	TapeSideBuy  int32 = 0
	TapeSideSell int32 = 1

	TapeAggressorPassive int32 = 0
	TapeAggressorActive  int32 = 1
)

// P2 indicator output selectors.
const (
	MACDLine      int32 = 0
	MACDSignal    int32 = 1
	MACDHistogram int32 = 2

	BandMiddle int32 = 0
	BandUpper  int32 = 1
	BandLower  int32 = 2
)

// HostImportNames returns the full sorted allowlist of host imports exposed on
// module "env" in P2 (P1 surface + contract §2.2 P2 extensions). Tests assert
// this surface never exposes direct broker access (invariant I-1).
func HostImportNames() []string {
	names := []string{
		ImportAbort,
		ImportAccountBalance,
		ImportAccountEquity,
		ImportAccountLeverage,
		ImportBookAsk,
		ImportBookAskQty,
		ImportBookBid,
		ImportBookBidQty,
		ImportBookDepth,
		ImportBookImbalance,
		ImportCandlesCount,
		ImportCancelIntent,
		ImportClosePosition,
		ImportCVD,
		ImportEmitIntent,
		ImportFundingRate,
		ImportGetCandles,
		ImportGetParam,
		ImportGetTape,
		ImportIndATR,
		ImportIndBollinger,
		ImportIndEMA,
		ImportIndMACD,
		ImportIndRSI,
		ImportIndSMA,
		ImportLog,
		ImportMarkPrice,
		ImportNowMS,
		ImportOpenInterest,
		ImportPositionAvg,
		ImportPositionQty,
		ImportPositionUnreal,
		ImportTapeCount,
	}
	sort.Strings(names)
	return names
}

// Errors returned by ABI helpers.
var (
	ErrOutOfBounds   = errors.New("abi: memory range out of bounds")
	ErrShortBuffer   = errors.New("abi: buffer too small")
	ErrInvalidRange  = errors.New("abi: invalid range")
	ErrInvalidUTF8   = errors.New("abi: invalid utf-8 string")
	ErrInvalidIntent = errors.New("abi: invalid intent")
)
