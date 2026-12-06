# HL Rate Budget & Data Reuse — Contract v1.0

> **Status:** Approved — v1.1 (2026-12-06; open questions resolved; impl authorized from v1.0)
> **Date:** 2026-12-04
> **Canonical:** `go_be_arbitrage/plans/hl-rate-budget/contract.md`
> **Mirror:** `FE_arbitrage/plans/hl-rate-budget/contract.md` (byte-identical)
> **Change control:** human approval + version bump + mirror sync.
> **Implementation gate:** frozen v1.0; dispatch BE implementation per §8.

## 0. Workstream map (the six agreed items)

| # | Workstream | Depends on | Priority | Outcome |
|---|---|---|---|---|
| W1 | Batch/crawler reads DB only (no live HL) | — | P0 | 0 HL calls for bulk profile checks |
| W2 | Shared cache + stale-while-revalidate | — | P0 | Repeat views reuse portfolio/fills/bootstrap |
| W3 | Sync data reused by live/detail | W2 | P1 | Sync and profile checks stop double-fetching |
| W4 | Global weighted HL budget + priority + Retry-After | — | P0 | 429 near zero, no data loss |
| W5 | Sync scope tuning (tiered lookback, portfolio cadence) | W4 | P1 | Fewer calls per wallet without losing hot-wallet depth |
| W6 | WS multiplexing / reduced REST bootstrap | W2 | P2 | Fewer bootstrap calls per profile view |

Explicitly **out of scope**: buying/rotating proxies, multi-IP evasion, any change that violates venue ToS. IP separation may be an infrastructure option later but is not part of this contract.

---

## 1. Scope

### 1.1 Goal

Reduce Hyperliquid `/info` pressure while keeping the most complete data available:

- keep synced 4 periods (`1D/7D/30D/ALL`) + equity + daily snapshots;
- keep live positions/activity for real user views;
- eliminate avoidable/duplicate HL calls (sync then profile check, per-profile REST bootstrap);
- make 429 non-fatal: never blank a wallet, always surface vintage via `as_of`.

### 1.2 Verified baseline (current code)

- Two independent clients with independent pacers:
  - sync client `NewClient("", 30s, 2s)` — `internal/app/app.go:272`;
  - live client `NewLiveClient("", 12s, 200ms, 4)` — `internal/app/app.go:278`, defaults `internal/hyperliquid/live.go:28-35`.
- Live ceiling: `200ms × 4 concurrent` ≈ 20 req/s ≈ 1200 req/min, i.e. the whole per-IP budget before sync traffic is added.
- `FetchAll` subdivides at 2000 fills/page, max 60 calls, 10s deadline, min slice 1h; truncation flag on budget/timeout — `internal/hyperliquid/client.go:20-33,163-247`.
- Live detail cache: `detail-live|venue|addr|period`, 60s single-flight — `internal/trader/service.go:339-345`.
- Portfolio is fetched **directly, uncached** from the live detail/performance path — `internal/trader/live_performance.go:264-267,274-327`.
- Fills universe cached 60s single-flight — `internal/trader/live_universe.go:37-68`; `LiveCacheTTL=60s`, `SyncCacheTTL=300s` — `internal/trader/ondemand.go:61-63`.
- Watcher bootstrap does 3 REST calls (fills, open orders, funding) per first subscribe — `internal/trader/watcher.go:668-694`; positions come from the separate §1.1 REST snapshot.
- Upstream user WS is already a shared multiplexed connection per address — `internal/hyperliquid/userstream.go:205-353`; only priority wallets subscribe — `internal/trader/watcher.go:224-244,547-568`.
- Sync defaults: `FullLookback=365d`, `PortfolioInterval=24h`, `Workers=1` default / `4` in app, `SyncInterval=3h`; positions only for hot wallets — `internal/trader/sync.go:53-66,365-399,746-778`, `internal/app/app.go:439-454`.
- `Detail`/`Performance` default to `sync=1` (DB read) unless `live=1` — `internal/trader/handler.go:416-426`, FE SSR already uses `sync=1` (`FE_arbitrage/src/app/[locale]/(protected)/traders/[address]/page.tsx:25-26`).
- Observed symptom (baseline): wallet header `LIVE · Error · Metrics as of 1d ago` = WS connected (`LIVE`) but `trader_period_metrics.data_status=error` after sync 429; `as_of` is the last successful vintage.

