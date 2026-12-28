// Package broker defines the strategy-bot execution seam and the P1 paper
// simulation adapter (contract v1.1 §4.5, D8, D9).
package broker

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

// DefaultTakerFeeBps is used when the venue has no venue_fee_schedule row.
const DefaultTakerFeeBps = 5

// ErrUnsupportedOrderType is returned for intents the P1 simulation adapter
// cannot fill (contract §4.5 only specifies market fills at next bar open).
var ErrUnsupportedOrderType = errors.New("broker: limit intents are not supported in P1 simulation")

// SubmitResult is the adapter acknowledgement for an accepted intent.
type SubmitResult struct {
	Accepted      bool
	Reason        string
	ClientOrderID string
}

// ExecutionAdapter is implemented by Paper SimulationBroker and (later, P3)
// ExchangeBroker. It is the only component allowed to receive strategy intents
// after the host risk gate has approved them (invariant I-1).
type ExecutionAdapter interface {
	SubmitIntent(ctx context.Context, intent abi.Intent) (SubmitResult, error)
}

// CancellableAdapter is optionally implemented by adapters that can cancel a
// still-pending intent by its client_ref.
type CancellableAdapter interface {
	CancelIntent(ctx context.Context, clientRef string) bool
}

// IdempotentExecutionAdapter is optionally implemented by adapters that accept
// a stable idempotency key and client order id (used by the P3 outbox
// dispatcher). Retrying the same ids must not create a duplicate order.
type IdempotentExecutionAdapter interface {
	SubmitIntentWithIDs(ctx context.Context, intent abi.Intent, clientOrderID, idempotencyKey string) (SubmitResult, error)
}

// PriceLevel is one order-book level for the P2 ImpactModel.
type PriceLevel struct {
	Price float64 `json:"price"`
	Qty   float64 `json:"qty"`
}

// OrderBook is a top-N book snapshot used by ImpactModel (best levels first).
type OrderBook struct {
	Bids []PriceLevel `json:"bids"`
	Asks []PriceLevel `json:"asks"`
}

// BookSource returns a book snapshot for symbol at the fill moment; nil means
// no book data is available.
type BookSource interface {
	Book(symbol string) *OrderBook
}

// ImpactModel implements the P2 "impact" fill model: walk the recorded book
// (volume-weighted across levels) and fall back to FallbackBpsModel when no
// book data exists or depth is insufficient (contract v1.2 §5).
type ImpactModel struct {
	Source BookSource
}

// Book returns the current book snapshot for symbol (nil when unavailable).
func (m ImpactModel) Book(symbol string) *OrderBook {
	if m.Source == nil {
		return nil
	}
	return m.Source.Book(symbol)
}

// WalkBook computes the volume-weighted fill price for qty against one side of
// book. It returns ok=false when the book is nil, empty, malformed, or does not
// contain enough quantity to fill the order.
func WalkBook(book *OrderBook, side string, qty float64) (price, impactBps float64, ok bool) {
	if book == nil || math.IsNaN(qty) || math.IsInf(qty, 0) || qty <= 0 {
		return 0, 0, false
	}
	var levels []PriceLevel
	switch side {
	case abi.SideBuy:
		levels = book.Asks
	case abi.SideSell:
		levels = book.Bids
	default:
		return 0, 0, false
	}
	if len(levels) == 0 {
		return 0, 0, false
	}
	best := levels[0].Price
	if math.IsNaN(best) || math.IsInf(best, 0) || best <= 0 {
		return 0, 0, false
	}
	remaining := qty
	notional := 0.0
	for _, lvl := range levels {
		if remaining <= 0 {
			break
		}
		if math.IsNaN(lvl.Price) || math.IsInf(lvl.Price, 0) || lvl.Price <= 0 ||
			math.IsNaN(lvl.Qty) || math.IsInf(lvl.Qty, 0) || lvl.Qty <= 0 {
			return 0, 0, false
		}
		take := lvl.Qty
		if take > remaining {
			take = remaining
		}
		notional += lvl.Price * take
		remaining -= take
	}
	if remaining > 1e-12 {
		return 0, 0, false
	}
	vwap := notional / qty
	var impact float64
	if side == abi.SideBuy {
		impact = (vwap - best) / best * 1e4
	} else {
		impact = (best - vwap) / best * 1e4
	}
	if math.IsNaN(impact) || math.IsInf(impact, 0) || impact < 0 {
		impact = 0
	}
	return vwap, impact, true
}

// FillPrice returns the all-in fill price (fee included per contract §4.5), the
// per-unit fee component, the realized slippage/impact in bps and whether the
// book was walked. When no usable book exists it falls back to
// MarketFillPrice(side, refPrice, fallbackBps, feeBps).
func (m ImpactModel) FillPrice(symbol, side string, qty, refPrice, fallbackBps, feeBps float64) (price, unitFee, realizedBps float64, usedBook bool, err error) {
	if book := m.Book(symbol); book != nil {
		if vwap, impactBps, ok := WalkBook(book, side, qty); ok {
			price, unitFee, err = MarketFillPrice(side, vwap, 0, feeBps)
			if err != nil {
				return 0, 0, 0, false, err
			}
			return price, unitFee, impactBps, true, nil
		}
	}
	price, unitFee, err = MarketFillPrice(side, refPrice, fallbackBps, feeBps)
	if err != nil {
		return 0, 0, 0, false, err
	}
	return price, unitFee, fallbackBps, false, nil
}

