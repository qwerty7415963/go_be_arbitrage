package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/copytrade"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/logger"
	"github.com/qwerty7415963/go_be_arbitrage/internal/storage"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

// DB-015 contract keys. Error keys are emitted only when non-empty; the
// retention error key is tolerated either way when empty.
var metricsRequiredKeys = []string{
	// WS harvest
	"ws_harvest_pending", "ws_harvest_capacity", "ws_harvest_dropped_total",
	"ws_harvest_merged_total", "ws_harvest_skipped_total", "ws_harvest_flushes_total",
	"ws_harvest_oldest_pending_age_ms",
	// Sync
	"sync_runs_total", "sync_last_run_at", "sync_last_duration_ms",
	"sync_wallets_done_total", "sync_wallets_failed_total", "sync_fetch_errors_total",
	"sync_rate_limit_errors_total", "sync_upstream_latency_ms_total", "sync_consecutive_errors",
	"sync_write_retries_total", "sync_write_retry_exhausted_total",
	// Discovery
	"discovery_runs_total", "discovery_fetched_total", "discovery_inserted_total",
	"discovery_updated_total", "discovery_skipped_total", "discovery_last_duration_ms",
	"discovery_consecutive_errors",
	// DB pool
	"db_pool_total_conns", "db_pool_idle_conns", "db_pool_acquired_conns",
	"db_pool_max_conns", "db_pool_constructing_conns", "db_pool_empty_acquire_total",
	"db_pool_acquire_total", "db_pool_acquire_duration_ms_total", "db_pool_canceled_acquire_total",
	// Trade stream
	"ws_trade_frames_total", "ws_trade_events_total", "ws_trade_reconnects_total",
	"ws_trade_subs_sent_total", "ws_trade_over_cap_total", "ws_trade_coins", "ws_trade_subscribed",
	// Watcher
	"watcher_count", "watcher_upstream_subscribes_total", "watcher_resyncs_total",
	"watcher_observer_dropped_total", "watcher_position_refreshes_total",
	"watcher_position_refresh_dropped_total", "watcher_position_refresh_errors_total",
	// MarkStore
	"mark_refreshes", "mark_persists", "mark_skipped", "mark_errors", "mark_rows",
	"mark_dirty", "mark_cache_coins", "mark_stale", "mark_stale_coins",
	"mark_last_persist_at", "mark_last_refresh_at",
	// Retention
	"retention_rows_deleted_total", "retention_partitions_dropped_total", "retention_errors_total",
	"retention_last_run_at", "retention_last_duration_ms",
}

var metricsOptionalKeys = map[string]bool{
	"sync_last_error":      true,
	"discovery_last_error": true,
	"retention_last_error": true,
}

// logFieldsMap parses the flat key/value slice returned by logFields.
// It fails on odd length, non-string keys or duplicate keys.
func logFieldsMap(t *testing.T, fields []any) (map[string]any, []string) {
	t.Helper()
	if len(fields)%2 != 0 {
		t.Fatalf("logFields returned odd length %d", len(fields))
	}
	m := make(map[string]any, len(fields)/2)
	keys := make([]string, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		k, ok := fields[i].(string)
		if !ok {
			t.Fatalf("logFields key at index %d is %T, want string", i, fields[i])
		}
		if _, dup := m[k]; dup {
			t.Fatalf("duplicate logFields key %q", k)
		}
		m[k] = fields[i+1]
		keys = append(keys, k)
	}
	return m, keys
}

func assertRequiredMetricsKeys(t *testing.T, m map[string]any, keys []string) {
	t.Helper()
	for _, k := range metricsRequiredKeys {
		if _, ok := m[k]; !ok {
			t.Errorf("missing required metrics log key %q", k)
		}
	}
	allowed := make(map[string]bool, len(metricsRequiredKeys)+len(metricsOptionalKeys))
	for _, k := range metricsRequiredKeys {
		allowed[k] = true
	}
	for k := range metricsOptionalKeys {
		allowed[k] = true
	}
	for _, k := range keys {
		if !allowed[k] {
			t.Errorf("unexpected metrics log key %q", k)
		}
	}
}

func valueString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok {
		return "<missing>"
	}
	return fmt.Sprint(v)
}

