# Trader Storage Retention & Growth Control — Contract v1.1

> **Status:** A + B shipped; C closed (no code) — see §5
> **Date:** 2026-12-05
> **Shipped:** Group A `ea89e1b`; Group B `60bd315` (migration 000054)
> **Canonical:** `go_be_arbitrage/plans/trader-storage-retention/contract.md`
> **Mirror:** none (BE-only task, no FE work)
> **Change control:** any change requires human approval + version bump. Workers are read-only on this file.

## 1. Scope & precedence

Hard rules > `AGENTS.md` > this contract > task instructions.

### 1.1 Goal

Stop the unbounded disk growth of the trader scanner tables (`trader_fill_buffer` ~25GB, `trader_wallet_event` ~29GB, `trader_trades` ~4.6GB) by (a) closing the missing global-retention gap, (b) shrinking retention windows, (c) making windows env-configurable, and (d) moving to time-partitioned storage so retention becomes `DROP PARTITION` instead of slow, bloat-producing `DELETE`.

Work is delivered in **three sequential groups** (A → B → C). Each group is **verified and committed before the next starts**. Group C was re-assessed after B and closed without code (see §5).

### 1.2 In scope

- Group A (logic + config, no schema): add `trader_fill_buffer` to the global retention job; reduce default retention windows; wire retention durations (and the fill-buffer purge window) to env/config.
- Group B (schema): convert the three tables to time-range partitions (monthly); retention switches to dropping old partitions; remove indexes made redundant by partitioning.
- Operational step after each group (human/ops, not code): `VACUUM` / `pg_repack` to reclaim existing bloat.

### 1.3 Out of scope

- No API changes; no response-shape changes; no FE changes. `POST /v1/storage/retention/cleanup` and `GET/POST` trader endpoints keep identical contracts.
- No change to ingestion/fetch logic beyond retention wiring.
- No change to `trader_daily_stats` / `trader_period_metrics` / `trader_market_daily_stats` retention semantics.
- Group C (numeric precision reduction + `coin`/`market` normalization) — **closed, not implemented**; see §5.

### 1.4 Decisions

| ID | Decision |
|----|----------|
| D1 | `trader_fill_buffer` gets a **global** retention delete (`filled_at < now - interval`) in `RunFullCleanup`, in addition to the existing per-wallet `PurgeBuffer`. The per-wallet purge and the global cleanup share the same window so they never disagree. |
| D2 | New retention defaults: `TraderFillBufferMaxAge` = 14d, `TraderTradesMaxAge` = 30d, `TraderWalletEventMaxAge` = 30d. `PurgeRetention` (sync option) = 14d. |
| D3 | Retention durations are moved from hardcoded `DefaultRetentionConfig()` into `internal/config` env vars, so ops can tune them without a code change. |
| D4 | `trader_wallet_event.id BIGSERIAL` is **kept** — it is consumed by `tradergroup/alerts_eval_events.go` (dedup key `alertID|subject|id`) and `tradergroup/activity.go` (event ID hash). Do not drop it in Group B. |
| D5 | Partition key per table: `trader_fill_buffer` on `filled_at`, `trader_wallet_event` on `occurred_at`, `trader_trades` on `closed_at`. Monthly RANGE partitions. |
| D6 | Any UNIQUE/PK on a partitioned table must include the partition key (PostgreSQL requirement). Constraint adjustments are listed in §4.2. |
| D7 | Retention for the three partitioned tables becomes "drop partitions fully older than the window" (plus a boundary partition partial delete if a partition straddles the cutoff). The existing `DELETE`-based cleanup methods remain for safety/non-partitioned tables but are no longer the primary path. |
| D8 | Wallet-level "ALL" metrics and overview buckets continue to read `trader_daily_stats`/`trader_period_metrics` (400d), **not** `trader_trades`/`trader_wallet_event`. Shorter windows on the three tables must not regress those. (Verified: overview bucket uses 30D default range; market-detail `from/to` is user-supplied and returns empty when pruned — acceptable.) |