// Fill records a simulated market fill at next bar open.
type Fill struct {
	Intent      abi.Intent
	Symbol      string
	Side        string
	Qty         float64
	Open        float64
	Price       float64
	Fee         float64
	FeeBps      int
	SlippageBps float64
	TS          int64
}

// FeeModel resolves the venue taker fee in basis points (backed by
// venue_fee_schedule when a row exists, DefaultTakerFeeBps otherwise).
type FeeModel interface {
	TakerBps(venueID uuid.UUID) (int, bool)
}

// FeeSchedule is an alias for FeeModel kept for readability at call sites.
type FeeSchedule = FeeModel

// MapFeeSchedule is an in-memory venue_fee_schedule stand-in for tests and
// offline backtests.
type MapFeeSchedule map[uuid.UUID]int

// TakerBps implements FeeSchedule.
func (m MapFeeSchedule) TakerBps(venueID uuid.UUID) (int, bool) {
	bps, ok := m[venueID]
	return bps, ok
}

// ResolveTakerBps returns the venue taker fee in bps, defaulting to
// DefaultTakerFeeBps (5 bps) when the model is nil or has no row.
func ResolveTakerBps(model FeeModel, venueID uuid.UUID) int {
	if model != nil {
		if bps, ok := model.TakerBps(venueID); ok {
			return bps
		}
	}
	return DefaultTakerFeeBps
}

// LiquiditySchedule resolves instrument_liquidity.avg_impact_bps.
type LiquiditySchedule interface {
	AvgImpactBps(venueID, instrumentID uuid.UUID) (float64, bool)
}

// InstrumentKey identifies a (venue, instrument) liquidity row.
type InstrumentKey struct {
	VenueID      uuid.UUID
	InstrumentID uuid.UUID
}

// MapLiquiditySchedule is an in-memory instrument_liquidity stand-in.
type MapLiquiditySchedule map[InstrumentKey]float64

// AvgImpactBps implements LiquiditySchedule.
func (m MapLiquiditySchedule) AvgImpactBps(venueID, instrumentID uuid.UUID) (float64, bool) {
	v, ok := m[InstrumentKey{VenueID: venueID, InstrumentID: instrumentID}]
	return v, ok
}

// SlippageModel resolves the per-fill slippage in basis points.
type SlippageModel interface {
	SlippageBps(venueID, instrumentID uuid.UUID) float64
}

// FallbackBpsModel implements the P1 "bps" slippage model: an explicit
// slippage_bps override wins, otherwise instrument_liquidity.avg_impact_bps,
// otherwise 0 bps.
type FallbackBpsModel struct {
	OverrideBps *float64
	Liquidity   LiquiditySchedule
}

// SlippageBps implements SlippageModel.
func (m FallbackBpsModel) SlippageBps(venueID, instrumentID uuid.UUID) float64 {
	return ResolveSlippageBps(m.OverrideBps, m.Liquidity, venueID, instrumentID)
}

// ResolveSlippageBps applies the fallback precedence: override > liquidity >
// 0 bps. Negative values are clamped to 0.
func ResolveSlippageBps(override *float64, liquidity LiquiditySchedule, venueID, instrumentID uuid.UUID) float64 {
	if override != nil {
		return clampNonNegative(*override)
	}
	if liquidity != nil {
		if bps, ok := liquidity.AvgImpactBps(venueID, instrumentID); ok {
			return clampNonNegative(bps)
		}
	}
	return 0
}

// MarketFillPrice computes the contract §4.5 all-in fill price:
//
//	buy:  open * (1 + slippageBps/1e4) * (1 + takerBps/1e4)
//	sell: open * (1 - slippageBps/1e4) * (1 - takerBps/1e4)
//
// unitFee is the fee component per unit (positive magnitude) embedded in the
// all-in price; it is reported for trade accounting and must not be subtracted
// from Price a second time.
func MarketFillPrice(side string, open, slippageBps, feeBps float64) (price, unitFee float64, err error) {
	if math.IsNaN(open) || math.IsInf(open, 0) || open <= 0 {
		return 0, 0, fmt.Errorf("broker: invalid open price %v", open)
	}
	if math.IsNaN(slippageBps) || math.IsInf(slippageBps, 0) || math.IsNaN(feeBps) || math.IsInf(feeBps, 0) {
		return 0, 0, fmt.Errorf("broker: invalid bps slip=%v fee=%v", slippageBps, feeBps)
	}
	slip := slippageBps / 1e4
	fee := feeBps / 1e4
	switch side {
	case abi.SideBuy:
		slipped := open * (1 + slip)
		return slipped * (1 + fee), slipped * fee, nil
	case abi.SideSell:
		slipped := open * (1 - slip)
		return slipped * (1 - fee), slipped * fee, nil
	default:
		return 0, 0, fmt.Errorf("broker: unknown side %q", side)
	}
}

func clampNonNegative(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}