func isZeroish(v any) bool {
	if v == nil {
		return true
	}
	switch tv := v.(type) {
	case time.Time:
		return tv.IsZero()
	case string:
		return tv == "" || strings.HasPrefix(tv, "0001-01-01") || tv == "<nil>"
	case bool:
		return false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() == 0
	}
	s := fmt.Sprint(v)
	return s == "" || strings.HasPrefix(s, "0001-01-01")
}

func TestCollectMetricsSnapshot_NilSourcesSafe(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	rs := newRetentionRunState()

	snap := collectMetricsSnapshot(metricsSources{}, rs.snapshot(), now)

	fields := snap.logFields()
	m, keys := logFieldsMap(t, fields)
	assertRequiredMetricsKeys(t, m, keys)

	if _, ok := m["sync_last_error"]; ok {
		t.Errorf("sync_last_error must be omitted when empty")
	}
	if _, ok := m["discovery_last_error"]; ok {
		t.Errorf("discovery_last_error must be omitted when empty")
	}

	// Deterministic ordering across repeated calls.
	_, keys2 := logFieldsMap(t, snap.logFields())
	if !reflect.DeepEqual(keys, keys2) {
		t.Errorf("logFields key order is not deterministic:\n%v\n%v", keys, keys2)
	}
}

func representativeSources(t *testing.T) metricsSources {
	t.Helper()
	stream := hyperliquid.NewTradeStream("", 10, nil)
	if err := stream.SetCoins([]string{"BTC", "ETH"}); err != nil {
		t.Fatalf("SetCoins: %v", err)
	}
	return metricsSources{
		db:           nil, // *database.Database cannot be built without a live pool
		wsHarvest:    trader.NewWSHarvestService(nil, uuid.Nil, 10, time.Second),
		wsStream:     stream,
		syncSvc:      trader.NewSyncService(nil, nil, uuid.Nil, trader.SyncOptions{}),
		discoverySvc: trader.NewDiscoveryService(nil, nil, uuid.Nil, 0),
		watcherMgr:   &trader.WatcherManager{},
		markStore:    copytrade.NewMarkStore(nil, uuid.Nil, nil),
	}
}

func TestRetentionRunState_RecordAccumulates(t *testing.T) {
	rs := newRetentionRunState()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	rs.record(&storage.RetentionResult{MarketTrades: 7, PartitionsDropped: 2}, 1500*time.Millisecond, nil)
	m1, keys1 := logFieldsMap(t, collectMetricsSnapshot(metricsSources{}, rs.snapshot(), now).logFields())
	assertRequiredMetricsKeys(t, m1, keys1)

	if got := valueString(m1, "retention_rows_deleted_total"); got != "7" {
		t.Errorf("retention_rows_deleted_total = %q want 7", got)
	}
	if got := valueString(m1, "retention_partitions_dropped_total"); got != "2" {
		t.Errorf("retention_partitions_dropped_total = %q want 2", got)
	}
	if got := valueString(m1, "retention_errors_total"); got != "0" {
		t.Errorf("retention_errors_total = %q want 0", got)
	}
	if got := valueString(m1, "retention_last_duration_ms"); got != "1500" {
		t.Errorf("retention_last_duration_ms = %q want 1500", got)
	}
	if isZeroish(m1["retention_last_run_at"]) {
		t.Errorf("retention_last_run_at should be non-zero after record, got %v", m1["retention_last_run_at"])
	}

	rs.record(&storage.RetentionResult{MarketTrades: 7, PartitionsDropped: 2}, 250*time.Millisecond, errors.New("boom"))
	m2, _ := logFieldsMap(t, collectMetricsSnapshot(metricsSources{}, rs.snapshot(), now).logFields())
	if got := valueString(m2, "retention_rows_deleted_total"); got != "14" {
		t.Errorf("rows total after 2 records = %q want 14", got)
	}
	if got := valueString(m2, "retention_partitions_dropped_total"); got != "4" {
		t.Errorf("partitions total after 2 records = %q want 4", got)
	}
	if got := valueString(m2, "retention_errors_total"); got != "1" {
		t.Errorf("errors total after 1 failure = %q want 1", got)
	}
	if got := valueString(m2, "retention_last_duration_ms"); got != "250" {
		t.Errorf("retention_last_duration_ms = %q want 250", got)
	}
	if got := valueString(m2, "retention_last_error"); !strings.Contains(got, "boom") {
		t.Errorf("retention_last_error = %q want contains boom", got)
	}

	// A subsequent success must NOT clear the accumulated error total.
	rs.record(&storage.RetentionResult{MarketTrades: 1}, 10*time.Millisecond, nil)
	m3, _ := logFieldsMap(t, collectMetricsSnapshot(metricsSources{}, rs.snapshot(), now).logFields())
	if got := valueString(m3, "retention_rows_deleted_total"); got != "15" {
		t.Errorf("rows total after 3rd record = %q want 15", got)
	}
	if got := valueString(m3, "retention_errors_total"); got != "1" {
		t.Errorf("errors total must accumulate, got %q want 1", got)
	}
}

