package wasm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

// Session is a single strategy wasm instance bound to the P1 host ABI.
// A Session is not safe for concurrent use; the replay engine drives it
// sequentially.
type Session struct {
	opts Options
	rt   wazero.Runtime
	mod  api.Module
	mem  api.Memory

	fnOnInit           api.Function
	fnOnBar            api.Function
	fnOnTick           api.Function
	fnOnOrderUpdate    api.Function
	fnOnIntentResult   api.Function
	fnGetStateSize     api.Function
	fnSerializeState   api.Function
	fnRestoreState     api.Function
	fnGetSchemaVersion api.Function
	fnAlloc            api.Function

	schemaVersion int
	argsScratch   scratchAlloc
	bufScratch    scratchAlloc

	warmup        bool
	intentSeq     int32
	curSymbol     string
	curTF         string
	lastClose     float64
	cutoffTS      int64
	hasCutoff     bool
	callMode      callMode
	intentRecords map[int32]abi.Intent
	intentResults []abi.IntentResultEvent

	aborted  bool
	abortErr error
	closed   bool
}

// NewSession instantiates wasmBytes in a sandboxed wazero runtime, binds the
// P1 host imports, validates get_schema_version and calls on_init once.
func NewSession(ctx context.Context, wasmBytes []byte, opts Options) (*Session, error) {
	if err := opts.normalize(); err != nil {
		return nil, err
	}
	if len(wasmBytes) == 0 {
		return nil, ErrInvalidWasm
	}
	rtCfg := wazero.NewRuntimeConfig().
		WithMemoryLimitPages(opts.MemoryLimitPages).
		WithCloseOnContextDone(true)
	rt := wazero.NewRuntimeWithConfig(ctx, rtCfg)
	s := &Session{opts: opts, rt: rt, warmup: opts.Warmup, intentRecords: map[int32]abi.Intent{}}
	if err := s.registerHost(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, err
	}
	mod, err := rt.InstantiateWithConfig(ctx, wasmBytes, wazero.NewModuleConfig().WithName("strategy"))
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("wasm: instantiate: %w", err)
	}
	s.mod = mod
	s.mem = mod.Memory()
	if s.mem == nil {
		_ = s.Close(ctx)
		return nil, ErrMissingMemory
	}

	if s.fnOnInit = mod.ExportedFunction(abi.ExportOnInit); s.fnOnInit == nil {
		_ = s.Close(ctx)
		return nil, fmt.Errorf("%w: %s", ErrMissingExport, abi.ExportOnInit)
	}
	if s.fnOnBar = mod.ExportedFunction(abi.ExportOnBar); s.fnOnBar == nil {
		_ = s.Close(ctx)
		return nil, fmt.Errorf("%w: %s", ErrMissingExport, abi.ExportOnBar)
	}
	if s.fnGetSchemaVersion = mod.ExportedFunction(abi.ExportGetSchemaVersion); s.fnGetSchemaVersion == nil {
		_ = s.Close(ctx)
		return nil, fmt.Errorf("%w: %s", ErrMissingExport, abi.ExportGetSchemaVersion)
	}
	s.fnOnTick = mod.ExportedFunction(abi.ExportOnTick)
	s.fnOnOrderUpdate = mod.ExportedFunction(abi.ExportOnOrderUpdate)
	s.fnOnIntentResult = mod.ExportedFunction(abi.ExportOnIntentResult)
	s.fnGetStateSize = mod.ExportedFunction(abi.ExportGetStateSize)
	s.fnSerializeState = mod.ExportedFunction(abi.ExportSerializeState)
	s.fnRestoreState = mod.ExportedFunction(abi.ExportRestoreState)
	s.fnAlloc = mod.ExportedFunction(abi.ExportGuestAlloc)

	sv, err := s.fetchSchemaVersion(ctx)
	if err != nil {
		_ = s.Close(ctx)
		return nil, err
	}
	if sv != abi.SchemaVersion {
		_ = s.Close(ctx)
		return nil, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedSchemaVersion, sv, abi.SchemaVersion)
	}
	s.schemaVersion = sv

	if s.fnAlloc != nil {
		if _, err := s.ensureScratch(ctx, &s.bufScratch, defaultScratchBytes); err != nil {
			_ = s.Close(ctx)
			return nil, err
		}
	}

	s.callMode = callModeInit
	res, err := s.invoke(ctx, s.fnOnInit)
	s.callMode = callModeNone
	if err != nil {
		_ = s.Close(ctx)
		return nil, fmt.Errorf("wasm: on_init: %w", err)
	}
	if len(res) == 0 {
		_ = s.Close(ctx)
		return nil, fmt.Errorf("%w: on_init returned no value", ErrInitFailed)
	}
	if rc := int32(res[0]); rc != 0 {
		_ = s.Close(ctx)
		return nil, fmt.Errorf("%w: on_init returned %d", ErrInitFailed, rc)
	}
	return s, nil
}

// Close releases the wazero runtime and guest module. Safe to call multiple
// times.
func (s *Session) Close(ctx context.Context) error {
	if s.closed {
		return nil
	}
	s.closed = true
	if s.rt != nil {
		return s.rt.Close(ctx)
	}
	return nil
}

