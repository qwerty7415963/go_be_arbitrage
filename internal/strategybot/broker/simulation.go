package broker

import (
	"context"
	"fmt"
	"math"
	"sync"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
)

// Config configures a SimulationBroker.
type Config struct {
	VenueID      uuid.UUID
	InstrumentID uuid.UUID
	Fees         FeeModel
	Slippage     SlippageModel
	// Impact enables the P2 book-walking fill model; nil keeps the P1
	// FallbackBpsModel-only behaviour.
	Impact *ImpactModel
}

type pendingIntent struct {
	intent      abi.Intent
	feeBps      int
	slippageBps float64
}

// SimulationBroker is the P1 paper ExecutionAdapter. Accepted market intents
// are queued and filled at the next bar open with FallbackBpsModel slippage
// and the venue taker fee (contract §4.5, D9).
type SimulationBroker struct {
	mu      sync.Mutex
	cfg     Config
	pending []pendingIntent
	fills   []Fill
}

// NewSimulationBroker creates a simulation adapter. A nil Fees schedule falls
// back to DefaultTakerFeeBps; a nil Slippage model resolves to 0 bps.
func NewSimulationBroker(cfg Config) *SimulationBroker {
	return &SimulationBroker{cfg: cfg}
}

// SubmitIntent implements ExecutionAdapter. Market intents are queued for the
// next bar open; limit intents are rejected (P1 has no limit fill model).
func (b *SimulationBroker) SubmitIntent(ctx context.Context, intent abi.Intent) (SubmitResult, error) {
	if err := ctx.Err(); err != nil {
		return SubmitResult{}, err
	}
	if err := intent.Validate(); err != nil {
		return SubmitResult{}, err
	}
	if intent.Type != abi.IntentTypeMarket {
		return SubmitResult{}, ErrUnsupportedOrderType
	}
	feeBps := ResolveTakerBps(b.cfg.Fees, b.cfg.VenueID)
	slipBps := 0.0
	if b.cfg.Slippage != nil {
		slipBps = clampNonNegative(b.cfg.Slippage.SlippageBps(b.cfg.VenueID, b.cfg.InstrumentID))
	}
	b.mu.Lock()
	b.pending = append(b.pending, pendingIntent{intent: intent, feeBps: feeBps, slippageBps: slipBps})
	b.mu.Unlock()
	return SubmitResult{Accepted: true}, nil
}

// OnBar fills every pending market intent at bar.Open and returns the fills in
// submission order.
func (b *SimulationBroker) OnBar(ctx context.Context, bar abi.Candle) ([]Fill, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if math.IsNaN(bar.Open) || math.IsInf(bar.Open, 0) || bar.Open <= 0 {
		return nil, fmt.Errorf("broker: invalid bar open %v", bar.Open)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pending) == 0 {
		return nil, nil
	}
	fills := make([]Fill, 0, len(b.pending))
	for _, p := range b.pending {
		price, unitFee, realizedBps, err := func() (float64, float64, float64, error) {
			if b.cfg.Impact != nil {
				price, unitFee, realizedBps, _, err := b.cfg.Impact.FillPrice(
					p.intent.Symbol, p.intent.Side, p.intent.Quantity,
					bar.Open, p.slippageBps, float64(p.feeBps))
				return price, unitFee, realizedBps, err
			}
			price, unitFee, err := MarketFillPrice(p.intent.Side, bar.Open, p.slippageBps, float64(p.feeBps))
			return price, unitFee, p.slippageBps, err
		}()
		if err != nil {
			return nil, err
		}
		f := Fill{
			Intent:      p.intent,
			Symbol:      p.intent.Symbol,
			Side:        p.intent.Side,
			Qty:         p.intent.Quantity,
			Open:        bar.Open,
			Price:       price,
			Fee:         unitFee * p.intent.Quantity,
			FeeBps:      p.feeBps,
			SlippageBps: realizedBps,
			TS:          bar.TS,
		}
		fills = append(fills, f)
	}
	b.pending = nil
	b.fills = append(b.fills, fills...)
	return fills, nil
}

// CancelIntent removes a still-pending intent matching clientRef. It
// implements CancellableAdapter; already-filled or unknown refs return false.
func (b *SimulationBroker) CancelIntent(ctx context.Context, clientRef string) bool {
	if err := ctx.Err(); err != nil || clientRef == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, p := range b.pending {
		if p.intent.ClientRef == clientRef {
			b.pending = append(b.pending[:i], b.pending[i+1:]...)
			return true
		}
	}
	return false
}

// PendingCount returns the number of queued intents awaiting the next bar.
func (b *SimulationBroker) PendingCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// Fills returns a copy of all fills produced so far.
func (b *SimulationBroker) Fills() []Fill {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Fill, len(b.fills))
	copy(out, b.fills)
	return out
}
