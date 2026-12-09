package copytrade

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestMapAction_AllCombinations(t *testing.T) {
	cases := []struct {
		dir, side string
		open      bool
		posSide   string
		ok        bool
	}{
		{"open", "BUY", true, SideLong, true},
		{"open", "SELL", true, SideShort, true},
		{"close", "SELL", false, SideLong, true},
		{"close", "BUY", false, SideShort, true},
		{"open", "buy", true, SideLong, true},
		{"close", "sell", false, SideLong, true},
		{"open", "HOLD", false, "", false},
		{"weird", "BUY", false, "", false},
	}
	for _, tc := range cases {
		open, side, ok := MapAction(tc.dir, tc.side)
		if open != tc.open || side != tc.posSide || ok != tc.ok {
			t.Fatalf("MapAction(%q,%q)=(%v,%q,%v) want (%v,%q,%v)", tc.dir, tc.side, open, side, ok, tc.open, tc.posSide, tc.ok)
		}
	}
}

func TestNormalizeDir(t *testing.T) {
	cases := map[string]string{
		"Open Long":  DirOpen,
		"open short": DirOpen,
		"Close Long": DirClose,
		"close":      DirClose,
	}
	for raw, want := range cases {
		got, ok := NormalizeDir(raw)
		if !ok || got != want {
			t.Fatalf("NormalizeDir(%q)=(%q,%v) want %q", raw, got, ok, want)
		}
	}
	if _, ok := NormalizeDir("deposit"); ok {
		t.Fatal("deposit should not normalize")
	}
}

func TestTargetNotional_ModesAndCap(t *testing.T) {
	// FIXED
	if got := TargetNotional(SizingFixed, 500, 2, 100, 1000, 0); !almostEqual(got, 500) {
		t.Fatalf("fixed=%v", got)
	}
	// PCT_EQUITY 10% of 10000
	if got := TargetNotional(SizingPctEquity, 10, 1, 100, 10000, 0); !almostEqual(got, 1000) {
		t.Fatalf("pct=%v", got)
	}
	// RATIO 0.5 * (2 * 100)
	if got := TargetNotional(SizingRatio, 0.5, 2, 100, 10000, 0); !almostEqual(got, 100) {
		t.Fatalf("ratio=%v", got)
	}
	// cap applied
	if got := TargetNotional(SizingFixed, 5000, 1, 100, 10000, 1000); !almostEqual(got, 1000) {
		t.Fatalf("cap=%v", got)
	}
	// zero cap means no cap
	if got := TargetNotional(SizingFixed, 5000, 1, 100, 10000, 0); !almostEqual(got, 5000) {
		t.Fatalf("nocap=%v", got)
	}
}

func TestMarginAndQty(t *testing.T) {
	if got := Margin(1000, 5); !almostEqual(got, 200) {
		t.Fatalf("margin=%v", got)
	}
	if got := Qty(1000, 100); !almostEqual(got, 10) {
		t.Fatalf("qty=%v", got)
	}
	if got := Qty(1000, 0); got != 0 {
		t.Fatalf("qty zero price=%v", got)
	}
}

func TestUnrealizedPnL(t *testing.T) {
	if got := UnrealizedPnL(SideLong, 100, 110, 2); !almostEqual(got, 20) {
		t.Fatalf("long=%v", got)
	}
	if got := UnrealizedPnL(SideShort, 100, 90, 2); !almostEqual(got, 20) {
		t.Fatalf("short=%v", got)
	}
	if got := UnrealizedPnL(SideLong, 100, 90, 2); !almostEqual(got, -20) {
		t.Fatalf("long loss=%v", got)
	}
}

func TestLiquidationPrice(t *testing.T) {
	// LONG: entry*(1 - 1/lev + mmr)
	long := LiquidationPrice(SideLong, 100, 10, 0.005)
	if !almostEqual(long, 100*(1-0.1+0.005)) {
		t.Fatalf("long liq=%v", long)
	}
	// SHORT mirrored
	short := LiquidationPrice(SideShort, 100, 10, 0.005)
	if !almostEqual(short, 100*(1+0.1-0.005)) {
		t.Fatalf("short liq=%v", short)
	}
	if got := LiquidationPrice(SideLong, 100, 0, 0.005); got != 0 {
		t.Fatalf("zero leverage=%v", got)
	}
}

