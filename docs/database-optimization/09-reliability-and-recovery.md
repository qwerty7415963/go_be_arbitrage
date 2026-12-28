# 09 — Reliability and Recovery

**Date:** 2026-12-27  
**Scope:** Reliability, idempotency, crash/restart recovery, and recovery procedures for the `go_be_arbitrage` PostgreSQL write path. Companion to `01-current-system-audit.md` and `02-database-configuration.md`.  
**Principle:** No production state, migration, or application code is changed by this document. All procedures are read-only/safe unless an explicit approval gate is stated.  
**Primary task:** DB-016 (reliability/recovery tests). Cross-references: DB-004, DB-005, DB-015, DB-017.

## 1. Current reliability mechanisms

The following mechanisms are verified in the repository and are the baseline for recovery behaviour.

### 1.1 Deadlock retry (`retryDeadlock`)

- Location: `internal/trader/sync.go:203-242`, with `isDeadlockError` (`sync.go:203-212`).
- Behaviour: retries a function up to `attempts` times, only for PostgreSQL deadlock errors (`deadlock` / SQLSTATE `40P01`), with exponential backoff `100ms, 200ms, 400ms, ...`; non-deadlock errors return immediately; context cancellation aborts the backoff.
- Call sites in `SyncWallet`: incremental/full wallet-event projection, incremental/full recompute, positions replace, and equity upserts (`sync.go:501-537`, `557-559`, `658-663`, `697-699`).
- `WSHarvestService.flush` (`internal/trader/wsharvest.go:185-210`) has its own 3-attempt deadlock retry loop and re-queues the batch on failure.

### 1.2 Idempotent writes via `ON CONFLICT`

- `trader_fill_buffer`: `INSERT ... ON CONFLICT (venue_id, wallet_address, market, exchange_tid, filled_at) DO NOTHING RETURNING ...` (`internal/trader/fills.go:116-127`); only newly inserted fills are returned.
- `trader_wallet_event`: `INSERT ... ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING` (`fills.go:539-547`).
- `mark_snapshot`: `INSERT ... ON CONFLICT (venue_id, coin) DO UPDATE SET mark=..., at=..., source=...` (`internal/copytrade/mark.go:157-164`).

### 1.3 WSHarvest bounded queue and explicit drops

- `WSHarvestService` (`internal/trader/wsharvest.go:56-222`) batches trade-stream addresses into registry upserts.
- Queue is a buffered channel of capacity `4096` (`queueCap`); `Submit` uses a non-blocking send and, when full, increments `dropped` by the batch size (`wsharvest.go:115-121`). Drops are counted, never silent.
- `Start` drains the queue and flushes on batch-size or interval; `defer s.flush(context.Background())` performs a final flush when the context ends (`wsharvest.go:124-150`).
- `Stats()` exposes `Pending`, `Dropped`, `Merged`, `Skipped`, `Flushes` (`wsharvest.go:95-110`).

### 1.4 MarkStore cache and DB fallback

- `MarkStore` (`internal/copytrade/mark.go`) keeps an in-memory `marks` map refreshed every 5 s.
- DB persist is debounced to at most one all-coins `UNNEST` upsert per 30 s (`persistInterval`); `at` is refreshed for every persisted row.
- On persist error the cache stays fresh and `lastPersist` is not advanced, so the next due tick retries (`mark.go:119-171`).
- `Snapshot` reads the DB first and falls back to the cached value when no row exists (`mark.go:190-209`); `Mark`/`MarkPrice` serve the cached value (may be stale).
- `MarkStale` reports staleness against a threshold (`mark.go:211-214`).

### 1.5 Partition ensure-on-write

- `UpsertBufferFills` ensures the weekly partition for each distinct week before chunking (`internal/trader/fills.go:61-71`).
- `UpsertWalletEventsBatch` ensures the monthly partition for each distinct month before chunking (`fills.go:470-472`, `485-498`).
- `RetentionService.RunFullCleanup` ensures current + next partitions and drops partitions older than the configured window (`internal/storage/retention_service.go:240-255`).

### 1.6 Incremental projection flags and fallback

