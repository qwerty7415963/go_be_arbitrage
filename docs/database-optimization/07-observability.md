# 07 — Observability and Monitoring

**Date:** 2026-12-27  
**Task:** DB-015 (Observability)  
**Scope:** Production PostgreSQL `arbitrage-postgres-v3-mdupe6` (PG 16.16) + `go_be_arbitrage` ingestion. No code, migration, or production state is changed by this document.  
**Companions:** `01-current-system-audit.md`, `02-database-configuration.md`, `scripts/pg_write_opt_sampler.sql`, `plans/pg-write-optimization/contract.md`.  
**Audience:** Engineering / DBA / SRE.

---

## 1. Current observability state

### 1.1 PostgreSQL

| Capability | State | Evidence |
|---|---|---|
| `pg_stat_statements` | **Available 1.10, not installed** | `pg_available_extensions`; `shared_preload_libraries` unset (`02` §1) |
| `track_io_timing` | **off** | `pg_settings` (`02` §1); `pg_stat_io` read/write time columns are 0 |
| `track_wal_io_timing` | **off** | `pg_settings` (`02` §1) |
| `log_checkpoints` | **on** | `pg_settings` (`02` §1) — checkpoint start/end + WAL volume logged |
| `log_min_duration_statement` | not set (default disabled) | no slow-query log today; contract proposes temporary 500 ms only for profiling |
| Replication slots | 0 | audit §5.2 |
| Stats lifetime | Cumulative since postmaster start 2026-12-27 11:29:13 UTC; `pg_stat_database.stats_reset` is NULL (never reset) | audit §2.3, §5.2 |

Consequence: per-query attribution is currently impossible; IO timing is invisible; only aggregate table/index and WAL/checkpoint counters exist. All `pg_stat_*` deltas are rates over the short postmaster window (~3.4 h at audit time), not steady-state proof.

### 1.2 Application

- **No metrics endpoint / exporter exists.** Only `/health` and `/ready` (health package) are exposed; no `/metrics`, no Prometheus/OpenTelemetry sink.
- **In-process stats (not exported, not persisted):**
  - `WSHarvestService.Stats()` → `Pending`, `Dropped`, `Merged`, `Skipped`, `Flushes` (queue cap 4096, drop+count).
  - `SyncService.Stats()` → `Runs`, `LastRunAt`, `LastDuration`, `WalletsDone`, `WalletsFailed`, `FetchErrors`, `RateLimitErrors`, `UpstreamLatencyMs`, `ConsecutiveErrors`, `LastError`.
  - `DiscoveryService.Stats()` → `Runs`, `LastRunAt`, `LastDuration`, `Fetched`, `Inserted`, `Updated`, `Skipped`, `ConsecutiveErrors`, `LastError`.
  - `Database.Stats()` → pgxpool `TotalConns/IdleConns/AcquiredConns/MaxConns/...`.
  - `UserStream`, `TradeStream`, `WatcherManager` stats.
- **Retention worker** (`runRetentionWorker`, `internal/app/app.go:676`) runs `RetentionService.RunFullCleanup` on start and every interval; per-table deleted-row counts and partition drops (`trader_fill_buffer`, `trader_trades`, `trader_wallet_event`) are folded into `RetentionResult` (`PartitionsDropped`) and written to the application log. Counts are not persisted or exported.

### 1.3 Retention / sync cadence (relevant for metric interpretation)

- `traderSyncWorkers = 4` (`internal/app/app.go:579`).
- `WSHarvest` queue cap 4096 with explicit drop+count (`internal/trader/wsharvest.go`).
- Retention defaults: wallet events 30 d, fill buffer 14 d, trades 30 d, equity intraday 14 d (see `storage.DefaultRetentionConfig()`).

---

## 2. Application metrics (required)

