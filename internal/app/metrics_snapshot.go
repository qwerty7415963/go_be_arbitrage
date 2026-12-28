package app

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/copytrade"
	"github.com/qwerty7415963/go_be_arbitrage/internal/database"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/logger"
	"github.com/qwerty7415963/go_be_arbitrage/internal/storage"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

// wsHarvestCapacity is the bounded WS harvest queue capacity (wsharvest.go).
const wsHarvestCapacity = 4096

// retentionSnapshot is a cumulative point-in-time view of retention runs.
type retentionSnapshot struct {
	RowsDeletedTotal       int64
	PartitionsDroppedTotal int64
	ErrorsTotal            int64
	LastRunAt              time.Time
	LastDuration           time.Duration
	LastError              string
}

// retentionRunState accumulates retention worker results across runs.
type retentionRunState struct {
	mu                sync.Mutex
	rowsDeleted       int64
	partitionsDropped int64
	errorsTotal       int64
	lastRunAt         time.Time
	lastDuration      time.Duration
	lastError         string
}

func newRetentionRunState() *retentionRunState {
	return &retentionRunState{}
}

// retentionResultRows sums each distinct deleted-row count once. The alias
// fields TraderWalletEvents/GroupAlertEvent mirror canonical counts set by
// RunFullCleanup, so only the canonical fields are summed here.
func retentionResultRows(res *storage.RetentionResult) int64 {
	if res == nil {
		return 0
	}
	return res.RawMarketEvents +
		res.MarketTrades +
		res.MarketTickers +
		res.FundingRates +
		res.Opportunities +
		res.SystemEvents +
		res.TraderDaily +
		res.TraderMarketDaily +
		res.TraderEquity +
		res.TraderEquityIntraday +
		res.TraderFillBuffer +
		res.TraderTrades +
		res.TraderWalletEvent +
		res.GroupAlertEvents +
		res.TraderPositionSnapshots +
		res.DeadTraders
}

func (r *retentionRunState) record(res *storage.RetentionResult, dur time.Duration, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rowsDeleted += retentionResultRows(res)
	if res != nil {
		r.partitionsDropped += int64(res.PartitionsDropped)
	}
	r.lastRunAt = time.Now().UTC()
	r.lastDuration = dur
	if err != nil {
		r.errorsTotal++
		r.lastError = err.Error()
	} else {
		r.lastError = ""
	}
}

func (r *retentionRunState) snapshot() retentionSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return retentionSnapshot{
		RowsDeletedTotal:       r.rowsDeleted,
		PartitionsDroppedTotal: r.partitionsDropped,
		ErrorsTotal:            r.errorsTotal,
		LastRunAt:              r.lastRunAt,
		LastDuration:           r.lastDuration,
		LastError:              r.lastError,
	}
}

// metricsSources groups the optional in-process services read by the metrics worker.
type metricsSources struct {
	db           *database.Database
	wsHarvest    *trader.WSHarvestService
	wsStream     *hyperliquid.TradeStream
	syncSvc      *trader.SyncService
	discoverySvc *trader.DiscoveryService
	watcherMgr   *trader.WatcherManager
	markStore    *copytrade.MarkStore
}

// metricsLimits carries the cadences used for alert evaluation.
type metricsLimits struct {
	Interval          time.Duration
	SyncInterval      time.Duration
	RetentionInterval time.Duration
}

