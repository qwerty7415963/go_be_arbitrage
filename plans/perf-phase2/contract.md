# Perf Phase 2 — Group Watchlist Cash-Flow Decoupling Contract v1.0

> **Status:** Approved v1.0 (2026-12-22) — dispatch held pending human go.
> **Canonical:** `go_be_arbitrage/plans/perf-phase2/contract.md`
> **Mirror:** `FE_arbitrage/plans/perf-phase2/contract.md` (byte-identical)
> **Scope:** Backend + Performance only. **No API / DTO / FE / Swagger changes.**

## 1. Goal (Direction A)

Remove live Hyperliquid transfer fetching from the group-list read path:

- Persist daily deposit/withdraw cash flows in PostgreSQL, refreshed by a
  bounded background worker using the existing HL client + budget + pacer.
- `GET /v1/trader-groups` reads cash flows from the database only, in one
  batch for all members; ROI/TWR is still computed in Go with the same formula.
- Missing, stale, error, or insufficient-lookback data yields `partial=true`
  and `ROI=null` (same semantics as current `walletCashFlows` failure), never a
  blocked request.
- Lookback is fixed at **180 days**; `period=ALL` (400-day window) always yields
  `partial=true`, `ROI=null`, and never triggers a fetch.
- No group-summary/materialized read model in this phase (Phase 3).
- Cold overview-series / bucket query consolidation and indexes are **out of
  scope** and move to Phase 3.

Regression guards (must stay within existing thresholds, no code changes
required): follows list, group detail, group compare, scanner, wallet sync,
market, overview, bucket, wallet live tabs, watchlist writes.

## 2. Endpoints and API behavior (unchanged)

No route, method, request, response DTO, status code, error envelope, auth or
permission change.

| Endpoint | Auth | Contract behavior |
|---|---|---|
| `GET /v1/trader-groups?...` | JWT | Same params/response/meta. `period` stays `1D/7D/30D/90D/ALL` with current validation. `GroupListItem.ROI`, `partial`, `data_status` keep current types/semantics. |
| `GET /v1/trader-follows?...` | JWT | Unchanged. |
| `POST /v1/trader-groups/{id}/members`, `PATCH/DELETE .../members` | JWT | Same bodies/responses/errors; successful add enqueues cash-flow refresh for newly added members (side effect only). |
| All other endpoints | — | Unchanged. |

`period=ALL` (`days=400`) is never satisfiable by the 180-day lookback:
`flowsOK=false`, `partial=true`, `ROI=null` for the affected list rows, and no
worker enqueue is triggered for the ALL request.

## 3. Database schema — migration 000070

Create `migrations/000070_perf_wallet_cashflow.up.sql` and `.down.sql`
(number 000069 is reserved by Phase 1; do not renumber or reuse it):

```sql
CREATE TABLE IF NOT EXISTS trader_wallet_daily_cashflow (
    venue_id       UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    stat_date      DATE NOT NULL,
    cashflow       NUMERIC(30,12) NOT NULL DEFAULT 0,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address, stat_date),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_wallet_cashflow_lookup
    ON trader_wallet_daily_cashflow (venue_id, wallet_address, stat_date DESC);

CREATE TABLE IF NOT EXISTS trader_wallet_cashflow_state (
    venue_id        UUID NOT NULL REFERENCES venues(id) ON DELETE CASCADE,
    wallet_address  TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    status          TEXT NOT NULL CHECK (status IN ('ready', 'error')),
    lookback_days   INT NOT NULL DEFAULT 0 CHECK (lookback_days BETWEEN 0 AND 180),
    last_success_at TIMESTAMPTZ NULL,
    last_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    attempts        INT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_retry_at   TIMESTAMPTZ NULL,
    last_error      TEXT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_wallet_cashflow_state_repair
    ON trader_wallet_cashflow_state (status, last_success_at, next_retry_at);
```

Down migration:

```sql
DROP TABLE IF EXISTS trader_wallet_cashflow_state;
DROP TABLE IF EXISTS trader_wallet_daily_cashflow;
```

The state table is required to distinguish "never fetched" from "fetched
successfully with zero transfers".

## 4. Group-list DB-only cash-flow read

### 4.1 Batch read

Replace the per-member live `walletCashFlows` path in
`internal/tradergroup/repository.go` with one batch lookup for all unique
`(venue_id, wallet_address)` member keys (set-based `unnest`/join is fine;
number of queries must not grow with member count):

1. Read `trader_wallet_cashflow_state` for all member keys.
2. Read `trader_wallet_daily_cashflow` for valid keys and the requested window
   (`stat_date` from the period start through today, UTC day boundaries).
3. Build `map[walletKey]map[time.Time]float64`; compute TWR exactly as today.

A wallet key is **valid** when:

- `status = 'ready'`;
- `last_success_at` is not null and within **1 hour** of request time
  (`now - last_success_at <= 1h`; equality at boundary valid);
- `lookback_days >= requiredDays` where requiredDays is 1, 7, 30, 90 for
  `1D/7D/30D/90D`;
- for `period=ALL`: never valid (flowsOK=false, no enqueue).