> **Implementation status:** §2 app metrics are implemented via the periodic structured log worker (`internal/app/metrics_snapshot.go`, `ARBITRAGE_METRICS_INTERVAL` default 60s, `ARBITRAGE_METRICS_ENABLED` default true) with alert evaluation; partition-drop counts are now included in `RetentionResult`. HTTP `/metrics` exposition and the derived/histogram metrics of §2.4 remain deferred.

All metrics below should be exposed as counters/gauges/histograms (names indicative) and sampled at the same cadence as the DB sampler (≥ 60 s; ideally continuous). Source of truth is the in-process services listed in §1.2, extended where noted.

### 2.1 Ingestion throughput and volume

| Metric | Type | Source / how to obtain | Notes |
|---|---|---|---|
| `events_received_total` | counter | WS harvest + sync fill ingestion | raw events seen before dedup |
| `events_persisted_total` | counter | `UpsertWalletEventsBatch` inserted rows | DB-confirmed inserts |
| `events_per_second` | gauge (derived) | delta over 60 s | peak and sustained |
| `daily_event_volume` | gauge | `pg_stat_user_tables.n_tup_ins` delta per day on `trader_wallet_event_*` | partition-aware |
| `peak_throughput_eps` | gauge | max 1-min `events_per_second` | capacity planning |
| `batch_size_rows` | histogram | per `UpsertWalletEventsBatch` / `UpsertBufferFills` call | target chunk 500 |
| `batch_duration_ms` | histogram | per batch call (wall time) | p50/p95/p99 |
| `batch_calls_total` | counter | per chunk | detect over-chunking |
| `duplicate_events_total` | counter | `ON CONFLICT DO NOTHING` skipped rows | idempotency signal |
| `missing_events_total` | counter | reconciliation / expected-vs-persisted | integrity gate (target 0) |

### 2.2 Queue and backpressure

| Metric | Type | Source | Alert relevance |
|---|---|---|---|
| `ws_harvest_queue_depth` | gauge | `WSHarvestStats.Pending` | cap 4096 |
| `ws_harvest_queue_capacity` | gauge | 4096 (constant) | for ratio |
| `ws_harvest_dropped_total` | counter | `WSHarvestStats.Dropped` | any non-zero is a backpressure event |
| `ws_harvest_merged_total` | counter | `WSHarvestStats.Merged` | |
| `ws_harvest_skipped_total` | counter | `WSHarvestStats.Skipped` | malformed/normalization skips |
| `ws_harvest_flushes_total` | counter | `WSHarvestStats.Flushes` | |
| `oldest_pending_event_age_seconds` | gauge | oldest queued/unsynced event | requires new instrumentation (DB-015) |
| `retry_count_total` | counter | deadlock retries in fills/events/mark paths | currently logged only |
| `failed_batches_total` | counter | batch calls returning error | |
| `sync_queue_backlog` | gauge | pending wallets / passes | from `SyncService` |

### 2.3 Sync and discovery

| Metric | Type | Source |
|---|---|---|
| `sync_runs_total` | counter | `SyncStats.Runs` |
| `sync_last_run_at` | gauge (timestamp) | `SyncStats.LastRunAt` |
| `sync_last_duration_ms` | gauge | `SyncStats.LastDuration` |
| `sync_wallets_done_total` | counter | `SyncStats.WalletsDone` |
| `sync_wallets_failed_total` | counter | `SyncStats.WalletsFailed` |
| `sync_fetch_errors_total` | counter | `SyncStats.FetchErrors` |
| `sync_rate_limit_errors_total` | counter | `SyncStats.RateLimitErrors` |
| `sync_upstream_latency_ms_total` | counter | `SyncStats.UpstreamLatencyMs` |
| `sync_consecutive_errors` | gauge | `SyncStats.ConsecutiveErrors` |
| `sync_last_error` | info (label) | `SyncStats.LastError` |
| `discovery_runs_total`, `discovery_fetched/inserted/updated/skipped_total`, `discovery_consecutive_errors`, `discovery_last_error` | mixed | `DiscoveryStats` |

### 2.4 End-to-end latency

