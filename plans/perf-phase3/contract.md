# Perf Phase 3 — Group Summary Read Model + Cold Overview Optimization Contract v1.0

> **Status:** Approved v1.0 (2026-12-23) — dispatch held pending human go.
> **Canonical:** `go_be_arbitrage/plans/perf-phase3/contract.md`
> **Mirror:** `FE_arbitrage/plans/perf-phase3/contract.md` (byte-identical)
> **Scope:** Backend + local performance validation only. **No API / DTO / route / handler / Swagger / FE changes.** No CI workflow changes.

## 1. Goal

1. **Group summary read model**: `GET /v1/trader-groups` must read precomputed
   per-group summaries for the fast path instead of recomputing O(members)
   aggregates on every request (Phase 2 removed live transfers but the list is
   still O(members), p95 ~534ms on the small-fleet run). Keep exact response
   behavior; fall back to live aggregation for missing/stale summaries.
2. **Cold overview series + bucket optimization**: consolidate the cold
   `AggregateOverviewSeries` queries into one materialized pass and add the
   equity covering index needed by latest-equity/account series; warm bucket
   read-model/projector path so the first cold requests meet targets. Keep
   Phase 1 cache/SWR/snapshot behavior unchanged.
3. **Canonical baseline first**: before/with implementation, the full reference
   dataset must be re-measured (`100k wallets / 30k cohort x 30 days / 10 groups
   x 50 members / 500 follows`). Phase 2 group_compare small-fleet mismatch
   (`5 groups x 100 members`) must not be reused as baseline.

## 2. Locked decisions

- Group summary read model: **in scope**.
- Cold overview series + bucket optimization: **in scope**.
- `period=ALL` / cash-flow lookback 180 days: **unchanged** (`partial=true`,
  `ROI=null`, no enqueue; no 400-day backfill).
- Group compare bounded parallel (Phase 1): **unchanged** (regression guard
  only).
- `period=ALL` group-list summaries remain computed/read exactly as current
  semantics (ROI null when cash flows are unavailable); summary rows store the
  same status/partial/roi values as live computation.
- API/DTO/FE/Swagger: **no changes**.
- CI: **local/manual only**; do not add a GitHub Actions perf workflow.

## 3. Endpoints and API behavior (unchanged)

No route, method, request, response DTO, field, status code, error envelope,
auth, or permission changes.

- `GET /v1/trader-groups` keeps all params (`search`, `favorite`, `status`,
  `period`, `sort`, `dir`, `page`, `page_size`) and response/meta shape.
  `period` remains `1D/7D/30D/90D/ALL` with current validation.
- `GET /v1/trader-follows`, `GET /v1/traders/overview`,
  `/v1/traders/overview/series`, bucket endpoints, and all other endpoints keep
  exact current behavior.
- No frontend code changes (`FE_arbitrage/src` untouched).

## 4. Item 1 — Group summary read model

### 4.1 Semantics

`GET /v1/trader-groups` current behavior is the source of truth. For each
group/period, the precomputed summary must produce the same metric fields as
live `Repository.List`:

`member_count`, `window_days`, `account_value`, `unrealized_pnl`, `roi`,
`volume`, `open_positions`, `win_rate`, `data_status`, `partial`,
`missing_wallets`.

Group metadata (`name`, `description`, `is_favorite`, `notify_enabled`,
`updated_at`) and `followed_count` stay live/current (not part of the metric
summary) so rename/favorite/follow changes never serve stale metadata.

### 4.2 Fast path / fallback rules

- Read summaries for all of the user's groups for the requested `period`.
- A summary is usable when present and `computed_at` is within **15 minutes**
  (`now - computed_at <= 15m`).
- Usable summary: build `GroupListItem` from live group metadata + summary
  metrics (exact same sort/filter/pagination/response logic as today).
- Missing or stale summary for a group: compute that group via the current
  live aggregation path (Phase 2 `List` logic), return it normally, and
  **enqueue** a non-blocking refresh for `(group_id, period)`. Never block the
  request on refresh or make partial/stale semantics worse.