// SchemaVersion returns the guest get_schema_version() value cached at
// session creation.
func (s *Session) SchemaVersion() int {
	return s.schemaVersion
}

// SetWarmup toggles the warmup drop gate: while true, emit_intent returns 0
// and never reaches risk evaluation or the execution adapter (contract §4.5).
func (s *Session) SetWarmup(warmup bool) {
	s.warmup = warmup
}

// IsWarmup reports whether the warmup drop gate is active.
func (s *Session) IsWarmup() bool {
	return s.warmup
}

// IntentResults returns a copy of all intent_result events delivered to the
// strategy.
func (s *Session) IntentResults() []abi.IntentResultEvent {
	out := make([]abi.IntentResultEvent, len(s.intentResults))
	copy(out, s.intentResults)
	return out
}

// OnBar calls the strategy on_bar export for one bar of the given series.
// State/indicator computation and intent emission happen inside the guest.
func (s *Session) OnBar(ctx context.Context, symbol, timeframe string, tsMS int64) error {
	if !utf8.ValidString(symbol) || !utf8.ValidString(timeframe) {
		return fmt.Errorf("%w: symbol/timeframe must be valid UTF-8", abi.ErrInvalidUTF8)
	}
	s.curSymbol = symbol
	s.curTF = timeframe
	s.cutoffTS = tsMS
	s.hasCutoff = true
	series := s.opts.Candles.Candles(symbol, timeframe)
	s.lastClose = closeAtOrBefore(series, tsMS)

	total := len(symbol) + len(timeframe)
	var symPtr, tfPtr uint32
	if total > 0 {
		ptr, err := s.ensureScratch(ctx, &s.argsScratch, total)
		if err != nil {
			return err
		}
		symPtr = ptr
		tfPtr = ptr + uint32(len(symbol))
		if len(symbol) > 0 && !s.mem.Write(symPtr, []byte(symbol)) {
			return ErrInvalidMemoryRange
		}
		if len(timeframe) > 0 && !s.mem.Write(tfPtr, []byte(timeframe)) {
			return ErrInvalidMemoryRange
		}
	}
	prevMode := s.callMode
	s.callMode = callModeBar
	res, err := s.invoke(ctx,
		s.fnOnBar,
		uint64(symPtr), uint64(uint32(len(symbol))),
		uint64(tfPtr), uint64(uint32(len(timeframe))),
		uint64(tsMS),
	)
	s.callMode = prevMode
	if err != nil {
		return err
	}
	if len(res) == 0 {
		return fmt.Errorf("%w: on_bar returned no value", ErrExecution)
	}
	if rc := int32(res[0]); rc != 0 {
		return fmt.Errorf("%w: on_bar returned %d", ErrStrategyError, rc)
	}
	return nil
}

// OnTick delivers one intra-bar event JSON to the optional on_tick export.
// Trading imports are ignored while on_tick executes (D4).
func (s *Session) OnTick(ctx context.Context, event []byte) error {
	return s.callEventExport(ctx, s.fnOnTick, event, callModeTick, "on_tick")
}

// OnOrderUpdate delivers an order-update event JSON to the optional
// on_order_update export. Trading imports are ignored while it executes.
func (s *Session) OnOrderUpdate(ctx context.Context, event []byte) error {
	return s.callEventExport(ctx, s.fnOnOrderUpdate, event, callModeOrderUpdate, "on_order_update")
}

func (s *Session) callEventExport(ctx context.Context, fn api.Function, event []byte, mode callMode, name string) error {
	if fn == nil {
		return nil
	}
	if s.aborted {
		return s.abortedError()
	}
	if s.closed {
		return ErrSessionClosed
	}
	if len(event) == 0 || !utf8.Valid(event) {
		return fmt.Errorf("%w: %s event must be valid UTF-8 JSON", abi.ErrInvalidUTF8, name)
	}
	if !json.Valid(event) {
		return fmt.Errorf("wasm: %s event must be valid JSON", name)
	}
	ptr, err := s.ensureScratch(ctx, &s.argsScratch, len(event))
	if err != nil {
		return err
	}
	if !s.mem.Write(ptr, event) {
		return ErrInvalidMemoryRange
	}
	prevMode := s.callMode
	s.callMode = mode
	res, err := s.invoke(ctx, fn, uint64(ptr), uint64(uint32(len(event))))
	s.callMode = prevMode
	if err != nil {
		return err
	}
	if len(res) == 0 {
		return fmt.Errorf("%w: %s returned no value", ErrExecution, name)
	}
	if rc := int32(res[0]); rc != 0 {
		return fmt.Errorf("%w: %s returned %d", ErrStrategyError, name, rc)
	}
	return nil
}