| Metric | Type | Notes |
|---|---|---|
| `ingest_to_persist_latency_ms` | histogram | event receive → DB commit, p50/p95/p99 |
| `sync_pass_duration_ms` | histogram | per wallet pass |
| `query_latency_ms` (hot reads) | histogram | `ListSyncBatch`, `LoadBufferFills`, wallet-event aggregates, activity/alerts |

### 2.5 Retention

| Metric | Type | Source |
|---|---|---|
| `retention_deleted_rows_total{table=...}` | counter | `RetentionResult` fields |
| `retention_partitions_dropped_total{table=...}` | counter | `DropTraderPartitionsOlderThan` result |
| `retention_run_duration_ms` | histogram | worker run |
| `retention_errors_total` | counter | `RunFullCleanup` joined errors |

---

## 3. PostgreSQL metrics (required)

Sources: `pg_stat_wal`, `pg_stat_bgwriter`, `pg_stat_io`, `pg_stat_database`, `pg_stat_user_tables`, `pg_stat_user_indexes`, `pg_stat_activity`. All are cumulative since stats reset; use 60 s deltas (sampler §10) for rates.

### 3.1 WAL and checkpoint (`pg_stat_wal`, `pg_stat_bgwriter`)

| Metric | Source view/column | Baseline (current, 3.4 h window) |
|---|---|---|
| `wal_bytes_total` / `wal_bytes_per_second` | `pg_stat_wal.wal_bytes` | ~3.08 GB / ~0.9 GB/h |
| `wal_records_per_second` | `pg_stat_wal.wal_records` | ~12.7 M / 3.4 h |
| `wal_fpi_total` / `wal_fpi_per_second` | `pg_stat_wal.wal_fpi` | 211,316 / ~17.2/s |
| `wal_sync_per_second` | `pg_stat_wal.wal_sync` | ~130,388 / 3.4 h |
| `wal_buffers_full_total` | `pg_stat_wal.wal_buffers_full` | 217 |
| `checkpoints_timed_total`, `checkpoints_req_total` | `pg_stat_bgwriter` | 40 timed + 1 req in 3.4 h |
| `checkpoint_write_time_ms` | `pg_stat_bgwriter.checkpoint_write_time` | 8,357,108 ms |
| `checkpoint_sync_time_ms` | `pg_stat_bgwriter.checkpoint_sync_time` | 20,647 ms |
| `buffers_checkpoint` | `pg_stat_bgwriter` | 244,601 |
| `buffers_clean` | `pg_stat_bgwriter` | 97,838 |
| `buffers_backend` | `pg_stat_bgwriter` | 169,446 (~13.8/s) |
| `buffers_backend_fsync` | `pg_stat_bgwriter` | 0 |
| `maxwritten_clean` | `pg_stat_bgwriter` | 77 |
| `buffers_alloc` | `pg_stat_bgwriter` | 207,873 |

### 3.2 IO (`pg_stat_io`)

| Metric | Source | Baseline |
|---|---|---|
| reads/writes/fsyncs per `backend_type,object,context` | `pg_stat_io` | checkpointer 244,928 writes / 9,870 fsyncs; bgwriter 98,305 writes; autovacuum 332,236 reads / 22,450 writes / 5,847 evictions; client backend 60,088 reads / 678 writes / 185,205 evictions |
| `read_time_ms`, `write_time_ms`, `fsync_time_ms` | `pg_stat_io` (only once `track_io_timing=on`) | currently 0 (disabled) |
| evictions vs reuses per backend | `pg_stat_io` | client backend 185,205 evictions vs 145 reuses (small `shared_buffers`) |

### 3.3 Database-level (`pg_stat_database`)

| Metric | Source | Baseline |
|---|---|---|
| `numbackends` (active connections) | `pg_stat_database` | 3 active + 23 idle (audit §5.4) |
| `xact_commit`, `xact_rollback` | `pg_stat_database` | — |
| `blks_hit`, `blks_read`, hit ratio | `pg_stat_database` | 99.35% (59,454,045 hit / 391,878 read) |
| `tup_inserted/updated/deleted` | `pg_stat_database` | — |
| `temp_files`, `temp_bytes` | `pg_stat_database` | 0 |
| `deadlocks` | `pg_stat_database` | 6 in 3.4 h |
| `conflicts` | `pg_stat_database` | — |