// metricsSnapshot is a flat point-in-time snapshot of all exported metrics.
type metricsSnapshot struct {
	WSHarvestPending            int
	WSHarvestCapacity           int
	WSHarvestDroppedTotal       int64
	WSHarvestMergedTotal        int64
	WSHarvestSkippedTotal       int64
	WSHarvestFlushesTotal       int64
	WSHarvestOldestPendingAgeMs int64

	SyncRunsTotal                int64
	SyncLastRunAt                time.Time
	SyncLastDurationMs           int64
	SyncWalletsDoneTotal         int64
	SyncWalletsFailedTotal       int64
	SyncFetchErrorsTotal         int64
	SyncRateLimitErrorsTotal     int64
	SyncUpstreamLatencyMsTotal   int64
	SyncConsecutiveErrors        int64
	SyncWriteRetriesTotal        int64
	SyncWriteRetryExhaustedTotal int64
	SyncLastError                string

	DiscoveryRunsTotal         int64
	DiscoveryFetchedTotal      int64
	DiscoveryInsertedTotal     int64
	DiscoveryUpdatedTotal      int64
	DiscoverySkippedTotal      int64
	DiscoveryLastDurationMs    int64
	DiscoveryConsecutiveErrors int64
	DiscoveryLastError         string

	DBPoolTotalConns             int32
	DBPoolIdleConns              int32
	DBPoolAcquiredConns          int32
	DBPoolMaxConns               int32
	DBPoolConstructingConns      int32
	DBPoolEmptyAcquireTotal      int64
	DBPoolAcquireTotal           int64
	DBPoolAcquireDurationMsTotal int64
	DBPoolCanceledAcquireTotal   int64

	WSTradeFramesTotal     int64
	WSTradeEventsTotal     int64
	WSTradeReconnectsTotal int64
	WSTradeSubsSentTotal   int64
	WSTradeOverCapTotal    int64
	WSTradeCoins           int
	WSTradeSubscribed      int

	WatcherCount                       int
	WatcherUpstreamSubscribesTotal     int64
	WatcherResyncsTotal                int64
	WatcherObserverDroppedTotal        int64
	WatcherPositionRefreshesTotal      int64
	WatcherPositionRefreshDroppedTotal int64
	WatcherPositionRefreshErrorsTotal  int64

	MarkRefreshes     int
	MarkPersists      int
	MarkSkipped       int
	MarkErrors        int
	MarkRows          int
	MarkDirty         bool
	MarkCacheCoins    int
	MarkStale         bool
	MarkStaleCoins    int
	MarkLastPersistAt time.Time
	MarkLastRefreshAt time.Time

	RetentionRowsDeletedTotal       int64
	RetentionPartitionsDroppedTotal int64
	RetentionErrorsTotal            int64
	RetentionLastRunAt              time.Time
	RetentionLastDurationMs         int64
	RetentionLastError              string
}

