package copytrade

import (
	"math"
	"time"
)

const (
	GuardStrict = "strict"
	GuardOff    = "off"

	AdverseBps     = 5.0
	MarkStaleAfter = 60 * time.Second
)

// CheckEntryGuard evaluates the entry price guard for an open/increase signal.
// LONG passes when mark <= trader; SHORT when mark >= trader. Returns the
// signed difference in bps (positive = mark better than trader).
func CheckEntryGuard(mode, side string, trader, mark float64) (ok bool, code string, diffBps float64) {
	if trader <= 0 || mark <= 0 {
		return false, ReasonInvalidSignal, 0
	}
	if mode == GuardOff {
		return true, "", 0
	}
	if side != SideLong && side != SideShort {
		return false, ReasonInvalidSignal, 0
	}
	if side == SideLong {
		diff := (trader - mark) / trader * 1e4
		if mark <= trader {
			return true, "", diff
		}
		return false, ReasonPriceWorse, diff
	}
	diff := (mark - trader) / trader * 1e4
	if mark >= trader {
		return true, "", diff
	}
	return false, ReasonPriceWorse, diff
}

// AdversePrice applies an adverse bps move to a mark for a buy or sell fill.
func AdversePrice(mark float64, buy bool, bps float64) float64 {
	if mark <= 0 {
		return 0
	}
	if buy {
		return mark * (1 + bps/1e4)
	}
	return mark * (1 - bps/1e4)
}

// OpenFillPrice returns the fill price for an open/increase signal.
func OpenFillPrice(mode, side string, trader, mark float64) float64 {
	if mode == GuardOff {
		return AdversePrice(mark, side == SideLong, AdverseBps)
	}
	// strict: fill at the trader's price (guard already ensured it is not worse).
	return trader
}

// CloseFillPrice returns the fill price for a close/reduce: mark ± adverse.
// Closing a LONG is a sell; closing a SHORT is a buy.
func CloseFillPrice(side string, mark float64) float64 {
	return AdversePrice(mark, side == SideShort, AdverseBps)
}

// PriceVsTraderBps is positive when the copy fill is better than the trader.
func PriceVsTraderBps(side string, trader, fill float64) float64 {
	if trader <= 0 || fill <= 0 {
		return 0
	}
	if side == SideLong {
		return (trader - fill) / trader * 1e4
	}
	return (fill - trader) / trader * 1e4
}

// ClosePlan is the result of the N5 proportional-close calculation.
type ClosePlan struct {
	Qty    float64
	Full   bool
	Reason string
}

// PlanProportionalClose computes the copy quantity for a trader close group.
// ratio = groupClose / |startPosition|; qty = source contribution * ratio,
// floored to step, capped at the contribution. Full trader close closes all.
func PlanProportionalClose(contributionSize, groupCloseSize, startPosition, step float64) ClosePlan {
	if contributionSize <= 0 || groupCloseSize <= 0 {
		return ClosePlan{Reason: ReasonInvalidSignal}
	}
	baseline := math.Abs(startPosition)
	if baseline <= 0 || math.IsNaN(baseline) || math.IsInf(baseline, 0) {
		return ClosePlan{Reason: ReasonNoPositionBaseline}
	}
	ratio := groupCloseSize / baseline
	if ratio >= 1-epsilon {
		return ClosePlan{Qty: contributionSize, Full: true}
	}
	qty := contributionSize * ratio
	if step > 0 {
		qty = math.Floor(qty/step) * step
	}
	if qty > contributionSize {
		qty = contributionSize
	}
	if qty <= epsilon {
		return ClosePlan{Reason: ReasonDustBelowStep}
	}
	return ClosePlan{Qty: qty}
}