A valid key with **zero** daily rows is a successful zero-flow wallet:
`flowsOK=true`, empty day map, ROI remains computable.

An invalid key sets `flowsOK=false` for that wallet (resulting in
`ROI=null`/`partial=true` as today) and enqueues a non-blocking refresh,
except for `period=ALL` (no enqueue).

The request path must make **zero** calls to `transferFetcher`,
`trader.Service.Transfers`, HL clients, or OnDemand fetchers. `List` must not
wait for queue capacity or worker completion.

### 4.2 Cash-flow formula (must match current walletCashFlows)

For each transfer row: `amt = UsdcValue` if non-nil else `Amount` (if both
missing treat 0); `cf = amt`; if `IsDeposit != nil && !*IsDeposit` then
`cf = -amt`; else if `Type == "withdraw"` then `cf = -amt`; if `IsDeposit ==
nil` on other types keep current switch behavior; aggregate `cf` by
`Time.UTC().Truncate(24h)`. Missing/blank wallet address/keys normalized as
today (`strings.ToLower(strings.TrimSpace(...))`, `venueID` key).

## 5. Cash-flow worker (hybrid: lazy + add-member + repair sweep)

### 5.1 Seams and wiring

- Add a worker/fetcher seam in `internal/tradergroup` that accepts paginated
  transfers, e.g. `func(ctx, venueCode, addr string, days, limit int, cursor
  string) (*trader.TransfersPage, error)`, wired in `internal/app/app.go` to
  `traderService.Transfers` (same live client, cache, budget, pacer).
- Start the worker from `App.Run` with the app context; stop on context
  cancellation. Maximum worker concurrency is **4** fetches in flight.
- `AddMembers` enqueues newly added `(venue, address)` keys (successful add
  only; idempotent skips may avoid duplicates). `List` invalid-key enqueue is
  non-blocking.

### 5.2 Queue / coalescing / backpressure

- Queue is in-memory, bounded, deduplicated by `(venueID, normalized address)`;
  repeated enqueue while queued/in-flight coalesces to one job.
- `enqueue` never blocks request handling. If the queue is full, drop the
  duplicate/new job (repair sweep will recover it); expose counters
  `queued/refreshed/failed/dropped/stale_reads` for logging/observability.
- Respect each key's `next_retry_at` before retrying a failed job.

### 5.3 Fetch + persistence

For a job with venue code + address:

1. Fetch **180 days** via `Trader.Service.Transfers` (or injected seam) with
   `limit=500`, following `NextCursor` while `HasMore` until complete.
   - Guard against pathological pagination: cap at **100 pages** (50,000
     rows); if `HasMore` is still true at the cap, treat the job as failed
     (do not persist partial cash flows).
   - Fetch errors/timeouts/HL 429 respect the live client's pacer/budget/
     `Retry-After` behavior.
2. On success, in one DB transaction:
   - Replace daily rows for that wallet and lookback window (delete rows with
     `stat_date` inside the 180-day window, insert aggregated day rows, and
     delete rows older than the window).
   - Upsert state: `status='ready'`, `lookback_days=180`,
     `last_success_at=now`, `last_attempt_at=now`, `attempts=0`,
     `next_retry_at=NULL`, `last_error=NULL`, `updated_at=now`.
3. On failure, keep existing daily rows but upsert state: `status='error'`,
   `last_attempt_at=now`, `attempts=attempts+1`, `last_error=truncated error`,
   **preserve `last_success_at`/`lookback_days`**, and set `next_retry_at` with
   bounded exponential backoff (e.g. 1m, 5m, 15m, 1h cap). Existing rows are
   not valid for list reads while state is `error` or `last_success_at` is
   stale.

### 5.4 Triggers and repair sweep

- **List lazy enqueue**: invalid keys from `List` (missing/stale/error/insufficient
  lookback) enqueue non-blocking, except `period=ALL`.
- **Member add**: successful add enqueues newly added members.
- **Periodic repair sweep** every **15 minutes** (worker ticker; timer based,
  no new admin setting): select up to **200** group-member wallets that are
  missing state, `status='error'` and due (`next_retry_at` null or <= now), or
  `status='ready'` but `last_success_at` older than 1 hour; enqueue them.
  Repeated ticks drain remaining stale wallets without scanning unbounded work
  per tick. Never sweep/refresh wallets not referenced by any group membership.
- Cleanup once per 24 hours (bounded): delete state + daily rows for
  `(venue_id, wallet_address)` keys no longer present in
  `trader_group_members`. (Registry cascade still handles wallet deletion.)

## 6. Performance acceptance (same reference env as Phase 1)

Environment: 100k-wallet seeded perf DB / 30k cohort x 30 days / 10 groups x 50
members / 500 follows, BE from this branch with mock HL (`-hl-base-url`,
`-hl-live-pacer 1ms`, `HL_BUDGET_ENFORCE=false`), k6 `grafana/k6`.

