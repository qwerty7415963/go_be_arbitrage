# 03 — Ingestion Optimization

**Date:** 2026-12-27  
**Scope:** Go ingestion write path (`internal/trader`, `internal/copytrade`, `internal/tradergroup`) and benchmark baseline. No code/migration/production changes were made by this document.  
**Companion:** `01-current-system-audit.md`, `02-database-configuration.md`.  
**Task IDs:** DB-005 (ingestion reliability), DB-006 (MarkStore), DB-007 (unnecessary writes), DB-009 (benchmark baseline), DB-016 (reliability/recovery tests).  
**Status note:** Phase 2/3 code is in the working tree but uncommitted (per `plans/pg-write-optimization/checkpoints.md`). DB-005 reliability changes are implemented in the working tree (retry wrapping + counters, in-batch event dedup, drain/shutdown flush with `Done()`/`DrainTimeout` default 10s, metrics fields); durable write queues, dead-letter table, and block-with-timeout durable writes remain deferred to P2 (§13.5). Facts below are from the audited repo state; deployed-image provenance is unverified (DB-008).

## 1. Current ingestion implementation

### 1.1 Buffer fills — `UpsertBufferFills`

- File: `internal/trader/fills.go:54-166`.
- `UpsertBufferFills` (`fills.go:54-87`): ensures one partition per distinct ISO week (`weekKey`, `ensureTraderWeeklyPartition`), then processes input in chunks of `batchChunkSize = 500` (`fills.go:35, 74-86`).
- `upsertBufferFillsChunk` (`fills.go:89-166`): opens one transaction per chunk, builds parallel slices, executes a single `INSERT ... SELECT FROM UNNEST(...) ON CONFLICT (venue_id, wallet_address, market, exchange_tid, filled_at) DO NOTHING RETURNING market, exchange_tid, filled_at`, commits, and reconstructs the list of newly inserted fills preserving input order with a `bufferFillKey` dedup map (`fills.go:44-52, 133-165`).
- Callers: `SyncWallet` stages venue fills (`internal/trader/sync.go:480`); reconstruction loads them via `LoadBufferFills`/`LoadBufferFillsByMarket`.

### 1.2 Wallet events — `UpsertWalletEventsBatch`

- File: `internal/trader/fills.go:456-550`.
- Parses variadic args (`parseUpsertWalletEventsBatchArgs`, `fills.go:628-649`), resolves venue/address from the first event if missing, ensures monthly partitions once per batch (`ensureWalletEventPartitions`, `fills.go:485-498`), then chunks at 500 rows with one transaction per chunk (`upsertWalletEventsChunkTx`, `fills.go:500-510`).
- The chunk statement (`upsertWalletEventsChunk`, `fills.go:512-550`) UNNESTs coin/event_type/size_delta/price/realized_pnl/occurred_at/dedup_key and inserts with `ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING`.
- Single-row wrapper: `UpsertWalletEvent` (`fills.go:208-238`) builds one `WalletEventInput` and delegates to the batch.
- Callers: `ProjectWalletEvents` (`internal/trader/wallet_event_projector.go:133-144`) and `ProjectWalletEventsIncremental` (`wallet_event_projector.go:156-175`).

### 1.3 Scheduling and workers

- `SyncService` (`internal/trader/sync.go:244-273`): options, worker pool, intervals, canary percent. `DefaultSyncOptions` sets `Workers: 1` (`sync.go:81`); production is configured to 4 workers per audit (`internal/app/app.go:579`).
- `SyncAll` (`sync.go:1221-1245`): lists a candidate batch (`ListSyncBatch`), selects due wallets (`selectDueBatch`), runs `fanOutAbort` with the configured worker count and a rate-limit circuit breaker (`RateLimitAbortAfter`, default 10).
- `SyncWallet` (`sync.go:425-604`): fetch → `UpsertBufferFills` → incremental/full event projection → recompute affected days → recalc periods → portfolio/positions → final state write. Deadlock retry is applied around projection, recompute, positions, and equity writes; DB-005 now wraps each `UpsertBufferFills` chunk and MarkStore persist in `retryDeadlock` and counts retries/exhaustion (`sync_write_retries_total`, `sync_write_retry_exhausted_total`).
- `Start` (`sync.go:1298-1360`): runs once, then ticks until `ctx.Done()`; DB-005 adds shutdown drain: in-flight pass finishes under a decoupled worker ctx bounded by `opts.DrainTimeout` (default 10s), logs drained/remaining, and closes `Done()`.
- `WSHarvest` queue: capacity 4096 with drop + count (audit §4.3). Not re-read here; treat as the only existing backpressure reference.

