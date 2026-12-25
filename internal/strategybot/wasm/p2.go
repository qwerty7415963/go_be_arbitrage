package wasm

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/tetratelabs/wazero/api"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/indicators"
)

type callMode int

const (
	callModeNone callMode = iota
	callModeInit
	callModeBar
	callModeTick
	callModeOrderUpdate
	callModeIntentResult
)

func (m callMode) String() string {
	switch m {
	case callModeInit:
		return "on_init"
	case callModeBar:
		return "on_bar"
	case callModeTick:
		return "on_tick"
	case callModeOrderUpdate:
		return "on_order_update"
	case callModeIntentResult:
		return "on_intent_result"
	default:
		return "host"
	}
}

func sanitizeF64(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func (s *Session) nowMS() int64 {
	if s.opts.Clock == nil {
		return 0
	}
	return s.opts.Clock()
}

func (s *Session) readSymbol(mod api.Module, symPtr, symLen uint32) (string, bool) {
	sym, err := s.readGuestString(mod, symPtr, symLen)
	if err != nil {
		return "", false
	}
	return sym, true
}

func (s *Session) readSymTF(mod api.Module, symPtr, symLen, tfPtr, tfLen uint32) (string, string, bool) {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return "", "", false
	}
	tf, err := s.readGuestString(mod, tfPtr, tfLen)
	if err != nil {
		return "", "", false
	}
	return sym, tf, true
}

// visibleSeries trims a provider series to bars with ts <= the current primary
// bar timestamp (multi-TF lookahead guard, contract §5).
func (s *Session) visibleSeries(symbol, timeframe string) []abi.Candle {
	if s.opts.Candles == nil {
		return nil
	}
	series := s.opts.Candles.Candles(symbol, timeframe)
	if !s.hasCutoff || len(series) == 0 {
		return series
	}
	lo, hi := 0, len(series)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if series[mid].TS <= s.cutoffTS {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return series[:lo]
}

func closesOf(series []abi.Candle) []float64 {
	out := make([]float64, len(series))
	for i, c := range series {
		out[i] = c.Close
	}
	return out
}

func highsOf(series []abi.Candle) []float64 {
	out := make([]float64, len(series))
	for i, c := range series {
		out[i] = c.High
	}
	return out
}

func lowsOf(series []abi.Candle) []float64 {
	out := make([]float64, len(series))
	for i, c := range series {
		out[i] = c.Low
	}
	return out
}

func indicatorAt(out []float64, index int) float64 {
	if index < 0 || index >= len(out) {
		return 0
	}
	return sanitizeF64(out[index])
}

func (s *Session) hostIndSMA(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen, periodU, indexU uint32) float64 {
	sym, tf, ok := s.readSymTF(mod, symPtr, symLen, tfPtr, tfLen)
	if !ok {
		return 0
	}
	out := indicators.SMA(closesOf(s.visibleSeries(sym, tf)), int(int32(periodU)))
	return indicatorAt(out, int(int32(indexU)))
}

func (s *Session) hostIndEMA(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen, periodU, indexU uint32) float64 {
	sym, tf, ok := s.readSymTF(mod, symPtr, symLen, tfPtr, tfLen)
	if !ok {
		return 0
	}
	out := indicators.EMA(closesOf(s.visibleSeries(sym, tf)), int(int32(periodU)))
	return indicatorAt(out, int(int32(indexU)))
}

func (s *Session) hostIndRSI(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen, periodU, indexU uint32) float64 {
	sym, tf, ok := s.readSymTF(mod, symPtr, symLen, tfPtr, tfLen)
	if !ok {
		return 0
	}
	out := indicators.RSI(closesOf(s.visibleSeries(sym, tf)), int(int32(periodU)))
	return indicatorAt(out, int(int32(indexU)))
}

func (s *Session) hostIndATR(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen, periodU, indexU uint32) float64 {
	sym, tf, ok := s.readSymTF(mod, symPtr, symLen, tfPtr, tfLen)
	if !ok {
		return 0
	}
	series := s.visibleSeries(sym, tf)
	out := indicators.ATR(highsOf(series), lowsOf(series), closesOf(series), int(int32(periodU)))
	return indicatorAt(out, int(int32(indexU)))
}

func (s *Session) hostIndMACD(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen, fastU, slowU, signalU, indexU, lineU uint32) float64 {
	sym, tf, ok := s.readSymTF(mod, symPtr, symLen, tfPtr, tfLen)
	if !ok {
		return 0
	}
	line, sig, hist := indicators.MACD(closesOf(s.visibleSeries(sym, tf)),
		int(int32(fastU)), int(int32(slowU)), int(int32(signalU)))
	switch int32(lineU) {
	case abi.MACDLine:
		return indicatorAt(line, int(int32(indexU)))
	case abi.MACDSignal:
		return indicatorAt(sig, int(int32(indexU)))
	case abi.MACDHistogram:
		return indicatorAt(hist, int(int32(indexU)))
	default:
		return 0
	}
}

func (s *Session) hostIndBollinger(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen, periodU uint32, mult float64, indexU, bandU uint32) float64 {
	sym, tf, ok := s.readSymTF(mod, symPtr, symLen, tfPtr, tfLen)
	if !ok {
		return 0
	}
	middle, upper, lower := indicators.Bollinger(closesOf(s.visibleSeries(sym, tf)), int(int32(periodU)), mult)
	switch int32(bandU) {
	case abi.BandMiddle:
		return indicatorAt(middle, int(int32(indexU)))
	case abi.BandUpper:
		return indicatorAt(upper, int(int32(indexU)))
	case abi.BandLower:
		return indicatorAt(lower, int(int32(indexU)))
	default:
		return 0
	}
}

func (s *Session) bookFor(symbol string) *BookSnapshot {
	if s.opts.OrderFlow == nil {
		return nil
	}
	return s.opts.OrderFlow.Book(symbol, s.nowMS())
}

func (s *Session) hostBookDepth(_ context.Context, mod api.Module, symPtr, symLen uint32) int32 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return 0
	}
	b := s.bookFor(sym)
	if b == nil {
		return 0
	}
	n := len(b.Bids)
	if len(b.Asks) < n {
		n = len(b.Asks)
	}
	return int32(n)
}

