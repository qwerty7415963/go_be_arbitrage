# 06 — Partitioning and Retention

**Date:** 2026-12-27  
**Scope:** Partitioning layout, partition automation, retention execution, and archive evaluation for `go_be_arbitrage`. No code, migration, or production state was changed.  
**Companion:** `01-current-system-audit.md`, `02-database-configuration.md`, `05-autovacuum-and-wal.md`.  
**Task IDs:** DB-014 (partition pre-creation & retention), DB-017 (partition granularity), DB-018 (archive evaluation).  

## 1. Current partitioning

Source: `pg_inherits` / `pg_class` on 2026-12-27 and migrations 000054, 000074.

| Table | Partitioning | Partition count | Range |
|---|---|---:|---|
| `trader_wallet_event` | monthly RANGE on `occurred_at` | 13 | 202602 … 202702 |
| `trader_trades` | monthly RANGE on `closed_at` | (monthly, per 000054) | not separately counted in audit |
| `trader_fill_buffer` | weekly RANGE on `filled_at` (ISO week, Monday UTC) | 54 | 2025w52 … 2026w53 |
| `trader_fill_buffer_old` | legacy monthly (kept after 000074) | retained | pre-swap table |

- `trader_wallet_event` and `trader_trades` remain monthly by contract (out of scope to change in v1.0; see `plans/pg-write-optimization/contract.md` §1.3).
- `trader_fill_buffer` moved from monthly (000054) to weekly (000074) for 14-day retention with partition drops instead of row deletes.
- Partition parents (`trader_wallet_event`, `trader_trades`, `trader_fill_buffer`) are 0-byte artifacts with XID age 2,147,483,647 (artifact of the partitioned-table swap); real children carry the data.

## 2. Partition sizes and growth

Source: `pg_total_relation_size` on 2026-12-27.

### 2.1 `trader_wallet_event` (monthly)

| Partition | Total size |
|---|---:|
| `trader_wallet_event_202612` | 452 MB (heap 132 MB, indexes 320 MB) |
| `trader_wallet_event_202611` | 123 MB |
| `trader_wallet_event_202610` | 79 MB |
| `trader_wallet_event_202609` | 34 MB |
| `trader_wallet_event_202608` | 21 MB |
| `trader_wallet_event_202607` | 15 MB |

Inserts on `202612`: 503,857; dead tuples 304. Indexes on `202612`: `dedup_key_occurred_at_key` (legacy unique, 125 MB, 0 scans), `venue_id_wallet_address_coin_occ_idx` (92 MB, 1,642 scans), `venue_id_wallet_address_occurred_idx` (64 MB, 0 scans, candidate drop DB-010), `md5_occurred_at_idx` (unique, 45 MB, 503,858 scans, keep).

### 2.2 `trader_fill_buffer` (weekly)

| Partition | Total size |
|---|---:|
| `fill_buffer_2026w52` | 78 MB (heap 41, idx 38) |
| `fill_buffer_2026w51` | 36 MB |
| `fill_buffer_2026w50` | 21 MB |
| `fill_buffer_2026w49` | 22 MB |

Inserts: w52 277,295, w51 125,648, w50 71,991, w49 77,894. Dead tuples: 0 on w52.

### 2.3 Growth observations

- `trader_wallet_event` grows roughly 4–5× month over month in the current window (15 MB → 452 MB from July to December), dominated by index size (320 MB of 452 MB in December).
- `trader_fill_buffer` weekly size is bounded by the 14-day retention window; total retained fill_buffer ≈ 3–4 weeks × ~50 MB ≈ 150–200 MB, vs the historical 20 GB monthly baseline.
- The current instance is small (single largest table 452 MB); do not size from the historical baseline (20 GB fills, 35 GB events). Revisit when volumes approach those levels.

## 3. Partition pruning effectiveness

Partition pruning requires the partition key to appear in the query predicate. The following read paths omit the partition key and therefore scan every partition of the parent.

