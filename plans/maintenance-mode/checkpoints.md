# Maintenance Mode — Checkpoints

Contract: `plans/maintenance-mode/contract.md` v1 (frozen 2026-12-16).
Run: `run_d0d53392905a`.

## Batch 1 — BE (impl)

### Impl checkpoint — go_be_arbitrage

- Feature: maintenance-mode
- Contract version: v1
- Branch: dev
- Commit SHA: pending (human commits later)
- Dispatch / task: `ctx_762ac0ccc1f0` / `task_91b4dc2455f7` (model `opencode-go/deepseek-v4.1-flash`)
- Files changed:
  - `internal/appsettings/model.go`
  - `internal/appsettings/service.go`
  - `internal/appsettings/handler.go`
  - `internal/appsettings/service_test.go`
  - `internal/appsettings/handler_test.go`
  - `internal/app/app.go`
  - `docs/TESTPLAN.md`
  - `docs/docs.go`, `docs/swagger.json`, `docs/swagger.yaml`
- Endpoints implemented: extended existing `GET /v1/admin/settings`, `PATCH /v1/admin/settings`, `GET /v1/public/features` (no new routes, no migration)
- Tests run (worker):
  - `gofmt -l` on changed `.go` files -> clean
  - `go vet ./...` -> PASS
  - `go test -short -race -count=1 ./internal/appsettings/...` -> BLOCKED: `-race requires cgo` (no gcc)
  - `go test -short -count=1 ./internal/appsettings/...` -> PASS
  - `go test -short -count=1 ./internal/httpserver/... -run TestDocs` -> PASS
  - `golangci-lint run ./...` -> installed v2.15.0 but fails loading repo v1 config (`output.formats` expected map, got slice) — pre-existing config/schema mismatch
  - `swag init -g cmd/server/main.go -o docs` -> PASS (maintenance fields present in swagger JSON/YAML)
- Orchestrator verification (2026-12-16):
  - `git diff --stat`: 10 files changed, 636 insertions(+), 2 deletions(-), only allowlisted paths + `plans/maintenance-mode/` docs
  - `go test -short -count=1 ./internal/appsettings/...` -> PASS (`ok ... 0.297s`)
  - `go vet ./...` -> PASS (no output)
- Evidence: diff reviewed for `app.go`, `handler.go`, `model.go`, `service.go`; fields seeded in `app.go`; cache TTL 5s; 500-rune trim validation; feature flags + admin settings include both fields.
- Known risks: `-race` and golangci-lint gates remain environment-blocked (pre-existing on this machine/repo); no commit pushed.
- Open questions: none.

## Batch 1 — FE (impl)

### Impl checkpoint — FE_arbitrage

- Feature: maintenance-mode
- Contract version: v1
- Branch: dev
- Commit SHA: pending (human commits later)
- Dispatch / task: `ctx_22b88493a3cd` / `task_d121f5c155f0` (model `opencode-go/deepseek-v4.1-flash`)
- Files changed (tracked): `src/types/admin.ts`, `src/hooks/use-feature-flags.ts`, `src/app/[locale]/admin/config/page.tsx`, `src/messages/vi.json`, `src/messages/en.json`, `src/proxy.ts`, `tests/unit/components/admin-config-page.test.tsx`, `tests/unit/proxy.test.ts`, `docs/test-cases.md`
- New files: `src/lib/maintenance.ts`, `src/app/[locale]/maintenance/page.tsx`, `src/app/[locale]/maintenance/_components/maintenance-refresh.tsx`, `tests/unit/lib/maintenance.test.ts`, `tests/e2e/maintenance.spec.ts` (orchestrator mock fixtures: `tests/fixtures/maintenance-mode/*.json`)
- Screens/components:
  - Admin config "Maintenance" section: switch (`maintenance_mode`) + textarea (`maintenance_message`, maxLength 500, trim + 500-char validation), saved through existing GET/PATCH `/v1/admin/settings`
  - `/[locale]/maintenance` server page: localized title/description or decoded `x-maintenance-message`, Logo, retry control, `robots: noindex, nofollow`
  - `MaintenanceRefresh` client: polls `/api/health` + `/api/v1/public/features` every 30s (`no-store`); when healthy and flag false waits 5s then single `location.reload()`; timer cleanup
  - Proxy gate: bypass admin/maintenance, locale resolution, 503 rewrite, `Retry-After`, `Cache-Control: no-store`, CSP/nonce, `x-maintenance-message`; existing normal path intact
- Tests run (worker):
  - `pnpm type-check` -> PASS
  - `pnpm lint` -> PASS (0 errors, 10 pre-existing warnings)
  - `pnpm vitest run tests/unit/lib/maintenance.test.ts tests/unit/components/admin-config-page.test.tsx tests/unit/proxy.test.ts tests/unit/lib/messages-parity.test.ts` -> PASS (4 files, 50 tests)
  - `npx playwright test tests/e2e/maintenance.spec.ts` -> PASS (2 tests; dev-server log shows ECONNREFUSED localhost:8080 from refresh poller because no BE is running — expected, dev fails open)