- `SyncOptions` exposes `WalletEventsIncremental`, `TradeReconstructIncremental`, `IncrementalCanaryPercent`, and `IncrementalOverlap` (`internal/trader/sync.go:57-65`).
- `SyncWallet` computes `hasLateOrOutOfOrder`; when late/out-of-order fills are detected it forces the full projection/recompute path instead of the incremental path (`sync.go:496-498`).
- Errored wallets cool down using `backoffDelay + retryJitter` before retry (`sync.go:1109-1124`).

### 1.7 Transactional chunking and partial progress

- `UpsertBufferFills` chunks input at `batchChunkSize=500` and commits one transaction per chunk; on error it returns fills inserted by earlier chunks plus the error (`fills.go:74-87`, `89-166`).
- `UpsertWalletEventsBatch` chunks at 500 rows, one transaction per chunk (`fills.go:473-483`).
- `SyncWallet` advances the cursor and finalizes sync state only after a successful `recalcAll` (`sync.go:575-599`).

## 2. Current gaps

Verified from code and configuration; each maps to a task ID.

1. **No graceful drain of in-flight sync passes on shutdown.** `App.Shutdown` cancels the root context after a 15 s HTTP shutdown window and a 300 ms sleep, then closes the DB (`internal/app/app.go:879-903`). `SyncService.Start` returns on `ctx.Done()` without waiting for the in-flight `SyncWallet` to finish or persist its final cursor (`sync.go:1247-1260`). Recovery relies on the incremental overlap window and idempotent writes. → DB-005, DB-016.
2. **Unbuffered fan-out.** `fanOut` and `fanOutAbort` use an unbuffered `chan string`; slow workers or a slow DB can stall dispatch, and there is no bounded queue or backpressure beyond context cancellation (`sync.go:1049-1215`). → DB-005.
3. **Rate-limit abort after 10 consecutive failures.** `fanOutAbort` stops feeding new wallets after `RateLimitAbortAfter` (default 10) consecutive rate-limit errors; in-flight wallets finish, but the remaining due wallets are deferred to the next tick with no adaptive backoff (`sync.go:1163-1215`, default in `sync.go:82`). → DB-005.
4. **No query or statement timeouts at the pool.** `internal/database/database.go` sets no `MaxConnIdleTime`, statement, idle-in-transaction, or lock timeouts; `internal/config/config.go` exposes no related env vars (`02` §6.2). → DB-004.
5. **No statement/lock/idle-in-transaction timeout at the database.** `statement_timeout=0`, `lock_timeout=0`, `idle_in_transaction_session_timeout=0` (verified, `02` §1). → DB-001, DB-004.
6. **WSHarvest queue cap drops.** Capacity 4096 with drop+count; dropped trade-stream batches are not persisted and are only recovered by later stream traffic or discovery. → DB-005, DB-015.
7. **No durable ingestion or outbox.** All queues (`WSHarvest.pending`, sync in-memory state) are process-local; a crash loses queued work. Only committed DB writes survive. → DB-005, DB-007, DB-016, DB-019.
8. **Upstream replayability is unverified.** Fill fetch uses a time range with a 5-minute default overlap; no documented cursor or replay guarantee from the upstream venue has been verified. → DB-005, DB-016, section 7.
9. **MarkStore has no dirty tracking.** Every persist tick upserts all active coins even when marks are unchanged; this is required by contract D3 for `at` freshness, but it amplifies writes and there is no metric for skipped persists (`mark.go:119-171`). → DB-006, DB-015.
10. **No reliability metrics or alerts.** WSHarvest drop counts and sync counters exist in code, but there is no documented export/alerting or dashboard for them. → DB-015.
11. **No scenario-level recovery tests.** There is no documented or automated matrix for PG unavailability, crash during batch, restart, duplicate replay, out-of-order events, network interruption, queue saturation, partial batch failure, rollback, or disk exhaustion. → DB-016.

## 3. Scenario test matrix

All tests below are to be run in **staging or an ephemeral PostgreSQL instance**, never by inducing failures in production. Production verification is limited to the read-only checks in section 5.

### 3.1 PostgreSQL unavailable

- **How to test (safe):** Run the integration suite against an ephemeral Postgres, stop the container/service in that isolated environment, then restart it. Do not touch production.
- **Expected behaviour:** New sync passes fail fast with logged errors; in-flight transactions roll back; no partial writes; WSHarvest flush retries and re-queues; HTTP health/read paths that do not need DB may still respond; when PG returns, sync resumes from the last committed cursor plus the overlap window.
- **Pass criteria:** No panic or goroutine leak; no duplicate or partial rows; recovery within one sync tick after PG is healthy; error logs reference the DB failure.