### 3.4 Tables and indexes (`pg_stat_user_tables`, `pg_stat_user_indexes`)

| Metric | Source | Baseline |
|---|---|---|
| `n_tup_ins/upd/del/hot_upd` per table | `pg_stat_user_tables` | wallet_event 202612: 503,857 inserts; fill_buffer w52: 277,295 inserts |
| `n_live_tup`, `n_dead_tup` | `pg_stat_user_tables` | max dead 3,379 (`trader_registry`) |
| `HOT update ratio` | `n_tup_hot_upd / n_tup_upd` | `trader_registry` 0.0%, `trader_sync_state` 0.0%, `mark_snapshot` 88.6%, `trader_leaderboard_ref` 98.3% |
| `seq_scan`, `idx_scan` | `pg_stat_user_tables/indexes` | legacy dedup index scans 0 (125 MB); md5 index 503,858 scans |
| `autovacuum_count`, `autoanalyze_count` | `pg_stat_user_tables` | — |
| table/index sizes (bytes) | `pg_relation_size`, `pg_indexes_size`, `pg_total_relation_size` | wallet_event 202612: heap 132 MB + idx 320 MB = 452 MB total; dedup legacy 125 MB; md5 45 MB |
| invalid indexes | `pg_index.indisvalid` | 0 |

### 3.5 Activity and locks (`pg_stat_activity`)

| Metric | Source | Baseline |
|---|---|---|
| sessions by `state` | `pg_stat_activity` | 3 active / 23 idle |
| `idle in transaction` count | `pg_stat_activity` | 0 |
| lock waiters | `pg_stat_activity` (wait_event_type='Lock') | 0 |
| WAL sync waiters | `pg_stat_activity` (wait_event='WALSync') | — |
| max state duration | `pg_stat_activity` | — |
| long transactions > 1 min | `pg_stat_activity` | 0 |

### 3.6 Autovacuum

| Metric | Source | Baseline |
|---|---|---|
| autovacuum worker IO (reads/writes/evictions/reuses) | `pg_stat_io` (backend_type='autovacuum worker') | 332,236 reads / 22,450 writes / 5,847 evictions / 326,207 reuses |
| dead tuples per hot table | `pg_stat_user_tables.n_dead_tup` | max 3,379 |
| `autovacuum_count` deltas | `pg_stat_user_tables` | — |

---

## 4. Infrastructure metrics (required)

Host: Ubuntu 24.04, 3 vCPU, 7.8 GiB RAM, no swap, `/dev/sda1` ext4 387 GB (20 GB used / 368 GB avail). Container memory limits are 0 (unlimited) — OOM risk is managed by sizing, not cgroups (audit §3.3).

| Metric | Unit | Source | Baseline / target |
|---|---|---|---|
| CPU utilization (system + per-process postgres/backend) | % | OS / container stats | 3 vCPU budget |
| RAM used / available / cached | bytes/% | `/proc/meminfo` | ~4 GiB available at audit time |
| Swap usage | bytes | `/proc/meminfo` | 0 (none configured) — alert if any swap appears |
| Disk utilization (busy %) | % | `iostat`/node exporter | |
| IOPS (read/write) | ops/s | `iostat` | |
| Disk throughput | MB/s | `iostat` | |
| Disk latency (await) | ms | `iostat` | |
| Storage used / available | bytes/% | `df` | 20 GB used / 368 GB avail; alert at 80% |
| Docker service health / restart count | count | `docker service ls/ps` | backend had 3 panic restarts 2026-12-27 12:10–12:11 UTC (SIWE domain) |
| Container memory (postgres, backend) | bytes | `docker stats` | no cgroup limit; watch host OOM |

