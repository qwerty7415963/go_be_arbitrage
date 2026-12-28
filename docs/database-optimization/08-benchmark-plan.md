# 08 — Benchmark Plan

**Date:** 2026-12-27  
**Task:** DB-009 (Baseline capture)  
**Scope:** Measurement protocol for PostgreSQL write-path optimization (no destructive production tests).  
**Companions:** `01-current-system-audit.md`, `02-database-configuration.md`, `07-observability.md`, `scripts/pg_write_opt_sampler.sql`, `plans/pg-write-optimization/contract.md`.  
**Audience:** Engineering / DBA / QA.

---

## 1. Principles

1. **Identical datasets and hardware** for every comparison. Same instance class (3 vCPU / 7.8 GiB / ext4 SSD), same PostgreSQL major version (16), same schema/partition layout, same input data. No mixing of the historical large instance and the current fresh v3 instance (audit §6.1).
2. **Realistic production-sized tables and indexes.** Benchmarks run against tables that reproduce production shape (partitions, indexes, FKs), ideally via `perf/seed` or a restored snapshot, not empty tables.
3. **Replay realistic distributions**, including duplicates (conflict rate ~3.25× re-attempts observed historically, contract §1.1), out-of-order/late fills, and the real mix of wallets/coins.
4. **Exercise normal, peak, and sustained load** (not just a 10 s burst). Include concurrent readers (activity/alerts queries) alongside writers.
5. **At least 3 repetitions** per scenario; report median and spread, not single runs.
6. **Delta measurements, not absolutes where workload varies.** Normalize per event (SQL executions/event, WAL bytes/event, FPI/event) per contract D1.
7. **No destructive tests on production.** Staging/clone only (§6).
8. **Do not reset production stats.** `pg_stat_*` are cumulative since postmaster start; the fresh v3 instance has `stats_reset = NULL` (never reset). Never call `pg_stat_reset*()` on production; if a reset is ever needed, document it and treat it as a new baseline epoch.
9. **Measure first, then change** (contract D1). Capture baseline before every phase; compare normalized rates.

---

## 2. Baseline T0 — current implementation

### 2.1 What T0 is

T0 is the **current, unoptimized (or partially optimized) implementation** as deployed on the v3 instance: image defaults (empty `postgresql.auto.conf`), Phase 2/3 code present in the working tree but uncommitted/deploy provenance unverified (audit §4.2, DB-008), `pg_stat_statements` not installed. It is the reference against which T1–T9 deltas are computed.

### 2.2 Capture method

1. **PostgreSQL counters (read-only sampler):** run `scripts/pg_write_opt_sampler.sql` for ≥ 60 s (default window) and for phase gates ≥ 1 h (contract §3.1). Store raw output at `plans/pg-write-optimization/evidence/T0_<date>_<host>.txt`.
2. **App metrics (DB-015):** capture `WSHarvestStats`, `SyncService.Stats()`, `DiscoveryService.Stats()`, `Database.Stats()`, retention counts at the same wall-clock window; log or export them.
3. **Per-query (only after DB-002):** once `pg_stat_statements` is enabled, capture top statements by total time before/after.
4. **Infrastructure:** capture CPU/RAM/disk/IOPS during the same window (`iostat`, `vmstat`, `df`).
5. **Schema/size snapshot:** table/index sizes via sampler §6–§7; partition counts (fill_buffer 54 weekly/monthly, wallet_event 13 monthly — audit §5.7).

### 2.3 Handling of cumulative stats

- Counters are **since postmaster start** (audit §2.3). For a rate, take two samples and divide by elapsed seconds (sampler does this for the 60 s window).
- `pg_stat_database.stats_reset` is NULL on this instance → no prior reset; baseline epoch = postmaster start 2026-12-27 11:29:13 UTC.
- After any restart (DB-001/DB-002), counters reset to zero → record the new postmaster start time as a new baseline epoch and do not compare across the restart without normalizing by epoch.
- Never reset stats manually on production.