// collectMetricsSnapshot gathers stats from every available source. Nil sources
// yield zero values so the snapshot is always safe to build.
func collectMetricsSnapshot(src metricsSources, ret retentionSnapshot, now time.Time) metricsSnapshot {
	_ = now
	snap := metricsSnapshot{
		RetentionRowsDeletedTotal:       ret.RowsDeletedTotal,
		RetentionPartitionsDroppedTotal: ret.PartitionsDroppedTotal,
		RetentionErrorsTotal:            ret.ErrorsTotal,
		RetentionLastRunAt:              ret.LastRunAt,
		RetentionLastDurationMs:         ret.LastDuration.Milliseconds(),
		RetentionLastError:              ret.LastError,
	}

	if src.wsHarvest != nil {
		st := src.wsHarvest.Stats()
		snap.WSHarvestPending = st.Pending
		snap.WSHarvestCapacity = wsHarvestCapacity
		snap.WSHarvestDroppedTotal = st.Dropped
		snap.WSHarvestMergedTotal = st.Merged
		snap.WSHarvestSkippedTotal = st.Skipped
		snap.WSHarvestFlushesTotal = st.Flushes
		snap.WSHarvestOldestPendingAgeMs = st.OldestPendingAge.Milliseconds()
	}

	if src.syncSvc != nil {
		st := src.syncSvc.Stats()
		snap.SyncRunsTotal = st.Runs
		snap.SyncLastRunAt = st.LastRunAt
		snap.SyncLastDurationMs = st.LastDuration.Milliseconds()
		snap.SyncWalletsDoneTotal = st.WalletsDone
		snap.SyncWalletsFailedTotal = st.WalletsFailed
		snap.SyncFetchErrorsTotal = st.FetchErrors
		snap.SyncRateLimitErrorsTotal = st.RateLimitErrors
		snap.SyncUpstreamLatencyMsTotal = st.UpstreamLatencyMs
		snap.SyncConsecutiveErrors = st.ConsecutiveErrors
		snap.SyncWriteRetriesTotal = st.WriteRetries
		snap.SyncWriteRetryExhaustedTotal = st.WriteRetriesExhausted
		snap.SyncLastError = st.LastError
	}

	if src.discoverySvc != nil {
		st := src.discoverySvc.Stats()
		snap.DiscoveryRunsTotal = st.Runs
		snap.DiscoveryFetchedTotal = st.Fetched
		snap.DiscoveryInsertedTotal = st.Inserted
		snap.DiscoveryUpdatedTotal = st.Updated
		snap.DiscoverySkippedTotal = st.Skipped
		snap.DiscoveryLastDurationMs = st.LastDuration.Milliseconds()
		snap.DiscoveryConsecutiveErrors = st.ConsecutiveErrors
		snap.DiscoveryLastError = st.LastError
	}

	if src.db != nil {
		if st := src.db.Stats(); st != nil {
			snap.DBPoolTotalConns = st.TotalConns
			snap.DBPoolIdleConns = st.IdleConns
			snap.DBPoolAcquiredConns = st.AcquiredConns
			snap.DBPoolMaxConns = st.MaxConns
			snap.DBPoolConstructingConns = st.ConstructingConns
			snap.DBPoolEmptyAcquireTotal = st.EmptyAcquireCount
			snap.DBPoolAcquireTotal = st.AcquireCount
			snap.DBPoolAcquireDurationMsTotal = st.AcquireDuration.Milliseconds()
			snap.DBPoolCanceledAcquireTotal = st.CanceledAcquireCount
		}
	}

	if src.wsStream != nil {
		st := src.wsStream.Stats()
		snap.WSTradeFramesTotal = st.Frames
		snap.WSTradeEventsTotal = st.Events
		snap.WSTradeReconnectsTotal = st.Reconnects
		snap.WSTradeSubsSentTotal = st.SubsSent
		snap.WSTradeOverCapTotal = st.OverCap
		snap.WSTradeCoins = st.Coins
		snap.WSTradeSubscribed = st.Subscribed
	}

	if src.watcherMgr != nil {
		st := src.watcherMgr.Stats()
		snap.WatcherCount = st.Watchers
		snap.WatcherUpstreamSubscribesTotal = st.UpstreamSubscribes
		snap.WatcherResyncsTotal = st.Resyncs
		snap.WatcherObserverDroppedTotal = st.ObserverDropped
		snap.WatcherPositionRefreshesTotal = st.PositionRefreshes
		snap.WatcherPositionRefreshDroppedTotal = st.PositionRefreshDropped
		snap.WatcherPositionRefreshErrorsTotal = st.PositionRefreshErrors
	}

	if src.markStore != nil {
		st := src.markStore.Stats()
		snap.MarkRefreshes = st.Refreshes
		snap.MarkPersists = st.Persists
		snap.MarkSkipped = st.Skipped
		snap.MarkErrors = st.Errors
		snap.MarkRows = st.Rows
		snap.MarkDirty = st.Dirty
		snap.MarkCacheCoins = st.CacheCoins
		snap.MarkStale = st.Stale
		snap.MarkStaleCoins = st.StaleCoins
		snap.MarkLastPersistAt = st.LastPersist
		snap.MarkLastRefreshAt = st.LastRefresh
	}

	return snap
}

