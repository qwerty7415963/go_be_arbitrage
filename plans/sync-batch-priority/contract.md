# Sync Batch & Priority Retry — Contract v1.0

> **Status:** Approved — v1.0
> **Date:** 2026-12-08
> **Canonical:** `go_be_arbitrage/plans/sync-batch-priority/contract.md`
> **Mirror:** none (BE-only; no FE or wire-contract change beyond the admin settings JSON)
> **Tier:** L3 (scheduler/concurrency + migration/index + admin API)

## 1. Goal

Bound each scheduler tick to a small, prioritized batch so the trader sync
pipeline cannot monopolize the process for hours, user-visible wallets refresh
first, and errored wallets recover without synchronized 429 retry waves.

## 2. Problem

Observed on the dev DB on 2026-12-08:

- `trader_sync_state`: ~106k rows, **44,333** `sync_status='error'`, `last_error`
  dominated by Hyperliquid `status 429`.
- `SyncAll` calls `ListSyncQueue` which selects **every** active registry wallet
  (no `LIMIT`) and runs one unbounded fan-out pass. A pass can last hours, so the
  1m scheduler tick and the admin interval settings are largely meaningless.
- Queue order is `pending first, s.updated_at ASC`. A failed wallet gets
  `updated_at = now`, so an errored wallet is pushed to the back after every
  attempt even though its `last_fills_sync_at` is old.
- `backoffDelay` is 5m → 6h with no jitter. Tens of thousands of wallets that
  failed together become due together, producing repeated 429 waves.
- `WithOnSyncComplete` fires the bucket projector after every non-empty pass; a
  per-minute batch would rebuild overview buckets continuously.

## 3. Decisions

| ID | Decision |
|----|----------|
| D1 | Batch size = **100** wallets per tick by default; admin-tunable via `trader_sync_batch_size` (min 10, max 500). No env var. |
| D2 | Priority = wallets present in `trader_follows` **or** `trader_group_members` for the venue. No on-demand/viewed priority, no admin force-sync in this contract. |
| D3 | Candidate selection happens in SQL with `LIMIT batch*4`; Go applies the existing `walletDue` predicate and caps the final batch at `batch`. |
| D4 | Error retry keeps its position by data vintage: sort by `last_fills_sync_at NULLS FIRST`, then `updated_at`; errors tie-break before pending/ready. A failed wallet must not be pushed behind fresh ready wallets. |
| D5 | Error backoff gets deterministic jitter of **0–30%** keyed by `(lower(address), retry_count)`. |
| D6 | A batch aborts early after **10 consecutive rate-limit failures** (`isRateLimit`): stop dispatching new wallets, let in-flight wallets finish, do not cancel the shared ctx. |
| D7 | `onSyncComplete` fires at most once per **5 minutes**; the existing 30m bucket-projector ticker remains the fallback. |
| D8 | Base scheduler tick stays 1m; hot/cold intervals and portfolio cadence are unchanged. |
| D9 | No schema columns are added in this contract; migration `000057` adds indexes only. |
| D10 | No FE changes. Swagger changes only for the new `AdminSettings` field. |

## 4. Scheduler contract

### 4.1 Repository: `ListSyncBatch`

Replace the unbounded `ListSyncQueue` use in `SyncAll` with:

```go
func (r *Repository) ListSyncBatch(
    ctx context.Context, venueID uuid.UUID, now time.Time,
    hotInterval time.Duration, candidateLimit int,
) ([]SyncItem, error)
```

SQL shape (exact formatting may vary; semantics are fixed):

