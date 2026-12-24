# PostgreSQL Write-Path Optimization — Contract v1.0

> **Status:** Approved v1.0 (2026-12-24) — **dispatch held** (no worker dispatch per human; this contract is authored only).
> **Canonical:** `go_be_arbitrage/plans/pg-write-optimization/contract.md`
> **Mirror:** none (BE + DB ops only; no API/DTO/FE changes)
> **Change control:** human approval + version bump. Workers are read-only on this file.
> **Commit control:** human explicitly authorized committing after each phase in `go_be_arbitrage` for this feature (M1 override; no push; `opencode.json` stays untracked).
> **Related:** `plans/trader-storage-retention/contract.md` (D4 id-keep still applies; its "hash dedup_key rejected" decision is superseded **only** for the index-only hash approach in D5 below, because `dedup_key` text remains stored and reversible).

## 1. Scope & precedence

Hard rules > `AGENTS.md` > this contract > task instructions.

### 1.1 Goal

Cut PostgreSQL write amplification, SQL executions/commits, WAL/full-page-image (FPI) volume, index maintenance cost, and retention delete churn for the `go_be_arbitrage` ingestion lifecycle on the production 8GB/3-vCPU box, while preserving event integrity, idempotency, trading-state consistency, and query latency.

The problem is systemic (measured 2026-12-24 on `arbitrage-postgres`, PG 16.16):

- ~440 commits/s: `mark_snapshot` 272/s (one autocommit upsert per coin every 5s), `trader_wallet_event` ~99/s per-row inserts, `trader_equity_intraday` ~35/s, `trader_sync_state` ~11/s, `trader_period_metrics` ~10/s, `trader_fill_buffer` ~11/s.
- `trader_wallet_event_202612`: 36GB total (heap 12GB + 24GB indexes, dedup unique `(dedup_key, occurred_at)` 9.8GB); `trader_fill_buffer_202612`: 20GB (heap 4.8GB + 15.5GB indexes).
- 568.7GB WAL, 1.269B WAL records, 78.94M FPIs, 166.7M `wal_sync`, 2,512+155 checkpoints since 2026-12-15; `shared_buffers=128MB`, `wal_compression=off`, `checkpoint_timeout=5min`, `max_wal_size=1GB`; `buffers_backend=153.2M` vs checkpointer 179.5k; buffer hit 32.68%.
- `trader_fill_buffer`: 18.0M inserts vs 16.5M deletes (per-wallet `PurgeBuffer` on hot path + monthly partitions vs 14d retention).
- 5% incremental canary (`ARBITRAGE_INCREMENTAL_CANARY_PERCENT=5`) means 95% of wallets do full re-projection on each new fill: 72.5M dedup-index scans vs 22.3M inserted rows (~3.25x conflict re-attempts).

### 1.2 In scope

- **Phase 1:** PostgreSQL config tuning (`ALTER SYSTEM`), `pg_stat_statements` + logging, baseline/measurement protocol, docs/ops runbook. One backend/PG restart window allowed (no fixed downtime limit).
- **Phase 2:** Go ingestion refactor: batched writes (fills, wallet events, equity, trades, positions), atomic rebuilds, partition-check caching, `SyncWallet` duplicate-write/recalc cleanup, `mark_snapshot` batched periodic persist, removing per-wallet fill deletion from the sync hot path, incremental-projection audit/tests and batch efficiency. No schema changes.
- **Phase 3:** Schema/index/partition migrations with proof gates:
  - expression unique dedup index on `trader_wallet_event` (`md5(dedup_key)`), keeping `dedup_key` text;
  - proven index consolidation/drops (candidate list in §5.3);
  - `trader_fill_buffer` weekly partitions with partition-drop 14d retention (14–21d retained) replacing row DELETE churn.
- **Phase 4:** Final 24–72h measurement, acceptance report, docs (`docs/SYSTEM_DESIGN.md`, `docs/BE_ARCHITECTURE.md` tuning lines, `docs/TESTPLAN.md`), operational cleanup of old tables.

### 1.3 Out of scope