### 2.4 Minimum T0 capture duration

- ≥ 1 h for phase gates; ≥ 24 h before Phase 3 index decisions (contract §3.1).
- At least 3 repetitions of the 60 s sampler per scenario.

### 2.5 T0 verified values (to reuse, not re-measure blindly)

From audit §5.2–§5.6 (3.4 h window, small fresh instance): WAL 3.08 GB (~0.9 GB/h), 211,316 FPI, 40 timed + 1 req checkpoints, checkpoint_write_time 8,357,108 ms, checkpoint_sync_time 20,647 ms, buffers_backend 169,446, buffers_alloc 207,873, hit ratio 99.35%, deadlocks 6, max dead tuples 3,379, top table wallet_event 202612 = 452 MB (heap 132 MB + idx 320 MB). Historical contract §6 numbers (527 GB WAL, 78.5 M FPI, 36 GB wallet_event) describe the **old** instance and must not be used for current sizing (audit §6.1).

---

## 3. Scenarios T1–T9

Each scenario changes one variable (or a defined bundle) and measures the same metric set (§4). Include goal, changed variables, and expected measured deltas. Targets are from contract §6; report actual deltas, do not hard-code assumptions.

### T1 — PostgreSQL configuration only (DB-001/DB-002)

- **Goal:** quantify the effect of tuning alone (no code/schema change).
- **Changed vars:** `shared_buffers` 128 MB → 1 GB; `effective_cache_size` 4 → 5 GB; `max_wal_size` 1 → 4 GB; `checkpoint_timeout` 300 → 900 s; `wal_compression` off → lz4; `track_io_timing`/`track_wal_io_timing` on; `pg_stat_statements` enabled; pool/autovacuum per `02`.
- **Expected deltas:** checkpoints 40/3.4h → ≤ ~4–6/3.4h (target ≤ 1/10 min); `buffers_backend` ≥ 80% reduction; WAL bytes/day ≥ 30–40% reduction; FPI/day ≥ 50% reduction; hit ratio stays ≥ 99% (may improve).

### T2 — Batch fills (Phase 2, `fills.go`)

- **Goal:** measure batching of `UpsertBufferFills` (UNNEST, chunk 500).
- **Changed vars:** per-row inserts → chunked multi-row inserts; ensure partitions once per call.
- **Expected deltas:** fewer round trips and commits for the same fill volume; no regression in inserted-row correctness; chunk boundary handled.

### T3 — Batch wallet events (Phase 2)

- **Goal:** measure `UpsertWalletEventsBatch` + projector batching.
- **Changed vars:** per-event inserts → chunked multi-row; in-batch dedup map (if added, DB-005).
- **Expected deltas:** commits/s reduction; SQL exec/event reduction; duplicate handling via `ON CONFLICT DO NOTHING` unchanged.

### T4 — Unnecessary writes (DB-007)

- **Goal:** remove redundant writes in hot paths (`repository.go`, `fills.go`, `wallet_event_projector.go`, `overview_bucket_readmodel_repo.go`, `mark.go`).
- **Changed vars:** eliminated duplicate `trader_sync_state` writes, duplicate `recalcAll`, per-wallet `PurgeBuffer` on hot path, etc.
- **Expected deltas:** `tup_updated` reduction on `trader_sync_state`; fewer commits; no change in resulting state (parity required).

### T5 — MarkStore persist (DB-006)

- **Goal:** batch `mark_snapshot` persist (one UNNEST upsert every 30 s instead of per-coin autocommit every 5 s).
- **Changed vars:** 272 commits/s → ~0.03/s; `at` refreshed for all persisted rows.
- **Expected deltas:** `mark_snapshot` commits/s ≥ 99% reduction; row versions ≥ 5× reduction; staleness ≤ ~30 s (< 60 s threshold).

### T6 — Connection pool (DB-004)

