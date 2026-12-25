package wasm

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/qwerty7415963/go_be_arbitrage/internal/risk"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

const guestAllocID = 0

func (s *Session) registerHost(ctx context.Context, rt wazero.Runtime) error {
	b := rt.NewHostModuleBuilder(abi.HostModule)
	b.NewFunctionBuilder().WithFunc(s.hostNowMS).Export(abi.ImportNowMS)
	b.NewFunctionBuilder().WithFunc(s.hostCandlesCount).Export(abi.ImportCandlesCount)
	b.NewFunctionBuilder().WithFunc(s.hostGetCandles).Export(abi.ImportGetCandles)
	b.NewFunctionBuilder().WithFunc(s.hostEmitIntent).Export(abi.ImportEmitIntent)
	b.NewFunctionBuilder().WithFunc(s.hostLog).Export(abi.ImportLog)
	b.NewFunctionBuilder().WithFunc(s.hostGetParam).Export(abi.ImportGetParam)
	b.NewFunctionBuilder().WithFunc(s.hostAbort).Export(abi.ImportAbort)

	// P2 order flow.
	b.NewFunctionBuilder().WithFunc(s.hostBookDepth).Export(abi.ImportBookDepth)
	b.NewFunctionBuilder().WithFunc(s.hostBookBid).Export(abi.ImportBookBid)
	b.NewFunctionBuilder().WithFunc(s.hostBookBidQty).Export(abi.ImportBookBidQty)
	b.NewFunctionBuilder().WithFunc(s.hostBookAsk).Export(abi.ImportBookAsk)
	b.NewFunctionBuilder().WithFunc(s.hostBookAskQty).Export(abi.ImportBookAskQty)
	b.NewFunctionBuilder().WithFunc(s.hostBookImbalance).Export(abi.ImportBookImbalance)
	b.NewFunctionBuilder().WithFunc(s.hostTapeCount).Export(abi.ImportTapeCount)
	b.NewFunctionBuilder().WithFunc(s.hostGetTape).Export(abi.ImportGetTape)
	b.NewFunctionBuilder().WithFunc(s.hostCVD).Export(abi.ImportCVD)
	// P2 derivatives.
	b.NewFunctionBuilder().WithFunc(s.hostFundingRate).Export(abi.ImportFundingRate)
	b.NewFunctionBuilder().WithFunc(s.hostOpenInterest).Export(abi.ImportOpenInterest)
	b.NewFunctionBuilder().WithFunc(s.hostMarkPrice).Export(abi.ImportMarkPrice)
	// P2 indicators.
	b.NewFunctionBuilder().WithFunc(s.hostIndSMA).Export(abi.ImportIndSMA)
	b.NewFunctionBuilder().WithFunc(s.hostIndEMA).Export(abi.ImportIndEMA)
	b.NewFunctionBuilder().WithFunc(s.hostIndRSI).Export(abi.ImportIndRSI)
	b.NewFunctionBuilder().WithFunc(s.hostIndMACD).Export(abi.ImportIndMACD)
	b.NewFunctionBuilder().WithFunc(s.hostIndATR).Export(abi.ImportIndATR)
	b.NewFunctionBuilder().WithFunc(s.hostIndBollinger).Export(abi.ImportIndBollinger)
	// P2 account reads.
	b.NewFunctionBuilder().WithFunc(s.hostPositionQty).Export(abi.ImportPositionQty)
	b.NewFunctionBuilder().WithFunc(s.hostPositionAvgPrice).Export(abi.ImportPositionAvg)
	b.NewFunctionBuilder().WithFunc(s.hostPositionUnrealizedPnL).Export(abi.ImportPositionUnreal)
	b.NewFunctionBuilder().WithFunc(s.hostAccountEquity).Export(abi.ImportAccountEquity)
	b.NewFunctionBuilder().WithFunc(s.hostAccountBalance).Export(abi.ImportAccountBalance)
	b.NewFunctionBuilder().WithFunc(s.hostAccountLeverage).Export(abi.ImportAccountLeverage)
	// P2 trading ops.
	b.NewFunctionBuilder().WithFunc(s.hostCancelIntent).Export(abi.ImportCancelIntent)
	b.NewFunctionBuilder().WithFunc(s.hostClosePosition).Export(abi.ImportClosePosition)

	if _, err := b.Instantiate(ctx); err != nil {
		return fmt.Errorf("wasm: register host module: %w", err)
	}
	return nil
}

func (s *Session) hostNowMS(_ context.Context, _ api.Module) int64 {
	if s.opts.Clock == nil {
		return 0
	}
	return s.opts.Clock()
}

func (s *Session) readGuestString(mod api.Module, ptr, length uint32) (string, error) {
	b, err := s.readGuestBytes(mod, ptr, length)
	if err != nil {
		return "", err
	}
	return abi.ReadString(b, 0, uint32(len(b)))
}

