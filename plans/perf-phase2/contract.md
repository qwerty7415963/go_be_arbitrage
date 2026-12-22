# Perf Phase 2 — Group Detail / Watchlist Optimization Contract v1.0

> **Status:** Draft v1.0 (2026-12-22). Awaiting human approval before freeze.
> **Canonical:** `go_be_arbitrage/plans/perf-phase2/contract.md`
> **Mirror:** `FE_arbitrage/plans/perf-phase2/contract.md` (byte-identical)
> **Scope:** Backend + Performance only. **No API/DTO/FE changes.**

## 1. Goal

Optimize the remaining Phase 1 bottlenecks and cold paths without changing
request/response behavior:

1. **`watchlist_list` groups list**: currently p95 1.9s due to per-member live
   transfer enrichment (O(members), production HL pacer 200ms makes it much worse).
   Decouple live transfer/cash-flow work from the read path.
2. **`follows_list`**: already 202ms p95 after Phase 1; no further work in
   Phase 2 (keep as regression guard).
3. **Cold overview/bucket paths**: 5m–15m cold first-request latency; improve
   cold query/index and read-model warm-up.
4. **Group compare**: 688ms p95 after Phase 1 (target <800ms); no further work in
   Phase 2 (keep as regression guard).
5. **Live tabs**: 25ms cold / 8ms warm under 1ms pacer; production 200ms pacer
   remains the dominant cost (no change).

## 2. Endpoints and API behavior (unchanged)

No route, method, request, response DTO, status code, error envelope, auth or
permission change. All endpoints below remain exactly as today.

## 3. Item 1 — Group list live transfer/cash-flow decoupling (Hướng A)

### 3.1 Problem

`Repository.List` (`internal/tradergroup/repository.go`) calls `walletCashFlows`
per member, which calls `traderService.Transfers` → live HL fetch. This makes
group list latency O(members × pacer) and cannot be load-tested against
production HL.

### 3.2 Solution

- **Persist cash flows**: new table `trader_wallet_daily_cashflow`
  (`venue_id`, `wallet_address`, `stat_date`, `cashflow`, `updated_at`,
  PK `venue_id, wallet_address, stat_date`), populated by a background job
  using the existing HL client + budget/pacer (reuses `transferFetcher` seam).
- **Group list reads from DB only**: `List` no longer calls `walletCashFlows`;
  it fetches cash flows for all member keys in **one batch query** from the
  new table and computes TWR in Go as before.
- **Missing data semantics**: if a member has no cash-flow rows (or stale
  beyond 24h), ROI is `null` and `partial=true`, exactly as today when
  `walletCashFlows` returns `ok=false`.
- **Background refresh**: a new worker (similar to `runOverviewSnapshotWorker`)
  refreshes cash flows for active wallets on a configurable interval (default
  15m), with bounded concurrency and the shared HL budget/pacer. Member
  add/remove triggers an immediate refresh for the affected wallet(s).
- **No API change**: `GroupListItem.ROI` remains `*float64`; `partial` and
  `data_status` semantics unchanged.

### 3.3 Migration

`000070_perf_wallet_daily_cashflow.up.sql` / `.down.sql`:
```sql
CREATE TABLE IF NOT EXISTS trader_wallet_daily_cashflow (
    venue_id    UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    stat_date   DATE NOT NULL,
    cashflow    NUMERIC(30,12) NOT NULL DEFAULT 0,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address, stat_date),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry(venue_id, wallet_address) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_wallet_cashflow_lookup
    ON trader_wallet_daily_cashflow (venue_id, wallet_address, stat_date DESC);
```

Down: `DROP TABLE IF EXISTS trader_wallet_daily_cashflow;`.

## 4. Item 2 — Cold aggregate query consolidation (overview/bucket)

### 4.1 Overview series cold path

- Consolidate the 3 sequential queries in `AggregateOverviewSeries`
  (`AggregateDailyPnLSeries`, `AggregateAccountDailyPnLSeries`,
  `SeriesWalletCount`) into a single materialized CTE that scans
  `trader_daily_stats` once for the 30-day window and joins both bucket maps.
