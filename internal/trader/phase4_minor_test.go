package trader

import (
	"testing"
	"time"
)

// Phase 4.8: truncated history can create a synthetic first cycle. This test
// documents the current behavior; it is not a correctness guarantee.
func TestReconstruct_OrphanCycle_CurrentBehavior(t *testing.T) {
	now := time.Now().UTC()
	fills := []Fill{
		{Market: "BTC", Tid: 1, FilledAt: now, Buy: false, Quantity: 1, Price: 100, ClosedPnL: -5, Fee: 1},
		{Market: "BTC", Tid: 2, FilledAt: now.Add(time.Minute), Buy: true, Quantity: 1, Price: 90, ClosedPnL: 0, Fee: 1},
	}
	trades := ReconstructTrades(fills)
	if len(trades) != 1 {
		t.Fatalf("trades: %d", len(trades))
	}
	if trades[0].Long {
		t.Errorf("first closing sell is currently reconstructed as a short cycle")
	}
	if trades[0].Net() != -7 {
		t.Errorf("net: %v", trades[0].Net())
	}
}

// Phase 4.11: shadow compare for a complete fill history. Incremental replay
// from nil state must match the full reconstruction.
func TestShadowCompare_FullVsIncremental(t *testing.T) {
	now := time.Now().UTC()
	fills := []Fill{
		{Market: "BTC", Tid: 1, FilledAt: now, Buy: true, Quantity: 2, Price: 100, ClosedPnL: 0, Fee: 1},
		{Market: "BTC", Tid: 2, FilledAt: now.Add(time.Minute), Buy: false, Quantity: 2, Price: 110, ClosedPnL: 20, Fee: 1},
		{Market: "ETH", Tid: 3, FilledAt: now.Add(2 * time.Minute), Buy: true, Quantity: 1, Price: 50, ClosedPnL: 0, Fee: 0.5},
	}
	full := ReconstructTrades(fills)

	closed, state := ApplyTradeFills(nil, fills[:2])
	if len(closed) != 1 || closed[0].Net() != full[0].Net() {
		t.Fatalf("incremental/full mismatch: full=%+v inc=%+v", full, closed)
	}
	if state == nil || state["BTC"] != nil {
		t.Fatalf("expected flat BTC state, got %+v", state)
	}

	closed2, _ := ApplyTradeFills(state, fills[2:])
	if len(full) != len(closed)+len(closed2) {
		t.Fatalf("trade count mismatch: full=%d inc=%d", len(full), len(closed)+len(closed2))
	}
}
