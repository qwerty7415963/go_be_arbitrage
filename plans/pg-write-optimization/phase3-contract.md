# Phase 3 Contract — pg-write-optimization (Schema, Indexes, Partitions)

> **Status:** Draft v1.0 (2026-12-24) — awaiting human approval; no worker dispatch until approved.
> **Master contract:** `plans/pg-write-optimization/contract.md` v1.0 (§5, §7, §8, D5, D8, D9, D10, D11). If this draft conflicts with the master contract, the master contract wins.
> **Canonical:** `go_be_arbitrage/plans/pg-write-optimization/phase3-contract.md`
> **Mirror:** none (BE + DB ops only; no API/DTO/FE changes)
> **Change control:** human approval + version bump.
> **Commit control:** worker does not commit/push; human commits after verification. Working tree may contain unrelated strategy-bot changes — do not touch/stage them.
> **Prerequisite:** Phase 2 committed `481842c` and verified; `pg_stat_statements` enabled with ≥72h post-Phase-2 stats before index-drop decisions; DB backup + disk headroom confirmed.

## 1. Scope & precedence

Hard rules > `AGENTS.md` > master contract > this document > task instructions.

### 1.1 In scope (Phase 3 only)

- **3A / D5:** Replace unique `(dedup_key, occurred_at)` on `trader_wallet_event` with expression unique `((md5(dedup_key)), occurred_at)` (index only; `dedup_key` text stays stored); change `ON CONFLICT` target; drop old index only after verification.
- **3B / D8:** Move `trader_fill_buffer` to weekly UTC ISO-week partitions (`<table>_YYYYwWW`, Monday 00:00 UTC), partition-drop 14d retention (retained age 14–21d), remove steady-state row-DELETE churn for fill buffer; preserve existing rows in-window.
- **3C / D9:** Proof-gated index consolidation/drops from master §5.3 only; add companion indexes before dropping an index where needed; every drop has a down migration.

### 1.2 Out of scope

- No API, route, DTO, field, status-code, permission, Swagger, or FE changes (`FE_arbitrage/src` untouched; no FE mirror).
- No changes to money/PnL/fee/equity math, precision, or trade reconstruction rules.
- No FK removal, no `trader_wallet_event.id` column/sequence removal, no PK `(id, occurred_at)` drop (D6), no `synchronous_commit=off`.
- No partition-scheme change for `trader_wallet_event`, `trader_trades`, or `trader_equity_intraday`.
- No sync cadence, batch size, worker count, canary default (5%), retention duration (14d/30d/30d), or BRIN changes.
- No new infrastructure or connection-pool architecture changes.

### 1.3 Locked decisions carried into Phase 3

| ID | Decision |
|----|----------|
| D5 | Expression unique index on `((md5(dedup_key)), occurred_at)`; `dedup_key` text retained. Pre-check existing collisions and abort if any. Old unique index kept during build + code deploy; dropped only after verification. Fallback only if PG16 expression `ON CONFLICT` inference is rejected/unworkable: add app-written `dedup_hash BYTEA` (16B md5 digest) + unique `(dedup_hash, occurred_at)`, keep `dedup_key` text; record in checkpoint. |
| D6 | `trader_wallet_event` PK `(id, occurred_at)` KEPT. Not a drop candidate. |
| D8 | `trader_fill_buffer` weekly UTC ISO-week partitions, bounds `[Monday 00:00 UTC, next Monday 00:00 UTC)`, retention window still `ARBITRAGE_RETENTION_FILL_BUFFER` (14d default), implemented as `DROP` of partitions whose upper bound ≤ `now() - 14d`; retained age 14–21d approved. Remove steady-state row `DELETE` and per-wallet `PurgeBuffer`; global row delete is not the primary path. |
| D9 | Index drops require proof: `pg_stat_statements` + `EXPLAIN (ANALYZE, BUFFERS)` + benchmark showing no material query regression (p95 regression ≤10%); companion index may be added first; no blind drops from `idx_scan` alone. |
| D10 | Sequential phases; green tests + evidence checkpoint + commit before Phase 4. |
| D11 | Rollback ready: every migration has a working down; online-safe operations preferred; low-traffic/maintenance window allowed where unavoidable. |