- **Goal:** pool 25/25 → 20 max / 5 min with idle/timeout settings.
- **Changed vars:** `MaxConns`, `MinConns`, `ConnMaxIdleTime`, statement (30 s), idle-in-tx (60 s), lock (10 s) timeouts.
- **Expected deltas:** idle connections reduced (baseline 23 idle); no regression in integration/e2e; stuck queries fail faster.

### T7 — Indexes (DB-003, DB-010, DB-020)

- **Goal:** validate dedup hash index and candidate drops.
- **Changed vars:** expression unique `(md5(dedup_key), occurred_at)` replacing `(dedup_key, occurred_at)`; drop proven-unused indexes.
- **Expected deltas:** dedup index 125 MB → ≤ 3.5 GB on large instance (historical 9.8 GB → ≤ 3.5 GB); index total materially smaller; no query regression (p95 ≤ +10%); `EXPLAIN (ANALYZE, BUFFERS)` evidence required before any drop (D9).

### T8 — Autovacuum (DB-012)

- **Goal:** improve HOT update ratios on `trader_registry` and `trader_sync_state` (currently 0.0%).
- **Changed vars:** fillfactor / autovacuum tuning (scale factor 0.05, cost limit 1500, naptime 30 s, work_mem) per contract D2.
- **Expected deltas:** HOT ratio improvement; dead tuples stay < 10 k; no autovacuum saturation (worker IO monitored).

### T9 — Combined (Phase 2 + Phase 3 + tuning)

- **Goal:** end-to-end validation of the full change set.
- **Changed vars:** all of T1–T8.
- **Expected deltas (contract §6):** commits/s ≤ 50 (expected < 30), ≥ 80% reduction vs Phase 1 baseline; fsync/s ≥ 80% reduction; WAL bytes/day ≥ 30–40% after Phase 1 plus further; FPI/day ≥ 50% after Phase 1; `buffers_backend` ≥ 80% reduction; hit ratio materially improved (goal > 80%, report actual); `mark_snapshot` commits 272/s → ~0.03/s; dead-tuple/vacuum churn ≥ 90% reduction after Phase 3; event integrity 0 lost/duplicate; query/sync p95 no regression > 10%; no sync throughput reduction.

---

## 4. Benchmark matrix for ingestion

### 4.1 Matrix

| Batch size (rows) | Flush interval (ms) | Concurrency (writers) |
|---|---|---|
| 100 | 50 | 1 |
| 500 | 100 | 2 |
| 1000 | 200 | 4 |
| 5000 | 500 | |

Run the full Cartesian product (4 × 4 × 3 = 48 cells) where feasible; at minimum cover the diagonal (100/50, 500/100, 1000/200, 5000/500) at concurrency 1 and 4. Production default target is batch 500 / flush 100 ms / concurrency per current `traderSyncWorkers=4`.

### 4.2 Metrics captured per cell

- **Throughput:** events/sec (received and persisted), batches/sec.
- **Efficiency:** SQL executions/event, commits/event, WAL bytes/event, FPI/event, fsync/event.
- **Latency:** p50/p95/p99 of batch duration, persist latency, and hot read queries (activity, alerts, `LoadBufferFills`, `ListSyncBatch`, wallet-event aggregates).
- **Resource:** CPU %, RAM, disk util/IOPS/throughput/latency, `buffers_backend`, `buffers_alloc`, evictions vs reuses.
- **Correctness:** inserted vs expected count, duplicate count, missing count, state parity (sync state + period metrics) vs full rebuild.
- **Stability:** deadlock count, retry count, failed batches, queue drops, oldest pending age.

### 4.3 Measurement cadence

- Warm-up: 5 min discard.
- Measurement window: ≥ 10 min per cell (≥ 1 h for phase gates).
- Cool-down: 2 min between cells.
- Repetitions: ≥ 3 per cell; report median + min/max.
- Concurrent readers: run at least one cell set with the activity/alerts query mix at production-like concurrency.

---

## 5. Acceptance criteria

Based on the baseline (T0) and contract targets (§3 T9). All must be reported with evidence paths; none may be asserted without measurement.