- No API, route, DTO, field, status-code, permission, Swagger, or FE changes. `FE_arbitrage/src` untouched. No FE contract mirror.
- No changes to money/PnL/fee/equity math, precision, or trade reconstruction rules.
- No new infrastructure (Kafka/Redpanda/ClickHouse/Redis queues), no `synchronous_commit=off`, no FK removal, no `trader_wallet_event.id` column/sequence removal.
- **No dropping `trader_wallet_event` PK `(id, occurred_at)` in v1.0** (see D6).
- No partition-scheme change for `trader_wallet_event`, `trader_trades`, or `trader_equity_intraday` in v1.0 (future contract/version).
- No change to sync CADENCE, batch size, hot/cold intervals, canary default (5%), retention durations (still 14d/30d/30d), or other VPS apps.
- No BRIN additions, no `work_mem` increases, no connection-pool architecture changes (PgBouncer) in v1.0.

### 1.4 Locked decisions

| ID | Decision |
|----|----------|
| D1 | **Measure first, then change.** Capture baseline (`pg_stat_wal`, `pg_stat_io`, `pg_stat_user_tables`, write rates, WAL/FPI per hour, event volume/24h, index sizes) before/after each phase using a read-only sampler. Acceptance compares normalized rates (workload may vary); all phase gates are evidence-based in `plans/pg-write-optimization/checkpoints.md`. |
| D2 | **PostgreSQL tuning** (Phase 1, via `ALTER SYSTEM`, persisted in PGDATA volume, restart): `shared_buffers=2GB`, `effective_cache_size=5GB`, `wal_compression=zstd`, `max_wal_size=4GB`, `min_wal_size=1GB`, `checkpoint_timeout=15min`, `wal_buffers=16MB`, `bgwriter_lru_maxpages=400`, `bgwriter_delay=100ms`, `autovacuum_naptime=30s`, `autovacuum_vacuum_scale_factor=0.05`, `autovacuum_vacuum_cost_limit=1500`, `maintenance_work_mem=512MB`, `effective_io_concurrency=200`, `random_page_cost=1.1`, `idle_in_transaction_session_timeout=60s`; `synchronous_commit=on` unchanged; `shared_preload_libraries='pg_stat_statements'`, `track_io_timing=on`; temporary `log_min_duration_statement=500ms`, `log_checkpoints=on`, `log_lock_waits=on` for profiling (reset/relax at Phase 4). `shared_buffers=2GB` safe: production container has no memory limit (7.755GiB host) and host has ~5.5GB available after cleanup. |
| D3 | **`mark_snapshot`**: in-memory refresh loop stays 5s (authoritative cache). DB persist is debounced to **one batched `UNNEST` upsert every 30s**, all active coins, one statement/autocommit tx; `at` refreshed for every persisted row so DB staleness is ≤~30s (< 60s `MarkStaleAfter`/cutover threshold). On DB error leave cache intact and retry on next 5s tick; first refresh persists. Changed-only persistence is NOT used because consumers rely on `at` freshness. |
| D4 | **True batch writes** (Phase 2, chunk size 500 where applicable, one tx per chunk): `UpsertBufferFills`, `UpsertWalletEventsBatch`/event projection, `ReplaceTradesForDay` trade inserts, `ReplacePositions` coin rows, equity intraday/daily upserts, `recalcAll` period upserts all use multi-row `UNNEST`/`INSERT ... SELECT ... ON CONFLICT ... RETURNING` (or `COPY` only if proven better; no new infra). Preserve current semantics: only newly inserted fills returned, input order preserved; duplicates skipped; partial-progress-on-error behavior preserved; `retryDeadlock` retained. |
| D5 | **Wallet-event dedup index**: replace unique `(dedup_key, occurred_at)` (9.8GB) with expression unique `((md5(dedup_key)), occurred_at)` (16-byte hash, partition key included; index only, **`dedup_key` text column stays stored** for reversibility/audit). Verify PG16 partitioned expression index + `ON CONFLICT` inference in staging first. Pre-check existing rows for `(md5(dedup_key), occurred_at)` collisions; abort if any. Old unique index is kept while the new one is built and code is deployed; dropped only after verification. **Pre-approved fallback only if expression `ON CONFLICT` is rejected/unworkable:** add `dedup_hash BYTEA` (16B md5 digest, app-written) + unique `(dedup_hash, occurred_at)`, keep `dedup_key` text; record in checkpoint. |
| D6 | **`trader_wallet_event` PK `(id, occurred_at)` is KEPT.** It is not dropped in v1.0. Revisit only after measurement + tests prove sequence/id uniqueness, alert dedup (`alertID|subject|id`), activity ID/cursor stability, and no DB-object reliance; requires a new contract version/addendum. `id` and its sequence remain untouched regardless. |
| D7 | **Incremental projection**: audit `ProjectWalletEventsIncremental`/`recomputeAffectedIncremental` correctness (state missing, late/out-of-order fills, rebuild atomicity), add tests, fix defects; keep code default canary at 5%. Raising `ARBITRAGE_INCREMENTAL_CANARY_PERCENT` in production (5→25→50→100) is an ops step after green tests + measured evidence, recorded in checkpoint; never silent. |
| D8 | **Fill-buffer retention**: `trader_fill_buffer` moves to **weekly UTC ISO-week partitions** (`<table>_YYYYwWW`, Monday 00:00 UTC boundaries), retention window stays `14d` (`ARBITRAGE_RETENTION_FILL_BUFFER`), implemented as `DROP` of partitions whose upper bound ≤ `now() - 14d`, so retained age is **14–21d** (approved). Steady-state row `DELETE` and per-wallet `PurgeBuffer` are removed; global row delete is not the primary path. Migration preserves all existing rows in-window via batched backfill and atomic swap; old table kept as `trader_fill_buffer_old` until Phase 4 verification. |
| D9 | **Index drops require proof.** Candidates in §5.3 may be dropped only after `pg_stat_statements` (enabled in Phase 1) + `EXPLAIN (ANALYZE, BUFFERS)` + benchmark evidence showing no material query regression; else keep. Companion index may be added before dropping one. No blind drops from `idx_scan` alone (counter reset window unknown). Every drop has a down migration recreating it. |
| D10 | **Phases are sequential.** Each phase ends with green tests + evidence checkpoint + a commit in `go_be_arbitrage` before the next phase starts. No worker dispatch for this contract (contract authoring only). |
| D11 | **Rollback ready.** Config changes revert via `ALTER SYSTEM RESET` + restart; code phases revert by commit; migrations have working down migrations; online-safe index operations preferred (per-partition build/drop; low-traffic window if unavoidable). |