## 2. Prerequisites & pre-flight (read-only first)

1. **Migration numbering:** Current tracked latest is `000071_perf_phase3`. Confirm target DB `migrate version` and latest file before allocating; expected Phase 3 numbers start at `000072` (`000072` dedup index, `000073` drop old dedup index, `000074` fill-buffer weekly; additional proven index-drop migrations allocate sequentially after). Do not collide with pending migrations on the target branch.
2. **D5 collision pre-check** (must return 0 rows; abort if any):
   ```sql
   SELECT 1
   FROM trader_wallet_event
   GROUP BY md5(dedup_key), occurred_at
   HAVING count(*) > 1
   LIMIT 1;
   ```
   Run on the parent and/or each existing child partition; record output in checkpoint.
3. **PG16 compatibility proof:** In staging or a disposable PG16 database, verify partitioned expression unique index creation + `ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING` inference works. If rejected, stop and use the D5 fallback; do not deploy a conflict target lacking its unique index.
4. **Baseline evidence:** preserve Phase 1/2 sampler outputs and `pg_stat_statements` ≥72h; record index sizes/scans and `EXPLAIN (ANALYZE, BUFFERS)` for candidate queries. Disk headroom, backup/restore point, and maintenance window confirmed.
5. **Current schema inventory:** discover actual names of existing unique/index constraints on `trader_wallet_event` and `trader_fill_buffer`; document in checkpoint before dropping anything.

## 3. Workstream 3A — Wallet-event dedup hash index (D5)

### 3.1 Migration A (`000072_*`): create expression unique index

- Create required expression **unique** index on `trader_wallet_event`: `((md5(dedup_key)), occurred_at)` on the partitioned parent and all existing child partitions, with future partitions inheriting it through the partitioned index.
- Online-safe procedure preferred. Because the project's `golang-migrate` postgres runner executes migration SQL in a transaction and `CREATE INDEX CONCURRENTLY` cannot run inside a transaction, the implementation must either:
  - provide a documented out-of-transaction ops script/SQL sequence for production (`CREATE UNIQUE INDEX ... ON ONLY parent`, per-partition `CREATE UNIQUE INDEX CONCURRENTLY`, then `ALTER INDEX ... ATTACH PARTITION`), with the migration verifying/attaching state; **or**
  - build in a measured low-traffic/maintenance window with transactional `CREATE UNIQUE INDEX` on parent + partitions.
  Whichever path is chosen, document lock/latency, exact index names, and down behavior. Migration tests must pass via `database.RunMigrate` up/down/up.
- Keep the old unique `(dedup_key, occurred_at)` index in place; do not drop it in this migration.
- Down migration drops the new expression index (per partition + parent), leaving the old index untouched.

### 3.2 Code change: conflict target

- Change every `trader_wallet_event` insert conflict target from `(dedup_key, occurred_at)` (or legacy equivalent) to `ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING`:
  - `UpsertWalletEvent` single-row wrapper
  - `UpsertWalletEventsBatch` / `upsertWalletEventsInTx` batch path
  - any other wallet-event insert path (search all `INSERT INTO trader_wallet_event`).
- Stored columns, dedup key format, and state updates (`net_position`, `last_filled_at`, `last_filled_tid`) remain unchanged. Dedup stays DB-constraint driven.
- Verify `EXPLAIN` insert plan uses the new unique index; run duplicate/concurrent batch tests.

### 3.3 Migration B (`000073_*`): drop old unique index

- Drop the old `(dedup_key, occurred_at)` unique index only after: code deployed with new conflict target, duplicate/integration tests green, and index size/scan/plan verification recorded.
- Prefer online-safe per-partition drop; otherwise use a measured low-traffic window. Down migration recreates the old unique index (concurrently or documented low-traffic path).
- Rollback order: before old drop → revert BE; after old drop → recreate old unique index first, then revert BE. Never run a binary whose conflict target lacks its unique index.