## 2. Execution model (phased)

| Group | Type | Tier | Dispatch gate |
|-------|------|------|---------------|
| A | Logic + config, no schema | L2 | After human approves this contract |
| B | Schema migration (partition) | L3 | After A is verified + committed |
| C | Type/normalization refactor | — | Closed — not implemented, see §5 |

Each group produces its own `checkpoints.md` entry and is human-committed before the next begins. No code for B starts until A's acceptance + commit.

## 3. Group A — close retention gap + shrink windows + config (no schema)

### 3.1 Add `trader_fill_buffer` to global retention

`internal/storage/retention_service.go`:

1. Add `CleanupTraderFillBuffer(ctx, maxAge)` → `DELETE FROM trader_fill_buffer WHERE filled_at < NOW() - $1::interval`.
2. Add `TraderFillBuffer int64` to `RetentionResult`.
3. Add `TraderFillBufferMaxAge time.Duration` to `RetentionConfig` and `DefaultRetentionConfig`.
4. Wire into `RunFullCleanup` (`run("trader_fill_buffer", ...)`), before `trader_trades`/`trader_wallet_event`.
5. Add `trader_fill_buffer` count to the retention worker log fields in `internal/app/app.go:runRetentionWorker`.

### 3.2 Shrink default windows

- `internal/trader/sync.go:66` `PurgeRetention` 60d → **14d**.
- `internal/storage/retention_service.go` `DefaultRetentionConfig()`:
  - `TraderTradesMaxAge` 60d → **30d**.
  - `TraderWalletEventMaxAge` 90d → **30d**.
  - new `TraderFillBufferMaxAge` = **14d** (D2).

### 3.3 Wire retention to config/env (D3)

- Add fields to `internal/config/config.go` (mirror the existing `SyncFullLookback*` pattern) with defaults matching D2:
  - `ARBITRAGE_RETENTION_FILL_BUFFER` (14d)
  - `ARBITRAGE_RETENTION_TRADER_TRADES` (30d)
  - `ARBITRAGE_RETENTION_WALLET_EVENT` (30d)
  - `ARBITRAGE_SYNC_PURGE_RETENTION` (14d) → feeds `SyncOptions.PurgeRetention`
- Replace `storage.DefaultRetentionConfig()` at both call sites (`internal/app/app.go:513` and `internal/storage/handler.go:274`) with a config-derived `RetentionConfig`.
- Keep `DefaultRetentionConfig()` as the fallback for tests; production uses env-derived values.

### 3.4 Group A verification

- `go vet ./...`, `golangci-lint run ./...`.
- `go test -short -race -count=1 ./internal/storage/... ./internal/trader/... ./internal/config/...`.
- `go test -tags=integration -race -count=1 ./internal/storage/...` (fill-buffer cleanup deletes rows older than window and leaves recent rows).
- Unit tests: `CleanupTraderFillBuffer` SQL shape; `DefaultRetentionConfig` values; config env parsing defaults/overrides; `PurgeRetention` default.
- Ops check (human): run `POST /v1/storage/retention/cleanup`, confirm `trader_fill_buffer` count drops and table size shrinks after `VACUUM`.

## 4. Group B — time partitioning + partition-drop retention (schema)

### 4.1 Migration `000054_trader_partitioned_retention`

Convert the three tables to monthly RANGE-partitioned tables. Approach (non-destructive, online-safe):

1. Create new partitioned tables (`trader_fill_buffer_p`, `trader_wallet_event_p`, `trader_trades_p`) with the same columns plus the partition key as required.
2. Attach initial partitions for the current + recent months.
3. Backfill existing rows into the new tables (idempotent, batched).
4. Rename old → `_old`, new → canonical name (single `ALTER ... RENAME` pair under a short write lock), or `ALTER TABLE ... ATTACH PARTITION` the legacy table as the "current" partition if column sets are identical.
5. Down migration restores the pre-partition shape (reverse rename + drop partitioned tables), retaining data.