- Add covering index on `trader_daily_stats (venue_id, stat_date)
  INCLUDE (wallet_address, realized_pnl)` if `EXPLAIN` shows a seq scan or
  sort spill.
- `DISTINCT ON` latest equity: extend `idx_equity_wallet_date` INCLUDE to
  cover `end_equity_perp` (currently only `end_equity`), or add a new index
  `(venue_id, wallet_address, stat_date DESC) INCLUDE (end_equity, end_equity_perp)`.

### 4.2 Bucket detail cold path

- The read model + projector already handles warm; cold first request
  (`BucketDetail`/`BucketWallets`/`BucketMarkets`) falls through to live
  compute. Add a warm-up call in `Refresh` (projector already runs every 30m)
  and optionally on startup. No query rewrite needed if p95 < 2s cold.

## 5. Item 3 — Group compare further optimization (optional, deferred)

- After Phase 1 parallelization (688ms p95), further reduction requires
  batching shared member data across groups. This is higher-risk and lower
  priority; defer to Phase 3 unless Phase 2 measurements show regression.

## 6. Performance acceptance (target env: same as Phase 1)

| Area / flow | Phase 1 p95 | Phase 2 target |
|---|---:|---:|
| `watchlist_list` (groups list) | 1,884 ms | **p95 < 500 ms, p99 < 1000 ms** |
| `overview_series` cold (no snapshot) | deferred | **p95 < 1500 ms** (warm stays < 500) |
| `bucket` cold (detail/wallets/markets) | ~1.6s observed | **p95 < 2000 ms** |
| Other areas | within thresholds | **No regression** |

- `smoke.js`: 100% checks, 0 failed requests.
- `all.js` default 60s: 100% checks, 0 failed requests, all thresholds pass.
- Update `perf/k6/lib/thresholds.js`: `watchlist_list: [500, 1000]`,
  `overview_series_cold` (if added), `bucket` stays 2500/4000.
- Update `perf/README.md` and `docs/PERFORMANCE.md` with Phase 2 baseline.

## 7. Test expectations

- Migration up/down/up on test DB.
- Unit: cash-flow DB read + TWR computation; background refresh logic;
  `partial`/`ROI=null` when no cash-flow rows; member add/remove triggers
  refresh.
- Integration: cash-flow round-trip; group list read-only from DB (no live
  calls); cold overview series query consolidation correctness; index usage
  via `EXPLAIN`.
- No API/DTO/route/handler changes; no FE changes; no swagger.

## 8. Allowed files (BE worker, if approved)

May edit/create:
- `migrations/000070_perf_wallet_daily_cashflow.up.sql`, `.down.sql`
- `internal/tradergroup/repository.go`, `repository_integration_test.go`
- `internal/tradergroup/cashflow_repo.go` (new) or extend existing repo
- `internal/tradergroup/cashflow_worker.go` (new)
- `internal/app/app.go` (wire worker, if needed)
- `internal/trader/overview_repo.go` (consolidate queries)
- `internal/trader/overview_repo_test.go` / integration
- `perf/k6/lib/thresholds.js`, `perf/README.md`
- `docs/TESTPLAN.md` (Phase 2 cases)
- `plans/perf-phase2/checkpoints.md`

Must not edit: `docs/swagger*`, routes/handlers/DTOs, FE repo, migrations
`000065`-`000069`, `plans/supervisor/**`, `contract.md` body, `git commit`/`git push`.

## 9. Out of scope (Phase 3+)

- Group summary read model (materialized group metrics table).
- Real-time series (no stale cache).
- Cold query rewrite beyond what is listed.
- WebSocket/admin watched markets.

## 10. Version history

| Version | Date | Change |
|---|---|---|
| v1.0 | 2026-12-22 | Draft Phase 2 contract: group-list cash-flow decoupling, cold query/index, perf targets |
