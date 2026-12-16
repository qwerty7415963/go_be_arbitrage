# Contract v1 — Maintenance Mode (admin-configurable + auto fallback)

> Status: Approved (2026-12-16)
> Canonical: `go_be_arbitrage/plans/maintenance-mode/contract.md`
> Mirror: `FE_arbitrage/plans/maintenance-mode/contract.md` (byte-identical)
> Approved decisions: auto fallback when BE unhealthy/unreachable = yes; extend existing endpoints (`/v1/admin/settings`, `/v1/public/features`); admin routes always bypass = yes; admin-configurable message + auto-reload = yes; Traefik fallback when FE itself is down = no.
> Change control: human approval + version bump + mirror sync.

## 1. Scope

- Backend persists two new admin settings in `app_settings` (`maintenance_mode`, `maintenance_message`) and exposes them only through existing endpoints.
- FE proxy gate shows a localized maintenance page for normal user routes when maintenance is enabled, or automatically when backend health fails in production.
- FE admin config gets controls for the two settings. Admin routes are always bypassed by the gate.
- No DB migration (key-value table), no new environment variables, no FE-container-down (Traefik) fallback.
- ETA is free text inside `maintenance_message` (no datetime field).
- Out of scope: per-locale admin messages, health endpoint changes, new routes, auth changes.

## 2. Endpoints

### 2.1 GET /v1/admin/settings (existing; extended)

- Listener: admin (`:8081`, Tailscale per deployment). Auth: JWT + admin role (unchanged).
- Request: none.
- 200: existing envelope `{ "success": true, "data": AdminSettings }`; `data` keeps all existing fields and adds:
  - `maintenance_mode` boolean
  - `maintenance_message` string
- Errors: unchanged (401/403/etc.).

### 2.2 PATCH /v1/admin/settings (existing; extended)

- Auth: as 2.1.
- Request JSON (partial; omitted field unchanged):
  - all existing fields (unchanged)
  - `maintenance_mode`?: boolean
  - `maintenance_message`?: string
- 200: full updated `AdminSettings` (same shape as 2.1).
- 400: existing validation envelope (`domain.ErrCodeValidation` = `COMMON-902`) when `maintenance_message` exceeds 500 Unicode code points after trimming; message text: `maintenance_message must be at most 500 characters`.
- Audit: `app_settings.updated_by` = authenticated admin UUID.
- Unknown JSON fields stay ignored (existing Gin binding behavior).

### 2.3 GET /v1/public/features (existing; extended)

- Listener: public (`:8080`). Auth: none.
- 200:

```json
{
  "success": true,
  "data": {
    "copy_trade_enabled": false,
    "maintenance_mode": false,
    "maintenance_message": ""
  }
}
```

- `maintenance_mode`: default `false` when row missing/unreadable/invalid.
- `maintenance_message`: default `""` when row missing/unreadable. Always present.
- Service caches maintenance settings in-process for at most 5s; a PATCH updates the serving instance's cache immediately. Read errors fall back to defaults and do not fail the endpoint.

### 2.4 GET /health (existing; unchanged)

- 200 healthy; 503 unhealthy (e.g. DB down). Used by FE gate and the maintenance page's auto-refresh poller.

## 3. DTOs

### 3.1 `AdminSettings` added fields

| field | type | notes |
| --- | --- | --- |
| `maintenance_mode` | boolean | default `false` |
| `maintenance_message` | string | trimmed, max 500 Unicode code points, default `""` |

### 3.2 `FeatureFlags` added fields

| field | type | notes |
| --- | --- | --- |
| `maintenance_mode` | boolean | default `false` |
| `maintenance_message` | string | default `""` |

### 3.3 `app_settings` keys

| key | value format | default |
| --- | --- | --- |
| `maintenance_mode` | `"true"` / `"false"` (`strconv.FormatBool`) | `"false"` |
| `maintenance_message` | plain text (no HTML) | `""` |

## 4. Validation