## 2. Execution model

| Phase | Type | Tier | Gate |
|---|---|---|---|
| 1 | PG config + observability + baseline | ops/config (docs commit) | Approved by this contract; restart allowed; record pre/post metrics |
| 2 | Go ingestion refactor (no schema) | L3 (concurrency/dedup/money-adjacent invariants) | After Phase 1 verified + committed |
| 3 | Migrations: dedup index, proven index drops, fill-buffer weekly partitions | L3 + migration risk review | After Phase 2 verified + committed; proof gates per D9; maintenance window allowed |
| 4 | Final measurement, docs, cleanup | ops/docs | After Phase 3 committed |

Per-phase checkpoint file: `plans/pg-write-optimization/checkpoints.md` (impl checkpoint + QA checkpoint + measurement evidence). No dispatch/sessions/queue artifacts required until human requests dispatch.

## 3. Phase 1 — Baseline, observability, PostgreSQL tuning

1. **Pre-change baseline (read-only):** run sampler capturing: `pg_stat_wal` deltas (records/FPI/bytes/sync), `pg_stat_user_tables` deltas (ins/upd/del), `pg_stat_user_indexes` sizes/scans, `pg_stat_io`, `pg_stat_bgwriter`, `pg_stat_database` hit ratio, `mark_snapshot` active coins, `trader_registry` active wallets, `pg_stat_activity` waits, table/index sizes; 10s deltas sampled over ≥1h (and a 24h capture before Phase 3 decisions). Persist raw output path in checkpoint.
2. **Apply config (one restart, unlimited downtime approved):**
   - `ALTER SYSTEM SET shared_preload_libraries='pg_stat_statements';`
   - All D2 settings via `ALTER SYSTEM` (or a versioned SQL script stored under `scripts/` and run inside the container; no secrets).
   - Restart `arbitrage-postgres` container; verify `SHOW` values and `pg_stat_statements` present (`CREATE EXTENSION IF NOT EXISTS pg_stat_statements;`).
