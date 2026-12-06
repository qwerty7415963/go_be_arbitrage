# QA Blockers Fix — Contract v1.1

> Status: Approved (2026-12-06) — D4 resolved by human: clean data, no new column
> Date: 2026-12-06
> Canonical: `go_be_arbitrage/plans/qa-blockers/contract.md`
> Mirror: `FE_arbitrage/plans/qa-blockers/contract.md` (byte-identical)
> Change control: any change requires human approval + version bump + mirror sync.
> Origin: browser QA sweep of the dev app (FE `:3000`, BE `:8080`, admin `:8081`, Postgres `:5433` db `arbitrage_test`).

## 1. Scope

### In scope
Four blockers found by QA, fixed in place (no new feature surface):

1. **Admin console unusable** — admin login/refresh/me/logout target the admin listener `:8081`, which has no `/v1/auth/*` routes and applies JWT+role to all `/v1`; admin data calls also send `credentials:'include'` against a wildcard CORS origin, so the browser blocks every request.
2. **Overview "Account Size" buckets empty** — account bucket membership reads the wrong table.
3. **Venue list polluted with test venues** — `/v1/public/venues` and the funding-arbitrage venue picker surface ~160 test venues.
4. (Non-blocking, logged) Hyperliquid `429` rate-limit on background sync — tracked, not fixed here.

### Out of scope
- New public user features, new endpoints, new admin config APIs.
- Wallet/SIWE flows (QA could not exercise; separate work).
- Background sync deadlock/rate-limit remediation (separate plan).
- Any production config/migration beyond what is explicitly listed in §4.

### Precedence
Hard rules > AGENTS.md > this contract > task instructions.

## 2. Verified root causes

### B1 — Admin console broken (auth + CSP)
- `internal/httpserver/routes.go` `SetupAdminRoutes` applies `middleware.JWT` + `RequireRole("admin")` to the whole admin engine and registers **no** `/v1/auth/*` routes. `POST http://localhost:8081/v1/auth/login` → **401** (JWT aborts before 404). Verified: `:8080/v1/auth/login` → 200 (admin token); `:8081/v1/venues` with that Bearer token → 200.
- **Primary browser blocker = app CSP, not CORS.** `.env` already sets `ARBITRAGE_CORS_ORIGINS=http://localhost:3000,http://localhost:5173`, and `:8081` returns correct `Access-Control-Allow-Origin: http://localhost:3000` + `Allow-Credentials: true` for both preflight (204) and GET (200). The real blocker is the app's Content-Security-Policy built in `FE_arbitrage/src/proxy.ts`: `connect-src 'self' wss://api.hyperscanai.xyz https://challenges.cloudflare.com ws: wss:` — it does **not** allow `http://localhost:8081`, so the browser blocks every `:8081` fetch ("Failed to fetch") even Bearer-only, leaving admin pages on "Loading...". (The admin client also sent `credentials:'include'`; that is still removed as hygiene, but is not the blocker.)
- FE auth for admin is split inconsistently: `admin-api-client.ts` `performRefresh()` already uses the **public** auth service (`@/services/auth` → `/api/v1/auth/*` → `:8080`), while `src/services/admin.ts` `login/getMe/refresh/logout` target `:8081 /v1/auth/*`.

### B2 — "Account Size" buckets all 0
- Two code paths read `trader_position_summary.account_value` (empty):
  1. `internal/trader/overview_bucket_repo.go` `bucketMembershipCTE(kind="account", …)` — powers bucket detail/wallets.
  2. `internal/trader/overview_repo.go` `AggregateAccountBuckets`, `AccountWalletCount`, `AggregateAccountDailyPnLSeries` — powers the **overview summary** (`/v1/traders/overview` `account_buckets`) and the account series.
- DB evidence: `trader_position_summary` has **0** rows with `account_value` set, while `trader_equity_daily` has **932,640** rows with `end_equity` and `trader_period_metrics` has **175,328** rows with `realized_pnl` (which is why "Performance" buckets are populated).
- The rest of the code is consistent on `trader_equity_daily.end_equity`: `BucketWallets` sorts/joins via latest `trader_equity_daily.end_equity`, and `accountBucketCondition` already references `end_equity`.
- NOTE (v1.2): fixing only `overview_bucket_repo.go` leaves the overview summary still at 0 — `overview_repo.go` must also be aligned.

