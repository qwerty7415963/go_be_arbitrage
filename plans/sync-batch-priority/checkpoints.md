# Sync Batch & Priority Retry — Implementation Checkpoints

> Contract: `plans/sync-batch-priority/contract.md` (v1.0)
> Date: 2026-12-08

## Review follow-ups (reviewer: approve with comments)

- Perf test fixed: `TestPerf_SyncThroughput` now drains the queue across
  batch-capped ticks (max 500) instead of expecting 1000 in one call.
  Verified: `go test -tags=perf -run TestPerf_SyncThroughput ./internal/trader/...`
  PASS (34.0s).
- `EXPLAIN ANALYZE` captured below (reviewer had no representative DB).
- Added `fanOutAbort` pacing-floor comment.
- Closed TESTPLAN gaps: handler invalid batch (9/501 → 400) and
  `walletDue` jitter boundary; migration tests now use version-aware down
  steps instead of hardcoded `down 2`.
- Remaining low-risk notes: candidate-window underfill is logged via
  `selected` vs `candidates` and monitored; `fanOut` is now test-only dead code;
  `SetAdminSettings` partial writes/onUpdate and the 50ms pacing floor are
  pre-existing patterns. `-race` remains blocked (no cgo/gcc).

## EXPLAIN ANALYZE — `ListSyncBatch` on dev DB

DB state at capture: migration 57 applied; `trader_registry` active = 106,992;
`trader_sync_state` = 106,303; `trader_follows` = 62; `trader_group_members` = 33.
Parameters: `now = NOW()`, hot interval 1800s, `LIMIT 400`.

Plan summary:

- `Seq Scan trader_registry` (~106,992 rows) + `Seq Scan trader_sync_state`
  (~106,303 rows) → hash join → top-N heapsort → `LIMIT 400`.
- Hashed subplans for follows/groups (62/33 rows).
- Planning: 15.1ms; Execution: **821.5ms**; shared buffers hit 2866 / read 2127.
- The 000057 indexes were not used by this ORDER BY shape (the leading key is a
  boolean EXISTS + vintage expression). They remain for scan/backoff support and
  future query shaping.

Decision: acceptable for the 1m scheduler tick (bounded read, ~0.8s), but monitor
`selected` vs `candidates` and query time. If it degrades, over-fetch more or move
the due predicate/backoff into SQL / precompute priority.

## Live verification (dev BE)

- `GET /v1/admin/settings` includes `trader_sync_batch_size=100` after seed.
- `PATCH` 50 → applied runtime; `PATCH` 9 → 400; restored 100.
- Sync logs (`logs/be-supervised-8080.err.log`):
  - `candidates=400 selected=100 done=17 failed=21 aborted=true duration_ms=73271`
  - `candidates=400 selected=100 done=18 failed=15 aborted=true duration_ms=57669`
  - `candidates=400 selected=100 done=15 failed=30 aborted=true duration_ms=39821`
- Early abort and batch cap are active; upstream 429 remains the throughput
  limiter. The specific debug wallet (`0xb71...`) is not follows/groups and still
  sits behind the older error backlog; not a scheduler regression.

## Tests

- `go build ./...`, `go vet ./...` PASS.
- `go test -short -count=1 ./...` PASS.
- New integration tests PASS: `ListSyncBatch` priority, batch 10+2+0, early abort
  429, migration 057.
- `go test -tags=integration -count=1 ./internal/appsettings/... ./internal/database/...`
  PASS.
- Full `./internal/trader` integration: only the two documented pre-existing
  failures remain (`TestRepo_PerformanceSeries_ModeCacheSeparation`,
  `TestService_Detail`); `TestSync_BackoffAndRetry` passes after removing stale
  shared `trader-test-venue` rows.
- `-race`: blocked in this environment (cgo/gcc unavailable).