### 1.4 MarkStore

- File: `internal/copytrade/mark.go`.
- `Refresh` (`mark.go:79-117`): fetches all mids, parses valid rows, replaces the in-memory map, then calls `persistSnapshot`.
- `persistSnapshot` (`mark.go:122-171`): debounces at `persistInterval` (default 30 s, `mark.go:53`), upserts all coins in one UNNEST statement, advances `lastPersist` only on success.
- `Mark`/`MarkPrice` read the cache; `Snapshot` reads DB first then cache; `MarkStale` (`mark.go:211-214`) compares age to a threshold.

### 1.5 Wallet-event projection paths

- `ProjectWalletEvents` (`wallet_event_projector.go:133-144`): loads all buffered fills for the wallet (no time bound, `wallet_event_projector.go:108-131`), classifies, batch upserts.
- `ProjectWalletEventsIncremental` (`wallet_event_projector.go:156-175`): per-market incremental apply with advisory lock, state read, event writes, state update in one transaction; rebuilds atomically (DELETE + classify + batch insert + state) on missing state or late/out-of-order fills (`wallet_event_projector.go:177-263`).
- State upserts: `UpdateWalletEventState` (`fills.go:437-454`) and `updateWalletEventStateQ` (`wallet_event_projector.go:318-333`) both unconditionally upsert.

### 1.6 Confirmed vs. assumptions

- **Confirmed (pre-DB-005 audit baseline):** chunk size 500, UNNEST statements, ON CONFLICT targets, partition ensure calls, worker count 4, MarkStore intervals. DB-005 adds `retryDeadlock` around fills chunks and MarkStore persist, in-batch event dedup, and graceful shutdown flush/drain (`Done()`, `DrainTimeout`).
- **Assumption (not verified in this env):** integration/e2e behaviour of Phase 2/3 code; deployed image contains the audited code (DB-008).

## 2. Verified gaps

| # | Gap | Evidence |
|---|-----|----------|
| G1 | ~~`UpsertBufferFills` is not wrapped in `retryDeadlock` on the hot path~~ Fixed by DB-005 | Each chunk is wrapped in `retryDeadlock` in `fills.go`; baseline evidence was `sync.go:480` |
| G2 | ~~Events batch has no in-batch dedup map~~ Fixed by DB-005 | `dedupWalletEventBatch` runs before `UpsertWalletEventsBatch`; baseline relied on DB constraint |
| G3 | No dedicated DB write queue / backpressure beyond WSHarvest | Audit §4.3; deferred to P2 (§13.5) |
| G4 | ~~`SyncService.Start` has no final flush on shutdown~~ Fixed by DB-005 | `Start` drains in-flight pass bounded by `DrainTimeout` and closes `Done()`; MarkStore flushes on cancel |
| G5 | ~~MarkStore has no dirty tracking and no configurable interval/stale detection beyond defaults~~ Fixed by DB-005/DB-006 working-tree changes | Baseline: `mark.go:30-45, 122-171`; now dirty tracking, configurable `PersistInterval`/`StaleAfter`, and `MarkStale` in `Snapshot`/`Stats` are implemented |
| G6 | Unnecessary unconditional upserts in hot paths | `fills.go:443-451`, `wallet_event_projector.go:322-333`, `repository.go:630-638`, `repository.go:881-886`, `overview_bucket_readmodel_repo.go:313-327`, `mark.go:157-164` (audit §7.8) |
| G7 | No statement/idle/lock timeouts at pool level | Audit §4.3; `internal/database/database.go:32-34`, `internal/config/config.go:179-181` |
| G8 | `LoadBufferFills*` and event queries omit partition key (see 04 §6) | `fills.go:364-370, 389-398, 553-557`; `wallet_event_projector.go:108-114, 213-218, 335-341` |