func TestRetentionRunState_RecordCountsAliasFieldsOnce(t *testing.T) {
	rs := newRetentionRunState()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// RunFullCleanup mirrors the canonical counts into the alias fields; those
	// aliases must not be summed a second time.
	rs.record(&storage.RetentionResult{
		MarketTrades:            1,
		TraderWalletEvent:       3,
		TraderWalletEvents:      3,
		GroupAlertEvent:         4,
		GroupAlertEvents:        4,
		TraderPositionSnapshots: 2,
		DeadTraders:             1,
	}, 500*time.Millisecond, nil)

	m, _ := logFieldsMap(t, collectMetricsSnapshot(metricsSources{}, rs.snapshot(), now).logFields())
	if got := valueString(m, "retention_rows_deleted_total"); got != "11" {
		t.Errorf("retention_rows_deleted_total = %q want 11 (alias fields must not double-count)", got)
	}
}

func TestBuildMetricsLogFields_AllKeysPresent(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	t.Run("zero snapshot", func(t *testing.T) {
		var snap metricsSnapshot
		m, keys := logFieldsMap(t, snap.logFields())
		assertRequiredMetricsKeys(t, m, keys)
	})

	t.Run("representative snapshot values map to keys", func(t *testing.T) {
		snap := metricsSnapshot{
			WSHarvestPending:                   11,
			WSHarvestCapacity:                  4096,
			WSHarvestDroppedTotal:              12,
			WSHarvestMergedTotal:               13,
			WSHarvestSkippedTotal:              14,
			WSHarvestFlushesTotal:              15,
			WSHarvestOldestPendingAgeMs:        16,
			SyncRunsTotal:                      21,
			SyncLastRunAt:                      now.Add(-time.Minute),
			SyncLastDurationMs:                 152,
			SyncWalletsDoneTotal:               23,
			SyncWalletsFailedTotal:             24,
			SyncFetchErrorsTotal:               25,
			SyncRateLimitErrorsTotal:           26,
			SyncUpstreamLatencyMsTotal:         27,
			SyncConsecutiveErrors:              0,
			SyncWriteRetriesTotal:              28,
			SyncWriteRetryExhaustedTotal:       29,
			DiscoveryRunsTotal:                 31,
			DiscoveryFetchedTotal:              32,
			DiscoveryInsertedTotal:             33,
			DiscoveryUpdatedTotal:              34,
			DiscoverySkippedTotal:              35,
			DiscoveryLastDurationMs:            36,
			DiscoveryConsecutiveErrors:         37,
			DBPoolTotalConns:                   41,
			DBPoolIdleConns:                    42,
			DBPoolAcquiredConns:                43,
			DBPoolMaxConns:                     44,
			DBPoolConstructingConns:            45,
			DBPoolEmptyAcquireTotal:            46,
			DBPoolAcquireTotal:                 47,
			DBPoolAcquireDurationMsTotal:       48,
			DBPoolCanceledAcquireTotal:         49,
			WSTradeFramesTotal:                 51,
			WSTradeEventsTotal:                 52,
			WSTradeReconnectsTotal:             53,
			WSTradeSubsSentTotal:               54,
			WSTradeOverCapTotal:                55,
			WSTradeCoins:                       56,
			WSTradeSubscribed:                  57,
			WatcherCount:                       61,
			WatcherUpstreamSubscribesTotal:     62,
			WatcherResyncsTotal:                63,
			WatcherObserverDroppedTotal:        64,
			WatcherPositionRefreshesTotal:      65,
			WatcherPositionRefreshDroppedTotal: 66,
			WatcherPositionRefreshErrorsTotal:  67,
			MarkRefreshes:                      71,
			MarkPersists:                       72,
			MarkSkipped:                        73,
			MarkErrors:                         74,
			MarkRows:                           75,
			MarkDirty:                          true,
			MarkCacheCoins:                     77,
			MarkStale:                          true,
			MarkStaleCoins:                     79,
			MarkLastPersistAt:                  now.Add(-2 * time.Minute),
			MarkLastRefreshAt:                  now.Add(-3 * time.Minute),
			RetentionRowsDeletedTotal:          81,
			RetentionPartitionsDroppedTotal:    82,
			RetentionErrorsTotal:               83,
			RetentionLastRunAt:                 now.Add(-4 * time.Minute),
			RetentionLastDurationMs:            85,
		}
		m, keys := logFieldsMap(t, snap.logFields())
		assertRequiredMetricsKeys(t, m, keys)

		want := map[string]string{
			"ws_harvest_pending":                     "11",
			"ws_harvest_capacity":                    "4096",
			"ws_harvest_dropped_total":               "12",
			"ws_harvest_merged_total":                "13",
			"ws_harvest_skipped_total":               "14",
			"ws_harvest_flushes_total":               "15",
			"ws_harvest_oldest_pending_age_ms":       "16",
			"sync_runs_total":                        "21",
			"sync_last_duration_ms":                  "152",
			"sync_wallets_done_total":                "23",
			"sync_wallets_failed_total":              "24",
			"sync_fetch_errors_total":                "25",
			"sync_rate_limit_errors_total":           "26",
			"sync_upstream_latency_ms_total":         "27",
			"sync_consecutive_errors":                "0",
			"sync_write_retries_total":               "28",
			"sync_write_retry_exhausted_total":       "29",
			"discovery_runs_total":                   "31",
			"discovery_fetched_total":                "32",
			"discovery_inserted_total":               "33",
			"discovery_updated_total":                "34",
			"discovery_skipped_total":                "35",
			"discovery_last_duration_ms":             "36",
			"discovery_consecutive_errors":           "37",
			"db_pool_total_conns":                    "41",
			"db_pool_idle_conns":                     "42",
			"db_pool_acquired_conns":                 "43",
			"db_pool_max_conns":                      "44",
			"db_pool_constructing_conns":             "45",
			"db_pool_empty_acquire_total":            "46",
			"db_pool_acquire_total":                  "47",
			"db_pool_acquire_duration_ms_total":      "48",
			"db_pool_canceled_acquire_total":         "49",
			"ws_trade_frames_total":                  "51",
			"ws_trade_events_total":                  "52",
			"ws_trade_reconnects_total":              "53",
			"ws_trade_subs_sent_total":               "54",
			"ws_trade_over_cap_total":                "55",
			"ws_trade_coins":                         "56",
			"ws_trade_subscribed":                    "57",
			"watcher_count":                          "61",
			"watcher_upstream_subscribes_total":      "62",
			"watcher_resyncs_total":                  "63",
			"watcher_observer_dropped_total":         "64",
			"watcher_position_refreshes_total":       "65",
			"watcher_position_refresh_dropped_total": "66",
			"watcher_position_refresh_errors_total":  "67",
			"mark_refreshes":                         "71",
			"mark_persists":                          "72",
			"mark_skipped":                           "73",
			"mark_errors":                            "74",
			"mark_rows":                              "75",
			"mark_dirty":                             "true",
			"mark_cache_coins":                       "77",
			"mark_stale":                             "true",
			"mark_stale_coins":                       "79",
			"retention_rows_deleted_total":           "81",
			"retention_partitions_dropped_total":     "82",
			"retention_errors_total":                 "83",
			"retention_last_duration_ms":             "85",
		}
		for k, w := range want {
			if got := valueString(m, k); got != w {
				t.Errorf("%s = %q want %q", k, got, w)
			}
		}
		for _, k := range []string{"sync_last_run_at", "mark_last_persist_at", "mark_last_refresh_at", "retention_last_run_at"} {
			if isZeroish(m[k]) {
				t.Errorf("%s should be non-zero, got %v", k, m[k])
			}
		}

		// Error keys must be omitted when empty.
		for _, k := range []string{"sync_last_error", "discovery_last_error"} {
			if _, ok := m[k]; ok {
				t.Errorf("%s must be omitted when empty", k)
			}
		}
		if v, ok := m["retention_last_error"]; ok && fmt.Sprint(v) != "" {
			t.Errorf("retention_last_error = %v want empty when unset", v)
		}

		// Deterministic ordering.
		_, keys2 := logFieldsMap(t, snap.logFields())
		if !reflect.DeepEqual(keys, keys2) {
			t.Errorf("logFields key order is not deterministic:\n%v\n%v", keys, keys2)
		}
	})

	t.Run("error keys emitted only when non-empty", func(t *testing.T) {
		snap := metricsSnapshot{
			SyncLastError:      "sync failed",
			DiscoveryLastError: "discovery failed",
			RetentionLastError: "retention failed",
		}
		m, keys := logFieldsMap(t, snap.logFields())
		assertRequiredMetricsKeys(t, m, keys)
		for k, w := range map[string]string{
			"sync_last_error":      "sync failed",
			"discovery_last_error": "discovery failed",
			"retention_last_error": "retention failed",
		} {
			if got := valueString(m, k); got != w {
				t.Errorf("%s = %q want %q", k, got, w)
			}
		}
	})
}

