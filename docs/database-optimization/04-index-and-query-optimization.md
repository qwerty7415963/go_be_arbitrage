# 04 — Index and Query Optimization

**Date:** 2026-12-27  
**Scope:** PostgreSQL indexes and query patterns for `trader_fill_buffer`, `trader_wallet_event`, and related hot tables. No code/migration/production changes were made by this document.  
**Companion:** `01-current-system-audit.md`, `02-database-configuration.md`.  
**Task IDs:** DB-003 (legacy dedup index), DB-010 (unused indexes), DB-011 (queries missing partition key), DB-020 (dedup design validation).  
**Status note:** Migration 000073 is a no-op in production (wrong name); the legacy 125 MB unique index remains. Phase 3 index drops are proof-gated and not yet executed.

## 1. Current schema and indexes

### 1.1 `trader_fill_buffer`

- Partitioning: weekly ISO-week partitions after migration 000074 (`trader_fill_buffer_YYYYwWW`, Monday 00:00 UTC). Parents are 0 bytes (partitioned). `trader_fill_buffer_old` (monthly) retained.
- Representative partition `fill_buffer_2026w52`: 78 MB total (heap 41 MB, idx 38 MB); inserts 277,295; dead 0 (audit §5.5).
- Columns/key: `UNIQUE (venue_id, wallet_address, market, exchange_tid, filled_at)`; FK to `trader_registry (venue_id, wallet_address) ON DELETE CASCADE` (migration 000074).
- Indexes (migration 000074): `idx_trader_fill_buffer_wallet_time (venue_id, wallet_address, filled_at)` and `idx_fill_buffer_wallet_market_time (venue_id, wallet_address, market, filled_at, exchange_tid)`.

### 1.2 `trader_wallet_event`

- Partitioning: monthly partitions (`trader_wallet_event_YYYYMM`), 13 partitions 202602–202702; representative `trader_wallet_event_202612`: 452 MB total (heap 132 MB, idx 320 MB); inserts 503,857; dead 304 (audit §5.5, §5.7).
- PK: `(id, occurred_at)` (kept in v1.0 per D6).
- Unique dedup: expression index on `((md5(dedup_key)), occurred_at)` (migration 000072, name in repo `trader_wallet_event_dedup_hash_uidx`).
- Indexes on `trader_wallet_event_202612` (audit §5.6):

| Index | Size | Scans | Notes |
|---|---:|---:|---|
| `dedup_key_occurred_at_key` (UNIQUE btree `(dedup_key, occurred_at)`) | 125 MB | 0 | legacy; target of failed migration 000073 drop |
| `venue_id_wallet_address_coin_occ_idx` | 92 MB | 1,642 | |
| `venue_id_wallet_address_occurred_idx` | 64 MB | 0 | candidate drop (DB-010, 72 h window) |
| `md5_occurred_at_idx` (UNIQUE btree `(md5(dedup_key), occurred_at)`) | 45 MB | 503,858 | hash dedup; keep |
| pkey | 16 MB | | |

### 1.3 HOT update ratios (audit §5.5, §7.11)

| Table | HOT ratio | Notes |
|---|---:|---|
| `trader_registry` | 0.0% | 202,413 updates, 3,379 dead (~19%) |
| `trader_sync_state` | 0.0% | 7,225 updates |
| `mark_snapshot` | 88.6% | |
| `trader_leaderboard_ref` | 98.3% | |
| `trader_period_metrics` | 56.3% | |

## 2. Verified discrepancies

| Claim | Production reality | Impact |
|---|---|---|
| Migration 000073 dropped the legacy dedup constraint | Wrong name → no-op; 125 MB index remains | DB-003 |
| Legacy index name in migration 000073 (`trader_wallet_event_dedup_key_occurred_at_key`) | Production index is `dedup_key_occurred_at_key` (audit §5.6) | migration must be corrected |
| Migration 000072 index name (`trader_wallet_event_dedup_hash_uidx`) | Production index is `md5_occurred_at_idx` (audit §5.6) | deploy/migration drift; verify provenance (DB-008) |
| `venue_id_wallet_address_occurred_idx` (64 MB) | 0 scans | DB-010 candidate |
| `pg_stat_statements` installed | Available 1.10, not installed | DB-002 (blocks evidence) |