### 4.2 Constraint adjustments (D6)

- `trader_fill_buffer`: `UNIQUE (venue_id, wallet_address, market, exchange_tid)` → `(..., filled_at)` added.
- `trader_wallet_event`: `PRIMARY KEY (id)` → `(id, occurred_at)`; `UNIQUE (dedup_key)` → `(dedup_key, occurred_at)`. `dedup_key` is deterministic per fill so the widened key remains effectively unique in practice (documented).
- `trader_trades`: PK `(venue_id, wallet_address, market, opened_at, closed_at)` already includes `closed_at` → unchanged.

### 4.3 Retention switch (D7)

- New `DropTraderPartitionsOlderThan` (or extend the existing cleanup) that detaches+drops partitions whose upper bound is older than the window, and prunes the boundary partition via targeted `DELETE` only when a partition straddles the cutoff.
- Keep `CleanupTraderFillBuffer` / `CleanupTraderTrades` / `CleanupTraderWalletEvent` as fallbacks; they now operate on the partitioned table and only scan the trailing partition(s).

### 4.4 Index cleanup after partitioning

- `idx_trader_wallet_event_time (occurred_at DESC)` becomes redundant once retention is partition-drop; drop it. Keep `idx_trader_wallet_event_wallet (venue_id, wallet_address, occurred_at DESC)` and `idx_trader_wallet_event_wallet`-style per-wallet indexes (they are used by per-wallet scans).
- `idx_trader_fill_buffer_wallet_time`, `idx_trader_trades_wallet_closed`, `idx_trader_trades_market_closed` are recreated as local (partitioned) indexes.

### 4.5 Group B verification

- `go vet ./...`, `golangci-lint run ./...`.
- Unit + handler tests for the retention/partition plumbing.
- Integration (`-tags=integration`): migration up partitions + backfills; retention drops old partitions and leaves in-window rows; down migration restores; write-path (`ReplaceTradesForDay`, `UpsertBufferFills`, `UpsertWalletEvent`) still works against partitioned tables; parity test comparing partitioned vs. plain-table query results for the same data.
- E2E smoke (`-tags=e2e`): trader activity + market-detail + overview buckets return expected rows after cutover.
- `docs/TESTPLAN.md` updated.

## 5. Group C — final decision (v1.1): not implemented as code

After Group A (leak fix + tighter windows) and Group B (partitioning), the root cause of unbounded growth is removed: raw fills are pruned globally, windows are bounded (14d/30d/30d), and retention is `DROP PARTITION` instead of bloat-producing `DELETE`. The original Group C ideas were re-assessed and **rejected**:

| Idea | Decision | Rationale |
|------|----------|-----------|
| Reduce `NUMERIC(30,12)` precision | Rejected | Money/PnL/price correctness risk (tiny asset prices ~1e-8, large notional); violates the money-safety rule; marginal size win. |
| Normalize `coin`/`market`/`wallet_address` to IDs | Rejected | Cross-cutting refactor across many queries + API; high risk, out of proportion to benefit. |
| Hash `dedup_key` to a fixed size | Rejected | `exchange_tid` is not stored in `trader_wallet_event`, so the original key cannot be reconstructed — a down migration would be lossy; marginal win once the table is 30d-partitioned. |

The remaining growth is **existing historical bloat** from the old row-`DELETE` retention, which is reclaimed operationally (no code, no money/API change):

- `pg_repack` (preferred, online) or `VACUUM (FULL, ANALYZE)` (locks) on the three tables to reclaim dead space.
- Lower autovacuum thresholds on hot/boundary partitions (e.g. `autovacuum_vacuum_scale_factor = 0.05`) so dead tuples do not accumulate.
- Review `pg_stat_user_indexes.idx_scan`; drop any B-added index (`idx_fill_buffer_wallet_market_time`, `idx_wallet_event_wallet_market_time`) that shows zero scans in production.
- Confirm retention drops partitions: old months disappear from `pg_inherits` and the `trader_*` counts in the retention log.

