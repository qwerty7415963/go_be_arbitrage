# Performance Optimization — Phase 1 (BE-only) Contract v1.0

> **Status:** Frozen v1.0 (2026-12-21). Orchestrator + BE worker implement; QA verifies.
> **Canonical:** `go_be_arbitrage/plans/perf-phase1/contract.md`
> **Mirror:** `FE_arbitrage/plans/perf-phase1/contract.md` (byte-identical)
> **Scope:** `go_be_arbitrage` only. **No API / DTO / FE / Swagger changes.**

## 1. Goal

Apply the low-risk Phase 1 optimizations identified by the HTTP performance
baseline (`docs/PERFORMANCE.md`, run 2026-12-21, k6 suite in `perf/`):

1. **`GET /v1/traders/overview/series`** is uncached and computes 3 sequential
   aggregate queries on every call (p95 ~4.8s warm at 30k cohort × 30d). Add the
   same cache + snapshot + SWR pattern already used by `Overview`.
2. **Follows list** (`GET /v1/trader-follows`) runs an N+1 group-name query per
   follow (p95 ~609ms at 500 follows). Batch group memberships in one query.
3. **Group compare** (`POST /v1/trader-groups/compare`) runs `Stats` +
   `Performance` sequentially per group (p95 ~1.6s for 3 groups). Run per-group
   work concurrently with bounded concurrency and deterministic output order.

Phase 2 (group-list live transfer/cash-flow decoupling, persisted transfers /
read model, cold aggregate query rewrite, new indexes) is **not** part of this
contract and will be frozen separately after Phase 1 is measured.

## 2. Endpoints and API behavior (unchanged)

No route, method, request, response DTO, status code, error envelope, auth or
permission change.

| Endpoint | Auth | Contract behavior |
|---|---|---|
| `GET /v1/traders/overview/series?venue=` | Public | `200`; `data` remains `OverviewSeries` (`venue`, `period=30D`, `pnl_metric=realized_pnl`, `series_days=30`, `pnl_series[]`, `account_series[]`, `series_wallets`). Unknown venue remains `400 INVALID_FILTER`. Legacy/extra query params remain ignored as today. |
| `GET /v1/trader-follows?...` | JWT | Same `pages/page_size/period/search/sort/dir/filter` semantics; same `data` rows + `meta`; each row `in_groups` remains the caller's group names for that `(venue, wallet)`. |
| `POST /v1/trader-groups/compare` | JWT | Same body `{group_ids:[2..10], period}`, same response shape, group order equals request `group_ids` order, same overlap/warnings/stats/series; same errors (`COMPARE_TOO_FEW`, `COMPARE_TOO_MANY`, ownership/not-found). |

No DB write-path, sync, execution, copy-trade or strategy-bot behavior changes.

## 3. Item 1 — Overview series cache + snapshot + SWR

### 3.1 Storage

Add migration **`000069_perf_overview_series_snapshots.up.sql`** /
**`.down.sql`** (number reserved: `000065`-`000068` belong to parallel
strategy-bot work; `golang-migrate` permits the gap; do not renumber):

```sql
CREATE TABLE IF NOT EXISTS trader_overview_series_snapshots (
    venue_id    UUID PRIMARY KEY REFERENCES venues(id) ON DELETE CASCADE,
    computed_at TIMESTAMPTZ NOT NULL,
    payload     JSONB NOT NULL
);
```

Down: `DROP TABLE IF EXISTS trader_overview_series_snapshots;`.

Repo methods (in `internal/trader/overview_snapshot_repo.go` or a sibling
`overview_series_snapshot_repo.go`):
- `GetOverviewSeriesSnapshot(ctx, venueID) (*OverviewSeriesSnapshot, error)`:
  returns `(nil, nil)` when absent.
- `UpsertOverviewSeriesSnapshot(ctx, venueID, payload []byte, computedAt time.Time) error`:
  upsert on `venue_id`.

### 3.2 Service behavior (`OverviewSeries`)

Mirror `Overview` caching exactly, keyed by normalized venue code:

1. Memory cache: 15-minute fresh TTL; entry stores value + expiry + refreshing.
2. Fresh memory hit -> return an independent clone (caller mutation must not
   mutate cached slices; `-race` clean).
3. Expired memory entry -> serve stale immediately and trigger one async
   refresh (singleflight); refresh updates memory cache + DB snapshot.
4. Memory miss -> look up DB snapshot for venue; if `computed_at` is within
   **45 minutes**, decode payload; on success populate memory cache and return.
   A DB read error or decode failure is ignored (fall through to compute), not
   returned to caller.