| Location | Query | Missing key | Impact |
|---|---|---|---|
| `internal/trader/fills.go:364-370` `LoadBufferFillsByMarket` | `WHERE venue_id, wallet_address, market` (no `filled_at`) | `filled_at` | scans all fill_buffer weeks |
| `internal/trader/fills.go:389-398` `WalletEventAggregates` | `WHERE venue_id, wallet_address, coin` (no `occurred_at`) | `occurred_at` | scans all wallet_event months |
| `internal/trader/wallet_event_projector.go:108-114` `loadWalletBufferFills` | `WHERE venue_id, wallet_address` (no `filled_at`) | `filled_at` | scans all fill_buffer weeks |
| `internal/trader/wallet_event_projector.go:213-218` (incremental path) | similar (no time bound) | `filled_at` / `occurred_at` | scans all partitions |
| `internal/trader/wallet_event_projector.go:335-341` | state update path (no time bound) | `occurred_at` | scans all wallet_event months |
| `internal/trader/backfill.go:64-68, 104-108` | backfill reads without time bound | `filled_at` / `occurred_at` | scans all partitions |
| `internal/tradergroup/activity.go:162-167` | `WHERE (venue_id, wallet_address) IN (...) AND event_type IN (...)` (no time bound) | `occurred_at` | scans all wallet_event months for group activity |

These are tracked as DB-011 (partition-key queries). Until fixed, partition pruning cannot take effect on the hottest read paths, and dropping old partitions still speeds up these queries only when the dropped partitions are gone entirely (which retention does). Adding a time bound (e.g. last N days matching the retention window) restores pruning without changing result semantics for in-window data.

## 4. Partition creation automation

### 4.1 Current mechanism

- On-write ensure: `ensureTraderPartition` / `ensureTraderWeeklyPartition` (`internal/trader/partitions.go`) create the monthly/weekly partition covering a given timestamp on demand. They are called from `UpsertBufferFills`, `UpsertWalletEventsBatch`, and `ReplaceTradesForDay`.
- In-process cache: `partitionCache map[string]struct{}` guarded by `partitionMu` (`repository.go:21-25`, `partitions.go`) caches positive results per `(table, period)` so repeated writes do not hit the DB. Cache is lost on process restart.
- Retention-side ensure: `RetentionService.EnsureTraderPartitions` (`internal/storage/partitions.go:40-69`) creates current + next period for each partitioned table. It is invoked from `RunFullCleanup` on the 24 h ticker (`internal/app/app.go:581, 635, 656`).
- Concurrent-create tolerance: both paths use `CREATE TABLE IF NOT EXISTS … PARTITION OF …` and re-check existence on error.

### 4.2 Gaps

1. **No startup pre-creation.** Partitions for the current/next period are created lazily on the first write or on the first 24 h cleanup tick. A burst of writes into a brand-new period (month/week boundary) can race on `CREATE TABLE` and surface `no partition of relation …` errors (observed in logs per checkpoints).
2. **No future-period pre-creation beyond +1 month / +2 weeks.** `EnsureTraderPartitions` creates only current + next. A backfill or a clock skew into a later month/week fails until the on-write path creates it.
3. **Cache is process-local.** After a restart the cache is cold; the first write to every in-retention period pays a DB existence check. Not incorrect, just latency.
4. **No advisory lock.** Concurrent creators rely on `IF NOT EXISTS` + error handling; safe but noisy.
5. **fill_buffer weekly has no 2027 partitions yet** beyond 2026w53. At the year boundary, new weeks must be created before writes land in them.
6. **trader_fill_buffer_old still present** (legacy monthly, kept after 000074). Must be dropped in Phase 4 after verification; until then it occupies disk and can confuse partition inventories.

## 5. Retention policy

### 5.1 Current execution

- `RetentionService.RunFullCleanup` (`internal/storage/retention_service.go:228-296`) runs on a 24 h ticker (`internal/app/app.go:581, 656`).
- Partitioned tables: `EnsureTraderPartitions` then `DropTraderPartitionsOlderThan` for `trader_fill_buffer` (14 d), `trader_trades` (30 d), `trader_wallet_event` (30 d). Drop is by whole partition whose upper bound ≤ cutoff.
- Row-level DELETEs still run for `trader_wallet_event` (`CleanupTraderWalletEvent`, `retention_service.go:205-213`) and `trader_trades` (`CleanupTraderTrades`) as a boundary fallback for rows in a partition that straddles the cutoff.
- `trader_fill_buffer` row DELETE (`CleanupTraderFillBuffer`) is retained as an API method but is not invoked by `RunFullCleanup` in weekly mode (Phase 3).
- Other tables use row-level DELETE by age (market data 7–30 d, daily/equity 400 d, group alerts 365 d, position snapshots 400 d, dead-trader prune 30 d).

### 5.2 Retention windows (defaults)