3. **Post-change measurement (≥1h):** WAL/FPI per hour, backend writes, hit ratio, lock/checkpoint stats, latency (`EXPLAIN` sample of `ListSyncBatch`, `LoadBufferFills`, wallet-event aggregates, activity/alerts queries).
4. **Docs commit:** update `docs/SYSTEM_DESIGN.md` / `docs/BE_ARCHITECTURE.md` tuning lines and add ops notes (settings, restart, verification queries, reset procedure). Restore `log_min_duration_statement=0`/remove temporary logging at Phase 4 unless still needed for index proof.
5. **Exit evidence:** settings verified; sampler outputs stored; no change to Go code/schema in this phase.

## 4. Phase 2 — Go ingestion refactor (no schema changes)

Exact requirements; preserve all queries' observable outputs/semantics unless stated:

### 4.1 `mark_snapshot` (`internal/copytrade/mark.go`)

- Keep refresh every 5s and in-memory map as source for `Mark`/`MarkPrice`.
- Persist at most once per 30s: collect current map into `coin[]`, `mark[]`, `at[]` (same `at` = refresh timestamp), `source[]`; execute **one** multi-row upsert (`unnest`) in one statement/autocommit. No per-coin loop.
- `at`/`source` semantics preserved: every persisted row reflects a refresh within ≤30s; `Snapshot`/cutover staleness checks (`>60s`) remain valid.
- DB errors do not poison cache; retry on next tick when persist is due.
- Tests: unit/integration for debounce, all-coins upsert, conflict update, error retry; no per-coin Exec.

### 4.2 `trader_fill_buffer` upsert (`internal/trader/fills.go`)

- `UpsertBufferFills`: chunk input (max 500 rows/chunk); per chunk one tx with multi-row `INSERT ... SELECT FROM unnest(...) ON CONFLICT (venue_id, wallet_address, market, exchange_tid, filled_at) DO NOTHING RETURNING ...`; return exactly the newly inserted fills, preserving input order; on error roll back current chunk, return fills inserted by earlier chunks + error (matches current partial-progress semantics).
- Ensure partitions once per call (distinct months), not per row; cache ensured months in-process with a mutex and fall back to DB check/create for unknown months (concurrent-create tolerance preserved).
- `LoadBufferFills`, `LoadBufferFillsByMarket`, `PurgeBuffer` signatures/semantics unchanged.

### 4.3 `trader_wallet_event` batch + atomic rebuilds (`fills.go`, `wallet_event_projector.go`)

- `UpsertWalletEventsBatch`: real multi-row `INSERT ... SELECT FROM unnest(...) ON CONFLICT (dedup_key, occurred_at) DO NOTHING` (chunk 500, one tx/chunk), `ensureTraderPartition` once per batch. Keep `UpsertWalletEvent` as a single-row wrapper for existing callers/tests.
- `ProjectWalletEvents` full rebuild: batch upserts (chunks, each tx); idempotent; still only inserts, does not delete.
- `ProjectWalletEventsIncremental`: per-market processing in one tx covering state read (lock/verify as needed) + event writes + `UpdateWalletEventState`; state-missing bootstrap and late/out-of-order rebuild (`DELETE` + classify + batch insert + state) **atomic in the same tx**; `retryDeadlock` retained by caller.
- All duplicate handling stays DB-constraint driven (`ON CONFLICT DO NOTHING`), no SELECT-then-INSERT.
- Preserve dedup key format and state updates (`net_position`, `last_filled_at`, `last_filled_tid`).

### 4.4 `SyncWallet` cleanup & batching (`internal/trader/sync.go`, `repository.go`, `equity.go`)