## 3. Index audit

### 3.1 Unused / duplicate / overlapping

- Legacy dedup index `dedup_key_occurred_at_key` (125 MB, 0 scans) duplicates the md5 unique index for conflict detection; both cannot be needed once BE uses the hash target.
- `venue_id_wallet_address_occurred_idx` (64 MB, 0 scans) overlaps `venue_id_wallet_address_coin_occ_idx` (92 MB, 1,642 scans) and the md5 index for event queries.
- Sync-state indexes `idx_trader_sync_state_scan` and `idx_trader_sync_state_error_due` (0 scans each) are candidates pending EXPLAIN on `ListSyncBatch`.

### 3.2 Oversized / bloat

- `trader_wallet_event_202612` indexes total 320 MB on a 132 MB heap (2.4×), dominated by two dedup indexes (125 + 45 MB) plus 92 + 64 MB.
- Historical contract baseline reported much larger sizes (9.8 GB dedup index); current v3 is small (audit §6.1). Do not size from historical numbers.

### 3.3 Write amplification

- `mark_snapshot` is rewritten for all coins every 30 s (see 03 §11) on top of an 88.6% HOT ratio.
- `trader_registry` has 0% HOT with 202,413 updates and ~19% dead tuples, indicating index coverage on updated columns / default fillfactor.
- `trader_sync_state` has 0% HOT with 7,225 updates.

### 3.4 Indexes preventing HOT updates

- Likely candidates: indexes that include frequently updated columns, or low fillfactor. Exact index definitions on `trader_registry`/`trader_sync_state` were not captured in this audit; confirm with `pg_indexes`/`pgstattuple` (extension available, not installed) before changing. Autovacuum tuning (DB-012, doc 02/03) is the companion task.

## 4. Deduplication index design (md5 hash) — validation (DB-020)

- Design: unique index on `((md5(dedup_key)), occurred_at)`; `dedup_key` text column stays stored and reversible (D5). PK `(id, occurred_at)` kept (D6).
- Conflict target in code: `ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING` (`fills.go:547`).
- Collision pre-check (must return 0 rows before any drop):
  - `SELECT 1 FROM trader_wallet_event GROUP BY md5(dedup_key), occurred_at HAVING count(*) > 1 LIMIT 1;` (per partition or parent).
- Collision probability is negligible for 128-bit md5 over ~50 M rows, but the pre-check is mandatory and aborts the migration on any collision (contract §9).
- Validation steps:
  1. Run the collision pre-check on every `trader_wallet_event_YYYYMM` partition.
  2. Build the expression unique index on a staging PG16 instance and verify `ON CONFLICT` inference with the exact syntax.
  3. Verify duplicate insert behaviour under concurrency and parity with the old text index.
  4. Compare index size and scan counts after a representative workload (DB-009).
- Fallback (only if expression `ON CONFLICT` is rejected): add `dedup_hash BYTEA` (16-byte md5 digest, app-written) with unique `(dedup_hash, occurred_at)`, keep `dedup_key` text, and record in checkpoint.

## 5. Proposed index actions

### 5.1 DB-003 — Drop legacy dedup index