---

## 5. Dashboards and alert thresholds

Dashboards are proposed layouts; implementation is part of DB-015. Thresholds are based on verified baseline (audit §5, §6) and contract targets (contract §6), and should be tuned after 24–72 h of tuned operation.

### 5.1 Dashboard layout (proposed)

1. **Ingestion overview** — events received/persisted per s, daily volume, peak, batch size/duration histograms, duplicate/missing counters, E2E latency p50/p95/p99.
2. **Queue & backpressure** — WS harvest queue depth vs cap, dropped total, oldest pending age, retry/failed batches, sync backlog.
3. **PostgreSQL WAL & checkpoints** — WAL bytes/s, FPI/s, wal_sync/s, checkpoint count & write/sync time, buffers_backend, buffers_alloc.
4. **Cache & IO** — hit ratio, backend evictions vs reuses, read/write/fsync by backend_type, IO latency (after `track_io_timing`).
5. **Tables & indexes** — top relations by size, dead tuples, HOT ratio, index scans/sizes, autovacuum counts.
6. **Connections & activity** — sessions by state, idle-in-tx, lock waiters, long transactions, pool stats.
7. **Retention** — deleted rows/partitions dropped per run, run duration, errors.
8. **Infrastructure** — CPU, RAM, swap, disk util/IOPS/throughput/latency, storage.

### 5.2 Alert thresholds (actionable)

| Alert | Condition | Severity | Basis |
|---|---|---|---|
| Checkpoint storm | timed checkpoints > 8/h (avg < 7.5 min) OR any req checkpoint | warn | baseline 40/3.4h ≈ 11.8/h; target ≤ 6/h (1/10 min) |
| Checkpoint storm critical | timed checkpoints > 16/h | critical | |
| Low cache hit ratio | hit ratio < 99% for 15 min | warn | baseline 99.35%; target keep ≥ 99% |
| Low cache hit ratio critical | hit ratio < 95% for 15 min | critical | |
| High backend writes | `buffers_backend` > 20/s sustained 15 min | warn | baseline ~13.8/s; target ≥ 80% reduction after Phase 1 |
| WAL throughput high | WAL > 1.2 GB/h sustained 30 min | warn | baseline ~0.9 GB/h; escalate `max_wal_size` at > 2 GB/h |
| WAL throughput critical | WAL > 2.0 GB/h sustained 30 min | critical | triggers DB-013 (4 → 8 GB) |
| FPI rate high | FPI > 30/s sustained 15 min | warn | baseline ~17.2/s; target ≥ 50% reduction after Phase 1 |
| Deadlocks | deadlocks > 5/h or increasing trend | warn | baseline 6 in 3.4 h |
| Dead tuples | any hot table > 10,000 dead OR HOT ratio < 20% on a table with > 100k updates/day | warn | baseline max 3,379 dead; `trader_registry`/`trader_sync_state` HOT 0% |
| Autovacuum lag | autovacuum_count not increasing while dead tuples grow | warn | |
| Connections high | used connections > 80 OR idle-in-transaction > 0 for > 60 s | warn | max_connections 100; pool target 20/5 |
| Lock contention | lock waiters > 0 for > 30 s | warn | baseline 0 |
| Long transactions | any transaction > 60 s | warn | baseline 0 |
| Temp files | temp_files > 0 | warn | baseline 0 (work_mem sizing) |
| Queue backpressure | `ws_harvest_dropped_total` increases OR queue depth > 3,000 | warn | cap 4096 |
| Queue backpressure critical | queue depth = 4096 sustained 5 min | critical | |
| Sync stall | `SyncService.LastRunAt` older than 2× configured sync interval OR `ConsecutiveErrors` > 3 | warn | |
| Retention failure | `RunFullCleanup` returns any error OR retention run missed its interval | warn | |
| Storage | disk usage > 80% | warn | 368 GB avail today |
| Host memory | available RAM < 1 GiB or any swap used | warn | no swap configured |
| Backend restarts | container restart count increases | warn | 3 panic restarts observed 2026-12-27 |