// StateSize returns the guest durable-state byte length via get_state_size.
func (s *Session) StateSize(ctx context.Context) (int, error) {
	if s.fnGetStateSize == nil {
		return 0, fmt.Errorf("%w: %s", ErrMissingExport, abi.ExportGetStateSize)
	}
	res, err := s.invoke(ctx, s.fnGetStateSize)
	if err != nil {
		return 0, err
	}
	if len(res) == 0 {
		return 0, fmt.Errorf("%w: get_state_size returned no value", ErrExecution)
	}
	n := int(int32(res[0]))
	if n < 0 {
		return 0, fmt.Errorf("%w: get_state_size returned %d", ErrStrategyError, n)
	}
	return n, nil
}

// SerializeState captures the guest durable state through serialize_state.
func (s *Session) SerializeState(ctx context.Context) ([]byte, error) {
	if s.fnSerializeState == nil || s.fnGetStateSize == nil {
		return nil, fmt.Errorf("%w: %s", ErrMissingExport, abi.ExportSerializeState)
	}
	size, err := s.StateSize(ctx)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		res, err := s.invoke(ctx, s.fnSerializeState, 0)
		if err != nil {
			return nil, err
		}
		if len(res) > 0 {
			if n := int(int32(res[0])); n != 0 {
				return nil, fmt.Errorf("%w: serialize_state returned %d for 0-byte state", ErrStrategyError, n)
			}
		}
		return []byte{}, nil
	}
	ptr, err := s.ensureScratch(ctx, &s.bufScratch, size)
	if err != nil {
		return nil, err
	}
	res, err := s.invoke(ctx, s.fnSerializeState, uint64(ptr))
	if err != nil {
		return nil, err
	}
	if len(res) == 0 {
		return nil, fmt.Errorf("%w: serialize_state returned no value", ErrExecution)
	}
	n := int(int32(res[0]))
	if n < 0 || n > size {
		return nil, fmt.Errorf("%w: serialize_state returned %d (state size %d)", ErrStrategyError, n, size)
	}
	raw, ok := s.mem.Read(ptr, uint32(n))
	if !ok {
		return nil, ErrInvalidMemoryRange
	}
	out := make([]byte, n)
	copy(out, raw)
	return out, nil
}

// RestoreState restores the guest durable state through restore_state.
func (s *Session) RestoreState(ctx context.Context, state []byte) error {
	if s.fnRestoreState == nil {
		return fmt.Errorf("%w: %s", ErrMissingExport, abi.ExportRestoreState)
	}
	if len(state) == 0 {
		res, err := s.invoke(ctx, s.fnRestoreState, 0, 0)
		if err != nil {
			return err
		}
		if len(res) > 0 && int32(res[0]) != 0 {
			return fmt.Errorf("%w: restore_state returned %d", ErrStrategyError, int32(res[0]))
		}
		return nil
	}
	ptr, err := s.ensureScratch(ctx, &s.bufScratch, len(state))
	if err != nil {
		return err
	}
	if !s.mem.Write(ptr, state) {
		return ErrInvalidMemoryRange
	}
	res, err := s.invoke(ctx, s.fnRestoreState, uint64(ptr), uint64(uint32(len(state))))
	if err != nil {
		return err
	}
	if len(res) == 0 {
		return fmt.Errorf("%w: restore_state returned no value", ErrExecution)
	}
	if rc := int32(res[0]); rc != 0 {
		return fmt.Errorf("%w: restore_state returned %d", ErrStrategyError, rc)
	}
	return nil
}

func closeAtOrBefore(series []abi.Candle, tsMS int64) float64 {
	for i := len(series) - 1; i >= 0; i-- {
		if series[i].TS <= tsMS {
			return series[i].Close
		}
	}
	return 0
}

func (s *Session) fetchSchemaVersion(ctx context.Context) (int, error) {
	res, err := s.invoke(ctx, s.fnGetSchemaVersion)
	if err != nil {
		return 0, err
	}
	if len(res) == 0 {
		return 0, fmt.Errorf("%w: get_schema_version returned no value", ErrExecution)
	}
	return int(int32(res[0])), nil
}

func (s *Session) invoke(ctx context.Context, fn api.Function, params ...uint64) ([]uint64, error) {
	if fn == nil {
		return nil, ErrMissingExport
	}
	if s.aborted {
		return nil, s.abortedError()
	}
	if s.closed {
		return nil, ErrSessionClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	timeout := s.opts.CallTimeout
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := fn.Call(callCtx, params...)
	if err != nil {
		if s.aborted {
			return nil, s.abortedError()
		}
		if ctx.Err() != nil {
			s.abortSession(ctx.Err())
			return nil, ctx.Err()
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			werr := fmt.Errorf("%w after %s", ErrWatchdogTimeout, timeout)
			s.abortSession(werr)
			return nil, werr
		}
		werr := fmt.Errorf("%w: %v", ErrExecution, err)
		s.abortSession(werr)
		return nil, werr
	}
	return res, nil
}

func (s *Session) abortSession(err error) {
	if !s.aborted {
		s.aborted = true
		s.abortErr = err
	}
	if s.mod != nil {
		_ = s.mod.Close(context.Background())
	}
}

func (s *Session) abortedError() error {
	if s.abortErr == nil {
		return ErrSessionAborted
	}
	return fmt.Errorf("%w: %w", ErrSessionAborted, s.abortErr)
}
