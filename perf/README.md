# HTTP Performance Suite — Watchlist / Trader Scanner / Overview

k6 load tests plus a deterministic seeder and Hyperliquid mock for the full API
surface behind the Watchlist, Trader Scanner, and Overview pages — including
wallet, group, bucket, and market detail, plus watchlist mutations.

Default targets are **isolated local test/perf databases only**. The seeder
refuses any database whose name does not contain `test` or `perf`.

## Layout

| Path | Purpose |
|---|---|
| `perf/seed/main.go` | Deterministic seeder + `-clean` for the perf venue/user |
| `perf/hlmock/main.go` | Local Hyperliquid `/info` + leaderboard mock |
| `perf/k6/lib/` | Config, HTTP/check helpers, thresholds, discovery/warmup, write lifecycle |
| `perf/k6/smoke.js` | One pass over every endpoint (including writes); correctness only |
| `perf/k6/cold.js` | No-warm-up cold first-call pass: overview summary/series + bucket detail/wallets/markets |
| `perf/k6/all.js` | All DB-backed read flows together (arrival-rate scenarios) |
| `perf/k6/scenarios/watchlist-read.js` | Groups/follows reads, group detail, compare, alerts |
| `perf/k6/scenarios/follows-read.js` | Follows list/keys/overview/status |
| `perf/k6/scenarios/scanner-read.js` | Scanner search + synced wallet detail + market detail |
| `perf/k6/scenarios/overview-read.js` | Overview/series + bucket detail/wallets/markets |
| `perf/k6/scenarios/wallet-live.js` | Live wallet tabs via mock HL (cold + warm cache) |
| `perf/k6/scenarios/watchlist-writes.js` | Group/member/alert/follow mutations |
| `perf/k6/results/` | JSON summaries (gitignored) |

## Server flags used by the suite

The production server defaults are unchanged (mainnet HL base URL, 200ms live
pacer). Two server-mode flags allow an isolated mock upstream:

```text
-hl-base-url     override Hyperliquid REST + stats base URL (default: mainnet)
-hl-live-pacer   interactive HL pacer floor (default: 200ms; perf uses 1ms)
```

`-hl-base-url` points `hyperliquid.Client` / `LiveClient` (and leaderboard
stats) at `perf/hlmock`. `-hl-live-pacer 1ms` keeps the remaining interactive
mock-HL paths (wallet live tabs and group detail/activity) fast enough to
load-test; group-list cash flows are DB-only (Phase 2) and refreshed by the
background worker. Production HL pacing is deliberately out of scope for this
suite.

## 1. Prepare an isolated perf database

The test compose file runs PostgreSQL 16 on port 5433 (`test`/`test`).

```powershell
docker compose -f docker-compose.test.yml up -d
# Optional dedicated DB (recommended so unrelated test rows cannot add noise):
docker exec arbitrage-postgres-test psql -U test -d postgres -c "CREATE DATABASE arbitrage_perf OWNER test;"
```

Apply migrations to that DB (from the repo root):

```powershell
$env:ARBITRAGE_DB_HOST='localhost'; $env:ARBITRAGE_DB_PORT='5433'
$env:ARBITRAGE_DB_USER='test'; $env:ARBITRAGE_DB_PASSWORD='test'
$env:ARBITRAGE_DB_NAME='arbitrage_perf'; $env:ARBITRAGE_DB_SSLMODE='disable'
$env:ARBITRAGE_JWT_SECRET='perf-only-jwt-secret-0123456789abcdef'
go run ./cmd/server migrate up
```

## 2. Seed

```powershell
$env:PERF_DB_URL='postgres://test:test@localhost:5433/arbitrage_perf?sslmode=disable'
go run ./perf/seed          # or: make perf-seed with PERF_DB_URL exported
go run ./perf/seed -clean   # remove all perf rows (venue/user scoped)
```

Defaults (override with environment variables):

