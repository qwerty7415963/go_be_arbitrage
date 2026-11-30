# Admin Console — UI Contract v1.0

> Status: Approved — v1.0  
> Date: 2026-11-30  
> Canonical: `go_be_arbitrage/plans/admin-console/contract.md`  
> Mirror: `FE_arbitrage/plans/admin-console/contract.md` (byte-identical)  
> Change control: any change requires human approval + version bump + mirror sync.  
> Implementation gate: contract is frozen; no production config/migration.

## 1. Scope & precedence

### In scope
- Admin-only UI for existing admin APIs.
- Admin shell, auth/role guard, navigation.
- Overview/status, config, market-data, traders, assets, engines, audit.
- Reuse FE design system (Graphite & Acid Lime).
- Responsive desktop-first admin console; vi/en.

### Out of scope
- New public user features.
- New scanner/alert/metric behavior.
- Full wallet sync trigger (API removed).
- New admin config APIs beyond existing `/v1/admin/settings`.
- Marketing redesign.
- Destructive engine actions until Phase 3 contract review.

### Precedence
Hard rules > AGENTS.md > this contract > task instructions.

## 2. Verified baseline

- FE has no admin UI or admin route group.
- Admin APIs live on backend admin listener (`:8081`, Tailscale-only) with JWT + role `admin`.
- Public FE uses `/api/*` rewrite to public backend.
- Admin config APIs already exist:
  - `GET/PATCH /v1/admin/settings`
  - `GET/PATCH /v1/admin/telegram/settings` (legacy narrow)
  - `GET/PATCH /v1/admin/perp-dexes` (legacy narrow)
- `POST /v1/admin/traders/sync-positions` was removed.
- No aggregated admin overview endpoint exists.
- Admin is created by `ARBITRAGE_ADMIN_EMAIL` / `ARBITRAGE_ADMIN_PASSWORD`.

## 3. Resolved decisions

- Admin UI uses `/v1/admin/settings` as the primary config source.
- Narrow Telegram/perp-dex endpoints are not used by the new UI.
- Setting metadata (`updated_by`, `updated_at`) is not displayed.
- No additional config APIs are in scope.
- Config is one page, not tabs/subroutes.
- Save is one action for the whole config page.
- Admin UI is desktop-first, dense ops console, light/dark, Graphite & Acid Lime.
- MVP includes Phase 1 shell/auth/config/overview plus Phase 2 market-data/settings.
- Destructive engine actions are deferred to Phase 3 with confirmation and feature flags.
- Login mode: email/password, matching existing admin creation.
- Admin UI deployment: separate Tailscale-only admin host calling admin API `:8081`; do not proxy admin API through public Next.
- Dashboard composes existing calls; no new `/v1/admin/overview` endpoint in v1.0.

## 4. Routes / information architecture

Route group: `/[locale]/admin`

| Route | Purpose |
|---|---|
| `/admin/login` | Admin email/password login |
| `/admin` | Overview: health, realtime, config summary |
| `/admin/config` | One-page admin settings |
| `/admin/traders` | Watched markets / trader ops |
| `/admin/market-data` | Venues, instruments, market subscriptions |
| `/admin/assets` | Asset logo list/refresh |
| `/admin/engines` | Strategies, risk, execution, reconciliation |
| `/admin/audit` | Storage, audit, retention |

Admin nav must not be shown to non-admin users.

## 5. Admin config page

`/[locale]/admin/config`

Sections on one page:
1. Telegram wallet cap
2. Perp DEX list
3. Overview snapshot interval

DTO (`AdminSettings`):
```json
{
  "max_wallets_per_user": 50,
  "perp_dexes": ["xyz"],
  "overview_snapshot_interval_seconds": 900
}
```

Rules:
- `max_wallets_per_user`: integer `1..1000`.
- `overview_snapshot_interval_seconds`: integer `300..3600`; show helper `5–60 minutes`.
- `perp_dexes`: array of non-empty strings, no duplicates, max 1000; empty means default dex only.
- One `Save` action for the page; submit all fields via one PATCH.
- Disable Save while dirty=false, pending, or admin lacks access.
- Success: toast + refetch.
- Validation error: inline per field, keep user input.
- API error: banner with code/request id; do not clear form.
- No optimistic update.
- No `updated_by` / `updated_at`.

## 6. API surface

Admin API client (separate from public `/api` rewrite; base points to admin listener):

| UI | API |
|---|---|
| Login | `POST /v1/auth/login` |
| Session | `POST /v1/auth/refresh`, `GET /v1/auth/me` |
| Config GET | `GET /v1/admin/settings` |
| Config PATCH | `PATCH /v1/admin/settings` |
| Watched markets | `/v1/admin/traders/markets` CRUD |
| Venues | `/v1/venues` CRUD |
| Instruments | `/v1/instruments` writes |
| Venue instruments | `POST /v1/venue-instruments` |
| Market subscribe | `GET /v1/market/subscribe` |
| Orderbook resync | `POST /v1/orderbook/resync` |
| Asset logos | `GET /v1/admin/assets/logos`, `POST /refresh` |
| Realtime | `GET /v1/admin/realtime/status` |
| Storage/audit | `/v1/storage/*` |
| Strategy | `/v1/strategies/*` |
| Risk | `/v1/risk/*` |
| Execution | `/v1/executions/*` |
| Reconciliation | `/v1/reconciliation/*` |

No public API changes. No new config API.

## 7. Auth, security, deployment

- Backend admin role remains the security boundary; client guard is UX only.
- Admin UI must not be exposed publicly without an explicit deployment decision.
- Recommended: admin hostname restricted to Tailscale, calling admin API on `:8081`; do not proxy admin API through the public Next server.
- Admin UI must set `noindex`.
- No secrets or admin tokens in localStorage beyond the existing access-token pattern.
- Refresh cookie must work on the chosen admin origin.
- CORS must allow the chosen admin origin.
- Non-admin: 403 view with sign-out, no data rendered.

## 8. UX / design

- Use existing tokens and primitives (`Button`, `Table`, `Dialog`, `Sheet`, `Input`, `Label`, `Toast`).
- Dense ops layout: 240px sidebar, 56px header, full-width tables.
- Status badges: ready/lime, stale/amber, error/red, syncing/neutral.
- Loading: skeletons; empty: explicit empty state; error: banner + retry.
- Destructive actions require confirmation with resource name.
- Admin login is email/password.
- vi/en through `next-intl`; no hardcoded copy.

## 9. Phases

### Phase 1
- Admin login, shell, nav, guard.
- Admin API client/base/CORS.
- Overview using health + realtime + config.
- Config page.
- Shared admin table/status/empty/error primitives.
- Tests: auth guard, 403, config validation/save.

### Phase 2
- Watched markets, venues/instruments, market subscribe, orderbook resync.
- Asset logos.
- Tests: CRUD, validation, confirmation.

### Phase 3
- Strategies, risk/kill switch, execution, reconciliation.
- Read-only first; actions behind confirmation.
- Tests: state transitions, permissions, error paths.

### Phase 4
- Storage/audit/retention/replay; polish, accessibility, visual regression.

## 10. Acceptance

- Non-admin cannot see admin nav or admin data.
- Admin can log in, load overview, edit all three config fields, save, and see persisted values.
- Invalid config shows field errors; no partial save.
- API/network errors preserve form state and show request id.
- Config page is one page, no tabs.
- No public API/DB changes required for Phase 1.

## 11. Version

- v1.0 — Approved, 2026-11-30. Contract frozen.