---

## 6. Required instrumentation changes (DB-015)

### 6.1 PostgreSQL (config-side, restart required for some)

- Enable `pg_stat_statements`: set `shared_preload_libraries='pg_stat_statements'`, restart, then `CREATE EXTENSION IF NOT EXISTS pg_stat_statements;` in DB `arbitrage` (DB-002).
- `track_io_timing = on` (reload) — populates `read_time/write_time/fsync_time` in `pg_stat_io`.
- `track_wal_io_timing = on` (reload) — populates WAL IO timing.
- Keep `log_checkpoints = on`; optionally `log_lock_waits = on` and temporary `log_min_duration_statement = 500 ms` for profiling (reset at Phase 4 per contract D2).
- Set `pg_stat_statements.track = all` initially, then top-N, to capture write-path statements.

### 6.2 Application-side (code changes, separate task)

- Add a metrics sink (minimal: periodic structured log + optional HTTP `/metrics` if a library is later approved; no new dependency required for log-based metrics). Export counters/gauges in §2 and §3-derived app metrics.
- Thread `Stats()` snapshots into the metrics sink: `WSHarvest`, `SyncService`, `DiscoveryService`, `Database` pool, `UserStream`/`TradeStream`/`WatcherManager`.
- Add missing instruments: `oldest_pending_event_age_seconds`, `retry_count_total`, `failed_batches_total`, `missing_events_total`, `ingest_to_persist_latency_ms`, `sync_pass_duration_ms`, `query_latency_ms`, retention metrics.
- Persist or at least log per-run retention counts including partition drops (currently only row counts are logged).

### 6.3 Sampling queries (read-only)

Use `scripts/pg_write_opt_sampler.sql` as the canonical sampler:

```bash
docker exec -i "$CID" psql -U arbitrage -d arbitrage \
  -v ON_ERROR_STOP=1 -f - < scripts/pg_write_opt_sampler.sql
```

It captures (cumulative + 60 s delta): `pg_stat_wal`, `pg_stat_bgwriter`, `pg_stat_database`, `pg_stat_io`, table/index sizes, `pg_stat_user_tables`, `pg_stat_user_indexes`, `pg_stat_activity`, `mark_snapshot`/`trader_registry` counts, and a 60 s rate window. It does **not** modify production tables or reset statistics. Window length is controlled by `\set sample_seconds` (default 60).

Supplementary ad-hoc queries (read-only):

```sql
-- Top statements after pg_stat_statements is enabled
SELECT queryid, calls, total_exec_time, mean_exec_time, rows,
       shared_blks_hit, shared_blks_read, wal_bytes
FROM pg_stat_statements
ORDER BY total_exec_time DESC LIMIT 20;

-- Dead tuples / HOT ratio
SELECT relname, n_live_tup, n_dead_tup,
       n_tup_hot_upd, n_tup_upd,
       CASE WHEN n_tup_upd > 0
            THEN round(100.0 * n_tup_hot_upd / n_tup_upd, 2) END AS hot_pct
FROM pg_stat_user_tables
WHERE relname LIKE 'trader_%' OR relname = 'mark_snapshot'
ORDER BY n_dead_tup DESC;

-- Partition sizes
SELECT c.relname, pg_size_pretty(pg_total_relation_size(c.oid)) AS total
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r','p')
  AND (c.relname LIKE 'trader_wallet_event%' OR c.relname LIKE 'trader_fill_buffer%')
ORDER BY pg_total_relation_size(c.oid) DESC;
```

---

## 7. Proposed changes (DB-015)

### 7.1 Enable missing PostgreSQL instrumentation