| Table / data | Window | Method |
|---|---|---|
| `trader_fill_buffer` | 14 d (retained age 14–21 d due to weekly drop) | partition drop |
| `trader_trades` | 30 d | partition drop + row DELETE fallback |
| `trader_wallet_event` | 30 d | row DELETE (partition drop attempted but monthly boundaries rarely align) |
| `trader_daily_stats`, `trader_market_daily_stats`, `trader_equity_daily` | 400 d | row DELETE |
| `trader_equity_intraday` | 14 d | row DELETE |
| `trader_position_snapshot_daily` | 400 d | row DELETE |
| raw market events | 7 d | row DELETE |
| market trades / tickers | 30 d | row DELETE |
| funding rates / system events | 90 d | row DELETE |
| group alert events | 365 d | row DELETE |

### 5.3 Gaps

- `trader_wallet_event` retention is still row-level DELETE on a 452 MB table with 320 MB of indexes; monthly partition drops rarely remove a whole month because the 30 d window straddles two months. This is the largest remaining delete churn.
- `DropTraderPartitionsOlderThan` only drops partitions whose upper bound ≤ cutoff; a partition straddling the cutoff is left for row DELETE (D7 boundary fallback). This is correct but means the row DELETE can never fully retire for monthly tables.
- No archive step: dropped partitions are `DROP TABLE`'d, data is gone. If historical analysis is later needed, it must be reconstructed from backups.
- `RetentionResult.TraderFillBuffer` reports deleted rows, not dropped partitions; accounting for partition drops is not folded into the result (noted in code comments).

## 6. Data lifecycle classification

| Class | Tables / data | Retention | Notes |
|---|---|---|---|
| Hot operational | `trader_registry`, `trader_sync_state`, `mark_snapshot`, `trader_position_summary`, `trader_leaderboard_ref` | indefinite (registry pruned when dead) | Small, frequently updated; must stay in Postgres |
| Reconstructable staging | `trader_fill_buffer` | 14–21 d | Staging for projection; can be re-fetched/backfilled from the exchange; partition drop is safe |
| Recent event history | `trader_wallet_event` | 30 d | Needed for incremental projection and activity/alerts; high volume |
| Recent trade history | `trader_trades` | 30 d | Needed for period metrics and activity |
| Historical aggregates | `trader_daily_stats`, `trader_market_daily_stats`, `trader_equity_daily`, `trader_period_metrics` | 400 d | Compact; keep in Postgres for fast reads |
| Intraday samples | `trader_equity_intraday` | 14 d | High frequency, low value after aggregation |
| Market data | `raw_market_events`, `market_trades`, `market_tickers`, `funding_rates` | 7–90 d | Re-fetchable from exchanges |
| Alerts / audit | `group_alert_events`, `system_events` | 90–365 d | Low volume; keep for audit |
| Archived (candidate) | anything older than its window | n/a | Candidate for Parquet/object storage (DB-018) |

## 7. Archive evaluation (DB-018) — P2, deferred

### 7.1 Position

Archiving (Parquet / object storage) is **not justified today**. Current data volumes are small (largest table 452 MB) and the instance has 368 GB free. The historical baseline (20 GB fills, 35 GB events) described a different, much larger instance that no longer exists. Implementing archive now would add complexity without measurable benefit.

### 7.2 When to revisit

Revisit only with measurable justification, any of:
- A single partition or table exceeds a threshold that hurts backup/restore or maintenance (e.g. > 10 GB sustained, or backup window > 1 h).
- Compliance or analytics requires retaining data beyond the current windows (e.g. > 400 d of equity history).
- Storage cost becomes a constraint (disk > 80% used).
- A consumer needs historical data that the retention policy now drops, and cannot reconstruct it.

### 7.3 Candidate approach (if triggered)

- Format: Parquet (columnar, compressed) in object storage (S3-compatible), one file per partition/month, with the same column schema as the source table.
- Pipeline: on partition drop, export the partition to Parquet before `DROP TABLE` (or as a separate scheduled job), verify row counts and checksums, then drop.
- Read path: analytics-only via DuckDB/Athena/Trino; not the application hot path. The application never reads archive.
- Integrity: keep a manifest (partition name, row count, min/max time, checksum) in Postgres or object storage.
- Retention of archive: separate, longer policy (e.g. 2–7 years) governed by compliance, not by the operational windows.

### 7.4 Risks / trade-offs