### B3 — Venue list polluted with test venues
- `internal/fundingarbitrage/repository.go` `GetPerpVenues` returns every `status='ACTIVE'` venue.
- DB evidence: 165 venues; 70 `E2E Exec Venue`, 49 `Trader Test Venue`, 16 `Trader Test Venue 2`, 16 `Other` (code `trader-test-venue-*`), 5 `Test Venue`, plus `Trader E2E Venue`, `Tradergroup/Traderfollow Test Venue`, etc. Real: `Hyperliquid`, `Binance` (and a few integration-only `PERP_DEX` names).
- `venues` has no `is_test`/`environment` column (`metadata` jsonb exists). Test suites create venues and never delete them; dev BE points at the shared `arbitrage_test` DB.

### B4 — Background sync rate-limit (non-blocking)
- `logs/be-supervised-8080.err.log`: `hyperliquid info: status 429: null` on `FetchWindow`. Not fixed in this contract.

### B5 — Admin read/health routes missing on the admin engine (v1.4)
- `/v1/traders/overview` admin "Market Data" page: `GET http://localhost:8081/v1/instruments` → **404**. `SetupAdminRoutes` registers only instrument **writes** (POST/PUT/DELETE), not the read `GET /v1/instruments`. (Venues GET already exists.)
- Admin overview "Health" card: `getHealth()` probes `/health`, `/v1/health`, `/api/health` on the admin base with no token; the admin engine applies `JWT` to everything and has no public `/health`, so all → **401** → Health shows "unknown".
- After Fix 5 (routes exist, `/health` → 200), two FE shape mismatches remain: `getHealth()` returns the `{success,data:{status}}` envelope (card reads `.status` → "unknown"); `getRealtimeStatus()` expects `{data}`, but `/v1/admin/realtime/status` returns a **bare** object → "No data returned". → Fix 6.

### B6 — Admin overview health/realtime shapes (v1.5, FE)
- `GET :8081/health` → `{success:true,data:{status:"healthy",checks:{...}}}`. `getHealth()` must unwrap `data`.
- `GET :8081/v1/admin/realtime/status` → bare object `{enabled, coin_subscriptions, …}` (no `data` wrapper). `getRealtimeStatus()` must accept the bare object.

## 3. Resolved decisions

- **D1 — Single shared auth service.** The public auth service (`:8080`, reachable same-origin via the Next `/api/*` rewrite) is the sole source of truth for auth (login/refresh/me/logout), for both public users and admin. The admin listener `:8081` remains **operations-only** (venues, instruments, strategies, risk, execution, reconciliation, storage, asset logos, realtime). This matches the code that already exists (`doRefresh` → public auth). Rationale: one JWT secret, one user table, admin role lives on the user; avoids duplicating auth routes + cookie-origin complications on a second listener.
- **D2 — Admin data client is Bearer-only.** `:8081` is called with `Authorization: Bearer` only; no cookies. CORS is already correct (`.env` sets `ARBITRAGE_CORS_ORIGINS` to the FE origin) — no CORS config change required.
- **D5 — CSP must allow the admin API origin (RESOLVED v1.3).** `FE_arbitrage/src/proxy.ts` `buildCsp()` must add the admin API origin to `connect-src`, derived from `process.env.NEXT_PUBLIC_ADMIN_API_BASE_URL` (default `http://localhost:8081` in dev), in addition to `'self'`, ws/wss, hyperscan, cloudflare. Without this, the browser cannot reach `:8081` at all regardless of CORS/Bearer.
- **D6 — Engines 403 via tenant assignment (RESOLVED, data-only).** Strategy/risk/execution/reconciliation are tenant-scoped (`getTenantID` reads JWT `tenant_id`); `admin@arbitrage` had `tenant_id = NULL` → 403. Human chose option 1: assign the admin a tenant. Applied on the dev DB: `admin@arbitrage` → tenant `6458e365-87c9-4868-9c22-545e81041351` (only tenant with data: 28 strategies, 6 venue accounts). Admin must re-login for the token to carry `tenant_id`. No code/schema change.
- **D3 — Account-size buckets use `trader_equity_daily.end_equity`.** Align the account membership CTE with the rest of the trader code (and with `accountBucketCondition`).
- **D4 — Venues: data cleanup via deactivation (RESOLVED v1.1).** Human decision: clean the data, **do not add a column**. Test venues are **deactivated** (`status='DISABLED'`, an existing `VenueStatusDisabled` value) rather than hard-deleted, because `venues` is referenced by many `NO ACTION` FKs (`venue_instruments`, `venue_accounts`, partitioned `trader_wallet_event`, …) — a hard `DELETE` fails or requires large dependent-row cleanup. Deactivation removes them from every `status='ACTIVE'` filter (public venue list, funding arbitrage) with no schema change and is reversible. E2E teardown cleanup is recommended follow-up but not a code deliverable of v1.1.