func TestBuildMetricsLogFields_FromSources(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	rs := newRetentionRunState()
	snap := collectMetricsSnapshot(representativeSources(t), rs.snapshot(), now)
	m, keys := logFieldsMap(t, snap.logFields())
	assertRequiredMetricsKeys(t, m, keys)

	if got := valueString(m, "ws_harvest_capacity"); got != "4096" {
		t.Errorf("ws_harvest_capacity = %q want 4096", got)
	}
	if got := valueString(m, "ws_trade_coins"); got != "2" {
		t.Errorf("ws_trade_coins = %q want 2", got)
	}
	if got := valueString(m, "ws_harvest_pending"); got != "0" {
		t.Errorf("ws_harvest_pending = %q want 0", got)
	}
}

func findAlert(alerts []alert, name string) (alert, bool) {
	for _, a := range alerts {
		if fmt.Sprint(a.Name) == name {
			return a, true
		}
	}
	return alert{}, false
}

func alertFieldsEmpty(v any) bool {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map, reflect.Array, reflect.String:
		return rv.Len() == 0
	case reflect.Ptr, reflect.Interface:
		return rv.IsNil()
	}
	s := fmt.Sprint(v)
	return s == "" || s == "[]" || s == "map[]"
}

func assertWarnAlert(t *testing.T, a alert) {
	t.Helper()
	if sev := fmt.Sprint(a.Severity); !strings.EqualFold(sev, "warn") {
		t.Errorf("alert %v severity = %q want warn", a.Name, sev)
	}
	if alertFieldsEmpty(a.Fields) {
		t.Errorf("alert %v fields must be non-empty", a.Name)
	}
}