### 1.3 In scope

- BE: budget/pacing, caching, DB fallback, sync lookback/portfolio cadence, watcher bootstrap reduction.
- Tests: unit/handler/integration/e2e as defined in §8.
- Config/env additions in §4.

### 1.4 Out of scope

- No wire/API shape changes (see §3). FE should require no code change.
- No DB migrations.
- No proxy/IP rotation, no multi-IP evasion.
- No change to PnL/ROI/funding semantics.
- No new scanner filters.

---

## 2. Endpoints (usage policy, no shape change)

No new, removed, or reshaped endpoints.

| Endpoint | Mode | Allowed caller | HL calls |
|---|---|---|---|
| `POST /v1/traders/search` | DB (`period_metrics`) | batch, scanner, UI list | 0 |
| `GET /v1/traders/:wallet?sync=1` | DB read model | batch, SSR, default API | 0 |
| `GET /v1/traders/:wallet/performance?sync=1&series_only=true` | DB read model | batch, SSR, tabs | 0 |
| `GET /v1/traders/:wallet?live=1` | live | interactive user only | fills universe + portfolio |
| `GET /v1/traders/:wallet/positions` | live | interactive user only | clearinghouse |
| `GET /v1/traders/:wallet/{activity,fills,orders,transfers,balances}` | live | interactive user only | per endpoint |
| `GET /v1/traders/ws?wallet=` | live WS | interactive user only | bootstrap REST (W6 reduces) |

**Policy (testable):** any batch/crawl flow MUST use `sync=1`/`search`; it MUST NOT call `live=1` or per-wallet live endpoints in a loop. `sync` default stays `true`; `live=1` remains explicit.

---

## 3. DTOs (unchanged)

No field additions/removals/renames.

- `metrics_source` stays `live | synced`.
- `data_status` stays the existing enum (`ready|syncing|stale|error` for synced; `ready|error` for live).
- `as_of` stays the data vintage (live fetch time, or last successful DB vintage on degradation).
- `is_partial` semantics unchanged.

Behavioral clarifications (not wire changes):

- Live failure with stale live cache or DB fallback keeps `data_status=error` and a non-null `as_of` (existing pattern in `service.go:347-354`).
- Serving stale within the SWR window does **not** flip `data_status`; `as_of` reveals the age.

---

## 4. Validation & configuration

New config/env keys. If the loader uses yaml snake_case, mirror the same names.

| Key | Default | Bounds | Purpose |
|---|---|---|---|
| `HL_BUDGET_ENFORCE` | `true` | bool | Global budget on/off (staging first) |
| `HL_BUDGET_WEIGHT_PER_MIN` | `900` | `[60,1200]` | Total weighted budget across both clients (75% of 1200) |
| `HL_INTERACTIVE_RESERVE_WEIGHT_PER_MIN` | `300` | `[0, total]` | Reserved for live/interactive |
| `HL_BUDGET_REDIS_URL` | empty | URL | Optional cross-instance budget (v1 interface; impl optional) |
| `HL_PORTFOLIO_CACHE_TTL` | `60s` | `[10s,300s]` | Fresh window for portfolio cache |
| `HL_PORTFOLIO_CACHE_MAX_STALE` | `5m` | `[ttl,30m]` | SWR max stale age |
| `HL_CACHE_MAX_WALLETS` | `1024` | `[64,8192]` | Bound per-wallet cache entries |
| `HL_BOOTSTRAP_CACHE_TTL` | `60s` | `[10s,300s]` | Watcher bootstrap cache |
| `HL_WS_MAX_USER_SUBS` | `10` | `[0,500]` | Cap for user-specific WS subscriptions. HL limits to **10 unique users per IP** (docs; mainnet observed 15) — default aligned to the documented safe value (v1.1). |
| `HL_DB_FALLBACK_MAX_AGE` | `24h` | `[1h,168h]` | Max DB vintage used as live fallback |
| `ARBITRAGE_SYNC_FULL_LOOKBACK_HOT` | `8760h` | `[720h,8760h]` | First backfill for hot wallets |
| `ARBITRAGE_SYNC_FULL_LOOKBACK_DEFAULT` | `2160h` | `[720h,8760h]` | First backfill for non-hot wallets |
| `ARBITRAGE_SYNC_PORTFOLIO_INTERVAL` | `24h` | `[1h,168h]` | Hot portfolio cadence (existing) |
| `ARBITRAGE_SYNC_PORTFOLIO_COLD_INTERVAL` | `72h` | `[24h,336h]` | Cold portfolio cadence |