| Env | Default | Meaning |
|---|---:|---|
| `PERF_WALLETS` | `100000` | Registry + 30D period-metric wallets |
| `PERF_OVERVIEW_WALLETS` | `30000` | Cohort with 30 days of daily stats/equity, refs, positions |
| `PERF_DAYS` | `30` | Daily history length |
| `PERF_TRADES_PER_WALLET` | `4` | Trades + market daily rows per cohort wallet (1..4) |
| `PERF_GROUPS` | `10` | Read-only watchlist groups |
| `PERF_GROUP_MEMBERS` | `50` | Members per read group (must be <= overview cohort) |
| `PERF_FOLLOWS` | `500` | Target follows (union of group members + extras) |
| `PERF_EVENT_WALLETS` | `3000` | Wallets with wallet events (group activity) |
| `PERF_PASSWORD` | `PerfLoadPass123!` | Password for `perf-load@arbitrage.local` |

Seeded extras: perf venue `perf-hyperliquid`, instruments/funding rates for
BTC/ETH/SOL, alerts + alert events + membership events, 30% of the cohort with
BTC/ETH positions, 4 leaderboard windows, and the perf user's wallet cap raised
to 1000 in `app_settings` (the default cap of 50 would reject write-scenario
members). Writes use spare wallets from the tail of the registry, so keep the
k6 `PERF_WALLETS` value aligned with the seeded value.

## 3. Start the mock and backend

Terminal A (mock):

```powershell
go run ./perf/hlmock -addr 127.0.0.1:18081
```