5. Otherwise compute live via existing
   `repo.AggregateOverviewSeries(ctx, venueID, overviewPeriod, overviewPnlMetric, since)`
   (same `since` calculation as today), with singleflight on cache key so
   concurrent misses compute once; populate memory cache; best-effort upsert DB
   snapshot (snapshot write failure does not fail the response); return.
6. On live compute error: if a stale memory entry exists (expired), return stale
   as in step 3; with no entry return the error (current behavior). Unknown
   venue stays `400 INVALID_FILTER`.
7. Async refresh uses a background context bounded to at most 30s and must not
   panic; singleflight/mutex must be race-free.

### 3.3 Warm / refresh worker

- `RefreshOverviewSnapshots(ctx, venueID)` continues to refresh the existing
  overview snapshot/cache and additionally recomputes + upserts the overview
  **series** snapshot and updates the series memory cache. If the existing
  overview computation fails, return as today; series refresh is best-effort
  and must not break the overview snapshot refresh. If series computation fails,
  keep existing overview result and do not update series snapshot.
- `WarmOverviewCache` continues calling `RefreshOverviewSnapshots`, so both
  overview and series are warmed at startup and on the existing
  `overview_snapshot_interval_seconds` cadence (default 900s). No new setting.
- `Overview` itself (summary endpoint) must remain unchanged in behavior,
  including its existing cache snapshot table.

## 4. Item 2 — Follows list batch group names (remove N+1)

In `internal/traderfollow/repository.go` `List`:

- Remove the per-follow query
  `SELECT g.name FROM trader_group_members m JOIN trader_groups g ... WHERE g.user_id=$1 AND m.venue_id=$2 AND m.wallet_address=$3`.
- Fetch all group-name memberships for the caller's follows with **one** query
  (e.g. `SELECT m.venue_id, m.wallet_address, g.name FROM trader_group_members m JOIN trader_groups g ON g.id=m.group_id WHERE g.user_id=$1` or reuse/extend `inGroupsSet`), then map to each follow row.
- Populate `InGroups` for every returned row; keep filter behavior
  `filter=in_groups|not_in_groups` based on the same membership set. Preserve
  search, sort, dir, page/page_size, total/meta and response shape.
- Empty memberships remain a non-nil empty slice `[]` (do not emit `null`).
- `in_groups` name order is not semantically significant; sorting names
  ascending is acceptable and preferred for determinism.
- Other batch queries (period metrics, summary, positions) may be left as-is;
  do not change returned values or nullability.
- No N+1 query per follow in `List` after the change.

## 5. Item 3 — Group compare bounded parallel per-group work

In `internal/tradergroup/repository.go` `Compare`:

- Preserve ownership checks and request validation order; preserve response
  shape and values.
- Run per-group `Stats` + `Performance` concurrently across `group_ids` with
  **bounded concurrency max 4** (At most 4 groups in flight; within a group
  keep current logic/data as needed). Required result order is the original
  `group_ids` order for both `groups` and `series` slices (preallocate fixed
  slices / write by index; no concurrent append).
- If one or more groups error: wait for in-flight work to finish safely, then
  return the error for the **lowest request index** that failed (deterministic);
  never return partial success. Cancellation/error must not leak goroutines.
- Fill `member_count`, `stats`, series points, overlap, warnings exactly as the
  sequential implementation (same membership lists and overlap computation).
- No new API fields; no context/ownership weakening.

## 6. Performance acceptance (reference env: perf DB, 100k wallets, 30k cohort x 30d)

Measured with the existing k6 suite in `perf/` (BE built from this branch,
mock HL, `-hl-base-url`, `-hl-live-pacer 1ms`, `HL_BUDGET_ENFORCE=false`):

| Area / flow | Baseline p95 | Phase 1 target |
|---|---:|---:|
| `overview_series` (warm; `/v1/traders/overview/series`) | ~4,808 ms | **p95 < 500 ms, p99 < 1000 ms** |
| `follows_list` (500 follows) | ~609 ms | **p95 < 300 ms, p99 < 600 ms** |
| `group_compare` (3 groups) | ~1,625 ms | **p95 < 1000 ms, p99 < 2000 ms** |
| Other areas (scanner, market, wallet_sync, overview, bucket, watchlist_list, group_detail, watchlist_misc, live, writes, setup) | within existing thresholds | **No regression; existing thresholds still pass** |