Invalid values fall back to defaults and log a warning (never crash).

---

## 5. Pagination / filtering / sorting

No change.

---

## 6. Caching & freshness (W2 core)

All usage shares the existing `OnDemandCache` semantics: expired entries are retained for stale-on-error; concurrent misses coalesce via single-flight.

| Key | TTL | Stale policy | Consumers |
|---|---|---|---|
| `fills-universe|venue|wallet` | 60s (unchanged) | stale-on-error, no SWR | detail, activity, performance 1D/7D/30D |
| `portfolio|venue|wallet` | 60s (new) | SWR up to 5m; stale-on-error indefinite | detail, performance (incl. `series_only`), equity/ALL |
| `fills|venue|wallet` | 60s (existing) | stale-on-error | fills tab, watcher (W6) |
| `orders|venue|wallet|status` | 60s (existing) | stale-on-error | orders tab, watcher (W6) |
| `transfers|venue|wallet|days` | 60s (existing) | stale-on-error | transfers tab |
| `bootstrap|venue|wallet` | 60s (new) | stale-on-error | watcher RESYNC (W6) |
| `detail-live|...`, `performance-live|...` | 60s (existing) | stale-on-error | detail/performance |

Rules:

1. **Portfolio SWR**: age ≤ TTL → fresh hit. TTL < age ≤ max-stale → return cached immediately and enqueue one background refresh (bounded queue, drop when full; single-flight per key). age > max-stale or miss → synchronous fetch; on error return stale (any age) with caller-side `data_status=error`.
2. **Single source per wallet**: detail and performance MUST read the same `portfolio|venue|wallet` entry; they must not mint separate portfolio keys.
3. **Bounded memory**: universe/portfolio/bootstrap keys are capped at `HL_CACHE_MAX_WALLETS`; evict oldest past 2×TTL first, then oldest (same pattern as `evictFillsUniverseIfNeeded`).
4. **No caching of errors**: failures are not cached (existing behavior).
5. **No semantic lie**: stale serving keeps the original `fetchedAt` as `as_of`.

---

## 7. Permissions

No change. All read endpoints remain public per current routes; no auth behavior changes.

---

## 8. Workstreams

### W1 — Batch reads DB only

**Changes**
- No API change. Enforce usage policy in §2.
- Add a conformance/integration test with a fake HL client that counts calls: `POST /traders/search`, `GET /traders/:w?sync=1`, `GET /traders/:w/performance?sync=1` MUST produce 0 upstream calls.
- Add a startup log line documenting `sync` default and `live=1` intent.
- Optional guard: when `HL_BUDGET_ENFORCE=true` and the caller is the batch role (if process roles are introduced later), `live=1` is rejected with `INVALID_FILTER`; otherwise unchanged. **v1 decision: do not add the guard**, keep wire behavior identical.

**Acceptance**
- Bulk scan of N wallets issues 0 HL calls.
- Existing SSR path unchanged.