- Remove duplicate `trader_sync_state` writes in one pass (`UpdateSyncProgress` + raw `UPDATE` at `:504-518` vs `:589-603`) and the duplicate `recalcAll` call (`:520` and `:638`): consolidate to one final write and one `recalcAll` at a point that preserves current success post-conditions **and** failure behavior (error in recalc must still fail the pass before later state is finalized). Cover with integration tests comparing resulting `trader_sync_state` fields and metrics for: new fills incremental, new fills full, no new fills, reprocess pending, fetch error.
- `recalcAll`: batch the 1D/7D/30D/ALL `UpsertPeriodMetrics` into one statement/tx (leaderboard reads unchanged); result values must be identical.
- `syncEquity`: batch intraday samples and daily rows (one chunked statement/tx per wallet update); failure remains auxiliary (logged, does not fail sync pass); intervals unchanged.
- `ReplaceTradesForDay`: trade inserts via batch inside the existing transaction; keep delete windows, upsert conflict target, market-daily rollup SQL, and transaction boundary.
- `ReplacePositions`: batch coin upserts inside existing transaction; summary upsert/delete-absent semantics unchanged.
- Remove `PurgeBuffer` call from `SyncWallet` (`sync.go:642`); keep method/options for compatibility/tests. Global retention `CleanupTraderFillBuffer` continues until Phase 3 replaces it with partition drops (no correctness gap: 14d window remains).
- Keep `recalcAll`/purge/sync ordering compatible with existing contract behaviors; do not change sync intervals/batch sizes/workers.

### 4.5 Incremental projection rollout (D7)

- Audit `ProjectWalletEventsIncremental` and `recomputeAffectedIncremental` against full paths (state missing, bootstrap from aggregates, late/out-of-order detection, atomic rebuild, duplicate/collision behavior). Add parity/edge tests. Fix defects found.
- Do **not** change the default canary env; document ops steps to raise production canary progressively after tests + post-deploy measurement.

### 4.6 Phase 2 verification

- `gofmt`, `go vet ./...`, `golangci-lint run ./...`, `go test -short -race -count=1 ./...`, integration against real PG (`-tags=integration -race`), e2e smoke (`-tags=e2e`).
- Required integration/unit cases: duplicate fills in one batch; partial conflict; empty batch; chunk boundary; error rollback; incremental vs full parity; late fill rebuild atomicity; state update in same tx; mark persist debounce/all-coins/error retry; sync state parity on success/error; recalc batch parity; equity failure not failing sync; retention/purge behavior.
- Update `docs/TESTPLAN.md`; record measurement (commit/s/fsync/rate/WAL) vs Phase 1.

## 5. Phase 3 — Schema, indexes, partitions

> Migration numbers: next free after `000071` (confirmed `000071` is the latest applied file at contract time). Allocate sequentially at implementation; names are indicative.

### 5.1 Wallet-event dedup hash index (D5)

1. Pre-check: `SELECT 1 FROM trader_wallet_event GROUP BY md5(dedup_key), occurred_at HAVING count(*) > 1 LIMIT 1` (per partition or parent) must return 0 rows.
2. Migration A (`000072_*`): create required expression **unique** index `(md5(dedup_key), occurred_at)` on `trader_wallet_event` (partitioned parent + children). Build online-safe per partition (`CREATE INDEX ... ON ONLY` + per-partition `CREATE INDEX CONCURRENTLY` + `ALTER INDEX ... ATTACH PARTITION`) where supported; document procedure and lock/latency. Old `(dedup_key, occurred_at)` unique index remains.
3. Deploy BE change: `ON CONFLICT` target matches the expression index (verify exact syntax against PG16 partitioned index in staging before deploy; e.g. `ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING`). Only the conflict target changes; stored columns/format unchanged.
4. Verify: duplicate insert behavior (including concurrent/duplicate batches), parity tests, index used by insert plan, size/scan reduction; only then Migration B (`000073_*`) drops the old text dedup unique index (online-safe per partition if possible; otherwise measured low-traffic window).
5. Down migrations: restore old unique index (create concurrently), switch code back before dropping new index in rollback flow. Keep `dedup_key` text in all cases.
6. Fallback (only if expression `ON CONFLICT` unsupported): `dedup_hash BYTEA` 16B column (md5 digest of `dedup_key`), app writes + backfill, unique `(dedup_hash, occurred_at)`; old/new indexes coexist during rollout; note in checkpoint.