- `maintenance_mode`: boolean JSON; no range validation.
- `maintenance_message`: trim leading/trailing whitespace before validation and persistence; <= 500 Unicode code points (runes); empty allowed; stored as plain text (FE renders as text, never HTML).
- Seed both keys at startup with `SeedIfNotExists` (`"false"`, `""`). Missing row / read error -> default (`false`, `""`); public features must not fail because of a read error.
- `Set*` must prime/refresh the service cache so the same process returns the new value immediately.

## 5. Pagination / filtering / sorting

N/A.

## 6. Caching / freshness and FE gate algorithm

### 6.1 Backend

- In-process cache for maintenance settings, TTL <= 5s.

### 6.2 FE proxy gate (`src/proxy.ts` + `src/lib/maintenance.ts`)

- Bypass (never rewritten, no gate fetch):
  - `/maintenance` and `/<locale>/maintenance` (`locale` in `vi`, `en`, optional trailing slash)
  - administrative pages: path equal to `/admin` or starting with `/admin/`, and `/<locale>/admin` or `/<locale>/admin/...`
  - existing matcher already skips `/api`, `/_next`, `/_vercel`, and paths containing a dot.
- Locale for the rewrite: first path segment if `vi`/`en`, else `NEXT_LOCALE` cookie if `vi`/`en`, else `vi`.
- Backend base resolution (no new env vars):
  1. `process.env.BACKEND_URL` if set
  2. else `process.env.API_INTERNAL_URL` if set
  3. else same-origin `{request origin}/api` (existing next.config rewrite maps `/api/*` to backend)
- Each freshness check fetches in parallel with 2s timeout each:
  - `GET <base>/v1/public/features`
  - `GET <base>/health`
- Decision rules, in order:
  1. features request OK and `data.maintenance_mode === true` -> maintenance ON; message = `typeof data.maintenance_message === 'string' ? data.maintenance_message : ''`.
  2. `/health` request fails (network error, timeout, non-2xx) -> maintenance ON only when `NODE_ENV === 'production'`; message = last-known message if last-known mode was ON, else `""`.
  3. features request fails (health OK) -> last-known maintenance mode/message; defaults `false`/`""`.
  4. both OK and flag is `false` -> maintenance OFF.
- Cache: decision stored in-process on `globalThis`; TTL 10s when OFF and both calls OK; TTL 5s when ON or any call failed. Concurrent requests share one in-flight check (single-flight).
- When maintenance is ON, rewrite to `/<locale>/maintenance`:
  - `NextResponse.rewrite(new URL('/<locale>/maintenance', request.url), { status: 503, ... })`; original browser URL is preserved.
  - Request headers forwarded to the page: existing `x-nonce`, plus `x-maintenance-message` = base64url(UTF-8 trimmed message) only when the message is non-empty. (Page reads it with `headers()`; invalid/absent header -> page falls back to localized default copy.)
  - Response headers: `Content-Security-Policy` (existing builder with the request nonce), `Retry-After: 300`, `Cache-Control: no-store`; delete `X-Powered-By`.
- When OFF or bypassed: behavior unchanged (next-intl middleware + CSP response header; request `x-nonce` propagates to server components as today).
- Non-production (`NODE_ENV !== 'production'`, i.e. dev/test): `/health` failure never triggers maintenance; flag `true` still does; failed calls fail open (last-known/default `false`).

### 6.3 FE maintenance page auto-refresh

- Client component polls every 30s:
  - `GET /api/health` (`cache: 'no-store'`)
  - `GET /api/v1/public/features` (`cache: 'no-store'`)
- When both are OK and `data.maintenance_mode === false`: wait 5s (outlast gate cache), then `window.location.reload()`; stop polling. Never schedule more than one reload.

## 7. Permissions

- Admin settings endpoints keep existing JWT admin auth. `/v1/public/features` stays unauthenticated.
- Gate bypasses admin pages during maintenance so an admin can log in (admin API over Tailscale) and disable the flag. No auth changes.
- Normal user routes are gated.

## 8. FE UI requirements

### 8.1 Maintenance page

- Route: `src/app/[locale]/maintenance/page.tsx` (server-rendered, locale-aware `vi`/`en`).
- Metadata: title from i18n; `robots: { index: false, follow: false }`.
- Content: brand Logo, heading (i18n title), message:
  - if request header `x-maintenance-message` decodes to a non-empty UTF-8 string -> show it as plain text (preserve line breaks);
  - else show localized default description.
