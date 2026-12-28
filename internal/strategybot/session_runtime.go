package strategybot

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/broker"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/state"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

// DefaultSessionBalance is the paper/live session risk balance baseline used by
// the embedded risk gate when no account snapshot supersedes it.
const DefaultSessionBalance = 100000.0

type collectingAdapter struct {
	pending []abi.Intent
}

func (c *collectingAdapter) SubmitIntent(_ context.Context, intent abi.Intent) (broker.SubmitResult, error) {
	c.pending = append(c.pending, intent)
	return broker.SubmitResult{Accepted: true}, nil
}

func (c *collectingAdapter) take() []abi.Intent {
	if len(c.pending) == 0 {
		return nil
	}
	out := c.pending
	c.pending = nil
	return out
}

type sessionLedger struct {
	initial  float64
	cash     float64
	position float64
	avgEntry float64
	realized float64
}

func newSessionLedger(initial float64) *sessionLedger {
	return &sessionLedger{initial: initial, cash: initial}
}

func ledgerFromSnapshot(snap *state.AccountSnapshot) *sessionLedger {
	l := newSessionLedger(DefaultSessionBalance)
	if snap == nil {
		return l
	}
	l.cash = snap.Cash
	l.position = snap.PositionQty
	l.avgEntry = snap.AvgEntry
	l.realized = snap.RealizedPnL
	return l
}