## 3. Batch vs. COPY evaluation

| Approach | Pros | Cons | Verdict |
|---|---|---|---|
| Multi-row `UNNEST` (current, 500/chunk) | One statement per chunk; `RETURNING` preserves newly-inserted list; fits existing tx/retry model; bounded memory; idempotent via ON CONFLICT | More SQL parsing/planning per chunk; not the absolute fastest bulk load | **Keep as baseline** (architect decision) |
| `COPY` → staging → merge | Fastest raw ingest for very large batches; minimal per-row overhead | Requires staging table + merge/upsert SQL; harder to return inserted rows; transaction/lock complexity; not needed at current volumes | Defer; evaluate only if benchmark shows UNNEST is the bottleneck |

**Trade-offs to record:** UNNEST keeps partial-progress semantics and `retryDeadlock` compatibility; COPY would require a new staging lifecycle and would complicate crash recovery. The benchmark in §4 must compare both on the same workload before any switch.

## 4. Benchmark design for batch sizes / flush intervals / concurrency (DB-009)

No benchmark has been run on the v3 instance; the matrix below is the **design only**. Results must be captured with the Phase 1 sampler (`pg_stat_wal`, `pg_stat_bgwriter`, `pg_stat_io`, commit rate) over comparable ≥1 h windows and stored under `plans/pg-write-optimization/evidence/`.

Scenario matrix (T2/T3):

| Batch size (rows) | Flush interval (ms) | Concurrency (writers) | Workload |
|---:|---:|---:|---|
| 100 / 500 / 1000 / 5000 | 50 / 100 / 200 / 500 | 1 / 2 / 4 | Synthetic fill/event ingest at production-like row rates |

Measured per scenario (no fabricated values; fill in from runs):
- Rows/s and commits/s
- p50/p95/p99 statement latency
- Deadlock count and retry rate
- WAL bytes/h and FPI/h
- `buffers_backend`, checkpoint frequency
- CPU and host memory headroom
- Error/drop counts

**Baseline:** UNNEST 500 rows/chunk, 30 s MarkStore persist, 4 sync workers.  
**Acceptance:** choose the smallest batch/interval that meets throughput targets without increasing p95 > 10% or deadlock rate; document the chosen values and evidence path.

## 5. Bounded queues and backpressure

- Current: only WSHarvest has a bounded queue (cap 4096, drop + count).
- Deferred to P2 (DB-005, §13.5):
  - Add a dedicated DB write queue per hot path (fills, events, mark snapshot) with a configurable capacity and a drop counter.
  - Expose metrics: queue depth, drops, retries, oldest item age.
  - Apply backpressure to producers when the queue is full (block with timeout) rather than silent drop for durable writes; keep drop+count for best-effort paths (metrics, marks).
  - Add a dead-letter/replay counter for dropped durable writes.
- **Assumption:** queue sizing and drop policy are new; no production evidence yet.

## 6. Retry with exponential backoff (`retryDeadlock`)

- Implementation: `isDeadlockError` (`sync.go:206-212`), `retryDeadlock` (`sync.go:214-242`): up to N attempts, 100 ms → 200 ms → 400 ms backoff, ctx-aware, non-deadlock errors return immediately.
- Scope to extend (DB-005):
  - Wrap `UpsertBufferFills` at `sync.go:480`.
  - Wrap MarkStore persist (`mark.go:164`) and make the pool Exec retriable.
  - Wrap `UpdateWalletEventState`/`updateWalletEventStateQ` callers where not already covered.
  - Keep 3 attempts on hot paths; keep existing 3-attempt usage for projection/recompute/positions/equity.
- Non-goals: do not retry non-deadlock errors or ctx cancellation.

## 7. Duplicate handling within a batch