### 5.2 `trader_fill_buffer` weekly partitions + partition-drop retention (D8)

- New partition key remains `filled_at`; child name `<table>_YYYYwWW` (ISO week, Monday 00:00 UTC); bounds `[Monday 00:00 UTC, next Monday 00:00 UTC)`.
- Migration (`000074_*`): create new weekly-partitioned table with identical columns/types/checks/FK (`trader_registry ... ON DELETE CASCADE`), unique `(venue_id, wallet_address, market, exchange_tid, filled_at)`, and the same functional indexes (`idx_trader_fill_buffer_wallet_time`, `idx_fill_buffer_wallet_market_time` as applicable); attach current/next weeks + back weeks covering retained data; batch-backfill all existing rows (idempotent); verify row counts; atomic rename swap (`old` kept as `trader_fill_buffer_old`); down migration restores the monthly table (reverse rename/rebuild using pre-000054 style) and drops weekly table/indexes.
- Code changes:
  - `internal/trader/partitions.go` + `internal/storage/partitions.go`: weekly naming/bounds, ensure current+next week(s), on-demand ensure any requested week (including backfill fills), and drop partitions whose upper bound ≤ cutoff; handle naming/parsing for `YYYYwWW`.
  - `internal/storage/retention_service.go`: for `trader_fill_buffer`, retention = ensure + drop partitions older than window; remove per-row `DELETE FROM trader_fill_buffer` from steady-state cleanup (`CleanupTraderFillBuffer` may remain as explicit fallback/API method but is not invoked by `RunFullCleanup` for fill buffer once weekly mode is active—exact implementation must be covered by tests); `RetentionResult.TraderFillBuffer` reports rows removed/dropped-partition impact consistently; `ARBITRAGE_RETENTION_FILL_BUFFER` still controls the window (14d default).
  - `sync.go`: no per-wallet `PurgeBuffer` (already in Phase 2).
- Retention semantics: retained data age 14–21 days (partition drop); no row-delete churn for fill buffer; late/backfill inserts into a week older than cutoff may create a partition that the next retention drop removes (existing semantics preserved).
- Cutover: coordinate migration + BE deploy in a short write-maintenance window (backend stopped/maintenance mode), because old code's monthly partition ensure would conflict with the weekly parent. Owner approved no fixed downtime limit. Verify read/write paths: fills upsert, buffer loads, recompute/trades, activity/alerts queries, retention logs, partition pruning in `EXPLAIN`.

### 5.3 Index consolidation candidates (proof-gated, D9)

Evidence from `pg_stat_statements` (≥72h after Phase 2) + `EXPLAIN (ANALYZE, BUFFERS)` + benchmark; perform only those proven safe; otherwise keep:

| Candidate | Evidence today | Required proof / companion |
|---|---|---|
| `trader_wallet_event` index `(venue_id, wallet_address, occurred_at)` (~5.3GB) | 1,368 scans / 1,236 tuples; alert scans mostly empty monthly | Add small `(event_type, occurred_at)` (or equivalent proven plan) for event alerts; verify group `activity` query (`activity.go:162-167`) via `(venue_id, wallet_address, coin, occurred_at, id)` prefix + sort with acceptable plan/p95; benchmark before/after |
| `trader_fill_buffer` index `(venue_id, wallet_address, market, filled_at, exchange_tid)` (~5.7GB; smaller after weekly) | 510k scans / 76M tuples (`LoadBufferFillsByMarket`) | Benchmark unique-prefix `(venue,wallet,market)` + small sort vs retained; no p95 regression |
| `idx_trader_sync_state_scan` (~65MB) and `idx_trader_sync_state_error_due` (~4.6MB) | 0 scans each | `EXPLAIN (ANALYZE, BUFFERS)` on `ListSyncBatch` (`repository.go:399-426`) and error queries; drop if unused |
| `trader_trades` index `(venue_id, market, closed_at DESC)` (~355MB) | 0 scans | Verify market-detail/trade queries use other index; benchmark; optional |
| PK `trader_wallet_event (id, occurred_at)` | 1.48GB, 0 scans | **NOT a candidate in v1.0** (D6) |
| Needed unique/composite indexes (`dedup_key`/hash, wallet+coin+occurred, fill unique, wallet_time, trades PK/wallet) | high usage | Keep |