func TestFeeAndRealized(t *testing.T) {
	if got := Fee(1000, DefaultFeeRate); !almostEqual(got, 0.5) {
		t.Fatalf("fee=%v", got)
	}
	// LONG closed in profit: (110-100)*2 - fee
	fee := Fee(220, DefaultFeeRate)
	if got := RealizedPnL(SideLong, 100, 110, 2, fee); !almostEqual(got, 20-fee) {
		t.Fatalf("realized long=%v", got)
	}
	// SHORT profit
	if got := RealizedPnL(SideShort, 100, 90, 2, 0); !almostEqual(got, 20) {
		t.Fatalf("realized short=%v", got)
	}
}

func TestEquityAndFreeMargin(t *testing.T) {
	positions := []*PaperPosition{
		{Coin: "BTC", Side: SideLong, Size: 1, EntryPrice: 100, Margin: 20, Status: PositionOpen},
		{Coin: "ETH", Side: SideShort, Size: 2, EntryPrice: 50, Margin: 10, Status: PositionOpen},
		{Coin: "SOL", Side: SideLong, Size: 1, EntryPrice: 10, Margin: 5, Status: PositionClosed},
	}
	marks := map[string]float64{"BTC": 110, "ETH": 40}
	// cash 100 + (110-100)*1 + (50-40)*2 = 130
	if got := Equity(100, positions, marks); !almostEqual(got, 130) {
		t.Fatalf("equity=%v", got)
	}
	if got := UsedMargin(positions); !almostEqual(got, 30) {
		t.Fatalf("used margin=%v", got)
	}
	if got := FreeMargin(130, positions); !almostEqual(got, 100) {
		t.Fatalf("free margin=%v", got)
	}
}

func TestDecideHedge_Open(t *testing.T) {
	existing := []*PaperPosition{
		{Coin: "BTC", Side: SideLong, Size: 1, Status: PositionOpen},
	}
	// hedge off, open short opposite → skip
	d := DecideHedge(DirOpen, "SELL", 1, existing, false)
	if !d.Skip || d.Reason != ReasonOppositePositionOpen {
		t.Fatalf("hedge off opposite: %+v", d)
	}
	// hedge on, open short → allowed
	d = DecideHedge(DirOpen, "SELL", 1, existing, true)
	if d.Skip || !d.Open || d.TargetSide != SideShort {
		t.Fatalf("hedge on: %+v", d)
	}
	// hedge off, open long (same side) → add allowed
	d = DecideHedge(DirOpen, "BUY", 1, existing, false)
	if d.Skip || !d.Open || d.TargetSide != SideLong {
		t.Fatalf("same side add: %+v", d)
	}
}

func TestDecideHedge_Reduce(t *testing.T) {
	existing := []*PaperPosition{
		{Coin: "BTC", Side: SideLong, Size: 2, Status: PositionOpen},
	}
	// cap reduce at position size
	d := DecideHedge(DirClose, "SELL", 5, existing, false)
	if d.Skip || d.Open || d.ReduceSize != 2 {
		t.Fatalf("cap reduce: %+v", d)
	}
	// partial
	d = DecideHedge(DirClose, "SELL", 1, existing, false)
	if d.Skip || d.ReduceSize != 1 {
		t.Fatalf("partial reduce: %+v", d)
	}
	// no matching position
	d = DecideHedge(DirClose, "BUY", 1, existing, false)
	if !d.Skip || d.Reason != ReasonNoMatchingPosition {
		t.Fatalf("no matching: %+v", d)
	}
}

func TestDecideHedge_InvalidSignal(t *testing.T) {
	d := DecideHedge("weird", "BUY", 1, nil, false)
	if !d.Skip || d.Reason != ReasonInvalidSignal {
		t.Fatalf("invalid: %+v", d)
	}
}