- Orchestrator verification (2026-12-16 ~12:08 local):
  - `pnpm type-check` -> PASS
  - `pnpm lint` -> PASS (0 errors, 10 pre-existing warnings; none in touched files)
  - targeted `pnpm vitest run ...` -> PASS (4 files, 50/50)
  - `npx playwright test tests/e2e/maintenance.spec.ts` -> PASS (2/2)
  - `git diff --stat`: 9 tracked files changed, 366 insertions(+), 32 deletions(-); new untracked feature files as listed above; pre-existing untracked `fe-dev*.log` untouched
  - Reviewed `src/lib/maintenance.ts`, `src/proxy.ts`, maintenance page/refresh component, admin config diff against contract v1
- Known risks: proxy gate adds cached server-side probes (5-10s TTL, single-flight); production fail-closed when backend base unreachable; auto-refresh polling adds 2 requests/30s per open maintenance tab. Live BE gate/auto-reload E2E not run locally (no BE :8080/DB).
- Open questions: none.

## Batch 2 — QA

### QA checkpoint — maintenance-mode

- Contract version: v1
- Dispatch / task: `ctx_685dbdaa94c7` / `task_64a6baaf4401` (model `opencode-go/deepseek-v4.1-flash`)
- Conformance mock vs real BE: PASS
  - Mock: FE fixtures `tests/fixtures/maintenance-mode/*.json` match contract DTOs (validated in `tests/unit/lib/maintenance.test.ts` and the conformance check)
  - Real BE: `go test -short -count=1 ./internal/appsettings/... ./internal/httpserver/...` PASS (4 maintenance unit + 6 handler tests + TestDocs)
  - Live BE check (`GET http://localhost:8080/v1/public/features`): ENV BLOCKED (no BE running; DB/docker not started)
- Gates:
  - mirror hash: PASS (contract.md, checkpoints.md, and all `plans/supervisor/` files SHA-256 equal across BE/FE)
  - m-commit-gate: PASS (no staged files, no `opencode.json` staged; BE diff exactly the 10 allowlisted files; FE exactly allowlisted tracked + untracked feature files; pre-existing untracked `fe-dev*.log` and BE `plans/copy-trade-qa-fixes/` noted)
  - type-check: PASS (`pnpm type-check`)
  - lint: PASS (`pnpm lint`: 0 errors, 10 pre-existing warnings)
  - format: PASS (`gofmt -l` on changed `.go` files empty)
  - unit: PASS (BE `go test -short -count=1 ./internal/appsettings/...` + `./internal/httpserver/...`; FE full `pnpm test`: 100 files / 809 tests)
  - build: PASS (BE `go build ./...`; FE `pnpm build`)
  - e2e: PASS (`npx playwright test tests/e2e/maintenance.spec.ts`: 2/2; ECONNREFUSED :8080 from dev poller expected)
- Product: PASS
- Env: BLOCKED — `go test -race` (cgo/gcc missing), `golangci-lint` v2.15.0 vs repo v1 config (`output.formats` map/slice mismatch), live BE curl (no BE running). None are product failures.
- Failed tests: none
- Raw logs: worker transcripts for `ctx_762ac0ccc1f0`, `ctx_22b88493a3cd`, `ctx_685dbdaa94c7`; command results summarized above.
- Risk review files: `internal/appsettings/service.go`, `src/lib/maintenance.ts`, `src/proxy.ts` (cache/single-flight concurrency; no auth/migration/money changes).
- Risk review result: PASS — focused orchestrator review of the flagged files found no blocking issues (mutex-guarded 5s caches with immediate cache priming on Set; `globalThis` gate cache with single-flight promise, 10s/5s TTL, 2s `AbortController` timeouts, last-known fallback, production-only fail-closed; bypass regex, base64url message header decoded as text, CSP/nonce/503 headers per contract). The separate code-reviewer subagent task was cancelled; review was completed inline.

## Acceptance report — maintenance-mode

- Contract version: v1
- BE commit: pending — uncommitted on `dev` (10 modified files + `plans/maintenance-mode/` docs)
- FE commit: pending — uncommitted on `dev` (9 modified + new feature paths + `tests/fixtures/maintenance-mode/` mocks + plans docs)
- QA result: PASS (env blockers: race, golangci-lint config, live BE)
- Risk review: PASS (no blocking findings)
- Open issues: env-blocked gates above; live-BE E2E for gate/auto-reload not run locally; custom message is single-language free text by design; FE-container-down Traefik fallback out of scope per approved plan.
- Recommendation: approve for human commit/push (BE + FE separately).