- **Throughput:** events/sec ≥ T0 (no reduction); ingest commits batched without blocking wallet passes.
- **Commit rate:** commits/s ≤ 50 after Phase 2 (expected < 30); ≥ 80% reduction vs Phase 1 baseline.
- **fsync:** `wal_sync`/s ≥ 80% reduction after Phase 2.
- **WAL:** bytes/day ≥ 30–40% reduction after Phase 1; further reduction after Phase 2/3.
- **FPI:** /day ≥ 50% reduction after Phase 1.
- **`buffers_backend`:** ≥ 80% reduction after Phase 1.
- **Cache hit ratio:** material improvement (goal > 80%, report actual; current 99.35% on small instance must not regress).
- **`mark_snapshot`:** commits 272/s → ~0.03/s; row versions ≥ 5× reduction.
- **Dedup index size:** 9.8 GB (historical) / 125 MB (current legacy) → ≤ 3.5 GB where applicable; index total materially smaller.
- **Fill-buffer churn:** steady-state row deletes → ~0; dead-tuple/vacuum churn ≥ 90% reduction after Phase 3.
- **Event integrity:** 0 lost or duplicate events (unit/integration/e2e + production spot checks).
- **Latency:** p95 no regression > 10% for sync pass and hot queries; index-drop candidates prove no regression before drop.
- **Correctness:** incremental vs full projection parity; sync state parity on success/error; migration up/down parity.
- **Growth:** table/index size growth rate documented per month; no unbounded growth.

---

## 6. Safety rules

- **No destructive load on production.** All write-heavy benchmarks run on a staging instance or a restored clone. Read-only `EXPLAIN (ANALYZE, BUFFERS)` may run on production only for queries already in the hot path and only during low-traffic windows, with timeout guards.
- **No production stats reset.** Do not call `pg_stat_reset()` or friends on production; if a reset occurs, record the new epoch.
- **No schema changes during benchmarking.** T7 index experiments run on staging; production index drops only after proof (D9) and with down migrations.
- **No `synchronous_commit=off`, no FK removal, no PK drop** (contract out of scope).
- **Maintenance windows** for Phase 3 migrations (backend paused); keep `_old` tables until Phase 4.
- **Disk headroom:** monitor `pg_wal` and table growth; abort if free disk < 20%.
- **Connection budget:** benchmark writers must not exceed the pool limit (20 after DB-004) plus headroom; use staging for high concurrency.
- **Rollback ready:** every scenario must be reversible (config reset, commit revert, migration down).

---

## 7. Deliverables and evidence storage

- Raw sampler outputs: `plans/pg-write-optimization/evidence/T<phase>_<date>_<host>.txt` (read-only; no production modification).
- App metric captures: `plans/pg-write-optimization/evidence/app_<phase>_<date>.json` (or logged extracts).
- `EXPLAIN (ANALYZE, BUFFERS)` outputs for index candidates: `plans/pg-write-optimization/evidence/explain_<candidate>_<date>.txt`.
- Per-phase checkpoint updates: `plans/pg-write-optimization/checkpoints.md` (impl checkpoint + QA checkpoint + measurement evidence) per contract D10.
- Final acceptance report (Phase 4) summarizing deltas vs T0 and T1–T9, with evidence paths.
- Docs updates: `docs/SYSTEM_DESIGN.md`, `docs/BE_ARCHITECTURE.md` tuning lines, `docs/TESTPLAN.md` (contract §1.2).

---

## 8. Open items

- Confirm staging/clone availability and data refresh procedure for benchmarking (currently only production v3 instance is documented).
- Verify deployed image provenance vs uncommitted Phase 2/3 code (DB-008) before T0 is declared.
- Decide final `shared_buffers` (1 GB recommended) and `max_wal_size` (4 GB recommended) before T1 (DB-001).
- Establish exact sync/retention intervals to interpret sync-stall and retention alerts (needed for §5 thresholds in 07).
- No destructive or infra changes were made while authoring this document.