### W2 — Shared cache + SWR

**Changes**
- Add `portfolio` cache helpers in `internal/trader` and use them in:
  - `fetchLivePerformance` (all branches: ALL, 1D/7D/30D, `seriesOnly`);
  - equity path used by detail/performance.
- Add bounded async refresh queue + single-flight for portfolio SWR.
- Add `bootstrap|venue|wallet` cache used by watcher `resyncSnapshot` for fills/orders/funding (per-call keys may reuse existing `fills`/`orders`).
- Add eviction bound for new keys.

**Acceptance**
- Two detail/performance views of the same wallet within 60s cause ≤1 portfolio HL call.
- Profile view + tab switch reuse the same portfolio entry.
- Stale entry within 5m is served without blocking; refresh happens once.

### W3 — Sync data reused by live/detail

**Changes**
- `SyncService` gains an optional cache publisher (`WithLiveCache(*OnDemandCache)`), and after a successful `syncEquity` publishes `portfolio|venue|wallet` best-effort.
- Live `Detail`/`Performance`: on fetch failure, first use in-memory stale live cache; if absent, read `GetPeriodMetrics` and return it with `metrics_source="synced"`, `data_status=error`, `as_of=DB as_of`, only when `now - m.UpdatedAt <= HL_DB_FALLBACK_MAX_AGE`.
- Never overwrite a fresher live cache with DB fallback.

**Acceptance**
- Live error with no live cache but a fresh-enough DB row returns non-empty metrics with `data_status=error`.
- Live error with a stale live cache keeps the stale live metrics (existing behavior).
- Sync success warms the portfolio cache; an immediate live detail call causes 0 portfolio HL calls.

### W4 — Global weighted budget + priority + Retry-After

**Changes**
- Add `hyperliquid.Budget` (weighted token bucket) with `Acquire(ctx, weight, priority)` and `Report429(retryAfter)`.
- Two buckets: interactive reserve (`HL_INTERACTIVE_RESERVE_WEIGHT_PER_MIN`) + shared remainder; background may use only shared; interactive may use reserve then shared.
- Weight map: address-based `/info` calls = 2; non-address (leaderboard, perp dexs, meta) = 1.
- Wire one `Budget` into both `hlClient` and `hlLive` in `app.go`; if `HL_BUDGET_ENFORCE=false`, keep current `AdaptivePacer` behavior.
- Parse `Retry-After` on 429 in `Client.FetchWindow` (seconds or HTTP-date); on 429, pause all clients until the deadline (global backoff) in addition to pacer backoff.
- Retries: interactive max 1 retry respecting Retry-After; background 0 immediate retries (retried next cycle).
- Optional Redis-backed budget behind an interface; in-process is the v1 default.

**Acceptance**
- Under synthetic burst from both clients, total admitted weight stays ≤ configured budget.
- Injected 429 with `Retry-After: 5` pauses all subsequent calls ≥5s; no hot loop.
- Interactive requests are served while background is throttled.
- Budget off → current behavior unchanged (tests still pass).

### W5 — Sync scope tuning

**Changes**
- Resolve first-backfill lookback by registry `last_trade_at`:
  - hot (within `ColdAfter`) → `ARBITRAGE_SYNC_FULL_LOOKBACK_HOT` (365d);
  - otherwise → `ARBITRAGE_SYNC_FULL_LOOKBACK_DEFAULT` (90d);
  - missing `last_trade_at` → default.
- Portfolio cadence: hot `24h`, cold `72h` (skip if within interval). Keep `PortfolioInterval` compatibility.
- Positions sync remains hot-only.
- `ALL` period window stays 365d over daily stats; document that non-hot wallets may have <365d first-pass history. No `is_partial` semantic change in v1.

**Acceptance**
- Cold/new wallet first pass fetches ≤90d fills; hot wallet keeps 365d.
- Portfolio call count for cold wallets drops vs baseline.
- Existing sync correctness tests pass.

