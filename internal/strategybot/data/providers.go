package data

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

const providerTapeLimit = 10000

// MarketDataProvider adapts the PostgreSQL OHLCV/order-flow/funding
// repositories to the wasm runtime P2 provider interfaces (session-bound to
// one venue/instrument). Methods are best-effort: repository errors resolve to
// "no data" values so the sandbox never panics.
type MarketDataProvider struct {
	Repo         *Repository
	VenueID      uuid.UUID
	InstrumentID uuid.UUID
	Ctx          context.Context
}

var (
	_ strategywasm.OrderFlowProvider   = (*MarketDataProvider)(nil)
	_ strategywasm.DerivativesProvider = (*MarketDataProvider)(nil)
)

func (p *MarketDataProvider) ctx() context.Context {
	if p.Ctx != nil {
		return p.Ctx
	}
	return context.Background()
}

// Book implements strategywasm.OrderFlowProvider.
func (p *MarketDataProvider) Book(symbol string, atTS int64) *strategywasm.BookSnapshot {
	if p == nil || p.Repo == nil {
		return nil
	}
	at := time.UnixMilli(atTS).UTC()
	snap, err := p.Repo.LatestBookAt(p.ctx(), p.VenueID, symbol, at)
	if err != nil || snap == nil {
		return nil
	}
	return &strategywasm.BookSnapshot{
		TS:   snap.TS.UnixMilli(),
		Bids: toWasmLevels(snap.Bids),
		Asks: toWasmLevels(snap.Asks),
	}
}

func toWasmLevels(in []BookLevel) []strategywasm.BookLevel {
	out := make([]strategywasm.BookLevel, len(in))
	for i, lvl := range in {
		out[i] = strategywasm.BookLevel{Price: lvl.Price, Qty: lvl.Qty}
	}
	return out
}

// Tape implements strategywasm.OrderFlowProvider.
func (p *MarketDataProvider) Tape(symbol string, fromTS, toTS int64) []abi.Tape {
	if p == nil || p.Repo == nil {
		return nil
	}
	rows, err := p.Repo.ListTapeRange(p.ctx(), p.VenueID, symbol,
		time.UnixMilli(fromTS).UTC(), time.UnixMilli(toTS).UTC(), providerTapeLimit)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make([]abi.Tape, 0, len(rows))
	for _, tr := range rows {
		side := abi.TapeSideBuy
		if tr.Side == "sell" {
			side = abi.TapeSideSell
		}
		aggressor := abi.TapeAggressorPassive
		if tr.Aggressor {
			aggressor = abi.TapeAggressorActive
		}
		out = append(out, abi.Tape{
			Price: tr.Price, Qty: tr.Qty, TS: tr.TS.UnixMilli(),
			Side: side, Aggressor: aggressor,
		})
	}
	return out
}

func (p *MarketDataProvider) latestFunding(atTS int64) *FundingSnapshot {
	if p == nil || p.Repo == nil {
		return nil
	}
	snap, err := p.Repo.LatestFundingAt(p.ctx(), p.VenueID, p.InstrumentID, time.UnixMilli(atTS).UTC())
	if err != nil {
		return nil
	}
	return snap
}

// FundingRate implements strategywasm.DerivativesProvider.
func (p *MarketDataProvider) FundingRate(symbol, timeframe string, atTS int64) float64 {
	if snap := p.latestFunding(atTS); snap != nil {
		return snap.FundingRate
	}
	return 0
}

// OpenInterest implements strategywasm.DerivativesProvider.
func (p *MarketDataProvider) OpenInterest(symbol string, atTS int64) float64 {
	if snap := p.latestFunding(atTS); snap != nil {
		return snap.OpenInterest
	}
	return 0
}

// MarkPrice implements strategywasm.DerivativesProvider.
func (p *MarketDataProvider) MarkPrice(symbol string, atTS int64) float64 {
	if snap := p.latestFunding(atTS); snap != nil {
		return snap.MarkPrice
	}
	return 0
}