### 3.2 Application crash during a batch

- **How to test (safe):** In staging, send `SIGKILL` to the backend while a `SyncWallet` pass is writing fills/events/metrics; restart and inspect.
- **Expected behaviour:** The killed pass leaves no finalized cursor because `FinalizeSyncProgress` runs only after successful `recalcAll`; rows already committed by earlier chunks remain; later chunks are absent; on restart the overlap window re-fetches and `ON CONFLICT DO NOTHING` skips already-staged fills.
- **Pass criteria:** No duplicate `trader_fill_buffer` or `trader_wallet_event` rows; final metrics match a clean run over the same range; `needs_reprocess` is true until a successful pass completes.

### 3.3 Application restart (graceful)

- **How to test (safe):** Send `SIGTERM` to a staging backend during normal operation; restart.
- **Expected behaviour:** HTTP server drains within 15 s; WSHarvest performs its final flush (`defer s.flush`); root context cancellation stops workers; on startup all services restart and sync resumes.
- **Pass criteria:** No dropped WSHarvest batch is reported after restart unless the process was killed mid-flush; startup completes without migration or connection errors; first `SyncAll` succeeds.

### 3.4 Database restart

- **How to test (safe):** In staging, restart Postgres using `docker service update --force` (never `docker restart`); keep the backend running.
- **Expected behaviour:** In-flight queries fail and are retried by `retryDeadlock` only where applicable (deadlocks); pool reconnects; sync passes that fail are retried on the next tick with overlap; no data corruption.
- **Pass criteria:** Pool recovers without backend restart; no stuck connections beyond the configured timeouts (once DB-004 is applied); sync lag clears within two ticks.

### 3.5 Duplicate replay

- **How to test (safe):** Integration test: call `UpsertBufferFills` and `UpsertWalletEventsBatch` twice with the identical input; replay a full `SyncWallet` for the same wallet/time range.
- **Expected behaviour:** Second call returns zero newly inserted fills; `ON CONFLICT DO NOTHING` skips duplicates; metrics after replay equal metrics before replay.
- **Pass criteria:** `inserted` length is 0 on replay; row counts unchanged; `trader_sync_state` fields unchanged except `updated_at`.

### 3.6 Out-of-order events

- **How to test (safe):** Integration test: feed fills whose `filled_at` is older than `state.FillsLastTime`; verify `hasLateOrOutOfOrder` returns true.
- **Expected behaviour:** The incremental path is bypassed; full `ProjectWalletEvents` and `recomputeAffected` run; affected days are rebuilt from buffer content; `needs_reprocess` remains true until success.
- **Pass criteria:** Metrics match a clean full recompute; no missing days; no duplicate trades after dedup in `recomputeAffectedIncremental`.

### 3.7 Network interruption (upstream)

- **How to test (safe):** In staging, block outbound access to the venue API (network namespace/firewall in the test environment) during a sync tick.
- **Expected behaviour:** `FetchTraderFills` fails; `SyncWallet` records `status="error"` with the error message using a fresh background context with a 30 s timeout; last-good metrics vintage is preserved; no cursor advance; retry uses backoff + jitter.
- **Pass criteria:** `DataStatus` becomes `DataError`/`DataStale` as appropriate; `RealizedPnL`/period metrics retain the previous vintage; the pass returns the fetch error; a later successful pass clears the error.

### 3.8 Queue saturation

- **How to test (safe):** Unit test: fill the WSHarvest queue to capacity, call `Submit` repeatedly, assert drops and no panic or memory growth.
- **Expected behaviour:** `Submit` returns immediately; `dropped` increments by the batch size; `Stats().Pending` does not exceed 4096; flushing continues for queued batches.
- **Pass criteria:** No blocking on the socket loop; `dropped > 0`; pending ≤ 4096; merged count reflects only accepted batches.

### 3.9 Partial batch failure