```sql
SELECT r.wallet_address, r.last_trade_at, s.last_fills_sync_at,
       COALESCE(s.sync_status, 'pending'),
       COALESCE(s.updated_at, r.first_seen_at),
       COALESCE(s.retry_count, 0),
       s.wallet_address IS NOT NULL
FROM trader_registry r
LEFT JOIN trader_sync_state s
  ON s.venue_id = r.venue_id AND s.wallet_address = r.wallet_address
WHERE r.venue_id = $1 AND r.status = 'active'
ORDER BY
  (
    EXISTS (SELECT 1 FROM trader_follows f
             WHERE f.venue_id = r.venue_id AND f.wallet_address = r.wallet_address)
    OR EXISTS (SELECT 1 FROM trader_group_members m
                WHERE m.venue_id = r.venue_id AND m.wallet_address = r.wallet_address)
  )
  AND (s.last_fills_sync_at IS NULL
       OR s.last_fills_sync_at <= $2::timestamptz - ($3 * interval '1 second')) DESC,
  COALESCE(s.last_fills_sync_at, 'epoch'::timestamptz) ASC,
  CASE WHEN COALESCE(s.sync_status, 'pending') = 'error' THEN 0 ELSE 1 END ASC,
  COALESCE(s.updated_at, r.first_seen_at) ASC,
  r.wallet_address ASC
LIMIT $4
```

- `$2` = the `now` passed into `SyncAll` (not SQL `NOW()`), `$3` = hot interval
  in seconds, `$4` = `batch*4` (minimum 400).
- `candidateLimit` is a candidate window only; it is not the batch size.
- If fewer than `batch` wallets remain due, the next tick continues; log
  `deferred`.

### 4.2 Selection in `SyncAll`

1. `batch := s.batchSize()` (default 100, clamped 10–500).
2. `items := repo.ListSyncBatch(ctx, venueID, now, s.walletHotInterval(), batch*4)`.
3. Iterate in SQL order; call `walletDue(it, now)`; append until `batch` is full.
4. `due` is the selected list; `deferred` is the count of due-looking items left
   unselected (or simply log selected vs candidate; exact counter optional).
5. `fanOut` the selected list with the early-abort rule (4.4).

`SyncAll(ctx, now) (done, failed int)` keeps its current signature.

### 4.3 `walletDue` and jitter

Keep the existing semantics:

- Error inside backoff → not due.
- `LastSuccess == nil` → due.
- Cold tier → `ColdInterval`; hot tier → `HotInterval`.

Only the error backoff changes:

```go
delay := backoffDelay(it.RetryCount)
delay += retryJitter(it.Address, it.RetryCount, delay) // 0..30% of delay
```

`retryJitter` must be deterministic for the same address/retry, in
`[0, 0.3*delay]`, and tested. Use a stable hash (e.g. FNV-1a), not `math/rand`
global state.

### 4.4 Early abort

- Add `RateLimitAbortAfter int` to `SyncOptions` (default 10).
- During the batch, count **consecutive** failures where `isRateLimit(err)` is
  true; reset the count on any success.
- At the threshold, stop feeding new addresses to workers. In-flight wallets
  finish normally. Do not cancel the batch context: `SyncWallet` uses it for DB
  writes and cancellation can leave partial state.
- Log the final line with `aborted=true`.
- Existing `fanOut` unit test must keep working; add a stop-aware variant or an
  option rather than changing behavior for callers that do not use it.

### 4.5 `onSyncComplete` throttle

- Add `SyncCompleteMinInterval time.Duration` to `SyncOptions` (default 5m).
- `SyncAll` invokes `onSyncComplete` only when `done > 0` and the last invocation
  is at least the interval old.
- Skipped invocations are dropped (no trailing trigger required); the existing
  30m bucket-projector loop covers eventual refresh.
- Use the `now` supplied to `SyncAll` or an injectable clock so the unit test is
  deterministic.

## 5. Admin settings

- New key: `trader_sync_batch_size`.
- Default `100`; allowed range `[10, 500]`.
- `AdminSettings` gains `TraderSyncBatchSize int` with JSON tag
  `trader_sync_batch_size`.
- `GET /v1/admin/settings` returns it; `PATCH /v1/admin/settings` accepts it as
  a pointer field (partial update).