| Area / flow | Phase 1 p95 | Phase 2 target |
|---|---:|---:|
| `watchlist_list` (groups list) | 1,884 ms | **p95 < 500 ms, p99 < 1000 ms** |
| All other existing areas (`scanner`, `follows_list`, `group_detail`, `group_compare`, `overview`, `overview_series`, `bucket`, `market`, `wallet_sync`, `live`, `writes`) | within existing thresholds | **No regression; thresholds unchanged** |

- Update `perf/k6/lib/thresholds.js`: `watchlist_list: [500, 1000]`; do not
  loosen/modify other limits.
- Update `perf/README.md` threshold table.
- `smoke.js`: 100% checks, 0 failed requests.
- `all.js` default 60s: 100% checks, 0 failed requests, all thresholds pass.
- Coordinator updates `docs/PERFORMANCE.md` with Phase 2 results after QA.
- The k6 perf gate includes list with missing/stale states: latency must remain
  DB-only (<500ms) while enqueue/worker runs asynchronously; no per-request live
  fetch.

## 7. Test expectations

Unit:

- Cash-flow aggregation formula: deposit/withdraw/internalTransfer, `UsdcValue`
  preferred over `Amount`, sign rules, UTC day bucketing, zero/missing rows.
- Freshness/validity helper: ready + <=1h + lookback>=required; boundary at 1h;
  stale/error/missing/insufficient lookback/ALL invalid; zero-row valid state
  yields empty map with ok=true.
- Batch key normalization and one-query-per-batch DB read behavior.
- Worker: pagination (`HasMore`/cursor), 100-page cap failure without persisting
  partial rows, transaction replace/delete-older-than-lookback, success state
  fields, failure state attempts/backoff/preserved last_success, retry honors
  `next_retry_at`, coalescing/non-blocking enqueue/drop, repair sweep selection
  and 200 limit, cleanup orphan keys, context cancellation.
- `Group.List` uses DB cash-flow path only; invalid enqueues; `period=ALL` never
  enqueues and yields partial/ROI null.

Integration (real test Postgres, build tag `integration`):

- Migration 000070 up -> down -> up.
- Batch cashflow/state repo round-trip (including zero-row valid wallet), one
  batch query regardless of member count, no live fetcher calls during `List`
  (query recorder/fake fetcher call count 0).
- Seeded state+daily rows produce same TWR/ROI as previous `walletCashFlows`
  fixture; stale/error/ALL produce partial + ROI nil; list enqueues invalid keys
  (non-blocking) except ALL.
- Worker with fake paginated fetcher writes DB state/rows; subsequent `List`
  returns ROI; add member triggers enqueue; repair sweep skips fresh wallets
  and picks stale/error/missing.
- Existing `internal/tradergroup` tests adapted for DB-backed cash flows;
  existing handler/API tests remain unchanged.

## 8. Allowed files (BE worker)

May edit/create:
- `migrations/000070_perf_wallet_cashflow.up.sql`, `.down.sql`
- `internal/tradergroup/repository.go`, `repository_integration_test.go`
- `internal/tradergroup/cashflow_repo.go` (new), `cashflow_worker.go` (new)
- `internal/tradergroup/cashflow_*_test.go` (new/updated tests)
- `internal/app/app.go` (wire worker/paginated fetcher; start/stop in Run)
- `perf/k6/lib/thresholds.js`, `perf/README.md`
- `docs/TESTPLAN.md` (Phase 2 cases only)
- `plans/perf-phase2/checkpoints.md` (worker appends impl checkpoint)

Must not edit: `docs/swagger*`, routes/handlers/DTOs, FE repo, migrations
`000065`-`000069`, `internal/trader/overview_repo.go` (cold query Phase 3),
`plans/supervisor/**`, `contract.md` body, `git commit`/`git push`.

## 9. Commands the worker runs

```powershell
gofmt -w <touched Go files>
go vet ./internal/tradergroup/... ./internal/app/... ./perf/...
go test -short -count=1 ./internal/tradergroup/... ./internal/app/...
go test -tags=integration -count=1 ./internal/tradergroup/...
```

- Race tests: attempt `go test -short -race -count=1 ./internal/tradergroup/...`
  and integration race; if host lacks cgo/gcc, run in Docker
  (`golang:1.27.1`) as in Phase 1 and report evidence; otherwise report BLOCKED.
- No API/DTO change -> no `swag init`.
- k6 full perf gate is coordinator/QA-run after worker completion (worker still
  updates threshold file and README; no `docs/PERFORMANCE.md` baseline yet).

## 10. Out of scope (Phase 3+)

- Group summary/materialized read model for list (O(members) in-memory
  aggregation removal).
- Cold overview-series/bucket query consolidation, new covering indexes,
  latest-equity rewrite.
- `period=ALL` 400-day cash-flow support (would need an internal windowed
  backfill with explicit truncation/completeness state; not in Phase 2).
- Real-time series, WebSocket/admin watched markets, any FE changes.

## 11. Version history

| Version | Date | Change |
|---|---|---|
| v1.0 | 2026-12-22 | Approved/frozen Phase 2 contract: Direction A group-list cash-flow persistence + worker (180d lookback, 1h freshness, 15m repair sweep), cold query work deferred to Phase 3 |