- **Current problem:** `pg_stat_statements` not installed; `track_io_timing`/`track_wal_io_timing` off; no per-query or IO timing data.
- **Evidence:** audit §5.8, §6.2; `02` §1, §8.2.
- **Root cause:** not enabled on the v3 instance.
- **Proposed solution:** DB-002 + `ALTER SYSTEM SET track_io_timing=on, track_wal_io_timing=on;` + `pg_reload_conf()`; combine restart with DB-001.
- **Affected objects:** PostgreSQL instance; `postgresql.auto.conf`.
- **Expected impact:** per-query attribution and IO latency available for DB-011/DB-015 and regression detection.
- **Complexity:** Low.
- **Risks/trade-offs:** small overhead from timing; restart needed for `shared_preload_libraries`.
- **Dependencies:** DB-001 (combined restart).
- **Testing strategy:** verify extension present, view populated after workload, timing columns non-zero.
- **Acceptance criteria:** `pg_stat_statements` installed in `arbitrage`; timing columns populated; sampler updated.
- **Rollback:** remove from `shared_preload_libraries`, restart, `DROP EXTENSION`; `ALTER SYSTEM RESET track_io_timing/track_wal_io_timing`.
- **Priority:** P0.

### 7.2 Export application metrics

- **Current problem:** in-process stats (`WSHarvest`, `SyncService`, `DiscoveryService`, pool) are not exported or persisted; no ingestion throughput/dedup/latency metrics.
- **Evidence:** §1.2; audit §4.3 (no backpressure metrics beyond WSHarvest).
- **Root cause:** no metrics sink/instrumentation.
- **Proposed solution:** implement DB-015 instrumentation (§6.2) with periodic structured logging at minimum and a documented scrape contract; add missing counters/gauges/histograms.
- **Affected files:** `internal/trader/*`, `internal/storage/*`, `internal/database/*`, `internal/app/app.go`.
- **Expected impact:** visibility into ingestion throughput, dedup, queue pressure, sync health, retention.
- **Complexity:** Medium.
- **Risks/trade-offs:** log volume; cardinality control on labels.
- **Dependencies:** none for logging; code change required (separate from this doc).
- **Testing strategy:** unit tests for counter increments; integration smoke; verify metrics appear in logs.
- **Acceptance criteria:** all §2 metrics emitted at ≥ 60 s cadence; no metric missing in a 24 h run.
- **Rollback:** disable metric emission via config flag.
- **Priority:** P1.

### 7.3 Adopt sampler as the benchmark/observability baseline tool

- **Current problem:** Measurement is ad-hoc; no standard capture tool or storage convention for baseline evidence.
- **Evidence:** contract D1; `scripts/pg_write_opt_sampler.sql`; §6.3.
- **Root cause:** No standardized sampling procedure or evidence path was defined for phase gates.
- **Proposed solution:** Standardize sampler runs (60 s default, ≥1 h for phase gates, ≥24 h for index decisions) and store raw output under `plans/pg-write-optimization/evidence/`.
- **Affected files/objects:** `scripts/pg_write_opt_sampler.sql`; evidence directory; phase checkpoint docs.
- **Expected impact:** Reproducible baseline evidence and regression detection across phases.
- **Complexity:** Low.
- **Risks/trade-offs:** Sampler overhead; production load variability; must not reset stats mid-window.
- **Dependencies:** DB-001/DB-002 (for full attribution).
- **Testing strategy:** Verify extension present and view populated; compare two windows for stability; confirm sampler does not modify production tables.
- **Acceptance criteria:** Every phase checkpoint references a sampler output path; sampler runs complete without errors.
- **Rollback:** Stop running the sampler; no data impact.
- **Priority:** P0.

---

## 8. Open items

- Approve DB-001/DB-002 restart window to enable `pg_stat_statements` and IO timing (combined).
- Decide metrics sink (structured logs vs HTTP `/metrics`) and any dependency approval — DB-015.
- Confirm retention worker interval and sync interval values for alert thresholds (currently not documented in audit) — needed to finalize §5.2 sync-stall threshold.
- After 24–72 h of tuned operation, recalibrate thresholds in §5.2 against measured baseline.
- No destructive or infra changes were made while authoring this document.