// logFields returns a deterministic flat key/value slice for structured logs.
// Empty error strings are omitted to keep log lines compact.
func (s metricsSnapshot) logFields() []any {
	fields := []any{
		"ws_harvest_pending", s.WSHarvestPending,
		"ws_harvest_capacity", s.WSHarvestCapacity,
		"ws_harvest_dropped_total", s.WSHarvestDroppedTotal,
		"ws_harvest_merged_total", s.WSHarvestMergedTotal,
		"ws_harvest_skipped_total", s.WSHarvestSkippedTotal,
		"ws_harvest_flushes_total", s.WSHarvestFlushesTotal,
		"ws_harvest_oldest_pending_age_ms", s.WSHarvestOldestPendingAgeMs,

		"sync_runs_total", s.SyncRunsTotal,
		"sync_last_run_at", s.SyncLastRunAt,
		"sync_last_duration_ms", s.SyncLastDurationMs,
		"sync_wallets_done_total", s.SyncWalletsDoneTotal,
		"sync_wallets_failed_total", s.SyncWalletsFailedTotal,
		"sync_fetch_errors_total", s.SyncFetchErrorsTotal,
		"sync_rate_limit_errors_total", s.SyncRateLimitErrorsTotal,
		"sync_upstream_latency_ms_total", s.SyncUpstreamLatencyMsTotal,
		"sync_consecutive_errors", s.SyncConsecutiveErrors,
		"sync_write_retries_total", s.SyncWriteRetriesTotal,
		"sync_write_retry_exhausted_total", s.SyncWriteRetryExhaustedTotal,

		"discovery_runs_total", s.DiscoveryRunsTotal,
		"discovery_fetched_total", s.DiscoveryFetchedTotal,
		"discovery_inserted_total", s.DiscoveryInsertedTotal,
		"discovery_updated_total", s.DiscoveryUpdatedTotal,
		"discovery_skipped_total", s.DiscoverySkippedTotal,
		"discovery_last_duration_ms", s.DiscoveryLastDurationMs,
		"discovery_consecutive_errors", s.DiscoveryConsecutiveErrors,

		"db_pool_total_conns", s.DBPoolTotalConns,
		"db_pool_idle_conns", s.DBPoolIdleConns,
		"db_pool_acquired_conns", s.DBPoolAcquiredConns,
		"db_pool_max_conns", s.DBPoolMaxConns,
		"db_pool_constructing_conns", s.DBPoolConstructingConns,
		"db_pool_empty_acquire_total", s.DBPoolEmptyAcquireTotal,
		"db_pool_acquire_total", s.DBPoolAcquireTotal,
		"db_pool_acquire_duration_ms_total", s.DBPoolAcquireDurationMsTotal,
		"db_pool_canceled_acquire_total", s.DBPoolCanceledAcquireTotal,

		"ws_trade_frames_total", s.WSTradeFramesTotal,
		"ws_trade_events_total", s.WSTradeEventsTotal,
		"ws_trade_reconnects_total", s.WSTradeReconnectsTotal,
		"ws_trade_subs_sent_total", s.WSTradeSubsSentTotal,
		"ws_trade_over_cap_total", s.WSTradeOverCapTotal,
		"ws_trade_coins", s.WSTradeCoins,
		"ws_trade_subscribed", s.WSTradeSubscribed,

		"watcher_count", s.WatcherCount,
		"watcher_upstream_subscribes_total", s.WatcherUpstreamSubscribesTotal,
		"watcher_resyncs_total", s.WatcherResyncsTotal,
		"watcher_observer_dropped_total", s.WatcherObserverDroppedTotal,
		"watcher_position_refreshes_total", s.WatcherPositionRefreshesTotal,
		"watcher_position_refresh_dropped_total", s.WatcherPositionRefreshDroppedTotal,
		"watcher_position_refresh_errors_total", s.WatcherPositionRefreshErrorsTotal,

		"mark_refreshes", s.MarkRefreshes,
		"mark_persists", s.MarkPersists,
		"mark_skipped", s.MarkSkipped,
		"mark_errors", s.MarkErrors,
		"mark_rows", s.MarkRows,
		"mark_dirty", s.MarkDirty,
		"mark_cache_coins", s.MarkCacheCoins,
		"mark_stale", s.MarkStale,
		"mark_stale_coins", s.MarkStaleCoins,
		"mark_last_persist_at", s.MarkLastPersistAt,
		"mark_last_refresh_at", s.MarkLastRefreshAt,

		"retention_rows_deleted_total", s.RetentionRowsDeletedTotal,
		"retention_partitions_dropped_total", s.RetentionPartitionsDroppedTotal,
		"retention_errors_total", s.RetentionErrorsTotal,
		"retention_last_run_at", s.RetentionLastRunAt,
		"retention_last_duration_ms", s.RetentionLastDurationMs,
	}
	if s.SyncLastError != "" {
		fields = append(fields, "sync_last_error", s.SyncLastError)
	}
	if s.DiscoveryLastError != "" {
		fields = append(fields, "discovery_last_error", s.DiscoveryLastError)
	}
	if s.RetentionLastError != "" {
		fields = append(fields, "retention_last_error", s.RetentionLastError)
	}
	return fields
}

// alert is one evaluated metrics alert.
type alert struct {
	Severity string
	Name     string
	Fields   []any
}

// alertState carries alert evaluation state across ticks.
type alertState struct {
	hasWSBaseline bool
	prevDropped   int64
	criticalTicks int
}

