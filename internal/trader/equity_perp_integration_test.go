//go:build integration

package trader

import (
	"context"
	"testing"
	"time"
)

// Perps performance reads the perp-only equity series (not combined), and 24H
// uses the intraday perp samples; combined keeps the base series.
func TestService_PerformanceSynced_PerpsUsesPerpEquity(t *testing.T) {
	svc, repo, _, venueID, _, addrs := searchFixture(t)
	ctx := context.Background()
	addr := addrs[0]
	now := time.Now().UTC()
	day := now.Add(-24 * time.Hour).Truncate(24 * time.Hour)
	combined := 1000.0
	perp := 400.0
	if err := repo.UpsertEquityDaily(ctx, venueID, addr, EquityDay{
		Date:          day,
		EndEquity:     &combined,
		EndEquityPerp: &perp,
	}); err != nil {
		t.Fatalf("upsert equity: %v", err)
	}
	if err := repo.UpsertEquityIntraday(ctx, venueID, addr, now.Add(-time.Hour), &combined, &perp); err != nil {
		t.Fatalf("upsert intraday: %v", err)
	}

	perps, err := svc.Performance(ctx, testVenueCode, addr, Period30D, PerformanceModePerps, false, true)
	if err != nil {
		t.Fatalf("perps: %v", err)
	}
	combinedPerf, err := svc.Performance(ctx, testVenueCode, addr, Period30D, PerformanceModeCombined, false, true)
	if err != nil {
		t.Fatalf("combined: %v", err)
	}
	lastValue := func(p *PerformanceDTO, rng string) float64 {
		pts := p.Series[rng].AccountValue
		if len(pts) == 0 {
			t.Fatalf("%s series empty: %+v", rng, p.Series)
		}
		return pts[len(pts)-1].Value
	}
	if got := lastValue(perps, "30D"); got != perp {
		t.Fatalf("perps 30D = %v want %v", got, perp)
	}
	if got := lastValue(combinedPerf, "30D"); got != combined {
		t.Fatalf("combined 30D = %v want %v", got, combined)
	}
	if got := lastValue(perps, "24H"); got != perp {
		t.Fatalf("perps 24H = %v want %v", got, perp)
	}
	if got := lastValue(combinedPerf, "24H"); got != combined {
		t.Fatalf("combined 24H = %v want %v", got, combined)
	}
}