- Any added index (e.g. `(event_type, occurred_at)`) must itself be justified; BRIN is deferred (out of scope v1.0).
- Each drop/add is its own migration with down; document final index inventory and sizes in checkpoint.

### 5.4 Phase 3 verification

- Full L3 matrix: `gofmt`, `go vet ./...`, `golangci-lint run ./...`, `go test -short -race -count=1 ./...`, integration (`-tags=integration -race`) on real PG including migration up/down, e2e (`-tags=e2e -race -count=1 ./...`).
- Migration tests: up creates weekly/index structures + backfills; down restores prior shape; parity queries on partitioned vs old data (weekly bounds, wallet/coin queries, retention drop); expression index duplicate/conflict behavior; old data preserved in `_old` until Phase 4; `TESTPLAN.md` updated.
- Risk review flags: migrations (mandatory), concurrency (batch tx/atomic rebuild), money (metrics/trades parity).

## 6. Benchmark, metrics, acceptance

Reference measurements at contract time (single 10s snapshot, not a substitute for Phase 1 baseline; index sizes from 2026-12-24):

- commits/s ≈440; `mark_snapshot` 272/s; wallet-event insert 98.6/s; fill-buffer insert 10.6/s; equity-intraday 34.9/s; sync-state 11.4/s; period-metrics 10/s.
- WAL 568.7GB since 15/12 (~63GB/day); FPI 78.94M; `wal_sync` 166.7M; checkpoints 2,667; `buffers_backend` 153.2M; `buffers_alloc` 38.4B; hit ratio 32.68%.
- Sizes: `trader_wallet_event_202612` 36GB (heap 12GB, idx 24GB incl. 9.8GB dedup, 7.6GB wallet+coin, 5.3GB wallet+time, 1.48GB PK); `trader_fill_buffer_202612` 20GB (heap 4.8GB, idx 15.5GB); `trader_equity_intraday` 10GB (7.5GB idx); fill-buffer 18.0M ins vs 16.5M del.

Benchmark protocol: same sampler over comparable windows (at least 1h post-phase; ≥24h where noted); report absolute and per-event-normalized numbers; compare median rates; record `pg_stat_statements` top queries before/after index changes.

Targets (verify, do not hard-code assumptions; report deltas):

| Metric | Target |
|---|---|
| Commits/s | Phase 2 ≤ 50 (expected <30); ≥80% reduction overall vs Phase 1 baseline |
| fsync (`wal_sync`) /s | ≥80% reduction after Phase 2 |
| WAL bytes/day | ≥30–40% reduction after Phase 1 (zstd + checkpoint); further after Phase 2/3 |
| FPI / day | ≥50% reduction after Phase 1 |
| `buffers_backend` | ≥80% reduction after Phase 1 |
| Buffer hit ratio | material improvement (goal >80%; report actual) |
| `mark_snapshot` commits | 272/s → ~0.03/s; row versions reduced ≥5x |
| wallet-event dedup index | 9.8GB → ≤3.5GB; index total materially smaller |
| fill-buffer row deletes / dead tuples | steady-state row deletes → ~0; dead-tuple/vacuum churn down ≥90% after Phase 3 |
| Event integrity | 0 lost/duplicate events (unit/integration/e2e + prod spot checks) |
| Query/sync latency | p95 no regression >10%; sync pass no regression; index-drop candidates prove no regression before drop |
| Throughput | no reduction in sync throughput; ingest commits batched without blocking wallet passes |

## 7. Testing requirements