- **Current problem:** migration 000073 is a no-op because it uses the wrong constraint/index name; the 125 MB legacy unique index `dedup_key_occurred_at_key` remains with 0 scans, duplicating the md5 index.
- **Evidence:** audit §5.6, §6.2; migration 000073 lines 7–10; `fills.go:547`.
- **Root cause:** name mismatch between migration (`trader_wallet_event_dedup_key_occurred_at_key`) and production (`dedup_key_occurred_at_key`); deployed BE conflict target is already the hash expression.
- **Proposed solution:** migration 000076 drops the legacy dedup constraint transactionally via a PL/pgSQL `DO $$` block: matches the unique constraint/index by column set (`dedup_key`, `occurred_at`) through `pg_constraint`/`pg_index`, with `lock_timeout='2s'`/`statement_timeout='30s'` and retry on lock contention. Down migration recreates it as `dedup_key_occurred_at_key`. Name drift note: production name `dedup_key_occurred_at_key` differs from repo's earlier `trader_wallet_event_dedup_key_occurred_at_key`. DB-014 detached cleanup is independent.
- **Affected files/objects:** `migrations/000076_*`, `trader_wallet_event` partitions.
- **Expected impact:** reclaim ~125 MB per current partition; lower write/index maintenance cost.
- **Complexity:** Low–Medium.
- **Risks/trade-offs:** dropping a unique index removes a constraint; must never run a binary whose conflict target lacks its unique index. Rollback must recreate the old index first.
- **Dependencies:** DB-020 validation; DB-009 measurement; BE deploy ordering (contract §8).
- **Testing:** integration duplicate-insert parity; migration up/down; EXPLAIN of insert plan.
- **Acceptance criteria:** legacy index absent; md5 unique present; duplicate behaviour unchanged; no regression in integration/e2e.
- **Rollback:** recreate legacy unique index concurrently, then revert BE.
- **Priority:** P1.

### 5.2 DB-010 — Unused index cleanup

- **Current problem:** several indexes have 0 scans but are still maintained on every write, adding WAL and vacuum cost.
- **Evidence:** audit §5.6 (`venue_id_wallet_address_occurred_idx` 64 MB, 0 scans); contract §5.3 candidates (`idx_trader_sync_state_scan`, `idx_trader_sync_state_error_due`, `trader_trades (venue_id, market, closed_at DESC)`).
- **Root cause:** indexes added for speculative/old query paths; usage not re-evaluated.
- **Proposed solution:** keep the architect decision: retain `md5` unique + `venue+wallet+coin+occurred+id`; drop only indexes proven unused after ≥72 h of `pg_stat_statements` evidence plus `EXPLAIN (ANALYZE, BUFFERS)` and a benchmark. Use `DROP INDEX CONCURRENTLY`; one migration per index with a down migration recreating it concurrently.
- **Affected files/objects:** migrations for each candidate; `trader_wallet_event`, `trader_sync_state`, `trader_trades`.
- **Expected impact:** reduced index maintenance, WAL, and storage; reclaim ~64 MB+ per candidate.
- **Complexity:** Medium.
- **Risks/trade-offs:** dropping a needed index causes query regression; proof gate (D9) and down migration mitigate.
- **Dependencies:** DB-002 (`pg_stat_statements`), DB-009 (benchmark), ≥72 h evidence window.
- **Testing:** EXPLAIN before/after for `ListSyncBatch`, activity/alerts queries, trade queries; benchmark p95.
- **Acceptance criteria:** no p95 regression > 10%; EXPLAIN confirms acceptable plans; down migration tested.
- **Rollback:** recreate index concurrently via down migration.
- **Priority:** P2.

## 6. Query audit (DB-011)

### 6.1 Missing partition key

Queries on partitioned tables that omit the partition key (`filled_at` / `occurred_at`) and therefore cannot prune partitions:

| Location | Query | Missing key |
|---|---|---|
| `internal/trader/fills.go:364-370` | `LoadBufferFillsByMarket` | `filled_at` range |
| `internal/trader/fills.go:389-398` | `WalletEventAggregates` | `occurred_at` (aggregates all history) |
| `internal/trader/fills.go:553-557` | `DeleteWalletEventsForMarket` | `occurred_at` range |
| `internal/trader/wallet_event_projector.go:108-114` | `loadWalletBufferFills` | `filled_at` range |
| `internal/trader/wallet_event_projector.go:213-218` | `DELETE trader_wallet_event` (rebuild) | `occurred_at` range |
| `internal/trader/wallet_event_projector.go:335-341` | `loadBufferFillsByMarketQ` | `filled_at` range |
| `internal/trader/backfill.go:64-68` | wallet_event aggregates per wallet | `occurred_at` bound |
| `internal/trader/backfill.go:104-108` | fill_buffer scan per wallet | `filled_at` bound |
| `internal/tradergroup/activity.go:162-167` | group wallet-event activity | `occurred_at` bound |

### 6.2 N+1, SELECT *, sorts, pagination

- No row-by-row N+1 pattern was identified in the audited files; `activity.go` issues a bounded set of batched queries per request and filters/sorts in Go (`activity.go:349-391`).
- `SELECT *` is not used in the audited repository queries; columns are enumerated.
- Sorts: `ListTrades` uses DB-side keyset pagination on `(closed_at DESC, market ASC, opened_at ASC)` (`repository.go:948-958`); `ListAllTrades` returns all retained rows for in-memory sort (`repository.go:981-1003`), bounded by 15-day retention.
- `activity.go` sorts all events in memory (`activity.go:370-376`) and paginates by cursor in Go; acceptable only because the result set is bounded by membership and retention.

### 6.3 Proposed fix (DB-011)

- Add time bounds where the caller has them (partition key) without changing results:
  - `LoadBufferFillsByMarket`/`loadBufferFillsByMarketQ`: add optional `from`/`to` parameters and push them into the WHERE clause.
  - `DeleteWalletEventsForMarket` and the rebuild DELETE: scope by the affected market's occurred_at range when known; otherwise keep the full delete (correctness first).
  - `WalletEventAggregates`: keep full history (net position requires it) but document that partition pruning is unavailable; consider a materialized/summary table only if measured.
  - Backfill queries: bound by the backfill window already computed by the caller.
  - Activity: push `occurred_at` bounds from `f.From`/`f.To` into SQL instead of filtering in Go.
- Validate with `EXPLAIN (ANALYZE, BUFFERS)` that partitions are pruned.

- **Affected files/objects:** `internal/trader/fills.go`, `internal/trader/wallet_event_projector.go`, `internal/trader/backfill.go`, `internal/tradergroup/activity.go`, `internal/trader/repository.go`.
- **Expected impact:** fewer partitions scanned; lower IO and latency on hot queries.
- **Complexity:** Medium.
- **Risks/trade-offs:** signature changes (internal callers must be updated); incorrect bounds could drop data; keep correctness-first defaults.
- **Dependencies:** DB-002 (measurement), DB-009 (benchmark).
- **Testing:** unit tests for bound handling; integration EXPLAIN/pruning checks; regression tests for activity pagination.
- **Acceptance criteria:** bounded queries show partition pruning in EXPLAIN; no result changes; p95 no regression.
- **Rollback:** revert the commit.
- **Priority:** P2.

## 7. BRIN vs. B-tree, composite ordering, partial indexes

- **BRIN:** deferred (out of scope v1.0 per contract). BRIN suits large, append-only, time-correlated tables but gives poor point lookups; B-tree remains the default for venue/wallet/coin lookups.
- **Composite ordering:** align index column order with the dominant filter+sort keys (`venue_id, wallet_address, coin, occurred_at` for events; `venue_id, wallet_address, market, filled_at, exchange_tid` for fills). The md5 unique index is retained as the dedup authority.
- **Partial indexes:** consider only for low-cardinality hot predicates (e.g., error-due sync state) if `pg_stat_statements`/EXPLAIN prove a benefit; not added without evidence. BRIN additions are deferred.

## 8. Index build strategy