func TestEvaluateMetricsAlerts_Healthy_NoAlerts(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Minute, RetentionInterval: time.Hour}
	snap := metricsSnapshot{
		WSHarvestPending:   10,
		SyncRunsTotal:      1,
		SyncLastRunAt:      now.Add(-30 * time.Second),
		RetentionLastRunAt: now.Add(-10 * time.Minute),
	}

	alerts, st := evaluateMetricsAlerts(snap, alertState{}, lim, now)
	if len(alerts) != 0 {
		t.Fatalf("healthy snapshot produced alerts: %+v", alerts)
	}
	// Second tick: dropped is flat, so no alert either.
	alerts, _ = evaluateMetricsAlerts(snap, st, lim, now.Add(time.Minute))
	if len(alerts) != 0 {
		t.Fatalf("second healthy tick produced alerts: %+v", alerts)
	}
	// Zero-value snapshot: nothing has run yet, must not alert.
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{}, alertState{}, lim, now)
	if len(alerts) != 0 {
		t.Fatalf("zero snapshot produced alerts: %+v", alerts)
	}
}

func TestEvaluateMetricsAlerts_WSDroppedIncrease_Warn(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Hour, RetentionInterval: 24 * time.Hour}

	// First tick establishes the baseline: never fires on tick 1.
	alerts, st := evaluateMetricsAlerts(metricsSnapshot{WSHarvestDroppedTotal: 5}, alertState{}, lim, now)
	if len(alerts) != 0 {
		t.Fatalf("first tick must set baseline without alerting, got %+v", alerts)
	}
	// Flat counter: no alert.
	alerts, st = evaluateMetricsAlerts(metricsSnapshot{WSHarvestDroppedTotal: 5}, st, lim, now.Add(time.Minute))
	if len(alerts) != 0 {
		t.Fatalf("flat dropped counter produced alerts: %+v", alerts)
	}
	// Increase: warn.
	alerts, st = evaluateMetricsAlerts(metricsSnapshot{WSHarvestDroppedTotal: 9}, st, lim, now.Add(2*time.Minute))
	a, ok := findAlert(alerts, "ws_queue_backpressure")
	if !ok {
		t.Fatalf("expected ws_queue_backpressure on dropped increase, got %+v", alerts)
	}
	assertWarnAlert(t, a)
	// Same value again: no repeat alert.
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{WSHarvestDroppedTotal: 9}, st, lim, now.Add(3*time.Minute))
	if _, ok := findAlert(alerts, "ws_queue_backpressure"); ok {
		t.Fatalf("no alert expected when dropped counter is flat, got %+v", alerts)
	}
}