- **How to test (safe):** Integration test: submit a batch where one chunk fails (for example a constraint violation or a cancelled context mid-chunk) and assert partial progress.
- **Expected behaviour:** Earlier chunks are committed; the failing chunk rolls back entirely; the function returns the partial inserted set plus the error; no half-written chunk.
- **Pass criteria:** Row counts equal the sum of successful chunks; no orphaned rows from the failed chunk; error is non-nil.

### 3.10 Transaction rollback

- **How to test (safe):** Integration test: force a deadlock or constraint failure inside a chunk transaction; verify rollback and `retryDeadlock` behaviour.
- **Expected behaviour:** The transaction rolls back; deadlock errors are retried up to the configured attempts with backoff; non-deadlock errors return immediately; no partial chunk persists.
- **Pass criteria:** Zero rows from the failed transaction; retry count matches configuration; final error type is correct.

### 3.11 Disk space exhaustion

- **How to test (safe):** In an isolated container with a small volume/quota, fill the disk and run retention + sync; restore space after.
- **Expected behaviour:** Writes fail with clear errors; retention deletes may fail if they cannot allocate; the process does not crash; after space is restored, sync and retention recover.
- **Pass criteria:** No panic; errors logged with the underlying cause; successful writes resume after space is restored.

### 3.12 Graceful shutdown

- **How to test (safe):** Integration/e2e: start the backend, send `SIGTERM`, measure shutdown duration and DB state.
- **Expected behaviour:** HTTP server shuts down within 15 s; WSHarvest final flush runs; root context cancels workers; DB pool closes.
- **Pass criteria:** Shutdown completes within 15 s plus the configured grace; no `context canceled` errors are treated as failures for in-flight work that was intentionally cancelled; no connection leaks in `pg_stat_activity` after exit.

## 4. Idempotency and dedup correctness

### 4.1 `trader_fill_buffer`

- Unique key: `(venue_id, wallet_address, market, exchange_tid, filled_at)` (`fills.go:126`).
- `ON CONFLICT DO NOTHING` makes staging idempotent; `UpsertBufferFills` returns only newly inserted fills, preserving input order via a `returned`/`used` key map (`fills.go:133-165`).
- Partitions are ensured before insert, so a backfill into an older week creates the required partition instead of failing.

### 4.2 `trader_wallet_event`

- Dedup key format: `venueID|walletAddress|market|tid|eventType` (`internal/trader/wallet_event_projector.go:85`).
- Unique index: `trader_wallet_event_dedup_hash_uidx` on `((md5(dedup_key)), occurred_at)` (migration `000072`); conflict target in code is `ON CONFLICT ((md5(dedup_key)), occurred_at) DO NOTHING` (`fills.go:547`).
- The legacy unique index `(dedup_key, occurred_at)` (`dedup_key_occurred_at_key`) still exists in production and is the target of the no-op migration 000073; it is to be dropped only after validation (DB-003, DB-020).
- `dedup_key` text is retained for audit and reversibility; only the index uses the md5 expression.
- The unique key includes `occurred_at`, so the same dedup key at a different event time is allowed; this preserves out-of-order/late-event handling.
- Pre-flight collision check required before relying solely on the hash index: `SELECT 1 FROM trader_wallet_event GROUP BY md5(dedup_key), occurred_at HAVING count(*) > 1 LIMIT 1` must return zero rows (contract §5.1).

### 4.3 Other idempotent upserts

- `mark_snapshot`: PK `(venue_id, coin)` with `ON CONFLICT DO UPDATE` (`mark.go:157-164`).
- Daily stats, period metrics, equity daily/intraday, positions, and cycle state use upsert/replace semantics keyed by venue/wallet/day (or venue/wallet/coin).
- `trader_sync_state` finalization happens only after a successful `recalcAll`, so a failed pass does not advance the cursor (`sync.go:575-599`).

### 4.4 Replay safety

- `SyncWallet` uses an `IncrementalOverlap` window (default 5 minutes) when `FillsLastTime` is set, so a restart or crash replays recent fills (`sync.go:446-455`).
- Projection and recompute are recompute-based, not blind increments; reruns are identical by design (`sync.go:244-248`).
- `ON CONFLICT DO NOTHING` is the dedup authority; no SELECT-then-INSERT is used (`contract.md` D4/D5).

### 4.5 Known correctness caveats