func bookLevelPrice(levels []BookLevel, levelU uint32) float64 {
	level := int(int32(levelU))
	if level < 0 || level >= len(levels) {
		return 0
	}
	return sanitizeF64(levels[level].Price)
}

func bookLevelQty(levels []BookLevel, levelU uint32) float64 {
	level := int(int32(levelU))
	if level < 0 || level >= len(levels) {
		return 0
	}
	return sanitizeF64(levels[level].Qty)
}

func (s *Session) hostBookBid(_ context.Context, mod api.Module, symPtr, symLen, levelU uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return 0
	}
	b := s.bookFor(sym)
	if b == nil {
		return 0
	}
	return bookLevelPrice(b.Bids, levelU)
}

func (s *Session) hostBookBidQty(_ context.Context, mod api.Module, symPtr, symLen, levelU uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return 0
	}
	b := s.bookFor(sym)
	if b == nil {
		return 0
	}
	return bookLevelQty(b.Bids, levelU)
}

func (s *Session) hostBookAsk(_ context.Context, mod api.Module, symPtr, symLen, levelU uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return 0
	}
	b := s.bookFor(sym)
	if b == nil {
		return 0
	}
	return bookLevelPrice(b.Asks, levelU)
}

func (s *Session) hostBookAskQty(_ context.Context, mod api.Module, symPtr, symLen, levelU uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return 0
	}
	b := s.bookFor(sym)
	if b == nil {
		return 0
	}
	return bookLevelQty(b.Asks, levelU)
}

func (s *Session) hostBookImbalance(_ context.Context, mod api.Module, symPtr, symLen, depthU uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return 0
	}
	depth := int(int32(depthU))
	if depth <= 0 {
		return 0
	}
	b := s.bookFor(sym)
	if b == nil {
		return 0
	}
	bidSum, askSum := 0.0, 0.0
	for i := 0; i < depth && i < len(b.Bids); i++ {
		bidSum += sanitizeF64(b.Bids[i].Qty)
	}
	for i := 0; i < depth && i < len(b.Asks); i++ {
		askSum += sanitizeF64(b.Asks[i].Qty)
	}
	denom := bidSum + askSum
	if denom == 0 {
		return 0
	}
	return sanitizeF64((bidSum - askSum) / denom)
}

func (s *Session) visibleTape(symbol string, fromTS int64) []abi.Tape {
	if s.opts.OrderFlow == nil {
		return nil
	}
	now := s.nowMS()
	raw := s.opts.OrderFlow.Tape(symbol, fromTS, now)
	if len(raw) == 0 {
		return nil
	}
	out := make([]abi.Tape, 0, len(raw))
	for _, t := range raw {
		if t.TS < fromTS || t.TS > now {
			continue
		}
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

func (s *Session) hostTapeCount(_ context.Context, mod api.Module, symPtr, symLen uint32, fromTS int64) int32 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return abi.HostErrMemory
	}
	return int32(len(s.visibleTape(sym, fromTS)))
}

func (s *Session) hostGetTape(_ context.Context, mod api.Module, symPtr, symLen uint32, fromTS int64, outPtr uint32) int32 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return abi.HostErrArgs
	}
	tapes := s.visibleTape(sym, fromTS)
	mem := mod.Memory()
	if mem == nil {
		return abi.HostErrMemory
	}
	if uint64(outPtr) > uint64(mem.Size()) {
		return abi.HostErrMemory
	}
	maxRecords := int((uint64(mem.Size()) - uint64(outPtr)) / abi.TapeSize)
	n := len(tapes)
	if n > maxRecords {
		n = maxRecords
	}
	if n == 0 {
		return 0
	}
	buf := make([]byte, n*abi.TapeSize)
	for i := 0; i < n; i++ {
		_ = abi.EncodeTape(buf[i*abi.TapeSize:(i+1)*abi.TapeSize], tapes[i])
	}
	if !mem.Write(outPtr, buf) {
		return abi.HostErrMemory
	}
	return int32(n)
}

