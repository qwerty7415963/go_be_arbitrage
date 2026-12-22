package trader

import (
	"context"
	"testing"
	"time"
)

func TestOverviewSeries_FreshCacheHitClonesAndNormalizes(t *testing.T) {
	now := time.Now().UTC()
	cached := OverviewSeries{
		Venue:         "stale",
		Period:        "1D",
		PnlMetric:     "pnl",
		SeriesDays:    1,
		SeriesWallets: 2,
		PnlSeries:     []DailyPnLSeriesRow{{Date: now, Bucket: "profitable", Pnl: 12}},
		AccountSeries: []DailyPnLSeriesRow{{Date: now, Bucket: "small", Pnl: 3}},
	}
	svc := &Service{
		overviewSeriesCache: map[string]cachedOverviewSeries{
			"hyperliquid": {val: cached, exp: time.Now().Add(time.Minute)},
		},
	}

	got, err := svc.OverviewSeries(context.Background(), " HyperLiquid ")
	if err != nil {
		t.Fatalf("OverviewSeries: %v", err)
	}
	if got.Venue != "hyperliquid" || got.Period != overviewPeriod || got.PnlMetric != overviewPnlMetric || got.SeriesDays != overviewSeriesDays {
		t.Fatalf("unexpected meta: %+v", *got)
	}
	if got.SeriesWallets != 2 || len(got.PnlSeries) != 1 || got.PnlSeries[0].Pnl != 12 || len(got.AccountSeries) != 1 || got.AccountSeries[0].Bucket != "small" {
		t.Fatalf("unexpected cached shape: %+v", *got)
	}

	got.PnlSeries[0].Pnl = 999
	got.AccountSeries[0].Bucket = "mutated"
	got.PnlSeries = append(got.PnlSeries, DailyPnLSeriesRow{Bucket: "extra"})

	got2, err := svc.OverviewSeries(context.Background(), "hyperliquid")
	if err != nil {
		t.Fatalf("second OverviewSeries: %v", err)
	}
	if len(got2.PnlSeries) != 1 || got2.PnlSeries[0].Pnl != 12 || got2.AccountSeries[0].Bucket != "small" {
		t.Fatalf("cached value mutated through returned slices: %+v", *got2)
	}
}

func TestCloneOverviewSeries_EmptySlicesNonNil(t *testing.T) {
	got := cloneOverviewSeries(OverviewSeries{})
	if got.PnlSeries == nil {
		t.Error("PnlSeries must be non-nil empty slice")
	}
	if got.AccountSeries == nil {
		t.Error("AccountSeries must be non-nil empty slice")
	}
	if len(got.PnlSeries) != 0 || len(got.AccountSeries) != 0 {
		t.Errorf("expected empty slices, got %d/%d", len(got.PnlSeries), len(got.AccountSeries))
	}
}
