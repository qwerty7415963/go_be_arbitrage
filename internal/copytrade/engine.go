package copytrade

import (
	"math"
	"strings"
)

// Config constants for v1 paper trading (contract §5). Fee rate and the
// maintenance-margin ratio are compile-time constants; funding is skipped.
const (
	DefaultFeeRate                = 0.0005
	DefaultMaintenanceMarginRatio = 0.005
	epsilon                       = 1e-9
)

// PositionView is the minimal open-position projection used by the hedge and
// margin helpers. It is deliberately decoupled from the DB model so the pure
// math is easy to test.
type PositionView struct {
	Side       string
	Size       float64
	EntryPrice float64
	Margin     float64
}

// HedgeDecision is the outcome of mirroring one trader fill onto a paper
// account under the configured hedge mode.
type HedgeDecision struct {
	Skip       bool
	Reason     string
	Open       bool
	TargetSide string
	ReduceSize float64
}

// NormalizeDir maps a raw fill direction ("Open Long", "close", ...) to the
// contract's canonical open/close token.
func NormalizeDir(raw string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(lower, "open"):
		return DirOpen, true
	case strings.HasPrefix(lower, "close"):
		return DirClose, true
	}
	return "", false
}

// MapAction implements contract §4.4 mirror-action mapping. It returns whether
// the action opens/adds or reduces, and the position side it targets.
func MapAction(dir, side string) (open bool, posSide string, ok bool) {
	dir = strings.ToLower(strings.TrimSpace(dir))
	side = strings.ToUpper(strings.TrimSpace(side))
	switch dir {
	case DirOpen:
		switch side {
		case "BUY":
			return true, SideLong, true
		case "SELL":
			return true, SideShort, true
		}
	case DirClose:
		switch side {
		case "SELL":
			return false, SideLong, true
		case "BUY":
			return false, SideShort, true
		}
	}
	return false, "", false
}

// TargetNotional computes the sizing target (contract §5), applying the
// optional max_notional_usd cap.
func TargetNotional(mode string, sizingValue, traderSize, price, equity, maxNotional float64) float64 {
	var target float64
	switch mode {
	case SizingFixed:
		target = sizingValue
	case SizingPctEquity:
		target = sizingValue / 100.0 * equity
	case SizingRatio:
		target = sizingValue * (traderSize * price)
	default:
		return 0
	}
	if target < 0 || math.IsNaN(target) || math.IsInf(target, 0) {
		return 0
	}
	if maxNotional > 0 && target > maxNotional {
		target = maxNotional
	}
	return target
}

// Qty converts a notional target into a base-asset quantity.
func Qty(notional, price float64) float64 {
	if price <= 0 {
		return 0
	}
	return notional / price
}

// Margin is the margin reserved for a notional at the given leverage.
func Margin(notional, leverage float64) float64 {
	if leverage <= 0 {
		return notional
	}
	return notional / leverage
}

// UnrealizedPnL computes a position's mark-to-market PnL.
func UnrealizedPnL(side string, entry, mark, size float64) float64 {
	if side == SideLong {
		return (mark - entry) * size
	}
	return (entry - mark) * size
}

// LiquidationPrice computes the lazy liquidation price (contract §5).
func LiquidationPrice(side string, entry, leverage, maintenanceMarginRatio float64) float64 {
	if leverage <= 0 {
		return 0
	}
	if side == SideLong {
		return entry * (1 - 1/leverage + maintenanceMarginRatio)
	}
	return entry * (1 + 1/leverage - maintenanceMarginRatio)
}

// Fee is notional × fee rate.
func Fee(notional, feeRate float64) float64 {
	if notional < 0 {
		notional = 0
	}
	return notional * feeRate
}

// RealizedPnL computes the realized PnL for a reduce, net of fee.
func RealizedPnL(side string, entry, exit, qty, fee float64) float64 {
	var gross float64
	if side == SideLong {
		gross = (exit - entry) * qty
	} else {
		gross = (entry - exit) * qty
	}
	return gross - fee
}

// Equity = cash_balance + Σ unrealized_pnl. marks maps coin → mark price; when
// a coin is absent the entry price is used (unrealized 0) so reads stay
// deterministic without a live mark source.
func Equity(cash float64, positions []*PaperPosition, marks map[string]float64) float64 {
	total := cash
	for _, p := range positions {
		if p == nil || p.Status != PositionOpen {
			continue
		}
		mark := p.EntryPrice
		if m, ok := marks[p.Coin]; ok && m > 0 {
			mark = m
		}
		total += UnrealizedPnL(p.Side, p.EntryPrice, mark, p.Size)
	}
	return total
}

// UsedMargin sums the reserved margin of open positions.
func UsedMargin(positions []*PaperPosition) float64 {
	var total float64
	for _, p := range positions {
		if p == nil || p.Status != PositionOpen {
			continue
		}
		total += p.Margin
	}
	return total
}

// FreeMargin = equity − Σ margin(open positions).
func FreeMargin(equity float64, positions []*PaperPosition) float64 {
	return equity - UsedMargin(positions)
}

// DecideHedge applies contract §4.4 hedge rules to one fill.
func DecideHedge(dir, side string, fillQty float64, positions []*PaperPosition, hedgeMode bool) HedgeDecision {
	open, targetSide, ok := MapAction(dir, side)
	if !ok || fillQty <= 0 {
		return HedgeDecision{Skip: true, Reason: ReasonInvalidSignal}
	}
	decision := HedgeDecision{Open: open, TargetSide: targetSide}
	if open {
		if !hedgeMode {
			for _, p := range positions {
				if p == nil || p.Status != PositionOpen || p.Size <= epsilon {
					continue
				}
				if p.Side != targetSide {
					decision.Skip = true
					decision.Reason = ReasonOppositePositionOpen
					return decision
				}
			}
		}
		return decision
	}
	// Reduce: target the same side only, cap at the current size.
	for _, p := range positions {
		if p == nil || p.Status != PositionOpen || p.Side != targetSide {
			continue
		}
		reduce := math.Min(fillQty, p.Size)
		if reduce <= epsilon {
			continue
		}
		decision.ReduceSize = reduce
		return decision
	}
	decision.Skip = true
	decision.Reason = ReasonNoMatchingPosition
	return decision
}