- Archive adds a failure mode: if export fails, either the drop is blocked (data retained, defeating retention) or data is lost. Requires robust verification.
- Adds operational burden (manifest, restore drills, schema evolution).
- Double storage during transition (partition + archive) until the drop succeeds.

### 7.5 Recommendation

Defer. Re-evaluate at the next quarterly review or when any trigger in §7.2 is met. Do not implement speculative archive infrastructure.

## 8. Proposed changes

### 8.1 DB-014 — Partition pre-creation and retention (implemented)


**Current problem:** Partitions are created lazily on first write or on the 24 h cleanup tick; no startup pre-creation; no future-period coverage beyond +1 month/+2 weeks; cache is process-local; `trader_fill_buffer_old` is still present. `trader_wallet_event` retention is still row-level DELETE on a 452 MB table.  
**Evidence:** §4.2, §5.1, §5.3; `internal/trader/partitions.go`, `internal/storage/partitions.go:40-69`, `internal/storage/retention_service.go:228-296`, `internal/app/app.go:581,635,656`.  
**Root cause:** Automation was built for on-demand safety, not for proactive coverage; retention for monthly tables cannot drop a whole month on a 30 d window.  
**Proposed solution:**
1. Call `RetentionService.EnsureTraderPartitions` at application startup (and on a daily ticker, not only the 24 h cleanup tick) to pre-create current + next +2 periods for all three partitioned tables. For `trader_fill_buffer`, pre-create current + next 4 weeks to cover backfill and clock skew.
2. Raise future-period coverage in `EnsureTraderPartitions` from +1 month to +2 (or +3) months for monthly tables; from +1 week to +4 weeks for weekly.
3. Add a lightweight advisory lock (or rely on `CREATE TABLE IF NOT EXISTS` + existence re-check, already present) to avoid noisy concurrent creates at period boundaries; document which path is used.
4. Drop `trader_fill_buffer_old` in a Phase 4 migration after verification (with a down migration recreating it from the parent if needed).
5. For `trader_wallet_event`, keep row-level DELETE for now (monthly partition drops cannot align with a 30 d window); add a measurement gate: if the table exceeds a threshold (e.g. 5 GB) or delete churn exceeds a threshold, evaluate moving to weekly partitioning as a contract change (DB-017).
6. Fold partition-drop counts into `RetentionResult` (or a separate `PartitionsDropped` field) so retention reporting is consistent.

**Affected files/objects:** `internal/storage/partitions.go`, `internal/storage/retention_service.go`, `internal/app/app.go` (startup + ticker), migration to drop `trader_fill_buffer_old`, `docs/TESTPLAN.md`.  
**Expected impact:** Fewer `no partition of relation` errors at period boundaries; lower tail latency on first write into a new period; consistent retention reporting.  
**Complexity:** Medium.  
**Risks/trade-offs:** Startup pre-creation adds a DB round-trip at boot (bounded, idempotent). Dropping `trader_fill_buffer_old` is irreversible without a backup; keep until Phase 4 verification.  
**Dependencies:** DB-008 (deploy traceability) for coordinating the startup change; DB-017 for granularity decisions.  
**Testing strategy:** Unit tests for `EnsureTraderPartitions` (current/next/future periods, weekly naming); integration tests for pre-creation on an empty DB; migration up/down for dropping `_old`; retention reporting tests.  
**Acceptance criteria:** Startup creates all in-retention and +2/+4 future periods with zero errors; no `no partition of relation` errors over a 7-day window; `_old` dropped only after verification.  
**Rollback:** Revert the startup call and ticker change; re-create `_old` from the parent if it was dropped (restore from backup if not).  
**Priority:** P1.

### 8.2 DB-017 — Partition granularity

**Current problem:** `trader_fill_buffer` is weekly (changed from monthly in 000074); `trader_wallet_event` and `trader_trades` are monthly. The choice of granularity is implicit and undocumented. Monthly `trader_wallet_event` partitions cannot be dropped on a 30 d retention window, so retention stays row-level DELETE.  
**Evidence:** §1, §5.3; `migrations/000054`, `migrations/000074`; `plans/pg-write-optimization/contract.md` §1.3 (no partition-scheme change for wallet_event/trades in v1.0).  
**Root cause:** Granularity was chosen per table during Phase 3 without a documented decision rule; the retention interaction was not fully resolved for monthly tables.  
**Proposed solution:** Adopt an explicit decision rule and document it; do not change schemes in v1.0.

