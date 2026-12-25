package strategybot

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/data"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

// P2 backtest data bounds (bounded synchronous request, contract §4.8/§5).
const (
	MaxBacktestTapeRows      = 100000
	MaxBacktestBookSnapshots = 50000
)

// replayOrderFlow is an in-memory P2 order-flow provider preloaded for one
// backtest request.
type replayOrderFlow struct {
	symbol string
	books  []*strategywasm.BookSnapshot
	tapes  []abi.Tape
}

var _ strategywasm.OrderFlowProvider = (*replayOrderFlow)(nil)

func newReplayOrderFlow(symbol string, books []*data.BookSnapshotRecord, trades []data.TapeTrade) *replayOrderFlow {
	p := &replayOrderFlow{
		symbol: symbol,
		books:  make([]*strategywasm.BookSnapshot, 0, len(books)),
		tapes:  make([]abi.Tape, 0, len(trades)),
	}
	for _, b := range books {
		if b == nil {
			continue
		}
		convert := func(in []data.BookLevel) []strategywasm.BookLevel {
			out := make([]strategywasm.BookLevel, len(in))
			for i, lvl := range in {
				out[i] = strategywasm.BookLevel{Price: lvl.Price, Qty: lvl.Qty}
			}
			return out
		}
		p.books = append(p.books, &strategywasm.BookSnapshot{
			TS:   b.TS.UnixMilli(),
			Bids: convert(b.Bids),
			Asks: convert(b.Asks),
		})
	}
	sort.SliceStable(p.books, func(i, j int) bool { return p.books[i].TS < p.books[j].TS })
	for _, tr := range trades {
		side := abi.TapeSideBuy
		if tr.Side == "sell" {
			side = abi.TapeSideSell
		}
		aggressor := abi.TapeAggressorPassive
		if tr.Aggressor {
			aggressor = abi.TapeAggressorActive
		}
		p.tapes = append(p.tapes, abi.Tape{
			Price: tr.Price, Qty: tr.Qty, TS: tr.TS.UnixMilli(),
			Side: side, Aggressor: aggressor,
		})
	}
	sort.SliceStable(p.tapes, func(i, j int) bool { return p.tapes[i].TS < p.tapes[j].TS })
	return p
}

func (p *replayOrderFlow) Book(symbol string, atTS int64) *strategywasm.BookSnapshot {
	if p == nil || symbol != p.symbol || len(p.books) == 0 {
		return nil
	}
	idx := sort.Search(len(p.books), func(i int) bool { return p.books[i].TS > atTS }) - 1
	if idx < 0 {
		return nil
	}
	return p.books[idx]
}

func (p *replayOrderFlow) Tape(symbol string, fromTS, toTS int64) []abi.Tape {
	if p == nil || symbol != p.symbol || len(p.tapes) == 0 || toTS < fromTS {
		return nil
	}
	out := make([]abi.Tape, 0)
	for _, tr := range p.tapes {
		if tr.TS < fromTS || tr.TS > toTS {
			continue
		}
		out = append(out, tr)
	}
	return out
}

// storeDerivatives lazily resolves funding/OI/mark from the Store at the
// requested timestamp (no future observations leak into backtests).
type storeDerivatives struct {
	ctx          context.Context
	store        Store
	venueID      uuid.UUID
	instrumentID uuid.UUID
}

var _ strategywasm.DerivativesProvider = (*storeDerivatives)(nil)

func (d *storeDerivatives) latest(atTS int64) *data.FundingSnapshot {
	if d == nil || d.store == nil {
		return nil
	}
	snap, err := d.store.LatestFundingAt(d.ctx, d.venueID, d.instrumentID, time.UnixMilli(atTS).UTC())
	if err != nil {
		return nil
	}
	return snap
}

func (d *storeDerivatives) FundingRate(_ string, _ string, atTS int64) float64 {
	if s := d.latest(atTS); s != nil {
		return s.FundingRate
	}
	return 0
}

func (d *storeDerivatives) OpenInterest(_ string, atTS int64) float64 {
	if s := d.latest(atTS); s != nil {
		return s.OpenInterest
	}
	return 0
}

func (d *storeDerivatives) MarkPrice(_ string, atTS int64) float64 {
	if s := d.latest(atTS); s != nil {
		return s.MarkPrice
	}
	return 0
}