Acceptance: table+index sizes drop after reclaim; no code change; money/API semantics untouched. Any future proposal to change money column precision or normalize identifiers requires a fresh contract (v2) with explicit money-risk review.

## 6. Retention values summary

| Setting | Old | New (A) |
|---------|-----|---------|
| `PurgeRetention` (fill buffer, per-wallet) | 60d | 14d |
| `TraderFillBufferMaxAge` (global) | — (missing) | 14d |
| `TraderTradesMaxAge` | 60d | 30d |
| `TraderWalletEventMaxAge` | 90d | 30d |

## 7. Testing requirements (per `AGENTS.md` tiers)

- **Group A:** L2 — unit + handler + targeted regression + `go vet`; `docs/TESTPLAN.md` updated (behavior/config change).
- **Group B:** L3 — full matrix (unit/handler/integration/e2e) + `docs/TESTPLAN.md` + migration tests. Migration diff triggers risk review per ORCHESTRATOR v2 §4.
- No FE tests (no FE changes).

## 8. Acceptance criteria

Group A:
- `trader_fill_buffer` is pruned by `RunFullCleanup` (verified by log count + row-count drop).
- Retention windows are D2 values and come from env/config (override is effective).
- Full test gate green; human runs `VACUUM` and confirms reclaimed space.

Group B:
- Three tables are range-partitioned (monthly); retention drops old partitions.
- Write paths (fill buffer upsert, wallet-event upsert, trade replace) and read paths (group activity/alerts, market-detail trades, overview buckets) behave identically to before (parity test).
- Full test gate green; `EXPLAIN` shows partition pruning on the retention and per-wallet queries.

## 9. Rollout & rollback

- Group A is code/config only; rollback = revert commit (defaults restored). Running cleanup again with old values does not corrupt data (deletes are time-windowed).
- Group B up migration is non-destructive (old data retained under `_old` until verified). Rollback = down migration (reverse rename) + revert BE.
- Deploy order (B): migrate → deploy BE → run `VACUUM`/`pg_repack` during low traffic.
- Retention deletes are idempotent and window-bounded; no risk of deleting in-window data if the window is configured correctly.

## 10. Work breakdown (dispatch per group, sequential)

Group A:
1. `retention_service.go`: `CleanupTraderFillBuffer` + `RetentionResult`/`RetentionConfig` + `RunFullCleanup` wiring.
2. `sync.go`: `PurgeRetention` default 14d.
3. `config.go` + `app.go` + `storage/handler.go`: env-driven retention + `SyncOptions.PurgeRetention`.
4. Tests (unit/integration) + `docs/TESTPLAN.md`.

Group B (after A committed):
1. Migration `000054` (partition + backfill + down) + retention partition-drop.
2. Constraint adjustments + index cleanup.
3. Verify write/read paths + parity integration test.
4. Full test matrix + `docs/TESTPLAN.md`.

Group C: closed without code (see §5); remaining work is operational reclaim.

## 11. Risks

- **Open-cycle reconstruction** when `PurgeRetention` shrinks: steady-state incremental sync carries open cycles via `trader_wallet_cycle_state` (`sync.go:999`), so open positions are not lost; only a fresh/backfilled wallet relies on full-buffer reconstruction. Mitigation: keep 14d (not shorter) and keep the value env-tunable (D3).
- **Partition PK/unique widening** (D6) loosens `dedup_key` uniqueness across `occurred_at`. Mitigation: dedup_key is deterministically derived from the fill, so collisions are not introduced in practice; documented + covered by the idempotent-upsert tests.
- **Migration backfill time** on ~29GB `trader_wallet_event`. Mitigation: batched/idempotent, run during low traffic; `_old` table kept until verified.
- **Retention `DELETE` bloat** returns if partition-drop path is bypassed. Mitigation: retention uses `DROP PARTITION` for the three tables (D7).

## 12. Version

- v1.1 (A+B shipped, C closed). Bump on any scope/contract change per change control.