### 3.4 Fallback (D5, only if expression inference is unworkable)

- Add `dedup_hash BYTEA` (16B md5 digest, app-written) + unique `(dedup_hash, occurred_at)`; keep `dedup_key` text; new migration numbers per sequential allocation; old/new indexes coexist during rollout; record reason and evidence in checkpoint. Do not use fallback silently.

## 4. Workstream 3B — `trader_fill_buffer` weekly partitions + partition-drop retention (D8)

### 4.1 Migration (`000074_*`)

- Create a new weekly-partitioned table with identical columns/types/checks/FK (`trader_registry ... ON DELETE CASCADE`), unique `(venue_id, wallet_address, market, exchange_tid, filled_at)`, and the same functional indexes (`idx_trader_fill_buffer_wallet_time`, `idx_fill_buffer_wallet_market_time` as applicable).
- Partition key remains `filled_at`; child name `<table>_YYYYwWW` (ISO week, Monday 00:00 UTC); bounds `[Monday 00:00 UTC, next Monday 00:00 UTC)`.
- Attach current/next weeks plus back weeks covering retained data (14d window; cover enough back weeks for the retained range).
- Batch-backfill all existing rows (idempotent); verify row counts/checks before swap; atomic rename swap keeping old table as `trader_fill_buffer_old`.
- Down migration restores the monthly partitioned table shape (reverse rename/rebuild using pre-000054 style) and drops weekly table/indexes. Old table stays as `trader_fill_buffer_old` until Phase 4 verification.

### 4.2 Code changes

- `internal/trader/partitions.go` + `internal/storage/partitions.go`: weekly naming/bounds helpers for `YYYYwWW`, parse/validate week keys, ensure current+next week(s), on-demand ensure for any requested week (including backfill/late inserts), and drop partitions whose upper bound ≤ cutoff.
- `internal/storage/retention_service.go`: for `trader_fill_buffer`, retention = ensure + drop partitions older than window; remove per-row `DELETE FROM trader_fill_buffer` from steady-state `RunFullCleanup` once weekly mode is active. `CleanupTraderFillBuffer` may remain as explicit fallback/API method but must not be invoked by `RunFullCleanup` for fill buffer. `RetentionResult.TraderFillBuffer` reports rows removed/dropped-partition impact consistently. `ARBITRAGE_RETENTION_FILL_BUFFER` still controls the window (14d default).
- `sync.go`: no per-wallet `PurgeBuffer` (already done in Phase 2).
- Preserve late/backfill semantics: an insert into a week older than cutoff may create a partition that the next retention drop removes.
- Cutover: coordinate migration + BE deploy in a short write-maintenance window (backend paused/maintenance mode) because old code's monthly partition ensure conflicts with the weekly parent; no fixed downtime limit approved by owner.

## 5. Workstream 3C — Proof-gated index consolidation (D9)

No index may be dropped from `idx_scan` alone. For each candidate below, collect `pg_stat_statements` ≥72h after Phase 2 + `EXPLAIN (ANALYZE, BUFFERS)` + benchmark; drop only if no material query regression (p95 ≤10% regression); add companion index first where required; each drop is its own migration with a down recreating it; document final index inventory and sizes in checkpoint.