func (l *sessionLedger) applyFill(side string, qty, price float64) float64 {
	if qty <= 0 || math.IsNaN(qty) || math.IsNaN(price) || price <= 0 {
		return 0
	}
	signed := qty
	if strings.EqualFold(side, abi.SideSell) {
		signed = -qty
	}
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

func (l *sessionLedger) equity(mark float64) float64 {
	return l.cash + l.position*mark
}

func (l *sessionLedger) unrealized(mark float64) float64 {
	return l.position * (mark - l.avgEntry)
}

func (l *sessionLedger) snapshot(mark float64) state.AccountSnapshot {
	return state.AccountSnapshot{
		Cash:        sanitizeFloat(l.cash),
		PositionQty: sanitizeFloat(l.position),
		AvgEntry:    sanitizeFloat(l.avgEntry),
		RealizedPnL: sanitizeFloat(l.realized),
		Equity:      sanitizeFloat(l.equity(mark)),
		MarkPrice:   sanitizeFloat(mark),
	}
}

func sanitizeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

type sessionCandleProvider struct {
	store    Store
	venueID  uuid.UUID
	maxBars  int
	explicit strategywasm.CandleProvider
	cache    map[strategywasm.CandleKey][]abi.Candle
}

func (p *sessionCandleProvider) Candles(symbol, timeframe string) []abi.Candle {
	if p.explicit != nil {
		return p.explicit.Candles(symbol, timeframe)
	}
	key := strategywasm.CandleKey{Symbol: symbol, Timeframe: timeframe}
	if series, ok := p.cache[key]; ok {
		return series
	}
	if p.store == nil {
		return nil
	}
	series, err := p.store.ListOHLCVRange(context.Background(), p.venueID, symbol, timeframe,
		time.Unix(0, 0).UTC(), time.Unix(4102444800, 0).UTC(), p.maxBars+1)
	if err != nil {
		return nil
	}
	if p.cache == nil {
		p.cache = map[strategywasm.CandleKey][]abi.Candle{}
	}
	p.cache[key] = series
	return series
}

type sessionAccountProvider struct {
	rt *sessionRuntime
}

func (a sessionAccountProvider) PositionQty(symbol string) float64 {
	if a.rt.strategy.Symbol != "" && symbol != a.rt.strategy.Symbol {
		return 0
	}
	return sanitizeFloat(a.rt.ledger.position)
}

func (a sessionAccountProvider) PositionAvgPrice(symbol string) float64 {
	if a.rt.strategy.Symbol != "" && symbol != a.rt.strategy.Symbol {
		return 0
	}
	return sanitizeFloat(a.rt.ledger.avgEntry)
}

func (a sessionAccountProvider) PositionUnrealizedPnL(symbol string) float64 {
	if a.rt.strategy.Symbol != "" && symbol != a.rt.strategy.Symbol {
		return 0
	}
	return sanitizeFloat(a.rt.ledger.unrealized(a.rt.mark))
}

func (a sessionAccountProvider) Equity() float64 {
	return sanitizeFloat(a.rt.ledger.equity(a.rt.mark))
}

func (a sessionAccountProvider) Balance() float64 {
	return sanitizeFloat(a.rt.ledger.cash)
}

func (a sessionAccountProvider) Leverage() float64 {
	return 1
}

var _ strategywasm.AccountProvider = sessionAccountProvider{}

// sessionRuntime is the active in-process runtime for one RUNNING session.
type sessionRuntime struct {
	session  *state.Session
	strategy *StrategyBot

	wasm      *strategywasm.Session
	collector *collectingAdapter
	provider  *sessionCandleProvider
	ledger    *sessionLedger
	account   sessionAccountProvider

	paper    *broker.SimulationBroker
	exchange *broker.ExchangeBroker

	clock     int64
	mark      float64
	eventSeq  int64
	outboxSeq int
	asyncErr  error

	pendingEvents []state.Event
}

func newSessionRuntime(ctx context.Context, svc *Service, session *state.Session, strategy *StrategyBot, wasmBytes []byte, restore *state.Checkpoint, replayEvents []state.Event, accountSnap *state.AccountSnapshot) (*sessionRuntime, error) {
	rt := &sessionRuntime{
		session:   session,
		strategy:  strategy,
		collector: &collectingAdapter{},
		ledger:    ledgerFromSnapshot(accountSnap),
		clock:     svc.now().UnixMilli(),
	}
	if accountSnap != nil {
		rt.mark = accountSnap.MarkPrice
	}
	rt.account = sessionAccountProvider{rt: rt}
	rt.provider = &sessionCandleProvider{store: svc.store, venueID: session.VenueID, maxBars: svc.maxBars}

	venueAccountID := uuid.Nil
	if session.VenueAccountID != nil {
		venueAccountID = *session.VenueAccountID
	}
	riskCtx := &strategywasm.RiskContext{
		Evaluator:       svc.riskEngine,
		TenantID:        session.TenantID,
		StrategyID:      session.StrategyID,
		VenueAccountID:  venueAccountID,
		InstrumentID:    session.InstrumentID,
		Balance:         DefaultSessionBalance,
		CurrentPosition: 0,
		CurrentLeverage: 1,
		MarketDepth:     1_000_000_000,
		MarketHealthy:   true,
		VenueHealthy:    true,
	}
	wasmSess, err := strategywasm.NewSession(ctx, wasmBytes, strategywasm.Options{
		Clock:   func() int64 { return rt.clock },
		Candles: rt.provider,
		Account: rt.account,
		Params:  strategy.Params,
		Risk:    riskCtx,
		Broker:  rt.collector,
	})
	if err != nil {
		return nil, err
	}
	rt.wasm = wasmSess

	if restore != nil {
		if err := state.RestoreCheckpoint(ctx, wasmSess, restore); err != nil {
			_ = wasmSess.Close(context.Background())
			return nil, err
		}
		rt.eventSeq = restore.EventCursor
	}
	if len(replayEvents) > 0 {
		if err := state.ReplayEvents(ctx, wasmSess, replayEvents); err != nil {
			_ = wasmSess.Close(context.Background())
			return nil, err
		}
		rt.collector.take()
		for _, ev := range replayEvents {
			if ev.Seq > rt.eventSeq {
				rt.eventSeq = ev.Seq
			}
		}
	}
	if svc.sessions != nil {
		if n, err := svc.sessions.CountOutbox(ctx, session.OwnerID, session.ID); err == nil {
			rt.outboxSeq = n
		}
	}

	if session.Mode == state.ModePaper {
		feeModel := broker.MapFeeSchedule{}
		if bps, ok, err := svc.store.VenueTakerBps(ctx, session.VenueID); err == nil && ok {
			feeModel[session.VenueID] = bps
		}
		liquidity := broker.MapLiquiditySchedule{}
		if avg, ok, err := svc.store.InstrumentLiquidity(ctx, session.VenueID, session.InstrumentID); err == nil && ok {
			liquidity[broker.InstrumentKey{VenueID: session.VenueID, InstrumentID: session.InstrumentID}] = avg
		}
		rt.paper = broker.NewSimulationBroker(broker.Config{
			VenueID:      session.VenueID,
			InstrumentID: session.InstrumentID,
			Fees:         feeModel,
			Slippage:     broker.FallbackBpsModel{Liquidity: liquidity},
		})
	} else {
		binding := broker.ExchangeBinding{
			TenantID:           session.TenantID,
			StrategyID:         session.StrategyID,
			StrategyInstanceID: strategy.ID,
			SessionID:          session.ID,
			VenueID:            session.VenueID,
			InstrumentID:       session.InstrumentID,
			VenueAccountID:     venueAccountID,
			Symbol:             strategy.Symbol,
			Mode:               session.Mode,
		}
		ex := broker.NewExchangeBroker(binding, svc.executionGateway)
		ex.OnFill = func(fillCtx context.Context, fill broker.FillNotification) {
			rt.handleLiveFill(fillCtx, fill)
		}
		rt.exchange = ex
	}
	return rt, nil
}

func (r *sessionRuntime) nextSeq() int64 {
	r.eventSeq++
	return r.eventSeq
}

func (r *sessionRuntime) appendEvent(ev state.Event, err error) error {
	if err != nil {
		return err
	}
	r.pendingEvents = append(r.pendingEvents, ev)
	return nil
}

func (r *sessionRuntime) deliverOrderUpdate(ctx context.Context, ev abi.OrderUpdateEvent) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if err := r.wasm.OnOrderUpdate(ctx, payload); err != nil {
		return err
	}
	return r.appendEvent(state.NewOrderUpdateEvent(r.session.ID, r.nextSeq(), payload))
}