- `followed_count` remains live via a batch query for the user's groups.
- Sorting, filtering (`search`, `favorite`, `status`), pagination, `total`,
  `meta` and group ordering must be identical to live results.

### 4.3 Storage — migration `000071`

Create `migrations/000071_perf_phase3.up.sql` and `.down.sql` (next free number
after Phase 2 `000070`; do not touch `000065`-`000070`). It contains both the
summary table and the equity covering index from section 5.

```sql
CREATE TABLE IF NOT EXISTS trader_group_summaries (
    group_id        UUID NOT NULL REFERENCES trader_groups(id) ON DELETE CASCADE,
    period          TEXT NOT NULL CHECK (period IN ('1D','7D','30D','90D','ALL')),
    member_count    INT NOT NULL DEFAULT 0,
    window_days     INT NOT NULL DEFAULT 0,
    account_value   NUMERIC(30,12) NULL,
    unrealized_pnl  NUMERIC(30,12) NULL,
    roi             NUMERIC(20,12) NULL,
    volume          NUMERIC(30,12) NULL,
    open_positions  INT NOT NULL DEFAULT 0,
    win_rate        NUMERIC(20,12) NULL,
    data_status     TEXT NOT NULL,
    partial         BOOLEAN NOT NULL DEFAULT FALSE,
    missing_wallets INT NOT NULL DEFAULT 0,
    computed_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (group_id, period)
);
CREATE INDEX IF NOT EXISTS idx_group_summaries_computed_at
    ON trader_group_summaries (computed_at);
```

Down migration drops `idx_group_summaries_computed_at` / table and the index
from section 5 (use `IF EXISTS`).

### 4.4 Refresh worker / invalidation

- New bounded background projector/worker in `internal/tradergroup` (same
  lifecycle pattern as the Phase 2 cash-flow worker): started in `App.Run`
  with app ctx, stopped on cancellation; no HL/upstream calls; DB-only.
- In-memory deduplicating queue keyed `(group_id, period)`; non-blocking enqueue
  (drop + counter when full; repair sweep recovers); max concurrency **2**
  summary computations.
- Triggers:
  - **List**: enqueue missing/stale `(group_id, period)` (non-blocking).
  - **AddMembers / RemoveMembers** (successful change): delete/invalidate that
    group's summary rows (all periods) and enqueue `30D` (plus the changed
    requested period on next List).
  - **Periodic refresh**: every **10 minutes**, refresh the **30D** summary for
    groups in bounded batches (max 100 groups per tick), using the same
    computation as live List; other periods are refreshed on demand by List
    enqueue + stale fallback. Do not scan/summarize groups with no members.
- Success upserts the row (`computed_at=now`); failure leaves existing row
  untouched (stale fallback handles it) and counts failure; no list request
  fails because of the projector.
- Counters/logging for queued/refreshed/failed/dropped/stale reads (same style
  as Phase 2 cashflow worker). No new admin setting/API.
- Summary computation must reuse/extract the existing List aggregation logic
  (one source of truth) so metric parity is enforceable by tests.

## 5. Item 2 — Cold overview series + bucket optimization

### 5.1 Overview series query consolidation

In `internal/trader/overview_repo.go` `AggregateOverviewSeries`:

- Consolidate the current 3 sequential queries (`AggregateDailyPnLSeries`,
  `AggregateAccountDailyPnLSeries`, `SeriesWalletCount`) so the 30-day
  `trader_daily_stats` window is materialized/scanned once (single SQL with
  materialized CTEs or one SQL returning both series + wallet count).
- Preserve exact output: same `pnl_series` rows/order/values, same
  `account_series` rows/order/values, same `series_wallets`, bucket boundaries,
  zero/null exclusion, UTC date semantics, and `OverviewSeries` response
  shape. Empty results stay non-nil empty slices.
- Phase 1 memory cache/SWR/DB snapshot/warm refresh behavior stays unchanged.
- Do not add fields to the response or change snapshot payload semantics.

### 5.2 Index (in migration 000071)