| Candidate | Required proof / companion |
|---|---|
| `trader_wallet_event` `(venue_id, wallet_address, occurred_at)` (~5.3GB) | Add small `(event_type, occurred_at)` or equivalent proven plan for event alerts; verify group activity query (`activity.go:162-167`) via `(venue_id, wallet_address, coin, occurred_at, id)` prefix + acceptable plan/p95; benchmark before/after. |
| `trader_fill_buffer` `(venue_id, wallet_address, market, filled_at, exchange_tid)` (~5.7GB; smaller after weekly) | Benchmark unique-prefix `(venue, wallet, market)` + sort vs retained; no p95 regression. |
| `idx_trader_sync_state_scan` (~65MB), `idx_trader_sync_state_error_due` (~4.6MB) | `EXPLAIN (ANALYZE, BUFFERS)` on `ListSyncBatch` (`repository.go:399-426`) and error queries; drop only if unused/proven safe. |
| `trader_trades` `(venue_id, market, closed_at DESC)` (~355MB) | Verify market-detail/trade queries use another index; benchmark; optional. |
| PK `trader_wallet_event (id, occurred_at)` (1.48GB, 0 scans) | **NOT a candidate in v1.0** (D6). |
| Needed unique/composite indexes (dedup hash/key, wallet+coin+occurred, fill unique, wallet_time, trades PK/wallet) | Keep. |

- Any added index (e.g. `(event_type, occurred_at)`) must itself be justified; BRIN deferred (out of scope v1.0).
- If proof is insufficient or regression is observed, keep the index and record decision.

## 6. Verification matrix (Phase 3 gates)

Required commands/evidence (record results + logs in `checkpoints.md`):
- `gofmt -l` (touched files clean), `go vet ./...`, `golangci-lint run ./...`
- `go test -short -race -count=1 ./...`
- `go test -tags=integration -race -count=1 ./...` on real PostgreSQL, including migration up/down/up tests
- `go test -tags=e2e -race -count=1 ./...` (DB-enabled host)
- Update `docs/TESTPLAN.md` with Phase 3 cases.

Required cases:
- 3A: collision pre-check; migration 000072 up/down/up; expression index exists on parent/children/future partition; duplicate insert + concurrent/duplicate batch conflict behavior; conflict target parity; `EXPLAIN` uses new index; 000073 drop old index up/down; rollback flow; fallback documented if used.
- 3B: migration 000074 up/down; weekly bounds/naming (`YYYYwWW`, Monday UTC); backfill row-count parity; old data preserved in `trader_fill_buffer_old`; ensure current/next/requested week; partition-drop retention (14–21d retention, upper bound ≤ cutoff); late/backfill partition behavior; `RunFullCleanup` no row DELETE for fill buffer; `RetentionResult` reporting; upsert/load/recompute/activity/alerts queries + partition pruning via `EXPLAIN`.
- 3C: per-candidate `pg_stat_statements`/`EXPLAIN`/benchmark evidence; each drop migration up/down; p95 no >10% regression; final index inventory/sizes.
- Risk review: migrations mandatory; concurrency (batch tx/atomic rebuild, partition ensure/attach), money (metrics/trades parity). No API/DTO/FE changes; `FE_arbitrage/src` untouched.

## 7. Rollout, rollback, disk

- 3A: build new expression unique index (old remains) → deploy BE with new conflict target → verify → drop old index. Rollback: before old drop revert BE; after old drop recreate old unique index first, then revert BE.
- 3B: maintenance window (backend paused) → migrate up → deploy weekly-aware BE → verify → resume. Rollback: pause backend → deploy previous BE → down migration → resume; keep `_old` until Phase 4.
- 3C: independent per-index migrations; down recreates index; evidence in checkpoint.
- Disk/headroom: budget WAL `max_wal_size=4GB`, weekly backfill copy (~20GB), kept `_old` table; monitor during backfill/index builds.

## 8. Deliverables / checkpoint

- New migrations + down migrations, code changes, ops runbook/scripts (if needed for online index build), tests, `docs/TESTPLAN.md` update, evidence under `plans/pg-write-optimization/evidence/phase3/`.
- Append impl checkpoint to `plans/pg-write-optimization/checkpoints.md` with: contract version, files changed, migrations applied/reverted, tests + results, pre-check SQL output, index sizes/scans before/after, `EXPLAIN`/benchmark evidence paths, retention semantics verification, rollback notes, known risks.
- Update `plans/pg-write-optimization/queue.md` (B3 status) after verification; no commit/push by worker.

## 9. Version

- v1.0-draft (2026-12-24) — drafted after Phase 2 commit `481842c`; awaiting human approval.