func (r *sessionRuntime) handleLiveFill(ctx context.Context, fill broker.FillNotification) {
	side := strings.ToLower(strings.TrimSpace(fill.Side))
	if side != abi.SideBuy && side != abi.SideSell {
		return
	}
	r.ledger.applyFill(side, fill.Qty, fill.Price)
	ts := fill.TS
	if ts == 0 {
		ts = r.clock
	}
	ev := abi.OrderUpdateEvent{
		Type:      "order_update",
		Status:    "FILLED",
		Symbol:    fill.Symbol,
		Side:      side,
		Qty:       fill.Qty,
		Price:     fill.Price,
		Fee:       fill.Fee,
		TS:        ts,
		ClientRef: fill.ClientOrderID,
	}
	if err := r.deliverOrderUpdate(ctx, ev); err != nil && r.asyncErr == nil {
		r.asyncErr = err
	}
}

func (r *sessionRuntime) applyPaperFills(ctx context.Context, bar abi.Candle) error {
	if r.paper == nil {
		return nil
	}
	fills, err := r.paper.OnBar(ctx, bar)
	if err != nil {
		return err
	}
	for _, f := range fills {
		side := strings.ToLower(f.Side)
		r.ledger.applyFill(side, f.Qty, f.Price)
		ev := abi.OrderUpdateEvent{
			Type:      "order_update",
			Status:    "FILLED",
			Symbol:    f.Symbol,
			Side:      side,
			Qty:       f.Qty,
			Price:     f.Price,
			Fee:       f.Fee,
			TS:        bar.TS,
			ClientRef: f.Intent.ClientRef,
		}
		if err := r.deliverOrderUpdate(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

func (r *sessionRuntime) commit(ctx context.Context, store state.SessionStore, outbox []state.OutboxEntry) error {
	if store == nil {
		return state.ErrNotConfigured
	}
	ckpt, err := state.CaptureCheckpoint(ctx, r.wasm, r.session.ID, r.eventSeq)
	if err != nil {
		return err
	}
	if err := store.CommitStep(ctx, ckpt, r.pendingEvents, outbox); err != nil {
		return err
	}
	r.pendingEvents = nil
	return nil
}

func (r *sessionRuntime) close() {
	if r.wasm != nil {
		_ = r.wasm.Close(context.Background())
	}
}

func (r *sessionRuntime) accountInfo() SessionAccountInfo {
	snap := r.ledger.snapshot(r.mark)
	return SessionAccountInfo{
		PositionQty: snap.PositionQty,
		AvgEntry:    snap.AvgEntry,
		RealizedPnL: snap.RealizedPnL,
		Equity:      snap.Equity,
		Balance:     snap.Cash,
		MarkPrice:   snap.MarkPrice,
	}
}

// SessionStepResult summarizes ProcessSessionBar for tests/observability.
type SessionStepResult struct {
	SessionID        uuid.UUID           `json:"session_id"`
	CheckpointCursor int64               `json:"checkpoint_cursor"`
	Account          SessionAccountInfo  `json:"account"`
	Outbox           []state.OutboxEntry `json:"-"`
}

func (r *sessionRuntime) internalAccount() state.InternalAccount {
	return state.InternalAccount{
		Symbol:      r.strategy.Symbol,
		PositionQty: r.ledger.position,
		Balance:     r.ledger.cash,
		Equity:      r.ledger.equity(r.mark),
	}
}

func (r *sessionRuntime) String() string {
	return fmt.Sprintf("session runtime %s (%s/%s)", r.session.ID, r.session.Mode, r.session.Status)
}