Add an equity covering index for the latest-equity/account-series query that
uses `COALESCE(end_equity_perp, end_equity)`:

```sql
CREATE INDEX IF NOT EXISTS idx_equity_wallet_date_perp
    ON trader_equity_daily (venue_id, wallet_address, stat_date DESC)
    INCLUDE (end_equity, end_equity_perp);
```

- Keep the existing `idx_equity_wallet_date` (no drop in this phase).
- Verify `EXPLAIN (ANALYZE, BUFFERS)` uses the new index (no full equity scan /
  no large temp sort spill on the reference data). Existing
  `idx_daily_stats_date` / `idx_period_metrics_cover` may be used; do not add
  redundant indexes unless EXPLAIN proves a gap.
- Down migration drops the new index; do not drop existing indexes.

### 5.3 Bucket cold path

- Ensure bucket read-model/projector refresh is triggered at startup (for the
  active venue) and after invalidation, so `BucketDetail`, `BucketWallets`,
  `BucketMarkets` do not repeatedly pay full cold compute.
- Keep Phase 1 read-model/cache semantics and response shapes unchanged.
- If the first request still computes live (read model absent/stale), it must
  remain correct and fall back to the existing live path.
- Add a cold k6 script (no warm-up) to measure first-call latency after
  clearing the perf venue's snapshot/bucket read-model rows and restarting BE;
  do not add CI workflows.

## 6. Performance acceptance (local/manual; reference dataset)

Reference seed (canonical): `PERF_WALLETS=100000`,
`PERF_OVERVIEW_WALLETS=30000`, `PERF_DAYS=30`, `PERF_TRADES_PER_WALLET=4`,
`PERF_GROUPS=10`, `PERF_GROUP_MEMBERS=50`, `PERF_FOLLOWS=500` (or explicit
`PERF_GROUPS=10 PERF_GROUP_MEMBERS=50` on the fast small-fleet DB for quick
checks; `group_compare` must always use 50-member groups for comparison).

| Area / flow | Previous | Phase 3 target |
|---|---:|---:|
| `watchlist_list` (30D, read-model warm) | Phase 2: avg 462 / p95 534ms (small-fleet) | **p95 < 300ms, p99 < 600ms** |
| `group_compare` (5 groups x 50 members) | Phase 1: avg 640 / p95 688ms | **p95 < 1000ms** (no regression) |
| `overview_series` cold (no memory/snapshot) | ~3.2-4.8s | **p95 < 1500ms, p99 < 3000ms** |
| `overview_series` warm | avg 7 / p95 14ms | **p95 < 500ms** (unchanged) |
| `bucket` cold first call (detail/wallets/markets) | ~1.6-3.1s observed | **p95 < 2000ms, p99 < 4000ms** |
| `bucket` warm | avg 13-58 / p95 68-96ms | existing **2500/4000ms** threshold, no regression |
| Other areas (`scanner`, `follows_list`, `group_detail`, `overview`, `market`, `wallet_sync`, `live`, `writes`) | within existing thresholds | **No regression; thresholds unchanged** |

- k6 threshold updates (`perf/k6/lib/thresholds.js`): `watchlist_list: [300, 600]`;
  add cold-area thresholds as appropriate (`cold_overview: [1500, 3000]`,
  `cold_bucket: [2000, 4000]`); do not loosen any other limit.
- `smoke.js`: 100% checks, 0 failed requests.
- `all.js` canonical default 60s: 100% checks, 0 failed requests, all thresholds
  pass.
- `wallet-live.js` and `watchlist-writes.js`: 100% checks, no failed requests.
- Cold measurement procedure: documented in `perf/README.md` (clear perf
  venue's `trader_overview_series_snapshots` + bucket read-model rows, restart
  BE, run `perf/k6/cold.js` with no warm-up; coordinator runs it). Cold numbers
  are recorded in `docs/PERFORMANCE.md` by the coordinator after QA.
- Because this phase has **no CI workflow changes**, performance gates are
  local/manual commands in the README/Makefile only.

