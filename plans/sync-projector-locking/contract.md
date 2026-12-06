# Sync & Projector Locking — Contract v1.0

> Status: Approved (v1.0, 2026-12-06) — Fix 1 uses session-level advisory lock (no long tx); Fix 2 retry cap = 3. Dispatch authorized.
> Date: 2026-12-06
> Canonical: `go_be_arbitrage/plans/sync-projector-locking/contract.md`
> Mirror: `FE_arbitrage/plans/sync-projector-locking/contract.md` (byte-identical)
> Change control: human approval + version bump + mirror sync.
> Origin: QA regression after `qa-blockers` fixes surfaced a DB lock pile-up (search 500/timeout) and continuing background deadlocks.

## 1. Scope

### In scope (BE only, no API change)
1. **Projector transaction scope** — the trader bucket projector holds an open transaction for its entire (now-long) rebuild, taking AccessShare locks on six source tables for minutes and blocking DDL (partition `DROP`) → lock pile-up.
2. **Sync write deadlock retry** — the sync workers (`Workers=4`) write concurrently to shared tables/partitions and hit `deadlock detected (SQLSTATE 40P01)`; on deadlock they drop the update instead of retrying (unlike the WS harvest path, which already retries).

### Out of scope
- Hyperliquid `429` rate-limit — already owned by `plans/hl-rate-budget/contract.md` (W4 budget + Retry-After). Not duplicated here.
- Partition/retention `DROP TABLE` job itself — unchanged; these fixes reduce the contention that blocks it.
- The earlier `qa-blockers` items (admin CSP/auth, account-size, venue cleanup) — closed.
- No new endpoints, no DTO changes, no DB migrations.

### Precedence
Hard rules > AGENTS.md > this contract > task instructions.

## 2. Verified root causes

### B1 — Projector holds a transaction across the rebuild
`internal/trader/overview_bucket_projector.go` `refreshOnce`:
- begins a transaction `p.repo.pool.Begin(ctx)`,
- takes `pg_try_advisory_xact_lock('trader_bucket_projector:'||venue)`,
- reads the source watermark via `tx.QueryRow(...)`,
- then runs the **entire rebuild** via `p.repo.*` / `p.svc.*` (separate pool connections) while the transaction stays **open (idle in transaction)**,
- commits `tx` only at the end.

Consequence: the transaction holds `AccessShare` locks on `trader_period_metrics`, `trader_equity_daily`, `trader_daily_stats`, `trader_positions`, `trader_trades`, `trader_registry` for the whole rebuild (minutes). This blocks concurrent DDL/`AccessExclusive` (e.g. the monthly partition `DROP TABLE trader_fill_buffer_YYYYMM`) and the queued writers behind it. Observed: PID idle-in-transaction ~9 min → `traders/search` 500 (30 s timeouts) until the backend was terminated. The rebuild became heavy because `qa-blockers` Fix 3 made account buckets non-empty (real wallets), so account bucket work no longer short-circuits.

### B2 — Sync writes drop the update on deadlock
`internal/trader/sync.go` runs `fanOut` with `Workers` goroutines (default 1; `internal/app/app.go` sets 4). Concurrent workers write to shared tables/partitions. On `deadlock detected (SQLSTATE 40P01)` the code only logs and returns:
- `sync …: wallet events projection failed` (`ProjectWalletEvents` / `ProjectWalletEventsIncremental` in `wallet_event_projector.go`),
- `sync …: intraday upsert failed` (`UpsertEquityIntraday` in `equity.go`).
There is no retry, so a transient deadlock permanently drops that wallet's projection/equity update. Contrast: `internal/trader/wsharvest.go:206` already retries on `deadlock`/`40P01`.

## 3. Resolved decisions

- **D1 — No long-lived transaction in the projector (CHOSEN: session-level lock).** Serialize with a session-level advisory lock (`pg_try_advisory_lock`/`pg_advisory_unlock`) on a dedicated acquired connection (no transaction), and run the rebuild with autocommit statements; keep `singleflight` as the in-process backstop. (Minimal commit-tx alternative not used.)
- **D2 — Retry transient deadlocks in sync.** Add a small `isDeadlockError` + `retryDeadlock` helper and wrap the deadlock-prone write calls; keep behavior identical on success and on non-deadlock errors.
- **D3 — Don't touch the 429 work.** Referenced to `hl-rate-budget`, not re-implemented.

## 4. Fix specs

### Fix 1 — Projector transaction scope (BE)

File `internal/trader/overview_bucket_projector.go`, `refreshOnce`:

Replace the current "one transaction for advisory lock + watermark + rebuild" with:

1. Acquire a dedicated connection and take a **session-level advisory lock** (not `_xact_`):
   ```go
   conn, err := p.repo.pool.Acquire(ctx)
   if err != nil { return }
   defer conn.Release()
   var locked bool
   if err := conn.QueryRow(ctx,
       `SELECT pg_try_advisory_lock(hashtext('trader_bucket_projector:' || $1::text))`, venueID).Scan(&locked); err != nil || !locked {
       return
   }
   defer conn.QueryRow(ctx,
       `SELECT pg_advisory_unlock(hashtext('trader_bucket_projector:' || $1::text))`, venueID).Scan(new(bool))
   ```
2. Read the source watermark and `GetProjectorState` with **autocommit queries** (pool or the acquired `conn`), no `Begin`.
3. Run the existing rebuild loop unchanged (it already uses `p.repo.*` autocommit calls).
4. Keep the `Enabled` gate, the freshness skip, and the `running → ready/error` state machine (`UpsertProjectorState`) unchanged.

Effect: no open transaction spans the rebuild, so no `AccessShare` locks are held for minutes; the advisory lock still serializes refreshes across processes, and `p.sf.Do` serializes within the process. (Alternative minimal fix, acceptable if session lock is awkward: keep `pg_try_advisory_xact_lock` + watermark in a short transaction, `Commit` before the rebuild, rely on singleflight. Implementer picks; contract prefers the session lock.)

### Fix 2 — Sync write deadlock retry (BE)

File `internal/trader/sync.go` (+ a shared helper; reuse the pattern from `wsharvest.go:200-215`):

1. Add helpers (package-level, e.g. in `sync.go` or `repository.go`):
   ```go
   func isDeadlockError(err error) bool {
       if err == nil { return false }
       s := err.Error()
       return strings.Contains(s, "deadlock") || strings.Contains(s, "40P01")
   }
   func retryDeadlock(ctx context.Context, attempts int, fn func() error) error
   ```
   `retryDeadlock` calls `fn` up to `attempts` times; on a non-deadlock error it returns immediately; on deadlock it waits a small backoff (e.g. 100ms, 200ms, 400ms) honoring `ctx` cancellation and returns the last error if exhausted.
2. Wrap the deadlock-prone writes in `sync.go` with `retryDeadlock(ctx, 3, ...)`, at minimum:
   - `ProjectWalletEvents` / `ProjectWalletEventsIncremental` (the "wallet events projection failed" site),
   - `recomputeAffected` / `recomputeAffectedIncremental`,
   - `UpsertEquityIntraday` and `UpsertEquityDaily` (the "intraday upsert failed" site),
   - `PurgeBuffer`, `ReplacePositions`.
   On retry-exhausted deadlock, preserve the existing log line (do not fail the whole wallet pass beyond current behavior).

No behavior change on success; no new deps.

## 5. API / DTO contract

No new, removed, or reshaped endpoints. No FE change. No mock/conformance surface.

## 6. Validation

- Fix 1: `refreshOnce` must not issue `pool.Begin` spanning the rebuild; advisory lock is session-scoped and released via `defer`.
- Fix 2: a deadlock error is retried up to the cap; non-deadlock errors are not retried; `ctx` cancellation aborts the retry loop.

## 7. Permissions / security

None. No auth, secret, or migration changes.

## 8. Test expectations

Tier: **L2** (concurrency/DB touched → flag for `code-reviewer`; no money/migration).

- Fix 1:
  - Unit: a testable extraction of lock acquisition asserts it uses `pg_try_advisory_lock` (session) and not `pg_try_advisory_xact_lock`/`Begin`.
  - Integration (tag `integration`, DB on `:5433`): `refreshOnce` completes and leaves the projector state `ready`; no open transaction remains in `pg_stat_activity` attributable to the projector after completion.
- Fix 2:
  - Unit: `isDeadlockError` matches `"deadlock detected (SQLSTATE 40P01)"` and `"40P01"` and rejects normal errors; `retryDeadlock` returns success on 2nd try, retries N times on persistent deadlock, does not retry a non-deadlock error, and returns on `ctx.Done()`.
- Run: `go vet ./...`, `go test -short -count=1 ./internal/trader/...`; integration as available.

## 9. Risk flags

- **concurrency** — advisory-lock change + deadlock retry (flag for `code-reviewer`).
- **DB / migrations** — no schema change; lock-behavior change only.

## 10. Acceptance criteria

1. During a bucket refresh, no `idle in transaction` transaction from the projector persists beyond the watermark read; `pg_stat_activity` shows no long-lived projector lock.
2. A forced concurrent write (integration test) that previously deadlocked now succeeds or retries without dropping the update; no new `40P01`-dropped writes in normal operation.
3. `traders/search`, `public/venues`, `traders/overview` remain 200; no lock pile-up under routine bucket/sync load.
4. No regressions in the `qa-blockers` fixes (admin console, account-size, venues).

## 11. Version

- v1.0 — Approved, 2026-12-06. Fix 1: session-level advisory lock. Fix 2: retry cap 3. Dispatch authorized.