- Authority remains the DB unique constraint (`ON CONFLICT DO NOTHING`); no SELECT-then-INSERT.
- Fills: `upsertBufferFillsChunk` already deduplicates the returned list with `bufferFillKey` (`fills.go:44-52, 133-165`).
- Events: add an in-batch dedup map keyed by `(md5(dedup_key), occurred_at)` (mirroring `mergeTraderEventFills`, `wallet_event_projector.go:265-283`) before UNNEST, to reduce conflict re-attempts in the 95% full-projection path.
- Keep dedup key format unchanged (`venueID|addr|market|tid|eventType`, `wallet_event_projector.go:85`).

## 8. Transaction semantics and ordering

- One transaction per 500-row chunk; partition ensure happens before the tx.
- Partial progress is preserved: earlier chunks commit; the current chunk rolls back on error and returns prior rows + error (`UpsertBufferFills`).
- Ordering in `SyncWallet`: fetch → stage fills → project events → recompute affected days → `recalcAll` → portfolio/positions → `FinalizeSyncProgress` (`sync.go:577-599`). `recalcAll` must complete before the final state write; a recalc error fails the pass.
- MarkStore persist is independent of the sync tx and must not poison the in-memory cache on failure.

## 9. Graceful shutdown and pending flush

- Implemented (DB-005):
  - On context cancellation, `SyncService.Start` stops launching new passes, lets the in-flight pass finish under a decoupled worker ctx bounded by `opts.DrainTimeout` (default 10s, configurable via `ARBITRAGE_SYNC_DRAIN_TIMEOUT`), then aborts it and closes `Done()`; it logs drained/remaining counts.
  - `MarkStore.Start` flushes dirty marks with a short detached timeout on cancellation and closes `Done()`.
  - No queued writes exist beyond WSHarvest; flush means finishing in-flight work plus one final MarkStore persist.
- Deferred to P2 (§13.5): durable write queues, dead-letter table, block-with-timeout durable write backpressure.

## 10. Crash recovery and replay

- Idempotency via ON CONFLICT keeps replay safe.
- `SyncWallet` replays from `FillsLastTime - overlap` (`sync.go:446-455`, default 5 min) and re-stages fills; duplicates are skipped.
- Partitions are ensured on demand for historical months/weeks (`partitions.go`), so a backfill targeting pruned months recreates the partition.
- Buffer retention is 14 days (`PurgeRetention`, `sync.go:77`); global retention drops old partitions (Phase 3) instead of row DELETE.
- State writes (`FinalizeSyncProgress`) are the cursor of record; a failed pass leaves `needs_reprocess=true`.

## 11. MarkStore optimization (DB-006)

### Implemented (working tree)

- Refresh every 5 s, persist every 30 s by default (`mark.go` options `PersistInterval`/`StaleAfter` configurable); one all-coins UNNEST upsert per persist.
- Dirty tracking via `sameMarkSnapshot` compares the current map against the last persisted snapshot; no-op ticks skip the write. `Flush(ctx)` persists immediately when dirty or never persisted.
- Stale detection integrated: `MarkStale` used in `Snapshot` (falls back to DB when stale) and `Stats`; `Done()` closes after final flush on shutdown.
- Persist Exec wrapped in `retryDeadlock`.
- `mark_snapshot` HOT ratio is 88.6% (audit §5.5) — baseline before these changes.

### Trade-offs

- Keep the 5 s in-memory refresh loop and 30 s persist cadence as the default (D3: `at` freshness ≤ 30 s, `MarkStale` threshold 60 s).
- Persist all coins when dirty **or** when the interval has elapsed, so `at` freshness is preserved while no-op ticks are skipped.
- Do not introduce Redis.

### Affected files / objects

- `internal/copytrade/mark.go`, `mark_test.go`, `mark_integration_test.go`.
- `mark_snapshot` table and its PK `(venue_id, coin)`.

### Risks

- Skipping a persist when nothing changed extends DB `at` age; mitigated by the interval-based forced persist.
- Concurrency between `Refresh` and `persistSnapshot` already guarded by `persistMu` and `mu`.