### W6 — WS multiplexing / reduced REST bootstrap

**Changes**
- Subscribe user-specific WS feeds for any wallet with an active browser subscriber (not only priority), up to `HL_WS_MAX_USER_SUBS`; priority wallets always eligible.
- Consume the `userFills` snapshot frame on subscribe to seed activity (bounded 200), instead of ignoring it; keep order/funding bootstrap (cached by W2).
- Over cap or no subscriber → current REST bootstrap path (fallback).
- Ensure unsubscribe on last subscriber/release (existing).

**Acceptance**
- Repeated profile views via WS cause fewer REST bootstrap calls (fills seeded from WS snapshot, orders/funding cached).
- Over-cap wallets still work via REST bootstrap.
- No subscription leak on teardown.

---

## 9. Test expectations

- **Unit**
  - Budget: weight accounting, reserve isolation, Retry-After parsing, global pause, enforce-off parity.
  - Cache: portfolio SWR (fresh/stale/max-stale/error), single-flight, eviction bounds, key sharing.
  - Fallback selection: stale live > DB > empty; `data_status=error` + non-null `as_of`.
  - Lookback resolver: hot/cold/missing.
- **Handler**
  - `Detail`/`Performance` sync vs live shapes unchanged; no new fields.
  - Batch endpoints issue 0 HL calls (fake client counter).
- **Integration**
  - Fake HL with call counter + 429 injection.
  - Sync warms portfolio cache; live detail reuses it.
  - DB fallback with controlled `updated_at`.
- **E2E**
  - Wallet detail still renders header/status; `sync=1` path green; live path degrades gracefully.
  - No changes to mock/conformance fixtures (no wire changes).

---

## 10. Rollout & observability

- Ship config with `HL_BUDGET_ENFORCE=false` first, observe, then enable in staging, then prod.
- Structured logs: 429 (endpoint, weight, retryAfter), budget wait, cache hit/stale, fallback source.
- Counters: HL calls by endpoint/priority, 429 count, cache hit ratio, stale serves, fallback count.
- No DB migration, no FE deploy required.

---

## 11. Risks & open questions

**Risks**
- HL may enforce per-address limits in addition to per-IP; budget reduces but cannot eliminate all 429.
- `Retry-After` may be absent; fallback exponential backoff applies.
- WS subscription cap per connection is unverified; the cap must be conservative.
- SWR may briefly serve older portfolios; `as_of` keeps it transparent.
- Cache memory growth; bounded eviction required.
- Reducing first-pass lookback for non-hot wallets reduces history depth for `ALL`.

**Open questions — RESOLVED (2026-12-06, v1.1)**
- HL WS cap — RESOLVED: HL documents max 10 WS connections/IP, 1000 subscriptions/IP, and **10 unique users across user-specific subscriptions per IP** (mainnet observed 15). `HL_WS_MAX_USER_SUBS` default lowered 50→10; wallets beyond the cap fall back to REST bootstrap.
- `Retry-After` — RESOLVED: parsed as delta-seconds or HTTP-date (`ParseRetryAfter`); invalid/absent → 0 → pacer backoff; covered by `TestParseRetryAfter`.
- Per-address info limit — none published by HL; address-based limits apply to trading actions, not `/info` reads.
- `is_partial` for `ALL` with first-pass <365d — DEFERRED (confirmed for v1): `is_partial` keeps its meaning "fetch incomplete/truncated"; tiered first-pass depth is surfaced via lookback config, not by overloading `is_partial`. Revisit in a future version if needed.

---

## 12. Version

- v0.1 — 2026-12-04: Draft for human review.
- v1.0 — 2026-12-04: Approved by human; implementation authorized. No wire/API changes; BE only.
- v1.1 — 2026-12-06: Open questions resolved. `HL_WS_MAX_USER_SUBS` default 50→10 (HL 10-unique-user/IP WS cap); `Retry-After` confirmed; `is_partial`-for-ALL deferral confirmed. No wire/API change.
