package copytrade

import (
	"testing"
	"time"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }
func sptr(v string) *string   { return &v }

func riskAccount(now time.Time) *accountRecord {
	return &accountRecord{
		RiskEnabled:        true,
		MaxExposurePct:     fptr(200),
		MaxCoinNotionalPct: fptr(25),
		MaxOpenPositions:   iptr(10),
		DailyLossPct:       fptr(5),
		DrawdownPct:        fptr(20),
		DayStartEquity:     fptr(1000),
		DayKey:             sptr(now.UTC().Format(riskDayLayout)),
		PeakEquity:         fptr(1000),
	}
}

func openPos(coin, side string, size, entry, mark float64) *PaperPosition {
	return &PaperPosition{Coin: coin, Side: side, Size: size, EntryPrice: entry, Notional: size * entry,
		Status: PositionOpen}
}

func TestEvaluateOpenRisk_DailyLossAndNewDayResume(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	a := riskAccount(now)
	ev := evaluateOpenRisk(a, 900, nil, nil, "BTC", SideLong, 100, now)
	if ev.Reason != ReasonRiskDailyLoss || ev.PausedBy != "daily_loss" {
		t.Fatalf("daily loss: %+v", ev)
	}

	next := now.Add(24 * time.Hour)
	ev = evaluateOpenRisk(a, 950, nil, nil, "BTC", SideLong, 100, next)
	if ev.Reason != "" || ev.PausedBy != "" || ev.DayStartEquity != 950 {
		t.Fatalf("new day must resume and rebase: %+v", ev)
	}

	a.PausedBy = sptr("manual")
	if ev := evaluateOpenRisk(a, 950, nil, nil, "BTC", SideLong, 100, next); ev.Reason != ReasonRiskPaused {
		t.Fatalf("manual pause must persist: %+v", ev)
	}
}

func TestEvaluateOpenRisk_Drawdown(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	a := riskAccount(now)
	a.PeakEquity = fptr(2000)
	a.DailyLossPct = nil
	ev := evaluateOpenRisk(a, 1500, nil, nil, "BTC", SideLong, 10, now)
	if ev.Reason != ReasonRiskDrawdown || ev.PausedBy != "drawdown" {
		t.Fatalf("drawdown: %+v", ev)
	}
}

func TestEvaluateOpenRisk_ExposureCoinAndPositions(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	a := riskAccount(now)
	a.MaxCoinNotionalPct = nil
	a.MaxOpenPositions = nil
	pos := []*PaperPosition{openPos("BTC", SideLong, 1, 1900, 1900)}
	marks := map[string]float64{"BTC": 1900}
	if ev := evaluateOpenRisk(a, 1000, pos, marks, "BTC", SideLong, 100, now); ev.Reason != "" {
		t.Fatalf("equal exposure must pass: %+v", ev)
	}
	if ev := evaluateOpenRisk(a, 1000, pos, marks, "BTC", SideLong, 101, now); ev.Reason != ReasonRiskExposure {
		t.Fatalf("exposure limit: %+v", ev)
	}

	// Per-coin above 25% but still within total exposure.
	a = riskAccount(now)
	pos = []*PaperPosition{openPos("BTC", SideLong, 0.1, 2000, 2000)}
	if ev := evaluateOpenRisk(a, 1000, pos, map[string]float64{"BTC": 2000}, "BTC", SideLong, 60, now); ev.Reason != ReasonRiskCoinNotional {
		t.Fatalf("coin limit: %+v", ev)
	}

	pos = []*PaperPosition{openPos("BTC", SideLong, 0.1, 100, 100), openPos("ETH", SideLong, 0.1, 100, 100)}
	a.MaxOpenPositions = iptr(2)
	if ev := evaluateOpenRisk(a, 1000, pos, nil, "BTC", SideLong, 10, now); ev.Reason != "" {
		t.Fatalf("adding to existing side must not add a position: %+v", ev)
	}
	if ev := evaluateOpenRisk(a, 1000, pos, nil, "SOL", SideLong, 10, now); ev.Reason != ReasonRiskMaxPositions {
		t.Fatalf("position count: %+v", ev)
	}
}
