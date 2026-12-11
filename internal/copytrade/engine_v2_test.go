package copytrade

import (
	"math"
	"math/rand"
	"testing"
)

func TestCheckEntryGuard_Boundaries(t *testing.T) {
	if ok, code, _ := CheckEntryGuard(GuardStrict, SideLong, 100, 100); !ok || code != "" {
		t.Fatalf("long equal must pass: %v %s", ok, code)
	}
	if ok, code, diff := CheckEntryGuard(GuardStrict, SideLong, 100, 101); ok || code != ReasonPriceWorse || diff >= 0 {
		t.Fatalf("long worse must skip: %v %s %v", ok, code, diff)
	}
	if ok, code, _ := CheckEntryGuard(GuardStrict, SideShort, 100, 100); !ok || code != "" {
		t.Fatalf("short equal must pass: %v %s", ok, code)
	}
	if ok, code, diff := CheckEntryGuard(GuardStrict, SideShort, 100, 99); ok || code != ReasonPriceWorse || diff >= 0 {
		t.Fatalf("short worse must skip: %v %s %v", ok, code, diff)
	}
	if ok, _, _ := CheckEntryGuard(GuardOff, SideLong, 100, 200); !ok {
		t.Fatal("guard off must pass")
	}
}

func TestOpenFillPrice(t *testing.T) {
	if got := OpenFillPrice(GuardStrict, SideLong, 100, 90); got != 100 {
		t.Fatalf("strict fill must be trader price, got %v", got)
	}
	if got := OpenFillPrice(GuardOff, SideLong, 100, 100); math.Abs(got-100.05) > 1e-9 {
		t.Fatalf("guard off long must be mark+5bps, got %v", got)
	}
	if got := OpenFillPrice(GuardOff, SideShort, 100, 100); math.Abs(got-99.95) > 1e-9 {
		t.Fatalf("guard off short must be mark-5bps, got %v", got)
	}
}

func TestCloseFillPrice_Adverse(t *testing.T) {
	if got := CloseFillPrice(SideLong, 100); math.Abs(got-99.95) > 1e-9 {
		t.Fatalf("closing long must sell lower, got %v", got)
	}
	if got := CloseFillPrice(SideShort, 100); math.Abs(got-100.05) > 1e-9 {
		t.Fatalf("closing short must buy higher, got %v", got)
	}
}

func TestPlanProportionalClose(t *testing.T) {
	cases := []struct {
		name                                  string
		contribution, groupClose, start, step float64
		wantQty                               float64
		wantFull                              bool
		wantReason                            string
	}{
		{"proportional", 100, 50, 200, 0, 25, false, ""},
		{"full close", 100, 200, 200, 0, 100, true, ""},
		{"over close caps", 100, 300, 200, 0, 100, true, ""},
		{"missing baseline", 100, 10, 0, 0, 0, false, ReasonNoPositionBaseline},
		{"dust", 0.001, 1, 100000, 1, 0, false, ReasonDustBelowStep},
		{"floor step", 100, 1, 3, 0.5, 33, false, ""},
	}
	for _, c := range cases {
		got := PlanProportionalClose(c.contribution, c.groupClose, c.start, c.step)
		if math.Abs(got.Qty-c.wantQty) > 1e-9 || got.Full != c.wantFull || got.Reason != c.wantReason {
			t.Fatalf("%s: got %+v want qty=%v full=%v reason=%s", c.name, got, c.wantQty, c.wantFull, c.wantReason)
		}
	}
}

// Property: strict opens never fill worse than the trader; proportional closes
// never exceed the source contribution and respect the step.
func TestEngineV2_Properties(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 2000; i++ {
		trader := 0.01 + rng.Float64()*100000
		mark := 0.01 + rng.Float64()*100000
		long := rng.Intn(2) == 0
		side := SideShort
		if long {
			side = SideLong
		}
		if ok, _, _ := CheckEntryGuard(GuardStrict, side, trader, mark); ok {
			fill := OpenFillPrice(GuardStrict, side, trader, mark)
			if long && fill > trader+1e-9 {
				t.Fatalf("long strict fill %v > trader %v", fill, trader)
			}
			if !long && fill < trader-1e-9 {
				t.Fatalf("short strict fill %v < trader %v", fill, trader)
			}
			if pv := PriceVsTraderBps(side, trader, fill); math.Abs(pv) > 1e-9 {
				t.Fatalf("strict price_vs_trader must be 0, got %v", pv)
			}
		}

		contrib := 0.0001 + rng.Float64()*10000
		groupClose := 0.0001 + rng.Float64()*50000
		start := 0.0001 + rng.Float64()*50000
		step := []float64{0, 0.0001, 0.001, 0.01, 0.1, 1}[rng.Intn(6)]
		plan := PlanProportionalClose(contrib, groupClose, start, step)
		if plan.Qty < -1e-12 || plan.Qty > contrib+1e-9 {
			t.Fatalf("close qty out of range: %+v contrib=%v", plan, contrib)
		}
		if step > 0 && !plan.Full && plan.Qty > 0 {
			if math.Abs(math.Mod(plan.Qty, step)) > 1e-9 && math.Abs(math.Mod(plan.Qty, step)-step) > 1e-9 {
				t.Fatalf("qty %v not floored to step %v", plan.Qty, step)
			}
		}
	}
}