Terminal B (backend on 18080, admin on 18082 to avoid the dev server's 8081):

```powershell
$env:ARBITRAGE_PORT='18080'; $env:ARBITRAGE_ADMIN_PORT='18082'; $env:ARBITRAGE_HOST='127.0.0.1'; $env:ARBITRAGE_ADMIN_HOST='127.0.0.1'
$env:ARBITRAGE_DB_HOST='localhost'; $env:ARBITRAGE_DB_PORT='5433'
$env:ARBITRAGE_DB_USER='test'; $env:ARBITRAGE_DB_PASSWORD='test'; $env:ARBITRAGE_DB_NAME='arbitrage_perf'
$env:ARBITRAGE_DB_SSLMODE='disable'; $env:ARBITRAGE_JWT_SECRET='perf-only-jwt-secret-0123456789abcdef'
$env:HL_BUDGET_ENFORCE='false'
go run ./cmd/server -hl-base-url http://127.0.0.1:18081 -hl-live-pacer 1ms
```

- `HL_BUDGET_ENFORCE=false` is an existing config env; without it the 900/min
  HL budget can block multi-hundred-wallet group reads.
- The mock returns an empty `meta` universe so background WS trade discovery
  does not subscribe to mainnet, and an empty leaderboard so discovery inserts
  no rows. Use a fresh/perf DB to avoid unrelated `hyperliquid` rows being
  synced by the background worker.
- Health checks: `http://127.0.0.1:18081/healthz`, `http://127.0.0.1:18080/health`.

## 4. Run k6

k6 runs in Docker (`grafana/k6`). `BASE_URL` must resolve from inside the
container (`host.docker.internal` on Docker Desktop).

```powershell
# correctness pass over every endpoint (97 requests / 158 checks on seed data)
docker run --rm --add-host=host.docker.internal:host-gateway `
  -v "D:\Code projects\go_be_arbitrage\perf\k6:/scripts" `
  -e BASE_URL=http://host.docker.internal:18080 -e PERF_WALLETS=100000 `
  grafana/k6:latest run /scripts/smoke.js

# or via make targets (same flags; K6_ENV adds/overrides -e values)
make perf-smoke
make perf-load  K6_ENV="-e PERF_DURATION=120s -e PERF_SCANNER_RATE=8"
make perf-live
make perf-writes
```

| Target | Script | Default profile |
|---|---|---|
| `perf-smoke` | `smoke.js` | 1 VU × 1 iteration, all endpoints |
| `perf-load` | `all.js` | 60s: watchlist 2/s, follows 2/s, scanner 4/s, overview 2/s |
| `perf-live` | `scenarios/wallet-live.js` | 2 VUs × 60s, cold mock calls + immediate cache-hit repeats |
| `perf-writes` | `scenarios/watchlist-writes.js` | 1 iteration / 2s × 60s (self-cleaning lifecycles) |
| `perf-stress` | `all.js` | same as load with caller-supplied `K6_ENV` rates/duration |

Login is rate-limited to 5/min/IP. Setup logs in once per run. When running
many scenarios back-to-back, either wait or reuse a token:

```powershell
$token = (Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18080/v1/auth/login `
  -ContentType 'application/json' `
  -Body '{"email":"perf-load@arbitrage.local","password":"PerfLoadPass123!"}').data.access_token
# add: -e PERF_TOKEN=$token
```

Results are printed as a k6 summary and can be exported with
`--summary-export /scripts/results/<name>.json`; make targets write into
`perf/k6/results/`.

## 5. Thresholds

Defined in `perf/k6/lib/thresholds.js`. Global: `checks > 99%`,
`http_req_failed < 1%`.

| Area tag | Default p95 / p99 | Notes |
|---|---:|---|
| `watchlist_list` | 300 / 600 ms | Groups list: group summary read model (15m freshness) with live fallback + async refresh |
| `cold_overview` | 1500 / 3000 ms | Cold overview summary/series with no memory cache or DB snapshot (`cold.js`, no warm-up) |
| `cold_bucket` | 2000 / 4000 ms | Cold bucket detail/wallets/markets before the projector/read model is warm (`cold.js`) |
| `watchlist_misc` | 800 / 1500 ms | Groups overview, follows keys/overview/status |
| `follows_list` | 300 / 600 ms | Follows list batches group names + assembles per-follow metrics in memory |
| `group_detail` | 1500 / 2500 ms | Group get/members/stats/performance/activity/positions/exposure/alerts |
| `group_compare` | 1000 / 2000 ms | Compare = bounded parallel stats over 2..10 groups |
| `scanner` | 500 / 1000 ms | `POST /v1/traders/search` |
| `wallet_sync` | 1000 / 2000 ms | `GET /:wallet` + `/performance` with `sync=1` |
| `market` | 1000 / 2000 ms | Market detail/wallets/trades |
| `overview` | 500 / 1000 ms | Overview summary (15m in-memory cache, warm) |
| `overview_series` | 500 / 1000 ms | `/overview/series` — warm memory cache + DB snapshot + SWR |
| `bucket` | 2500 / 4000 ms | Bucket detail/wallets/markets (read model or 5m warm cache) |
| `live` | 1500 / 3000 ms | Live tabs against mock HL with `-hl-live-pacer 1ms` |
| `live_warm` | 300 / 600 ms | Repeat call inside the 12s OnDemandCache TTL |
| `writes` | 800 / 1500 ms | Group/member/alert/follow mutations |

Override any area without editing files:
`-e PERF_P95_SCANNER=800 -e PERF_P99_SCANNER=1500` (uppercase area name,
milliseconds). Thresholds are baseline guardrails; recalibrate with the seeded
dataset and hardware recorded in `docs/PERFORMANCE.md`.

## 5.1 Cold first-call measurement (Phase 3)

Cold thresholds measure the very first requests against an empty overview
snapshot and bucket read model. Run this locally/manually after seeding (the
coordinator runs the canonical baseline/cold pass):

```powershell
# 1. Clear the perf venue's overview series snapshot and bucket read-model rows
docker exec arbitrage-postgres-test psql -U test -d arbitrage_perf -c "
DELETE FROM trader_overview_series_snapshots
 WHERE venue_id = (SELECT id FROM venues WHERE code = 'perf-hyperliquid');
DELETE FROM trader_bucket_detail
 WHERE venue_id = (SELECT id FROM venues WHERE code = 'perf-hyperliquid');
DELETE FROM trader_bucket_members
 WHERE venue_id = (SELECT id FROM venues WHERE code = 'perf-hyperliquid');
DELETE FROM trader_bucket_markets
 WHERE venue_id = (SELECT id FROM venues WHERE code = 'perf-hyperliquid');
DELETE FROM trader_bucket_counts
 WHERE venue_id = (SELECT id FROM venues WHERE code = 'perf-hyperliquid');
DELETE FROM trader_bucket_projector_state
 WHERE venue_id = (SELECT id FROM venues WHERE code = 'perf-hyperliquid');
"

# 2. Restart the backend (the bucket projector warms active data venues at startup)

# 3. Run the cold script immediately after restart (no warm-up / no discover step)
docker run --rm --add-host=host.docker.internal:host-gateway `
  -v "D:\Code projects\go_be_arbitrage\perf\k6:/scripts" `
  -e BASE_URL=http://host.docker.internal:18080 -e PERF_WALLETS=100000 `
  grafana/k6:latest run /scripts/cold.js
```

`cold.js` logs in only (it does not call the overview discovery/warm-up pass)
and batches one cold overview + overview/series call plus detail/wallets/markets
for a PnL bucket (`PERF_PNL_BUCKET`, default `profitable`) and an account bucket
(`PERF_ACCOUNT_BUCKET`, default `large`). Areas are tagged `cold_overview`
(1500/3000 ms) and `cold_bucket` (2000/4000 ms). Full warm baseline
(`smoke.js`/`all.js`) still runs separately; cold numbers are recorded in
`docs/PERFORMANCE.md` by the coordinator after QA.

## Endpoint coverage

Smoke covers every route; load scenarios share traffic across query variants.

- **Watchlist — groups/alerts (JWT):** `GET/POST /v1/trader-groups`,
  `GET /overview`, `POST /compare`, `GET/PATCH/DELETE /:id`,
  `POST /:id/duplicate`, `PATCH /:id/favorite`,
  `GET/POST/PATCH/DELETE /:id/members`, `GET /:id/activity`,
  `/:id/stats`, `/:id/positions`, `/:id/exposure`, `/:id/performance`,
  `GET/POST /:id/alerts`, `PATCH/DELETE /alerts/:alertId` (+ `/v1/trader-alerts/:alertId`),
  `GET /:id/alert-events`, `POST /:id/alert-events/read-all`,
  `POST /alert-events/:eventId/read` (+ `/v1/trader-alert-events/:eventId/read`),
  `GET /alerts/unread-count` (+ `/v1/trader-alerts/unread-count`).
- **Watchlist — follows (JWT):** `GET/DELETE /v1/trader-follows`,
  `GET /keys`, `GET /overview`, `GET /:venue/:address`, `PUT/DELETE /:venue/:address`,
  `PATCH /:venue/:address/preferences`.
- **Trader Scanner:** `POST /v1/traders/search` (sorts, filters, numbered page,
  sealed cursor walk); `GET /v1/traders/:wallet` (`sync=1` and `live=1`);
  `/:wallet/positions|activity|balances|fills|orders|transfers|performance`
  (`open`/`historical`, `1D/7D/30D/ALL`, `perps/combined`, `series_only`);
  `/v1/traders/markets/:market`, `/wallets`, `/trades`.
- **Overview:** `GET /v1/traders/overview`, `/overview/series`,
  `/overview/buckets/:kind/:id`, `/wallets`, `/markets` for both `pnl` and
  `account` buckets with sort/filter/page variants.

Out of scope: `/v1/admin/traders/markets` (admin watched markets) and the
WebSocket endpoint `/v1/traders/ws` (existing service-level PERF-03 covers WS
bursts). Mutations run in their own profile; do not mix them with read
thresholds unless you account for the extra write load.

## Cleanup

```powershell
go run ./perf/seed -clean
```

This removes the perf user's groups, follows, alerts/events, the
`perf-hyperliquid` registry and cascaded metrics/equity/positions/trades, perf
instruments/venue data, and the perf user itself. It does not modify the
migrated schema or other test fixtures.