- The md5 hash is 128 bits; collision probability is negligible but must be checked (contract §9). The pre-flight SQL aborts the migration on any collision.
- Expression `ON CONFLICT` inference against a partitioned index must be verified in staging on PG 16 before the legacy index is dropped (DB-020).
- `idempotency` of wallet-event state depends on `last_filled_at`/`last_filled_tid` being updated in the same transaction as event writes in the incremental path; this is an audit item in DB-005.

## 5. Recovery procedures

### 5.1 Restart rule

- **Always** restart Postgres with `docker service update --force arbitrage-postgres-v3-mdupe6`.
- **Never** use `docker restart` (project policy; also avoids bypassing service-level orchestration).
- Combine restart-required settings (`shared_buffers`, `wal_buffers`, `shared_preload_libraries`, `max_connections`, `huge_pages`, `archive_mode`) into one service update window where possible (`02` §7).

### 5.2 Application restart

1. Send `SIGTERM` to the backend service and allow up to 15 s for HTTP drain.
2. Confirm WSHarvest final flush completed (logs) and `pg_stat_activity` has no backend connections from the old process.
3. Start the backend; verify startup logs, migration version, and the first `SyncAll` result.
4. If the crash was mid-batch, rely on the overlap window and idempotent writes; run the duplicate-replay checks in section 3.5.

### 5.3 Database restart

1. Snapshot `postgresql.auto.conf` and `pg_settings` before the change (`02` §9).
2. Apply settings via `ALTER SYSTEM SET ...;` and `SELECT pg_reload_conf();` for reloadable parameters.
3. For restart-required parameters, run `docker service update --force arbitrage-postgres-v3-mdupe6`.
4. After restart, verify `SHOW` values, extension presence, and `pending_restart=f`.
5. Keep the backend running; its pool reconnects automatically. If pool connections are stuck, redeploy the backend only after the DB is healthy.

### 5.4 Rollback

- **Config:** `ALTER SYSTEM RESET <param>; SELECT pg_reload_conf();` for reloadable params; for restart-required params, restore `auto.conf` and run `docker service update --force`.
- **Extension:** `DROP EXTENSION pg_stat_statements;`, remove from `shared_preload_libraries`, restart.
- **Pool:** revert env vars and redeploy the backend image.
- **Migrations:** run the matching `.down.sql` migration; for dedup, recreate the legacy unique index concurrently before reverting BE code that targets it (never run a binary whose conflict target lacks its unique index).
- **Code:** revert the commit and redeploy; Phase 2 code is compatible with the current schema/indexes, so rollback is a redeploy.
- **Verification after rollback:** `SHOW` key params; `pg_stat_activity` counts; health checks; compare 24 h metrics to the pre-change baseline.

### 5.5 Verification queries

```sql
-- Migration state
SELECT version, dirty FROM schema_migrations;

-- Extension
SELECT extname, extversion FROM pg_extension WHERE extname = 'pg_stat_statements';

-- Key settings
SHOW shared_buffers; SHOW max_wal_size; SHOW checkpoint_timeout;
SHOW statement_timeout; SHOW lock_timeout; SHOW idle_in_transaction_session_timeout;

-- Pending restart
SELECT name, setting, pending_restart FROM pg_settings
WHERE name IN ('shared_buffers','max_connections','shared_preload_libraries','huge_pages');

-- Partition inventory
SELECT parent.relname, child.relname
FROM pg_inherits i JOIN pg_class parent ON parent.oid=i.inhparent
JOIN pg_class child ON child.oid=i.inhrelid
WHERE parent.relname IN ('trader_fill_buffer','trader_wallet_event')
ORDER BY parent.relname, child.relname;

-- Index inventory (example: wallet event)
SELECT indexname, pg_size_pretty(pg_relation_size(indexrelid::regclass)) AS size, idx_scan
FROM pg_stat_user_indexes
WHERE relname LIKE 'trader_wallet_event%'
ORDER BY pg_relation_size(indexrelid::regclass) DESC;

-- Deadlocks / errors
SELECT deadlocks, conflicts FROM pg_stat_database WHERE datname = current_database();

-- Checkpoint pressure
SELECT checkpoints_timed, checkpoints_req, checkpoint_write_time, checkpoint_sync_time
FROM pg_stat_bgwriter;
```

## 6. Proposed changes — DB-016 (reliability and recovery tests)