func TestEvaluateMetricsAlerts_WSPendingThreshold(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Hour, RetentionInterval: 24 * time.Hour}

	// Boundary: 3000 is NOT above threshold.
	alerts, st := evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 3000}, alertState{}, lim, now)
	if _, ok := findAlert(alerts, "ws_queue_backpressure"); ok {
		t.Fatalf("pending=3000 must not alert, got %+v", alerts)
	}
	// 3001 is above threshold.
	alerts, st = evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 3001}, st, lim, now.Add(time.Minute))
	a, ok := findAlert(alerts, "ws_queue_backpressure")
	if !ok {
		t.Fatalf("pending=3001 must alert, got %+v", alerts)
	}
	assertWarnAlert(t, a)
	// Below 4096: no critical alert.
	if _, ok := findAlert(alerts, "ws_queue_backpressure_critical"); ok {
		t.Fatalf("pending=3001 must not raise critical, got %+v", alerts)
	}
}

func TestEvaluateMetricsAlerts_WSBackpressureCriticalSustained(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	t.Run("fires only after ceil(5m/interval) consecutive ticks", func(t *testing.T) {
		lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Hour, RetentionInterval: 24 * time.Hour}
		var st alertState
		for tick := 1; tick <= 5; tick++ {
			var alerts []alert
			alerts, st = evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 4096}, st, lim, now.Add(time.Duration(tick)*time.Minute))
			a, ok := findAlert(alerts, "ws_queue_backpressure_critical")
			if tick < 5 {
				if ok {
					t.Fatalf("tick %d: critical fired early (%+v)", tick, a)
				}
				continue
			}
			if !ok {
				t.Fatalf("tick 5: critical did not fire; alerts=%+v", alerts)
			}
			if sev := fmt.Sprint(a.Severity); !strings.EqualFold(sev, "error") {
				t.Errorf("critical severity = %q want error", sev)
			}
			if alertFieldsEmpty(a.Fields) {
				t.Errorf("critical alert fields must be non-empty")
			}
		}

		// Counter resets once pending drops below 4096.
		alerts, st := evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 100}, st, lim, now.Add(6*time.Minute))
		if _, ok := findAlert(alerts, "ws_queue_backpressure_critical"); ok {
			t.Fatalf("critical must not fire after pending dropped, got %+v", alerts)
		}
		// A fresh streak of 1 tick must not fire after reset.
		alerts, st = evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 4096}, st, lim, now.Add(7*time.Minute))
		if _, ok := findAlert(alerts, "ws_queue_backpressure_critical"); ok {
			t.Fatalf("critical fired after counter reset on first tick: %+v", alerts)
		}
		// Completing the new streak (4 more ticks) fires again.
		fired := false
		for tick := 0; tick < 4; tick++ {
			alerts, st = evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 4096}, st, lim, now.Add(time.Duration(8+tick)*time.Minute))
			if _, ok := findAlert(alerts, "ws_queue_backpressure_critical"); ok {
				fired = true
				break
			}
		}
		if !fired {
			t.Fatalf("critical did not fire after completing second streak")
		}
	})

	t.Run("min 1 tick when interval >= 5m", func(t *testing.T) {
		lim := metricsLimits{Interval: 10 * time.Minute, SyncInterval: time.Hour, RetentionInterval: 24 * time.Hour}
		alerts, _ := evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 4096}, alertState{}, lim, now)
		if _, ok := findAlert(alerts, "ws_queue_backpressure_critical"); !ok {
			t.Fatalf("critical must fire on first tick when interval >= 5m, got %+v", alerts)
		}
	})

	t.Run("boundary 4095 never critical", func(t *testing.T) {
		lim := metricsLimits{Interval: 10 * time.Minute, SyncInterval: time.Hour, RetentionInterval: 24 * time.Hour}
		alerts, _ := evaluateMetricsAlerts(metricsSnapshot{WSHarvestPending: 4095}, alertState{}, lim, now)
		if _, ok := findAlert(alerts, "ws_queue_backpressure_critical"); ok {
			t.Fatalf("pending=4095 must not raise critical, got %+v", alerts)
		}
	})
}