## 12. Eliminating unnecessary writes (DB-007)

Candidate writes and conditional-upsert proposals (`IS DISTINCT FROM` / `WHERE` on ON CONFLICT DO UPDATE):

| Location | Write | Proposal |
|---|---|---|
| `internal/trader/repository.go:630-638` | `trader_position_summary` upsert on every sync pass | Add `WHERE trader_position_summary.* IS DISTINCT FROM EXCLUDED.*` so unchanged summaries are not rewritten |
| `internal/trader/repository.go:881-886` | Trade rows re-inserted by `ReplaceTradesForDay` | Keep delete+insert boundary; add a no-op guard when the recomputed set is identical to the stored set for that day |
| `internal/trader/fills.go:443-451` | `trader_wallet_event_state` upsert | Conditional update only when net_position/last_filled_at/last_filled_tid differ |
| `internal/trader/wallet_event_projector.go:322-333` | Same state upsert in the tx path | Same conditional update |
| `internal/copytrade/mark.go:157-164` | `mark_snapshot` all-coins upsert every 30 s | Dirty tracking (§11) |
| `internal/trader/overview_bucket_readmodel_repo.go:313-327` | Overview bucket upsert | Conditional update on changed aggregates |

**Confirmed vs. assumption:** the file:line refs are from the audit; the exact column lists and `IS DISTINCT FROM` syntax must be validated against the live schema during implementation. The DB-007 conditional-upsert rows below are proposals, not applied changes; the MarkStore dirty-tracking row is implemented by the DB-005/DB-006 working-tree changes (§11).

## 13. Proposed changes

### 13.1 DB-005 — Ingestion reliability

- **Implemented (DB-005):** retry wrapping + counters around fills chunks, MarkStore persist, and other write callers; in-batch event dedup (`dedupWalletEventBatch`); shutdown drain with `Done()` and `DrainTimeout` (default 10s) for `SyncService`/`MarkStore`; metrics fields (`sync_write_retries_total`, `sync_write_retry_exhausted_total`, WSHarvest queue stats). Pool timeouts handled under DB-004.
- **Deferred to P2 (§13.5):** durable per-hot-path write queues, dead-letter table + replay, block-with-timeout durable writes.
- **Evidence:** `sync.go:480`; `fills.go:512-550`; audit §4.3, §7.8 (baseline).
- **Root cause (baseline):** Phase 2 focused on batching; Phase 3 reliability gaps were not implemented.
- **Solution (applied for P1 items):** wrap DB writes in `retryDeadlock`; add in-batch event dedup; add graceful shutdown drain; deferred items per §13.5.
- **Affected files/objects:** `internal/trader/fills.go`, `internal/trader/sync.go`, `internal/trader/wallet_event_projector.go`, `internal/copytrade/mark.go`, `internal/database/database.go`, `internal/config/config.go`.
- **Expected impact:** fewer failed sync passes, lower deadlock-retry waste, observable backpressure, clean shutdown.
- **Complexity:** Medium.
- **Risks/trade-offs:** retry amplification under sustained contention; queue memory growth; timeout tuning for long backfills.
- **Dependencies:** DB-004 (pool/timeouts), DB-001 (tuning).
- **Testing strategy:** unit tests for retry wrapping and dedup map; integration tests for partial failure/replay; shutdown drain test.
- **Acceptance criteria:** no unhandled write errors in the sync path in integration/e2e; metrics exposed; graceful shutdown drains within the configured timeout.
- **Rollback:** revert the commit; no schema dependency.
- **Priority:** P1.

### 13.2 DB-006 — MarkStore optimization