- **Phase 1:** ops/config verification only (no Go behavior change); record settings, extension presence, baseline/post measurements, docs update; commit config/docs scripts.
- **Phase 2:** Tier **L3** (concurrency/dedup/money-adjacent): unit tests for touched packages, real-PG integration tests, e2e smoke, `docs/TESTPLAN.md` updated; risk review for concurrency.
- **Phase 3:** Tier **L3** + migration risk review: all above + migration up/down tests, partition/weekly and expression-index parity tests, `EXPLAIN` evidence, benchmark evidence for any index drop; `TESTPLAN.md` updated.
- **Phase 4:** final measurements + acceptance report; no code unless tests/docs fixes.
- Test commands: `gofmt -l`, `go vet ./...`, `golangci-lint run ./...`, `go test -short -race -count=1 ./...`, `go test -tags=integration -race -count=1 ./...` (real PG), `go test -tags=e2e -race -count=1 ./...`; record commands + results in checkpoints.

## 8. Rollout & rollback

- **Phase 1:** apply settings → restart → verify. Rollback: `ALTER SYSTEM RESET <param>` (or remove from SQL script) → restart. No data/schema impact.
- **Phase 2:** deploy normal binary; no schema dependency; rollback = revert commit/redeploy (compatible with current schema/indexes). Removing `PurgeBuffer` from hot path leaves global retention; rollback restores it.
- **Phase 3a dedup index order:** build expression unique index (old remains) → deploy BE with new conflict target → verify → drop old index. Rollback before old drop: revert BE. Rollback after old drop: recreate old unique index concurrently first, then revert BE (never run a binary whose conflict target lacks its unique index).
- **Phase 3b fill-buffer weekly:** maintenance window (backend paused) → migrate up → deploy weekly-aware BE → verify → start; keep `trader_fill_buffer_old` until Phase 4. Rollback: pause backend → deploy previous BE → down migration → resume; or reverse rename if migration verified.
- **Phase 3c index drops:** independent per-index migrations; down recreates index concurrently; keep evidence in checkpoint.
- **Disk/headroom:** ~279GB free before Phase 3; budget for WAL `max_wal_size=4GB`, weekly backfill copy (~20GB) and kept `_old` table; monitor.

## 9. Risks & mitigations

- **Dedup hash collision**: 128-bit md5 over ~50M rows — collision probability negligible; pre-flight SQL aborts if any existing collision; unique `(md5, occurred_at)` still includes exact month time; fallback 16B hash column retains text. If a collision were ever detected, migration aborts and no code deploy.
- **Expression `ON CONFLICT` inference / partitioned index build**: verify in staging with PG16; per-partition online build; fallback documented (D5).
- **Duplicates/missing events from batching**: DB unique constraints remain the dedup authority; integration tests for duplicate batch/rollback/retry; keep `retryDeadlock`.
- **Long transactions/lock contention from batches**: chunk size 500; short tx; preserve lock order; retries.
- **Recalc/state refactor semantic drift**: before/after integration parity tests for final `trader_sync_state` and metrics; error-path tests.
- **Weekly partition migration**: data loss risk mitigated by backfill count verification, keeping `_old`, atomic rename, maintenance window, down migration; retention semantics 14–21d explicitly accepted.
- **Index drop regression**: proof gate D9 + benchmark + down migration; alerts/activity index replacement before dropping.
- **Shared buffers/autovacuum tuning on 8GB host**: container no memory limit; host ~5.5GB available; `synchronous_commit` stays on; monitor host RAM/OOM, WAL disk, checkpoint, recovery time (longer checkpoint timeout).
- **Concurrent writer conflicts**: `trader_wallet_event` FK/unique/partition locks; deadlock retry already present; do not alter FK/constraints.
- **Incremental canary**: default unchanged; operational ramp only after tests.

## 10. Deferred / out of scope (future version)

- Drop `trader_wallet_event` PK `(id, occurred_at)` — revisit only with measurement + tests proving sequence/id uniqueness, alert dedup keys, activity cursor/API ID stability; new contract addendum.
- Weekly partitions for `trader_wallet_event` or `trader_equity_intraday`; `trader_trades` retention/routing tweaks.
- BRIN indexes, further index consolidation, FK cost review, `synchronous_commit=off` for reconstructible paths, connection pooling/PgBouncer changes.
- Any API/FE/observable response changes (none in v1.0).

## 11. Version

- v1.0 (2026-12-24) — approved; dispatch held; no implementation dispatched yet.