func (s *Session) hostCandlesCount(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen uint32) int32 {
	sym, err := s.readGuestString(mod, symPtr, symLen)
	if err != nil {
		return abi.HostErrMemory
	}
	tf, err := s.readGuestString(mod, tfPtr, tfLen)
	if err != nil {
		return abi.HostErrMemory
	}
	return int32(len(s.visibleSeries(sym, tf)))
}

func (s *Session) hostGetCandles(_ context.Context, mod api.Module, symPtr, symLen, tfPtr, tfLen, fromU, countU, outPtr uint32) int32 {
	sym, err := s.readGuestString(mod, symPtr, symLen)
	if err != nil {
		return abi.HostErrArgs
	}
	tf, err := s.readGuestString(mod, tfPtr, tfLen)
	if err != nil {
		return abi.HostErrArgs
	}
	from := int(int32(fromU))
	count := int(int32(countU))
	if from < 0 || count < 0 {
		return abi.HostErrArgs
	}
	if s.opts.Candles == nil || count == 0 {
		return 0
	}
	series := s.visibleSeries(sym, tf)
	if from >= len(series) {
		return 0
	}
	n := count
	if avail := len(series) - from; n > avail {
		n = avail
	}
	need := uint64(n) * abi.CandleSize
	mem := mod.Memory()
	if mem == nil {
		return abi.HostErrMemory
	}
	if uint64(outPtr) > uint64(mem.Size()) || uint64(outPtr)+need > uint64(mem.Size()) {
		return abi.HostErrMemory
	}
	buf := make([]byte, n*abi.CandleSize)
	written, err := abi.GetCandles(series, from, n, buf)
	if err != nil || written != n {
		return abi.HostErrArgs
	}
	if !mem.Write(outPtr, buf) {
		return abi.HostErrMemory
	}
	return int32(n)
}

func (s *Session) hostEmitIntent(ctx context.Context, mod api.Module, ptr, length uint32) int32 {
	if s.callMode != callModeBar {
		s.log(abi.LogWarn, fmt.Sprintf("emit_intent ignored: trading is only allowed in on_bar (mode %s)", s.callMode))
		return abi.HostReturnDropped
	}
	if s.warmup {
		return abi.HostReturnDropped
	}
	payload, err := s.readGuestBytes(mod, ptr, length)
	if err != nil {
		return abi.HostErrMemory
	}
	intent, err := abi.ParseIntent(payload)
	if err != nil {
		s.log(abi.LogWarn, fmt.Sprintf("emit_intent rejected: %v", err))
		return abi.HostErrInvalidIntent
	}
	return s.processIntent(ctx, mod, intent)
}

// processIntent is the single risk-gated write path used by emit_intent and
// close_position (invariant I-1).
func (s *Session) processIntent(ctx context.Context, mod api.Module, intent abi.Intent) int32 {
	s.intentSeq++
	id := s.intentSeq

	decision, err := s.evaluateRisk(intent)
	if err != nil {
		s.deliverIntentResult(ctx, mod, abi.IntentResultEvent{
			Type:      "intent_result",
			IntentID:  id,
			Status:    abi.IntentResultStatusReject,
			Reasons:   []string{err.Error()},
			ClientRef: intent.ClientRef,
		})
		return abi.HostErrDenied
	}
	if !decision.approved {
		s.log(abi.LogWarn, fmt.Sprintf("intent %d rejected by risk: %s", id, strings.Join(decision.reasons, "; ")))
		ok := s.deliverIntentResult(ctx, mod, abi.IntentResultEvent{
			Type:      "intent_result",
			IntentID:  id,
			Status:    abi.IntentResultStatusReject,
			Reasons:   decision.reasons,
			ClientRef: intent.ClientRef,
		})
		if !ok {
			return abi.HostErrCallback
		}
		return id
	}

	if s.opts.Broker == nil {
		ok := s.deliverIntentResult(ctx, mod, abi.IntentResultEvent{
			Type:      "intent_result",
			IntentID:  id,
			Status:    abi.IntentResultStatusReject,
			Reasons:   []string{"execution adapter not configured"},
			ClientRef: intent.ClientRef,
		})
		if !ok {
			return abi.HostErrCallback
		}
		return abi.HostErrDenied
	}
	result, err := s.opts.Broker.SubmitIntent(ctx, intent)
	if err != nil {
		s.log(abi.LogWarn, fmt.Sprintf("intent %d rejected by broker: %v", id, err))
		ok := s.deliverIntentResult(ctx, mod, abi.IntentResultEvent{
			Type:      "intent_result",
			IntentID:  id,
			Status:    abi.IntentResultStatusReject,
			Reasons:   []string{fmt.Sprintf("execution adapter rejected intent: %v", err)},
			ClientRef: intent.ClientRef,
		})
		if !ok {
			return abi.HostErrCallback
		}
		return id
	}
	if !result.Accepted {
		reason := result.Reason
		if reason == "" {
			reason = "execution adapter rejected intent"
		}
		s.log(abi.LogWarn, fmt.Sprintf("intent %d rejected by broker: %s", id, reason))
		ok := s.deliverIntentResult(ctx, mod, abi.IntentResultEvent{
			Type:      "intent_result",
			IntentID:  id,
			Status:    abi.IntentResultStatusReject,
			Reasons:   []string{reason},
			ClientRef: intent.ClientRef,
		})
		if !ok {
			return abi.HostErrCallback
		}
		return id
	}
	s.intentRecords[id] = intent
	s.log(abi.LogInfo, fmt.Sprintf("intent %d accepted: %s %s qty=%g", id, intent.Side, intent.Symbol, intent.Quantity))
	return id
}