Decision rule:
- **Weekly** partitions when (a) retention window < 30 d, (b) write volume is high and partition drop is the primary retention mechanism, and (c) retained age of 14–21 d is acceptable. Applies today to `trader_fill_buffer` (weekly).
- **Monthly** partitions when retention window ≥ 30 d or reads frequently span multi-week ranges and planning overhead must be bounded. Applies today to `trader_wallet_event` (monthly, 30 d) and `trader_trades` (monthly, 30 d).
- Current scheme: `trader_wallet_event` monthly, `trader_trades` monthly, `trader_fill_buffer` weekly (000074). No partition-scheme change in v1.0; this decision is recorded only.
- Re-evaluate `trader_wallet_event` to weekly only if: (a) table > 5 GB, (b) row-level DELETE churn > 100k rows / 24 h sustained, or (c) a contract amendment approves the change. Required evidence: DB-009/DB-013 measurements (table size, DELETE churn over ≥ 24 h). Any change needs a new migration, a maintenance window, and a contract version bump; track as a future amendment if triggers are hit.
- Late/out-of-order inserts: the on-write `ensure*Partition` path creates partitions for arbitrary past periods, including attaching/recreating a partition after retention dropped it. Retention never drops a partition whose upper bound > cutoff. For monthly tables, row-level DELETE handles straddling months (rows older than the cutoff inside a retained partition); detached empty tables are dropped and recreated by DB-014 logic.

**Affected files/objects:** `docs/database-optimization/06-partitioning-and-retention.md` (this doc), `internal/trader/partitions.go`, `internal/storage/partitions.go`; future contract amendment if changed.  
**Expected impact:** Documented, defensible granularity; no behaviour change in v1.0.  
**Complexity:** Low (documentation + no code).  
**Risks/trade-offs:** Deferring the wallet_event granularity decision leaves row-level DELETE churn in place; mitigated by the measurement gate and the DB-018 archive evaluation.  
**Dependencies:** Contract amendment for any scheme change; DB-014 for pre-creation.  
**Testing strategy:** n/a for documentation; any future change needs migration up/down + pruning `EXPLAIN` evidence.  
**Acceptance criteria:** Granularity rule documented; no partition-scheme change shipped under this task in v1.0.  
**Rollback:** n/a.  
**Priority:** P2.

### 8.3 DB-018 — Archive evaluation

- **Current problem:** No archive exists; partitions are dropped and data is gone; historical analysis beyond retention windows would require reconstruction from backups.
- **Evidence:** §7.1–§7.5; §6 (lifecycle); current volumes (largest table 452 MB) and 368 GB free disk.
- **Root cause:** Archiving is not justified at current scale; implementing it now would add complexity without measurable benefit.
- **Proposed solution:** Defer. If a trigger in §7.2 is met, export the partition to Parquet in object storage before `DROP TABLE`, verify row counts and checksums, keep a manifest, and provide analytics-only access (DuckDB/Athena/Trino). Requires a contract amendment, migration, and verified export before any drop.
- **Affected files/objects:** Future export pipeline/migration; object storage; manifest (Postgres or object storage); `retention_service.go` drop path.
- **Expected impact:** None in this cycle; future compliance/analytics capability only if triggered.
- **Complexity:** Low now (deferred); Medium–High if implemented.
- **Risks/trade-offs:** Export failure modes (blocked drop vs. data loss), double storage during transition, operational burden (manifest, restore drills, schema evolution).
- **Dependencies:** DB-014 (retention), DB-017 (granularity decision), contract amendment, storage budget approval.
- **Testing strategy:** Archive/restore drills; row-count and checksum verification; manifest validation; retention reporting tests.
- **Acceptance criteria:** No implementation until a §7.2 trigger is met; if implemented, export verified before drop, manifest present, restore tested, contract updated.
- **Rollback:** Retain partitions until export is verified; revert the migration if export fails.
- **Priority:** P2 (deferred).

## 9. Open items

- Decide whether `trader_wallet_event` should move to weekly partitioning (DB-017) — gated on size/delete-churn thresholds and a contract amendment.
- Approve dropping `trader_fill_buffer_old` after verification (DB-014).
- Add `occurred_at` / `filled_at` / `closed_at` bounds to the queries in §3 (DB-011) so partition pruning takes effect.
- Confirm retention reporting includes dropped partitions (DB-014).
- No destructive or infra changes were made during this audit.