- Update `perf/k6/lib/thresholds.js`: `overview_series: [500, 1000]`,
  `follows_list: [300, 600]`, `group_compare: [1000, 2000]`. Do not loosen any
  other limit. Update `perf/README.md` threshold table accordingly.
- `smoke.js`: 100% checks, 0 failed requests.
- `all.js` default 60s run: 100% checks, 0 failed requests, all thresholds pass.
- Cold series compute remains allowed (no snapshot/memory hit); correctness and
  shape must be identical; cold latency target is deferred.
- Record final baseline numbers in `docs/PERFORMANCE.md` only after the
  orchestrator runs the full perf suite (worker reports local evidence).

## 7. Test expectations

Unit / handler / integration (minimum):

- **Overview series cache/snapshot**
  - Fresh memory hit returns correct shape and cannot be mutated through the
    returned slices.
  - Expired memory entry returns stale immediately and refreshes asynchronously
    (singleflight; one refresh for concurrent callers).
  - Snapshot fresh (<45m) decode hit populates memory cache and avoids live
    compute; missing/stale/corrupt snapshot falls back to live compute.
  - Snapshot upsert failure does not fail response; live compute error behavior
    preserved; unknown venue still `400 INVALID_FILTER`.
  - `RefreshOverviewSnapshots` updates both overview + series snapshots;
    `WarmOverviewCache` warms both.
  - Snapshot repo round-trip: upsert -> get -> overwrite; absent returns nil.
  - Migration up/down/up succeeds on the test database.
- **Follows list**
  - Batch group names populate `in_groups` for all follows (multi-group,
    overlapping groups, no-group rows `[]`), filters `in_groups` /
    `not_in_groups` unchanged, sort/dir/page/total/meta unchanged, search
    unchanged.
  - Query count: no per-follow group-name query (helper/fake or integration
    evidence); response matches prior semantics.
- **Compare**
  - Multi-group response keeps request order for groups + series, same stats,
    members, overlap and warnings as sequential baseline; ownership/too-few/
    too-many errors unchanged; concurrent calls and `-race` pass; deterministic
    error precedence when multiple groups fail.
- Existing tests for all touched packages continue passing.
- Update `docs/TESTPLAN.md` with Phase 1 cases (`PERF-P1-*`) at the relevant
  section; do not disturb existing cases.

## 8. Allowed files (BE worker)

May edit/create:
- `migrations/000069_perf_overview_series_snapshots.up.sql`, `.down.sql`
- `internal/trader/overview_service.go`, `overview_snapshot_repo.go` (or new
  `overview_series_snapshot_repo.go`), related `*_test.go`
- `internal/traderfollow/repository.go`, related `*_test.go`
- `internal/tradergroup/repository.go`, related `*_test.go`
- `perf/k6/lib/thresholds.js`, `perf/README.md`
- `docs/TESTPLAN.md` (Phase 1 cases only)
- `plans/perf-phase1/checkpoints.md` (worker appends impl checkpoint)

Must not edit: `docs/swagger*`, routes/handlers/DTOs, FE repo, migrations
`000065`-`000068`, `plans/supervisor/**`, `contract.md` body (report ambiguity
instead), other features' files, `git commit`/`git push`.

## 9. Commands the worker runs

```powershell
gofmt -w <touched go files>
go vet ./internal/trader/... ./internal/traderfollow/... ./internal/tradergroup/...
go test -short -race -count=1 ./internal/trader/... ./internal/traderfollow/... ./internal/tradergroup/...
go test -tags=integration -race -count=1 ./internal/trader/... ./internal/traderfollow/... ./internal/tradergroup/...
```

- Integration tests use the existing test-DB conventions (`localhost:5433` /
  test Postgres when available; report `BLOCKED` if DB unavailable).
- No endpoint/DTO change -> no `swag init`.
- k6 perf run is performed by orchestrator/QA after worker completion; worker
  still verifies Go correctness and threshold file syntax.

## 10. Out of scope (Phase 2+)

- Group list live transfer/cash-flow decoupling, persisted transfer/cash-flow
  store, group summary read model.
- Cold aggregate query rewrite/consolidation, new indexes, materialized latest
  equity.
- `/v1/traders/overview/series` response format changes (e.g. adding source
  fields) and any FE work.
- WebSocket/admin watched markets.

## 11. Version history

| Version | Date | Change |
|---|---|---|
| v1.0 | 2026-12-21 | Frozen Phase 1 contract: series cache/snapshot, follows batch, compare parallel + perf thresholds |
