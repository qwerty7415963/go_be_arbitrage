# Plan — Maintenance Mode (contract v1)

> Status: Approved 2026-12-16. Contract: `plans/maintenance-mode/contract.md` (v1).
> Scope: BE + FE. No DB migration, no new env vars, no Traefik fallback.

## 1. Goal

When the platform is under maintenance or the backend is unhealthy/unreachable, users visiting the app see a localized maintenance page instead of the normal app. Admins control the mode through the existing admin config (DB-backed), not environment variables.

## 2. Decisions (frozen)

1. Auto fallback: when BE `/health` fails (or times out / non-2xx) in production, FE shows maintenance. Dev/test stays fail-open unless the admin flag is on.
2. API surface: extend existing `GET/PATCH /v1/admin/settings` and `GET /v1/public/features`; no new routes.
3. Admin routes `/admin/**` and `/<locale>/admin/**` always bypass the gate; the maintenance page itself is bypassed.
4. Admin can set a free-text `maintenance_message` (max 500 runes; may include ETA text). The maintenance page polls health/features every 30s and auto-reloads when the system is back.
5. Traefik/static fallback when FE itself is down: out of scope.

## 3. Backend (go_be_arbitrage)

- `internal/appsettings/model.go`: keys `SettingKeyMaintenanceMode` / `SettingKeyMaintenanceMessage`; defaults false / `""`; max 500 runes; add fields to `AdminSettings` and `FeatureFlags`.
- `internal/appsettings/service.go`: getters/setters with short in-process cache (<= 5s), trim + rune-length validation, include in `GetAdminSettings`, `SetAdminSettings`, `GetFeatureFlags`; seed helper unchanged (seed in app wiring).
- `internal/appsettings/handler.go`: `updateAdminSettingsRequest` adds `MaintenanceMode *bool`, `MaintenanceMessage *string`.
- `internal/app/app.go`: `SeedIfNotExists` for both new keys.
- Tests: `service_test.go`, `handler_test.go` per contract section 9; update `docs/TESTPLAN.md`; regenerate swagger via `swag init`.
- No migration: `app_settings` is key-value (migration 31).

## 4. Frontend (FE_arbitrage)

- Types: `src/types/admin.ts` (`AdminSettings`, `FeatureFlags`); `src/hooks/use-feature-flags.ts` fallback flags.
- Admin UI: `src/app/[locale]/admin/config/page.tsx` adds Maintenance section (switch + textarea) using existing admin settings API; i18n keys in `admin` namespace (vi/en).
- Gate helper: `src/lib/maintenance.ts` — decision/caching/single-flight, backend base resolution (`BACKEND_URL` -> `API_INTERNAL_URL` -> same-origin `/api`), message base64url encode/decode. No next/server imports so it is unit-testable.
- Proxy: `src/proxy.ts` — bypass checks, gate check before next-intl middleware, 503 rewrite to `/<locale>/maintenance` with `Retry-After`, `Cache-Control: no-store`, CSP + request `x-nonce` and `x-maintenance-message`. Keep existing CSP behavior/tests green; update `tests/unit/proxy.test.ts` accordingly.
- Page: `src/app/[locale]/maintenance/page.tsx` (server component; custom message from header or default; noindex; retry reload; auto-refresh hint) + `_components/maintenance-refresh.tsx` (client poller 30s -> wait 5s -> reload when healthy & flag false).
- i18n: `maintenance` namespace + admin keys in both `vi.json` and `en.json`.
- Fixtures (orchestrator): `tests/fixtures/maintenance-mode/*.json` from contract.
- Tests: unit gate/message/proxy/admin config; E2E `tests/e2e/maintenance.spec.ts`; update `docs/test-cases.md`.

## 5. Behavior matrix

| Case | Admin flag | `/health` | Result |
| --- | --- | --- | --- |
| Normal | off | OK | Normal app |
| Admin enables maintenance | on | OK | Maintenance (within ~5s), custom message if set |
| Upgrade fails (BE/DB down) | unknown | fail/503 | Maintenance (production) |
| BE recovers | off | OK | Maintenance page auto-reloads within ~30s |
| Dev/local without BE | off | fail | Normal (fail-open) |
| Admin pages | any | any | Bypassed (normal admin UI) |

## 6. Deploy / verify

- Deploy BE first, then FE. FE remains compatible if fields are missing (undefined -> false/empty).
- No new env vars; proxy reuses existing `BACKEND_URL` with fallbacks.
- Verify: enable toggle -> visit `/vi/traders` -> maintenance page; disable -> normal <= 10s; stop BE (staging) -> maintenance; start BE -> page auto-reloads <= 30s.

## 7. Risks / notes

- Proxy adds a cached (5-10s) health/features probe; single-flight prevents bursts. Production fail-closed can show maintenance if FE cannot reach the configured backend base.
- Admin toggle cannot be changed while BE is down; the auto fallback covers that case, and the flag state persists in DB.
- Custom message is single free-text (not localized); default copy is localized.