type riskDecision struct {
	approved bool
	reasons  []string
}

func (s *Session) evaluateRisk(intent abi.Intent) (riskDecision, error) {
	rc := s.opts.Risk
	if rc == nil || rc.Evaluator == nil {
		return riskDecision{}, fmt.Errorf("risk gate not configured")
	}
	price := 0.0
	if intent.Type == abi.IntentTypeLimit {
		price = intent.LimitPrice
	} else {
		if rc.Price != nil {
			price = rc.Price(intent.Symbol)
		}
		if price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
			price = s.lastClose
		}
	}
	if price < 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		price = 0
	}
	notional := intent.Quantity * price
	req := &risk.PreTradeCheckRequest{
		TenantID:       rc.TenantID,
		StrategyID:     rc.StrategyID,
		VenueAccountID: rc.VenueAccountID,
		InstrumentID:   rc.InstrumentID,
		Side:           strings.ToUpper(intent.Side),
		Quantity:       intent.Quantity,
		Price:          price,
		Notional:       notional,
	}
	res := rc.Evaluator.EvaluatePreTrade(req, rc.Balance, rc.CurrentPosition, rc.CurrentLeverage, rc.MarketDepth, rc.MarketHealthy, rc.VenueHealthy)
	if res == nil {
		return riskDecision{reasons: []string{"risk engine returned no decision"}}, nil
	}
	if res.Action != risk.RiskActionApprove {
		reasons := res.Reasons
		if len(reasons) == 0 {
			reasons = []string{fmt.Sprintf("risk action %s", res.Action)}
		}
		return riskDecision{reasons: reasons}, nil
	}
	return riskDecision{approved: true}, nil
}

func (s *Session) deliverIntentResult(ctx context.Context, mod api.Module, ev abi.IntentResultEvent) bool {
	if ev.Type == "" {
		ev.Type = "intent_result"
	}
	payload, err := abi.MarshalIntentResult(ev)
	if err != nil {
		s.log(abi.LogError, fmt.Sprintf("marshal intent_result: %v", err))
		return false
	}
	s.intentResults = append(s.intentResults, ev)
	if s.fnOnIntentResult == nil {
		return true
	}
	ptr, err := s.ensureScratch(ctx, &s.bufScratch, len(payload))
	if err != nil {
		s.abortSession(err)
		return false
	}
	if !mod.Memory().Write(ptr, payload) {
		s.abortSession(ErrInvalidMemoryRange)
		return false
	}
	prevMode := s.callMode
	s.callMode = callModeIntentResult
	res, err := s.fnOnIntentResult.Call(ctx, uint64(ptr), uint64(uint32(len(payload))))
	s.callMode = prevMode
	if err != nil {
		s.abortSession(fmt.Errorf("%w: on_intent_result: %v", ErrExecution, err))
		return false
	}
	if len(res) > 0 && int32(res[0]) != 0 {
		s.log(abi.LogWarn, fmt.Sprintf("on_intent_result returned %d", int32(res[0])))
		return false
	}
	return true
}

func (s *Session) hostLog(_ context.Context, mod api.Module, level, ptr, length uint32) {
	msg, err := s.readGuestString(mod, ptr, length)
	if err != nil {
		return
	}
	s.log(int(level), msg)
}

func (s *Session) log(level int, message string) {
	if s.opts.Logger != nil {
		s.opts.Logger(level, message)
	}
}

func (s *Session) hostGetParam(_ context.Context, mod api.Module, namePtr, nameLen uint32) float64 {
	name, err := s.readGuestString(mod, namePtr, nameLen)
	if err != nil {
		return 0
	}
	if s.opts.Params == nil {
		return 0
	}
	v, ok := s.opts.Params[name]
	if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func (s *Session) hostAbort(_ context.Context, _ api.Module, msgPtr, filePtr, line, col uint32) {
	s.log(abi.LogWarn, fmt.Sprintf("guest abort at line %d col %d", line, col))
}