- Use `CREATE INDEX CONCURRENTLY` / `DROP INDEX CONCURRENTLY` to avoid long exclusive locks; note golang-migrate runs migrations in a transaction, so CONCURRENTLY may require a non-transactional migration or a manual ops step.
- Build/drop per partition where possible; for partitioned parents, use `ON ONLY` + per-partition builds + `ATTACH` as needed.
- Run in a low-traffic window for anything that cannot be concurrent.
- Validate before/after with row counts, duplicate checks, EXPLAIN, and a benchmark; keep `_old` tables until Phase 4 verification.
- Every change has a down migration recreating the index concurrently.

## 9. Proposed changes (full subsections)

### 9.1 DB-003 — Legacy dedup index (see §5.1)

Already specified in §5.1 with all required subsections.

### 9.2 DB-010 — Unused indexes (see §5.2)

Already specified in §5.2 with all required subsections.

### 9.3 DB-011 — Queries missing partition key (see §6.3)

Already specified in §6.3 with all required subsections.

### 9.4 DB-020 — Dedup design validation (see §4)

- **Current problem:** The md5-based dedup design is in use but its safety preconditions (collision-free data, expression `ON CONFLICT` inference on partitioned tables) are not yet verified on PG16; the legacy text index is still present as a fallback.
- **Evidence:** §4 (collision pre-check, validation steps); audit §5.6 (`md5_occurred_at_idx` 45 MB, 503,858 scans; legacy `dedup_key_occurred_at_key` 125 MB, 0 scans); `fills.go:547`; migration 000072/000073 drift (audit §6.2).
- **Root cause:** The design depends on an expression unique index and 128-bit md5; collisions are theoretically possible and `ON CONFLICT` inference against a partitioned expression index must be confirmed before the legacy index is dropped.
- **Proposed solution:** Run the collision pre-check on every `trader_wallet_event_YYYYMM` partition; build the expression unique index on a staging PG16 instance and verify `ON CONFLICT` inference with the exact syntax; verify duplicate-insert behaviour under concurrency and parity with the old text index; compare index size/scan counts after a representative workload (DB-009). If expression `ON CONFLICT` is rejected, fall back to a `dedup_hash BYTEA` (16-byte md5 digest, app-written) unique on `(dedup_hash, occurred_at)` while keeping `dedup_key` text, and record the decision in a checkpoint.
- **Affected files/objects:** `migrations/000072_*`, `migrations/000073_*`, `trader_wallet_event` partitions, `internal/trader/fills.go`.
- **Expected impact:** Confirms the md5 dedup authority and unblocks safe removal of the legacy 125 MB index; avoids data-integrity risk from an unverified conflict target.
- **Complexity:** Low–Medium.
- **Risks/trade-offs:** Expression `ON CONFLICT` may not infer on a partitioned index; a collision, however unlikely, would block the migration; migration-name drift must be reconciled with production.
- **Dependencies:** DB-009 (measurement); DB-002 (evidence); DB-003 (gated on this validation); BE deploy ordering (contract §8).
- **Testing strategy:** Collision pre-check (expect 0 rows); staging build of the expression index; concurrency duplicate-insert parity; `EXPLAIN` of the insert plan; migration up/down.
- **Acceptance criteria:** 0 collisions across all partitions; `ON CONFLICT` inference verified on staging PG16; md5 unique index remains unique; result documented before DB-003 runs.
- **Rollback:** Retain the legacy index until validation passes; if the fallback is adopted, implement `dedup_hash` and keep both constraints until parity is confirmed.
- **Priority:** P1.

## 10. Open items

- Confirm the production index names against `pg_indexes` (deploy drift between migration names and production names).
- Run the DB-020 collision pre-check on all `trader_wallet_event` partitions.
- Validate expression `ON CONFLICT` inference on staging PG16.
- Collect ≥72 h of `pg_stat_statements` evidence before any DB-010 drop (DB-002).
- Decide which DB-011 signature changes are acceptable given internal callers.
- Confirm CONCURRENTLY feasibility under golang-migrate (non-tx migration support).