// evaluateMetricsAlerts evaluates the DB-015 alert rules. It is pure.
func evaluateMetricsAlerts(snap metricsSnapshot, st alertState, lim metricsLimits, now time.Time) ([]alert, alertState) {
	var alerts []alert

	// WS queue backpressure (warn): dropped counter increased or pending > 3000.
	droppedIncreased := st.hasWSBaseline && snap.WSHarvestDroppedTotal > st.prevDropped
	if droppedIncreased || snap.WSHarvestPending > 3000 {
		alerts = append(alerts, alert{
			Severity: "warn",
			Name:     "ws_queue_backpressure",
			Fields: []any{
				"pending", snap.WSHarvestPending,
				"capacity", snap.WSHarvestCapacity,
				"dropped_total", snap.WSHarvestDroppedTotal,
				"previous_dropped_total", st.prevDropped,
			},
		})
	}
	st.hasWSBaseline = true
	st.prevDropped = snap.WSHarvestDroppedTotal

	// WS queue backpressure critical: pending at capacity for ceil(5m/interval) ticks.
	if snap.WSHarvestPending >= wsHarvestCapacity {
		st.criticalTicks++
		required := int(math.Ceil(float64(5*time.Minute) / float64(lim.Interval)))
		if lim.Interval <= 0 {
			required = 1
		}
		if required < 1 {
			required = 1
		}
		if st.criticalTicks >= required {
			alerts = append(alerts, alert{
				Severity: "error",
				Name:     "ws_queue_backpressure_critical",
				Fields: []any{
					"pending", snap.WSHarvestPending,
					"capacity", snap.WSHarvestCapacity,
					"consecutive_ticks", st.criticalTicks,
				},
			})
		}
	} else {
		st.criticalTicks = 0
	}

	// Sync stall (warn): last run older than 2x sync interval or >3 consecutive errors.
	syncStale := !snap.SyncLastRunAt.IsZero() &&
		snap.SyncRunsTotal > 0 &&
		now.Sub(snap.SyncLastRunAt) > 2*lim.SyncInterval
	if syncStale || snap.SyncConsecutiveErrors > 3 {
		alerts = append(alerts, alert{
			Severity: "warn",
			Name:     "sync_stall",
			Fields: []any{
				"runs_total", snap.SyncRunsTotal,
				"last_run_at", snap.SyncLastRunAt,
				"consecutive_errors", snap.SyncConsecutiveErrors,
				"last_error", snap.SyncLastError,
			},
		})
	}

	// Retention failure (warn): last run errored or missed 2x retention interval.
	retentionMissed := !snap.RetentionLastRunAt.IsZero() &&
		now.Sub(snap.RetentionLastRunAt) > 2*lim.RetentionInterval
	if snap.RetentionLastError != "" || retentionMissed {
		alerts = append(alerts, alert{
			Severity: "warn",
			Name:     "retention_failure",
			Fields: []any{
				"last_run_at", snap.RetentionLastRunAt,
				"last_error", snap.RetentionLastError,
				"errors_total", snap.RetentionErrorsTotal,
				"missed_interval", retentionMissed,
			},
		})
	}

	return alerts, st
}

// runMetricsWorker logs a metrics snapshot immediately and on every ticker
// interval, evaluating alerts on each pass, until ctx ends.
func runMetricsWorker(ctx context.Context, log *logger.Logger, src metricsSources, ret *retentionRunState, lim metricsLimits) {
	if lim.Interval <= 0 {
		lim.Interval = time.Minute
	}
	var st alertState
	run := func() {
		var retSnap retentionSnapshot
		if ret != nil {
			retSnap = ret.snapshot()
		}
		now := time.Now().UTC()
		snap := collectMetricsSnapshot(src, retSnap, now)
		log.Info("metrics_snapshot", snap.logFields()...)

		alerts, next := evaluateMetricsAlerts(snap, st, lim, now)
		st = next
		for _, a := range alerts {
			fields := append([]any{"alert", a.Name, "severity", a.Severity}, a.Fields...)
			if a.Severity == "error" {
				log.Error("metrics_alert", fields...)
			} else {
				log.Warn("metrics_alert", fields...)
			}
		}
	}
	run()
	ticker := time.NewTicker(lim.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