- **Implemented (working tree):** dirty tracking, configurable interval/stale detection, stale fallback in `Snapshot`, `retryDeadlock` around persist, and `Flush`/`Done()` shutdown flush (§11). Baseline problem: MarkStore rewrote all coins every persist interval.
- **Evidence:** `mark.go:30-45, 122-171`; `mark_snapshot` HOT ratio 88.6% (audit §5.5).
- **Root cause:** Debounce exists but not change-aware.
- **Proposed solution:** add dirty tracking + configurable interval + stale detection + retry wrapping (§11).
- **Affected files/objects:** `internal/copytrade/mark.go` and tests; `mark_snapshot`.
- **Expected impact:** fewer `mark_snapshot` writes/commits; preserved `at` freshness ≤ 30 s.
- **Complexity:** Low–Medium.
- **Risks/trade-offs:** at-freshness vs. write reduction; must not break cutover staleness checks.
- **Dependencies:** DB-005 (retry/backpressure), DB-009 (measurement).
- **Testing strategy:** unit tests for dirty/no-dirty, interval config, error retry; integration for all-coins upsert and staleness.
- **Acceptance criteria:** no-op ticks produce zero DB writes; changed ticks persist all dirty coins; staleness remains < 60 s.
- **Rollback:** revert the commit.
- **Priority:** P1.

### 13.3 DB-007 — Eliminating unnecessary writes

- **Current problem:** unconditional upserts rewrite unchanged rows in hot paths.
- **Evidence:** audit §7.8; file:line in §12.
- **Root cause:** upserts lack change guards.
- **Proposed solution:** conditional updates via `IS DISTINCT FROM` / in-memory dirty checks (§12).
- **Affected files/objects:** files listed in §12; tables `trader_position_summary`, `trader_wallet_event_state`, `mark_snapshot`, overview buckets, `trader_trades`.
- **Expected impact:** reduced row versions, WAL, and vacuum churn.
- **Complexity:** Medium.
- **Risks/trade-offs:** subtle no-op detection; must preserve correctness of state fields and timestamps.
- **Dependencies:** DB-009 (before/after measurement).
- **Testing strategy:** integration comparing row versions/updated_at before/after; unit for dirty predicates.
- **Acceptance criteria:** unchanged inputs produce no `updated_at` change; changed inputs update normally.
- **Rollback:** revert the commit.
- **Priority:** P2.

### 13.4 DB-009 — Benchmark baseline capture

- **Current problem:** no baseline measurements exist for the v3 instance; `pg_stat_statements` is not installed (DB-002), so per-query attribution is unavailable.
- **Evidence:** audit §5, §6; `02-database-configuration.md` §8.2.
- **Root cause:** Phase 1 tuning/baseline not applied to v3 (audit §6.2).
- **Proposed solution:** install/enable `pg_stat_statements` (DB-002), run the Phase 1 sampler over ≥1 h (and a 24 h capture before Phase 3 decisions), store raw output under `plans/pg-write-optimization/evidence/`, and record normalized per-event metrics. Execute the §4 matrix for batch/interval/concurrency.
- **Affected files/objects:** PostgreSQL instance; `scripts/pg_write_opt_sampler.sql` (reference); evidence directory.
- **Expected impact:** evidence-based tuning and index decisions; regression detection.
- **Complexity:** Low (ops).
- **Risks/trade-offs:** sampler overhead; production load variability.
- **Dependencies:** DB-001, DB-002.
- **Testing strategy:** verify extension present and view populated; compare two windows for stability.
- **Acceptance criteria:** evidence files stored; baseline table published in `checkpoints.md`; no fabricated numbers in docs.
- **Rollback:** disable extension/sampler; no data impact.
- **Priority:** P1.

## 13.5 Deferred P2 items (DB-005)

The following pieces of the DB-005 proposal are explicitly deferred to P2:

- Durable per-hot-path write queues (fills, events, mark snapshot) with configurable capacity.
- Dead-letter table + replay for dropped durable writes.
- Block-with-timeout durable write backpressure (current durable writes still fail fast to caller/retry; drop+count remains only for best-effort WS harvest queue).

## 14. Open items

- Verify deployed image contains the audited Phase 2/3 code (DB-008).
- Approve and apply pool timeouts (DB-004) before relying on them in ingestion.
- Decide whether to add a persistent write queue or keep in-flight-only flushing.
- Confirm benchmark matrix execution window and ownership (DB-009).
- Validate conditional-upsert column lists against live schema before implementing DB-007.