func TestEvaluateMetricsAlerts_SyncStall_Stale(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Minute, RetentionInterval: 24 * time.Hour}

	// Stale: last run 3m ago > 2*syncInterval.
	alerts, _ := evaluateMetricsAlerts(metricsSnapshot{
		SyncRunsTotal: 1,
		SyncLastRunAt: now.Add(-3 * time.Minute),
	}, alertState{}, lim, now)
	a, ok := findAlert(alerts, "sync_stall")
	if !ok {
		t.Fatalf("expected sync_stall for stale sync, got %+v", alerts)
	}
	assertWarnAlert(t, a)

	// Boundary: exactly 2*interval is not ">" so no alert.
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{
		SyncRunsTotal: 1,
		SyncLastRunAt: now.Add(-2 * time.Minute),
	}, alertState{}, lim, now)
	if _, ok := findAlert(alerts, "sync_stall"); ok {
		t.Fatalf("sync at exactly 2*interval must not alert, got %+v", alerts)
	}

	// Runs==0 / zero LastRunAt: staleness is skipped even if time is old.
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{
		SyncRunsTotal: 0,
		SyncLastRunAt: now.Add(-3 * time.Minute),
	}, alertState{}, lim, now)
	if _, ok := findAlert(alerts, "sync_stall"); ok {
		t.Fatalf("Runs==0 must skip staleness check, got %+v", alerts)
	}
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{SyncRunsTotal: 1}, alertState{}, lim, now)
	if _, ok := findAlert(alerts, "sync_stall"); ok {
		t.Fatalf("zero LastRunAt must skip staleness check, got %+v", alerts)
	}
}

func TestEvaluateMetricsAlerts_SyncStall_ConsecutiveErrors(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Hour, RetentionInterval: 24 * time.Hour}

	// Boundary: 3 is not > 3.
	alerts, _ := evaluateMetricsAlerts(metricsSnapshot{SyncConsecutiveErrors: 3}, alertState{}, lim, now)
	if _, ok := findAlert(alerts, "sync_stall"); ok {
		t.Fatalf("consecutive errors 3 must not alert, got %+v", alerts)
	}
	// 4 consecutive errors: warn.
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{SyncConsecutiveErrors: 4}, alertState{}, lim, now)
	a, ok := findAlert(alerts, "sync_stall")
	if !ok {
		t.Fatalf("consecutive errors 4 must alert, got %+v", alerts)
	}
	assertWarnAlert(t, a)
}

func TestEvaluateMetricsAlerts_RetentionError_Warn(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Hour, RetentionInterval: 24 * time.Hour}

	alerts, _ := evaluateMetricsAlerts(metricsSnapshot{
		RetentionLastError: "delete from market_trades: connection refused",
		RetentionLastRunAt: now.Add(-time.Minute),
	}, alertState{}, lim, now)
	a, ok := findAlert(alerts, "retention_failure")
	if !ok {
		t.Fatalf("expected retention_failure on retention error, got %+v", alerts)
	}
	assertWarnAlert(t, a)
}