## 4. Fix specs

### Fix 1 + 2 — Admin auth + client (FE-only, no BE change)

Files under `FE_arbitrage/`:

- `src/services/auth.ts` — add a public email/password login wrapper:
  - `login(data: {email,password}): Promise<AuthResponse>` → `POST /api/v1/auth/login` via `apiClientNoAuth` (same shape as `register`). Returns `AuthResponse { access_token, user }`.
- `src/services/admin.ts` — stop pointing auth at the admin base:
  - `login`, `getMe`, `refresh`, `logout` become thin delegates to `@/services/auth` (public). Keep function names/signatures so `admin/login/page.tsx` and other callers compile unchanged. `getHealth` may continue using the admin client with `auth:false` (Bearer-less GET to `:8081 /health|/v1/health|/api/health`).
- `src/infrastructure/admin-api-client.ts` — remove `credentials: 'include'` from `adminApiClient` (Bearer-only). `adminApiClientNoAuth` is no longer needed for admin auth; remove or leave unused (implementer's choice, no behavior change). `performRefresh()` keeps using the public `authService.refresh()`.
- `src/app/[locale]/admin/login/page.tsx` — import the public `ApiError` from `@/infrastructure/api-client` (or re-export it from `admin.ts`) so the `err instanceof ApiError` branch still displays the real message.
- `src/proxy.ts` — **CSP `connect-src` must include the admin API origin** (D5). Derive it from `process.env.NEXT_PUBLIC_ADMIN_API_BASE_URL` (default `http://localhost:8081` when `isDev`), e.g. append the origin to the `connect-src` directive. This is the actual unblock for browser calls to `:8081`.

Result: admin login posts to `/api/v1/auth/login` (same-origin → `:8080`), sets the refresh cookie on the FE origin, sets the in-memory access token; admin data/write calls hit `:8081` with Bearer, now permitted by CSP and CORS. `POST /v1/auth/me` (public, protected) confirms the `admin` role; the existing admin-shell guard keeps working.

No BE change. No new public API. No backend CORS config change.

### Fix 3 — Account-size equity source (BE)

Align **all** account-bucket equity reads to the latest `trader_equity_daily.end_equity` per wallet (`DISTINCT ON (wallet_address) … ORDER BY wallet_address, stat_date DESC`), replacing `trader_position_summary.account_value`.

**(a) `internal/trader/overview_bucket_repo.go` — `bucketMembershipCTE(kind="account")`:**
```sql
WITH latest_equity AS (
  SELECT DISTINCT ON (wallet_address) wallet_address, end_equity
  FROM trader_equity_daily
  WHERE venue_id = $1 AND end_equity IS NOT NULL
  ORDER BY wallet_address, stat_date DESC
),
bucket_wallets AS (
  SELECT wallet_address FROM latest_equity
  WHERE end_equity > 0 AND <accountBucketCondition>
)
```

**(b) `internal/trader/overview_repo.go` — overview summary + series (three functions):**
- `AggregateAccountBuckets`: replace the `latest_equity` CTE with the same `DISTINCT ON (wallet_address) … trader_equity_daily.end_equity` form; keep the `bucketed` CTE, `LEFT JOIN trader_period_metrics`, and grouping unchanged.
- `AccountWalletCount`: count distinct wallets whose latest `end_equity > 0` from `trader_equity_daily`:
  ```sql
  SELECT COUNT(*)::int FROM (
    SELECT DISTINCT ON (wallet_address) end_equity
    FROM trader_equity_daily
    WHERE venue_id = $1 AND end_equity IS NOT NULL
    ORDER BY wallet_address, stat_date DESC
  ) t WHERE end_equity > 0
  ```
- `AggregateAccountDailyPnLSeries`: replace the `latest_equity` CTE with the same `DISTINCT ON (wallet_address) … trader_equity_daily.end_equity` form; move the `> 0` filter into the `wallet_bucket` selection (as before).

`accountBucketCondition` stays unchanged (it already references `end_equity`). Account args stay `[]any{venueID}`. `trader_equity_daily.stat_date` is the "latest" ordering key.

### Fix 4 — Venue list (data cleanup; no code change)

Approved v1.1 (no migration, no column, no code filter):
- One-time data cleanup on the dev DB (`arbitrage_test`, `:5433`): set `status='DISABLED'` for test venues whose `code` matches the test markers:
  `e2e-exec-venue-%`, `trader-test-venue%`, `trader-test-venue-%`, `test-venue-%`, `trader-e2e-venue`, `trader-pagecount-venue`, `tradergroup-test-venue`, `traderfollow-test-venue`.
  ```sql
  UPDATE venues SET status='DISABLED', updated_at=NOW()
  WHERE status='ACTIVE' AND code ~ '^(e2e-exec-venue-|trader-test-venue|trader-e2e-venue|trader-pagecount-venue|tradergroup-test-venue|traderfollow-test-venue|test-venue-)';
  ```
- Real venues (`hyperliquid`, `binance`, and integration venues such as `extended`, `variational`) stay `ACTIVE`.
- No hard delete (NO ACTION FKs). No schema change. Reversible via `status='ACTIVE'`.
- Follow-up (out of v1.1 code scope): E2E/integration tests should clean up or use an isolated DB so the leak does not recur.

### Fix 5 — Admin engine read + health routes (BE, v1.4)

Files: `internal/httpserver/routes.go`, `internal/app/app.go` (and any test callers of `SetupAdminRoutes`).

1. **Instruments read**: in `SetupAdminRoutes`, add `instruments.GET("", instrumentHandler.List)` to the `/v1/instruments` group (public `instrument.Handler.List` — returns `ApiResponse{data: [...]}`, same shape the FE admin `listInstruments()` expects).
2. **Public health**: register `s.adminEngine.GET("/health", healthHandler.Health)` **after** `RequestID/Logger/CORS` but **before** `s.adminEngine.Use(middleware.JWT(...))`, so it is not JWT-protected. This requires:
   - Add `healthHandler *health.Handler` to the `SetupAdminRoutes` signature.
   - Pass `healthHandler` at both call sites: `routes.go` `SetupRoutes` (calls `SetupAdminRoutes`) and `app.go:418`.
   - Update any test callers of `SetupAdminRoutes`.

Do not change JWT/role middleware on the rest of the admin engine. Do not add `/ready` or `/v1/health` (out of scope; `/health` first candidate is enough).

### Fix 6 — Admin overview health/realtime FE shapes (v1.5)

Files under `FE_arbitrage/`:

- `src/services/admin.ts` `getHealth()`: when the response is an object with a `data` object, return `res.data`; else if it already has `status`, return it as-is. (So `/health` `{success,data:{status:"healthy"}}` yields `{status:"healthy",…}`.)
- `src/services/admin.ts` `getRealtimeStatus()`: accept both `{data:{…}}` and a bare object. If `data` is an object return it; else if the body is an object return it; else throw. (Fixes "No data returned" for the bare `/v1/admin/realtime/status` response.)
- `src/app/[locale]/admin/page.tsx`: Health `StatusBadge` severity should be `success` when `status` is `'ok'` **or** `'healthy'` (backend returns `'healthy'`). Realtime stays as-is (bare object has no `status`/`connected`; showing neutral/derived label is acceptable).

No BE change. No new API.

## 5. API / DTO contract

No new endpoints, no new DTOs, no public API change. This contract has no mock/conformance surface.

## 6. Validation

- Fix 1/2: admin `login` must accept the same `{email,password}` payload and return the existing `AuthResponse` shape (`access_token`, `user` with `role`).
- Fix 3: account bucket membership = latest `end_equity` per wallet, `end_equity > 0`, bucketed by the existing thresholds (`apex >= 5,000,000`, `whale >= 1,000,000`, `large >= 100,000`, `medium >= 10,000`, `small > 0`).

## 7. Permissions

- Admin data/write endpoints on `:8081` remain JWT + role `admin` (unchanged).
- Auth endpoints (login/refresh/me/logout) remain on the public engine with existing rate-limit middleware (unchanged).
- No new secrets/tokens; access token stays in-memory, refresh cookie stays httpOnly.

## 8. Test expectations

Tier: **L2** (touches auth routing + money-adjacent aggregation).

- Fix 1/2 (FE):
  - Unit: `admin.ts` auth delegates call the public service; `adminApiClient` does not send credentials.
  - `pnpm type-check` + `pnpm lint` clean.
  - E2E (Playwright): admin login form → `/api/v1/auth/login` succeeds → redirects to `/admin` → overview loads; unauth admin route redirects to login.
- Fix 3 (BE):
  - Unit: `bucketMembershipCTE("account", bucketID)` renders a `latest_equity` CTE over `trader_equity_daily` and preserves `accountBucketCondition`.
  - Integration (tag `integration`): with `trader_equity_daily` seeded and `trader_position_summary` empty, `BucketWalletAddresses(…, "account", …)` returns expected wallets per bucket.
  - `go vet ./...` + targeted `go test -short -race -count=1 ./internal/trader/...`.
- Fix 4:
  - Data: after cleanup, `GET /api/v1/public/venues?market=perp` returns only real venues (no `E2E`/`Trader Test` names).
  - If tests touch venue creation: teardown assertion that no test venue persists.

No conformance/mock (no API surface).

## 9. Risk flags

- **auth** — Fix 1/2 changes admin auth routing (flag for `code-reviewer`).
- **money-adjacent aggregation** — Fix 3 changes how account buckets are computed (display only, no ledger writes; still flagged).
- **migrations** — none in v1.1 (Fix 4 is data-only deactivation).

## 10. Acceptance criteria

1. Admin can log in at `/en/admin/login` using `admin@arbitrage / admin123`; redirected to `/admin`; overview/config/traders/market-data/assets/engines/audit each load data (no "Loading..." hang, no CORS/network errors).
2. Non-admin / unauth `/en/admin/*` redirects to login (existing guard intact).
3. `/en/traders/overview` "Account Size" buckets show non-zero wallet counts and LONG/SHORT notional consistent with `trader_equity_daily`.
4. `GET /api/v1/public/venues?market=perp` lists only real venues (Hyperliquid, Binance, whitelisted integrations), no `E2E Exec Venue` / `Trader Test Venue` entries.
5. No new 5xx, no CORS errors, no regression in public pages.

## 11. Version

- v1.0 — Draft, 2026-12-06.
- v1.1 — Approved, 2026-12-06. D4 resolved: deactivate test venues (no column, no hard delete). Dispatch authorized.
- v1.2 — Approved, 2026-12-06. Fix 3 expanded: also align `overview_repo.go` account-bucket summary/series to `trader_equity_daily` (overview summary was still 0 after the v1.1 change).
- v1.3 — Approved, 2026-12-06. Root cause corrected: browser blocker for `:8081` is the app CSP `connect-src` (`src/proxy.ts`), not CORS. Added D5 + Fix 2 CSP entry (allow admin API origin).
- v1.4 — Approved, 2026-12-06. Added B5 + Fix 5: admin engine `GET /v1/instruments` read + public `GET /health` (outside JWT). (Engines 403 resolved operationally by assigning `admin@arbitrage` a tenant — D6, data-only, not code.)
- v1.5 — Approved, 2026-12-06. Added B6 + Fix 6: FE unwrap `getHealth` envelope + accept bare `getRealtimeStatus` body + health badge treats `healthy` as success.