- Hint that the page auto-reloads when the system is back, and a retry control that reloads the current URL.
- i18n namespace `maintenance` in both `src/messages/vi.json` and `src/messages/en.json`:
  - `title`, `description`, `retry`, `autoRefreshHint`.
- Client auto-refresh component (`'use client'`) per section 6.3.

### 8.2 Admin config UI

- File: `src/app/[locale]/admin/config/page.tsx`.
- New "Maintenance" section:
  - `Switch` bound to `maintenance_mode`
  - textarea bound to `maintenance_message` (`maxLength={500}`)
  - saved through existing `GET/PATCH /v1/admin/settings` along with existing fields; client-side validation trims the message and rejects > 500 characters.
- Types: add the fields to `AdminSettings` and `FeatureFlags` in `src/types/admin.ts`; update `FALLBACK_FLAGS` in `src/hooks/use-feature-flags.ts`.
- i18n keys in namespace `admin` (both locales): `maintenanceTitle`, `maintenanceMode`, `maintenanceModeHint`, `maintenanceMessage`, `maintenanceMessageHint`.

## 9. Test expectations

### BE unit (`internal/appsettings`)

- Defaults: `maintenance_mode=false`, `maintenance_message=""` (missing row / read error).
- `SetMaintenanceEnabled` persists `"true"`/`"false"`, updates cache/read-back; `SetAdminSettings` partial updates.
- Message: trims whitespace; 500 runes passes; 501 runes -> validation error (`COMMON-902`); empty allowed.
- `GetFeatureFlags` and `GetAdminSettings` include both fields.

### BE handler

- `GET /v1/admin/settings` response contains both new fields.
- `PATCH /v1/admin/settings` with `maintenance_mode` and/or `maintenance_message` (with `user_id` context) returns 200 full settings; message > 500 runes -> 400 validation error.
- `GET /v1/public/features` response contains both fields (defaults and set values).

### BE gates / docs

- `gofmt`, `go vet ./...`, `go test -short -race -count=1 ./internal/appsettings/...` (if `-race` unavailable, note it).
- `golangci-lint run ./...` if available.
- `swag init` (regenerate swagger docs) if available.
- Update `docs/TESTPLAN.md` with new case IDs (unit + handler).

### FE unit

- `tests/unit/lib/maintenance.test.ts`:
  - gate matrix (flag ON, both OK flag OFF, health fail prod ON, health fail dev OFF, features fail + health OK uses last-known, read-error defaults);
  - cache TTL (10s OFF / 5s ON-or-failure), single-flight;
  - backend base resolution (`BACKEND_URL`, `API_INTERNAL_URL`, same-origin `/api`);
  - encode/decode `x-maintenance-message` (UTF-8, base64url, invalid -> fallback).
- `tests/unit/components/admin-config-page.test.tsx` updated fixtures and a case covering the maintenance controls -> PATCH payload.
- `tests/unit/proxy.test.ts` updated for the gate (mock request `nextUrl`/`url` and gate/fetch; keep existing CSP tests green) + bypass/maintenance rewrite cases.
- Messages parity test passes (`tests/unit/lib/messages-parity.test.ts`).

### FE E2E

- `tests/e2e/maintenance.spec.ts`: `/vi/maintenance` and `/en/maintenance` render localized title/description, retry control, and `robots` noindex metadata.

### FE gates / docs

- `pnpm type-check`, `pnpm lint`, targeted `pnpm vitest run <touched tests>`, `npx playwright test tests/e2e/maintenance.spec.ts`.
- Update `docs/test-cases.md`.

### Mock fixtures / conformance

- Orchestrator-generated fixtures in `FE_arbitrage/tests/fixtures/maintenance-mode/`:
  - `features-default.json`, `features-maintenance-on.json`, `admin-settings.json`, `health-unhealthy.json`.
- Mock conformance: FE unit tests validate the fixtures match this contract's field names/types.
- Real BE conformance: BE handler tests cover the same shapes; optionally check public `GET /v1/public/features` on a running BE for both fields. Report env limitation if real BE is unavailable.

## 10. Version

- v1 — approved 2026-12-16.