- Persist in `app_settings`; seed `"100"` at startup when absent.
- App wiring applies the current value after constructing `SyncService` and on
  every successful admin update through the existing `WithOnUpdate` callback
  (same path as the three interval settings).
- No env var for this setting.

## 6. Migration `000057_sync_batch_indexes`

Up:

```sql
CREATE INDEX IF NOT EXISTS idx_trader_sync_state_scan
  ON trader_sync_state (venue_id, last_fills_sync_at, updated_at);

CREATE INDEX IF NOT EXISTS idx_trader_sync_state_error_due
  ON trader_sync_state (venue_id, updated_at)
  WHERE sync_status = 'error';
```

Down drops both indexes. No data migration; do not use `CONCURRENTLY` because
the migration runner executes in a transaction.

Run `EXPLAIN ANALYZE` against the dev DB before finalizing the query and report
the plan/timing.

## 7. Acceptance

- One tick processes at most `trader_sync_batch_size` wallets; logs show
  `selected=100` (or configured value), `done`, `failed`, `aborted`, `duration`.
- Follows/groups wallets are selected before non-interest wallets when both are
  due.
- An errored wallet with an old `last_fills_sync_at` is retried before fresh
  ready wallets and is not pushed behind them after a failure.
- Cooling-down errors are still skipped; backoff now includes jitter.
- Ten consecutive 429s stop the batch early; no context cancellation/partial
  write regression.
- `PATCH /v1/admin/settings {"trader_sync_batch_size": 50}` affects the next
  tick without a restart; invalid values return 400.
- Bucket projector is invoked at most once per 5m from sync completion.
- The specific dev wallet `0xb71ae0e322046e912d2eb3cd0c668428916ce1d0`
  (error, `last_fills_sync_at` null, `last_error` 429) appears in an early batch
  once its backoff expires, instead of waiting behind the whole backlog.

## 8. Tests required

Unit (`internal/trader`):

- `SetBatchSize` default/clamp/runtime.
- Due-batch selection respects order and cap.
- Retry jitter deterministic and bounded.
- Early abort on consecutive rate limits (fake fetch returning 429).
- `onSyncComplete` throttle.
- Existing `TestFanOut`, `TestSyncService_WalletDue_HotGate`,
  `TestSyncOptions_*` stay green.

Integration (`//go:build integration`):

- `ListSyncBatch` priority order + limit (follows/groups, error, pending, ready).
- `SyncAll` batch limit continues on the next tick (e.g. 5 due, batch 2 → 2+2+1).
- Early abort with a 429 fake fetch.
- Migration 000057 up/down index existence.
- Existing sync integration tests stay green (`TestSync_PoolEndToEnd`,
  `TestSync_BackoffAndRetry`, `TestSync_ColdTierSkip`, etc.).

Admin:

- Service/handler tests for the new batch field, persistence, validation and
  `onUpdate`.
- Swagger regenerated; TESTPLAN updated.

Commands:

```text
go build ./...
go vet ./...
go test -short -count=1 ./...
go test -tags=integration -count=1 ./internal/trader/... ./internal/appsettings/... ./internal/database/...
```

## 9. Non-goals

- No admin force-sync endpoint.
- No on-demand/recently-viewed priority marker.
- No changes to hot/cold interval values, portfolio cadence, or FE.
- No column/table changes beyond the two indexes.
- No commit; workers report evidence and leave the working tree for human review.

## 10. Rollout / monitoring

- Default batch 100; operators may raise it to 200 via admin settings if 429
  stays low, or lower it to 50 during upstream incidents.
- Monitor: sync `selected/done/failed/aborted/duration`, `SyncStats.RateLimitErrors`,
  count of wallets with `last_fills_sync_at` older than the hot interval.
- The 106k backlog drains in roughly 18h at 100 wallets/min; user-interest
  wallets are refreshed continuously regardless of backlog.