## 7. Test expectations

Unit / handler / integration (minimum):

- **Migration 000071**: up -> down -> up on dedicated test DB; table + indexes
  created/dropped/recreated.
- **Group summary parity**: for seeded groups/periods (`1D/7D/30D/90D/ALL`),
  summary fast path equals live `List` output for all metric fields, status,
  partial, missing_wallets, member_count, sort/filter/pagination/meta and
  followed_count/metadata.
- **Freshness/fallback**: fresh (<15m) uses summary; missing/stale triggers
  live fallback with identical response and non-blocking enqueue; summary
  upsert failure does not fail List; projector error leaves old row usable
  only via stale fallback path.
- **Invalidation**: AddMembers/RemoveMembers invalidate group summaries (all
  periods) and enqueue 30D; group delete cascades; periodic sweep bounded
  (max 100 groups/tick) and skips empty groups; queue coalescing/non-blocking
  drop/counters; context cancellation stops worker.
- **Cold queries**: consolidated `AggregateOverviewSeries` matches previous
  output exactly on seeded data (both series + counts, empty cases);
  `EXPLAIN` assertions verify the new equity index is used and no full-table
  scan/temp spill on the reference dataset; bucket cold fallback + projector
  warm path correctness.
- Existing `internal/trader`, `internal/tradergroup`, handler/E2E tests
  continue passing. No FE tests required because FE is unchanged.

## 8. Allowed files (BE worker)

May edit/create:
- `migrations/000071_perf_phase3.up.sql`, `000071_perf_phase3.down.sql`
- `internal/tradergroup/repository.go`, new `group_summary_repo.go` /
  `group_summary_worker.go` (names may vary), related `*_test.go`
- `internal/app/app.go` (wire/start/stop summary projector; no signature
  changes on clean dev)
- `internal/trader/overview_repo.go`, related `*_test.go` / integration tests
- `internal/trader/overview_bucket_projector.go` /
  `overview_bucket_service.go` only if needed for startup/warm-up correctness
- `perf/k6/lib/thresholds.js`, `perf/k6/cold.js` (new), `perf/README.md`
- `docs/TESTPLAN.md` (Phase 3 cases only)
- `plans/perf-phase3/checkpoints.md` (worker appends impl checkpoint)

Must not edit: `docs/swagger*`, routes/handlers/DTOs, FE repo,
migrations `000065`-`000070`, `plans/supervisor/**`, `contract.md` body,
`.github/workflows/**` (no CI changes), `git commit`/`git push`.

## 9. Commands the worker runs

```powershell
gofmt -w <touched Go files>
go vet ./internal/tradergroup/... ./internal/trader/... ./internal/app/...
go test -short -count=1 ./internal/tradergroup/... ./internal/trader/... ./internal/app/...
go test -tags=integration -count=1 ./internal/tradergroup/... ./internal/trader/...
```

- Race tests: attempt host `-race`; if cgo/gcc unavailable, run in Docker
  `golang:1.27.1` as in Phase 1/2 and report evidence; otherwise report BLOCKED.
- Integration tests use existing test-DB conventions (`localhost:5433`) and
  must apply migration 000071 cleanly.
- No API/DTO change -> no `swag init`.
- Full k6 canonical/cold baseline runs are coordinator/QA-run after worker
  completion; worker updates threshold/README/cold script only.

## 10. Out of scope

- Any API/DTO/route/handler/Swagger/FE change.
- 400-day `period=ALL` cash-flow backfill or lookback >180 days.
- Further group-compare batching/refactor (regression guard only).
- CI/nightly GitHub Actions workflow (local/manual only).
- WebSocket/admin watched markets.
- Real-time series (no stale cache) or changing Phase 1 cache/SWR TTLs.

## 11. Version history

| Version | Date | Change |
|---|---|---|
| v1.0 | 2026-12-23 | Approved/frozen Phase 3 contract: group summary read model (migration 000071), cold overview-series query consolidation + equity covering index, bucket cold warm-up, canonical baseline requirements, local-only validation |