func TestEvaluateMetricsAlerts_RetentionMissedInterval_Warn(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	lim := metricsLimits{Interval: time.Minute, SyncInterval: time.Hour, RetentionInterval: time.Hour}

	// Missed: 3h ago > 2*retentionInterval (2h).
	alerts, _ := evaluateMetricsAlerts(metricsSnapshot{
		RetentionLastRunAt: now.Add(-3 * time.Hour),
	}, alertState{}, lim, now)
	a, ok := findAlert(alerts, "retention_failure")
	if !ok {
		t.Fatalf("expected retention_failure on missed interval, got %+v", alerts)
	}
	assertWarnAlert(t, a)

	// Boundary: exactly 2*interval is not ">".
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{
		RetentionLastRunAt: now.Add(-2 * time.Hour),
	}, alertState{}, lim, now)
	if _, ok := findAlert(alerts, "retention_failure"); ok {
		t.Fatalf("retention at exactly 2*interval must not alert, got %+v", alerts)
	}

	// Zero lastRunAt and no error: no alert (never ran yet).
	alerts, _ = evaluateMetricsAlerts(metricsSnapshot{}, alertState{}, lim, now)
	if _, ok := findAlert(alerts, "retention_failure"); ok {
		t.Fatalf("zero retention state must not alert, got %+v", alerts)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func parseLogLines(s string) []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err == nil {
			out = append(out, m)
		}
	}
	return out
}

func countMsg(lines []map[string]any, msg string) int {
	n := 0
	for _, l := range lines {
		if fmt.Sprint(l["msg"]) == msg {
			n++
		}
	}
	return n
}

func TestRunMetricsWorker_LogsAndStopsOnCancel(t *testing.T) {
	buf := &lockedBuffer{}
	log := logger.NewWithWriter("debug", "json", buf)

	ret := newRetentionRunState()
	ret.record(&storage.RetentionResult{MarketTrades: 3}, time.Millisecond, errors.New("retention boom"))

	lim := metricsLimits{
		Interval:          10 * time.Millisecond,
		SyncInterval:      time.Hour,
		RetentionInterval: 24 * time.Hour,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runMetricsWorker(ctx, log, metricsSources{}, ret, lim)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		lines := parseLogLines(buf.String())
		if countMsg(lines, "metrics_snapshot") >= 2 && countMsg(lines, "metrics_alert") >= 1 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("timed out waiting for metrics_snapshot/metrics_alert logs; got: %s", buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}

	lines := parseLogLines(buf.String())

	// Snapshot run immediately + at least one tick; Info level with metric fields.
	var snapLine map[string]any
	for _, l := range lines {
		if fmt.Sprint(l["msg"]) == "metrics_snapshot" {
			snapLine = l
			break
		}
	}
	if snapLine == nil {
		t.Fatalf("no metrics_snapshot line found")
	}
	if lvl := fmt.Sprint(snapLine["level"]); !strings.EqualFold(lvl, "INFO") {
		t.Errorf("metrics_snapshot level = %q want INFO", lvl)
	}
	for _, k := range []string{"ws_harvest_pending", "ws_harvest_capacity", "retention_last_run_at"} {
		if _, ok := snapLine[k]; !ok {
			t.Errorf("metrics_snapshot line missing field %q", k)
		}
	}

	// Alert line: retention error → Warn level with alert/severity fields.
	var alertLine map[string]any
	for _, l := range lines {
		if fmt.Sprint(l["msg"]) == "metrics_alert" {
			alertLine = l
			break
		}
	}
	if alertLine == nil {
		t.Fatalf("no metrics_alert line found")
	}
	if lvl := fmt.Sprint(alertLine["level"]); !strings.EqualFold(lvl, "WARN") {
		t.Errorf("metrics_alert level = %q want WARN", lvl)
	}
	if got := fmt.Sprint(alertLine["alert"]); got != "retention_failure" {
		t.Errorf("metrics_alert alert = %q want retention_failure", got)
	}
	if got := fmt.Sprint(alertLine["severity"]); !strings.EqualFold(got, "warn") {
		t.Errorf("metrics_alert severity = %q want warn", got)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("runMetricsWorker did not return on ctx cancel")
	}

	// No further log lines after return.
	after := buf.String()
	time.Sleep(60 * time.Millisecond)
	if got := buf.String(); got != after {
		t.Fatalf("runMetricsWorker kept logging after cancel (%d -> %d bytes)", len(after), len(got))
	}
}