func (s *Session) hostCVD(_ context.Context, mod api.Module, symPtr, symLen uint32, fromTS int64) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return 0
	}
	total := 0.0
	for _, t := range s.visibleTape(sym, fromTS) {
		qty := sanitizeF64(t.Qty)
		switch t.Side {
		case abi.TapeSideBuy:
			total += qty
		case abi.TapeSideSell:
			total -= qty
		}
	}
	return sanitizeF64(total)
}

func (s *Session) hostFundingRate(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen uint32) float64 {
	sym, tf, ok := s.readSymTF(mod, symPtr, symLen, tfPtr, tfLen)
	if !ok || s.opts.Derivatives == nil {
		return 0
	}
	return sanitizeF64(s.opts.Derivatives.FundingRate(sym, tf, s.nowMS()))
}

func (s *Session) hostOpenInterest(_ context.Context, mod api.Module, symPtr, symLen uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok || s.opts.Derivatives == nil {
		return 0
	}
	return sanitizeF64(s.opts.Derivatives.OpenInterest(sym, s.nowMS()))
}

func (s *Session) hostMarkPrice(_ context.Context, mod api.Module, symPtr, symLen uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok || s.opts.Derivatives == nil {
		return 0
	}
	return sanitizeF64(s.opts.Derivatives.MarkPrice(sym, s.nowMS()))
}

func (s *Session) hostPositionQty(_ context.Context, mod api.Module, symPtr, symLen uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok || s.opts.Account == nil {
		return 0
	}
	return sanitizeF64(s.opts.Account.PositionQty(sym))
}

func (s *Session) hostPositionAvgPrice(_ context.Context, mod api.Module, symPtr, symLen uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok || s.opts.Account == nil {
		return 0
	}
	return sanitizeF64(s.opts.Account.PositionAvgPrice(sym))
}

func (s *Session) hostPositionUnrealizedPnL(_ context.Context, mod api.Module, symPtr, symLen uint32) float64 {
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok || s.opts.Account == nil {
		return 0
	}
	return sanitizeF64(s.opts.Account.PositionUnrealizedPnL(sym))
}

func (s *Session) hostAccountEquity(_ context.Context, _ api.Module) float64 {
	if s.opts.Account == nil {
		return 0
	}
	return sanitizeF64(s.opts.Account.Equity())
}

func (s *Session) hostAccountBalance(_ context.Context, _ api.Module) float64 {
	if s.opts.Account == nil {
		return 0
	}
	return sanitizeF64(s.opts.Account.Balance())
}

func (s *Session) hostAccountLeverage(_ context.Context, _ api.Module) float64 {
	if s.opts.Account == nil {
		return 0
	}
	return sanitizeF64(s.opts.Account.Leverage())
}

func (s *Session) hostCancelIntent(ctx context.Context, _ api.Module, intentIDU uint32) int32 {
	id := int32(intentIDU)
	if s.callMode != callModeBar {
		s.log(abi.LogWarn, fmt.Sprintf("cancel_intent %d ignored: trading is only allowed in on_bar (mode %s)", id, s.callMode))
		return abi.HostReturnDropped
	}
	if s.warmup {
		return abi.HostReturnDropped
	}
	rec, ok := s.intentRecords[id]
	if !ok {
		return abi.HostErrNotCancelable
	}
	canceller, ok := s.opts.Broker.(broker.CancellableAdapter)
	if !ok {
		return abi.HostErrNotCancelable
	}
	if !canceller.CancelIntent(ctx, rec.ClientRef) {
		return abi.HostErrNotCancelable
	}
	delete(s.intentRecords, id)
	s.log(abi.LogInfo, fmt.Sprintf("intent %d canceled", id))
	return abi.HostReturnOK
}

func (s *Session) hostClosePosition(ctx context.Context, mod api.Module, symPtr, symLen uint32) int32 {
	if s.callMode != callModeBar {
		s.log(abi.LogWarn, fmt.Sprintf("close_position ignored: trading is only allowed in on_bar (mode %s)", s.callMode))
		return abi.HostReturnDropped
	}
	if s.warmup {
		return abi.HostReturnDropped
	}
	sym, ok := s.readSymbol(mod, symPtr, symLen)
	if !ok {
		return abi.HostErrMemory
	}
	if s.opts.Account == nil {
		return abi.HostReturnDropped
	}
	qty := s.opts.Account.PositionQty(sym)
	if qty == 0 || math.IsNaN(qty) || math.IsInf(qty, 0) {
		return abi.HostReturnDropped
	}
	side := abi.SideBuy
	absQty := qty
	if qty > 0 {
		side = abi.SideSell
	} else {
		absQty = -qty
	}
	intent := abi.Intent{
		Type:       abi.IntentTypeMarket,
		Side:       side,
		Symbol:     sym,
		Quantity:   absQty,
		LimitPrice: 0,
		ClientRef:  fmt.Sprintf("close-%d", s.intentSeq+1),
	}
	return s.processIntent(ctx, mod, intent)
}
