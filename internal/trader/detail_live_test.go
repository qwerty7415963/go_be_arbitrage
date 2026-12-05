package trader

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestBuildLiveDetail_DegradedNoDB: fills 429 with portfolio OK (metrics
// DataError) and no fresh DB row must report DataError, not DataReady.
func TestBuildLiveDetail_DegradedNoDB(t *testing.T) {
	now := time.Now().UTC()
	snap := &LivePerformanceSnapshot{
		Metrics: &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true},
		AsOf:    now,
	}
	fallbackCalls := 0
	d := buildLiveDetail(nil, uuid.Nil, DefaultVenue, "0xabc", Period30D, snap,
		func() *PeriodMetrics { fallbackCalls++; return nil })
	if fallbackCalls != 1 {
		t.Fatalf("degraded payload must attempt DB fallback once, got %d", fallbackCalls)
	}
	if d.DataStatus != DataError || d.MetricsSource != "live" {
		t.Fatalf("status = %s/%s, want error/live", d.DataStatus, d.MetricsSource)
	}
	if d.AsOf == nil || !d.AsOf.Equal(now) {
		t.Fatalf("as_of = %v, want %v", d.AsOf, now)
	}
	if d.Metrics == nil || d.Metrics.DataStatus != DataError {
		t.Fatalf("degraded metrics must stay error: %+v", d.Metrics)
	}
}

// TestBuildLiveDetail_AllEquityOnlyReady: nil metrics from a successful ALL
// equity-only snapshot stay DataReady and never trigger DB fallback.
func TestBuildLiveDetail_AllEquityOnlyReady(t *testing.T) {
	now := time.Now().UTC()
	snap := &LivePerformanceSnapshot{
		Metrics: nil,
		Equity:  []EquityPointDTO{{Date: "2026-01-01", EndEquity: floatPtr(100)}},
		AsOf:    now,
	}
	d := buildLiveDetail(nil, uuid.Nil, DefaultVenue, "0xabc", PeriodALL, snap,
		func() *PeriodMetrics {
			t.Fatal("ALL equity-only success must not fall back to DB")
			return nil
		})
	if d.DataStatus != DataReady || d.MetricsSource != "live" {
		t.Fatalf("status = %s/%s, want ready/live", d.DataStatus, d.MetricsSource)
	}
	if d.Metrics != nil {
		t.Fatalf("ALL equity-only metrics must stay nil: %+v", d.Metrics)
	}
	if d.AsOf == nil || !d.AsOf.Equal(now) {
		t.Fatalf("as_of = %v, want %v", d.AsOf, now)
	}
}

// TestBuildLiveDetail_DegradedWithDBFallback: a fresh DB row wins over the
// degraded live payload (metrics_source=synced, DataError, DB vintage).
func TestBuildLiveDetail_DegradedWithDBFallback(t *testing.T) {
	now := time.Now().UTC()
	dbAsOf := now.Add(-30 * time.Minute)
	pnl := 42.0
	dbm := &PeriodMetrics{AsOf: dbAsOf, PnL: &pnl, DataStatus: DataReady}
	snap := &LivePerformanceSnapshot{
		Metrics: &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true},
		AsOf:    now,
	}
	d := buildLiveDetail(nil, uuid.Nil, DefaultVenue, "0xabc", Period30D, snap,
		func() *PeriodMetrics { return dbm })
	if d.DataStatus != DataError || d.MetricsSource != "synced" {
		t.Fatalf("status = %s/%s, want error/synced", d.DataStatus, d.MetricsSource)
	}
	if d.Metrics == nil || d.Metrics.PnL == nil || *d.Metrics.PnL != pnl {
		t.Fatalf("fallback metrics = %+v", d.Metrics)
	}
	if d.AsOf == nil || !d.AsOf.Equal(dbAsOf) {
		t.Fatalf("as_of = %v, want DB vintage %v", d.AsOf, dbAsOf)
	}
}

func floatPtr(v float64) *float64 { return &v }

// TestBuildLiveDetail_NilMetricsNoSeriesError (R6): nil metrics with no
// usable equity/series is degraded (DB fallback, else DataError), matching
// Performance.
func TestBuildLiveDetail_NilMetricsNoSeriesError(t *testing.T) {
	now := time.Now().UTC()
	snap := &LivePerformanceSnapshot{Metrics: nil, AsOf: now}
	calls := 0
	d := buildLiveDetail(nil, uuid.Nil, DefaultVenue, "0xabc", PeriodALL, snap,
		func() *PeriodMetrics { calls++; return nil })
	if calls != 1 {
		t.Fatalf("fallback calls = %d, want 1", calls)
	}
	if d.DataStatus != DataError || d.MetricsSource != "live" {
		t.Fatalf("status = %s/%s, want error/live", d.DataStatus, d.MetricsSource)
	}
	if d.AsOf == nil || !d.AsOf.Equal(now) {
		t.Fatalf("as_of = %v, want %v", d.AsOf, now)
	}
}