**Current problem:** There are no documented or automated scenario tests for crash, restart, duplicate replay, out-of-order events, network interruption, queue saturation, partial batch failure, rollback, or disk exhaustion; recovery behaviour is implicit and verified only by code inspection.  
**Evidence:** `01-current-system-audit.md` §4.3, §7.7/§7.13; `internal/trader/sync.go`, `internal/trader/wsharvest.go`, `internal/app/app.go:879-903`.  
**Root cause:** The write path grew incrementally with idempotent primitives but no failure-injection test matrix or recovery runbook was defined.  
**Proposed solution:** Implement the scenario matrix in section 3 as automated integration/e2e tests where feasible and as documented manual staging procedures otherwise; add idempotency/dedup tests in section 4; add reliability metrics and alerts (DB-015); add a graceful-shutdown drain for `SyncService` and a final flush contract for WSHarvest.  
**Affected files/objects:** `internal/trader/*_test.go`, `internal/storage/*_test.go`, `internal/copytrade/*_test.go`, `docs/TESTPLAN.md`, `internal/trader/sync.go` (drain), `internal/trader/wsharvest.go` (metrics), `internal/app/app.go` (shutdown ordering), monitoring config.  
**Expected impact:** Recovery behaviour becomes verifiable and reproducible; regressions in idempotency or crash recovery are caught before deploy.  
**Complexity:** Medium-High.  
**Risks/trade-offs:** Failure-injection tests require an isolated Postgres and can be flaky if timing-dependent; keep them out of the default `-short` unit run and gate them behind integration/e2e tags.  
**Dependencies:** DB-005 (ingestion reliability), DB-004 (pool/timeouts), DB-015 (observability).  
**Testing strategy:** Add tests under `-tags=integration` and `-tags=e2e`; document manual staging procedures for scenarios that cannot be automated safely (disk exhaustion, DB restart in prod-like env).  
**Acceptance criteria:** All 12 scenarios have either an automated test or a documented manual procedure with pass criteria; duplicate-replay and out-of-order tests pass; graceful-shutdown test passes; no change to production state.  
**Rollback:** Test-only changes revert by commit; no production impact.  
**Priority:** P1.

## 7. Upstream replayability assessment

**Status: unknown.** The fill fetch path uses a time range (`start.UnixMilli()` to `now.UnixMilli()`) plus an `IncrementalOverlap` window (default 5 minutes) (`internal/trader/sync.go:440-455`). No documented cursor, sequence number, or guaranteed replay window from the upstream venue has been verified in this audit.

### 7.1 What is safe today

- Writes are idempotent (`ON CONFLICT DO NOTHING`), so replaying an overlapping range does not create duplicates.
- State cursor advancement is gated on successful `recalcAll`, so a failed pass does not falsely advance the cursor.
- Late/out-of-order detection forces a full recompute instead of an incremental one.

### 7.2 Risk if upstream replayability is limited

- If the upstream retains fills for less than the overlap window, or if a crash spans more than the overlap window, fills can be missed without any error.
- If the upstream returns a different subset for the same range, metrics can drift silently.
- There is no reconciliation between upstream fill counts and stored buffer counts today.

### 7.3 Proposed durable ingestion (if replayability is unsupported)

Only if upstream verification shows no reliable replay:

1. Persist each raw fetch batch to a durable table (for example `trader_fill_fetch_log` with venue, wallet, range, payload hash, fetched_at) before projection.
2. Store and advance a per-wallet fetch cursor only after the batch is committed.
3. Add a reconciliation job comparing upstream counts/ranges to stored buffer counts.
4. Keep the change inside PostgreSQL (no new infrastructure) to stay within contract scope.

This is a design proposal only; it requires a new contract addendum and approval before implementation.

## 8. Open items

- Verify deployed image provenance against uncommitted Phase 2/3 code (DB-008).
- Verify upstream fill replayability and retention window (section 7).
- Decide whether `SyncService` gets a bounded drain window on shutdown and what the maximum drain time should be (DB-005).
- Confirm WSHarvest dropped-batch alerting threshold and dashboard ownership (DB-015).
- Decide whether MarkStore persist should expose a "skipped because unchanged" metric without changing the all-coins persist policy (contract D3).
- Approve the manual staging procedures in section 3 for any scenario that cannot be safely automated.