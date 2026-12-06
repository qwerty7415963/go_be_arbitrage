# qa-blockers — Checkpoints

## Impl checkpoint — BE

- Feature: qa-blockers
- Contract version: v1.5
- Branch: dev
- Commit SHA: pending (human commit)
- Files changed (BE):
  - `internal/trader/overview_bucket_repo.go` (Fix 3a — account membership uses `trader_equity_daily`)
  - `internal/trader/overview_repo.go` (Fix 3b — overview summary/series use `trader_equity_daily`)
  - `internal/trader/overview_test.go` (tests for 3a/3b)
  - `internal/httpserver/routes.go` (Fix 5 — admin engine `GET /v1/instruments`, public `GET /health`)
  - `internal/app/app.go` (Fix 5 — pass healthHandler to admin routes)
- Endpoints implemented:
  - no new public API; admin engine gains `GET /v1/instruments` and unauthenticated `GET /health`
  - admin auth now served by the public engine (`/v1/auth/*` on `:8080`)
- Data changes (dev DB `arbitrage_test`):
  - 160 test venues set `status='DISABLED'` (D4: no column, no hard delete)
  - `admin@arbitrage` assigned tenant `6458e365-87c9-4868-9c22-545e81041351` (D6, data-only)
- Tests run:
  - `go build ./...` → PASS
  - `go vet ./...` → PASS
  - `go test -short -count=1 ./internal/trader/...` → PASS (`-race` not runnable: no C compiler on host)

## Impl checkpoint — FE

- Files changed (FE):
  - `src/services/auth.ts` (public `login` wrapper)
  - `src/services/admin.ts` (auth delegates to public service; `getHealth` unwrap; `getRealtimeStatus` bare body)
  - `src/infrastructure/admin-api-client.ts` (Bearer-only: removed `credentials:'include'`)
  - `src/app/[locale]/admin/login/page.tsx` (public `ApiError`)
  - `src/app/[locale]/admin/page.tsx` (health badge treats `healthy` as success)
  - `src/proxy.ts` (CSP `connect-src` allows admin API origin)
- Tests run: `pnpm type-check` → PASS; `pnpm lint` → PASS (0 errors, pre-existing warnings only)

## QA checkpoint — qa-blockers

- Contract version: v1.5
- Conformance mock vs real BE: N/A (no wire/API change)
- Gates:
  - mirror hash: N/A (no mock)
  - m-commit-gate: pending (to be committed)
  - type-check: PASS
  - lint: PASS
  - format: n/a
  - unit: PASS (`go test -short`, `pytest` n/a)
  - build: PASS (`go build`, `pnpm type-check`)
  - e2e: manual browser QA PASS
- Product: **PASS**
  - Admin login (`admin@arbitrage/admin123`) works → `/en/admin`; all 7 admin pages load, 0 4xx.
  - Overview Account Size populated (Apex 81 / Whale 236 / Large 1135 / Medium 3577 / Small 37070; 42,099 wallets).
  - `/v1/public/venues?market=perp` → 4 real venues (Binance, Extended, Hyperliquid, Variational).
  - `traders/search`, `traders/overview` → 200.
- Env: OK
- Risk review files: auth (admin auth routing + CSP), trader aggregation (account-size).
- Known risks / notes:
  - `src/components/ui/table.tsx` had a pre-existing unrelated change (`touch-pan-x`→`touch-auto`) — left uncommitted.
  - Projector rebuild heaviness (from account buckets now populated) addressed in `sync-projector-locking`.
