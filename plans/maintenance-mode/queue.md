# Maintenance Mode — Queue

Contract: `plans/maintenance-mode/contract.md` v1 (frozen 2026-12-16).

| batch | owner | status | depends_on | dispatch | files |
| --- | --- | --- | --- | --- | --- |
| 1 | BE | done (verified) | contract v1 | ctx_762ac0ccc1f0 | `internal/appsettings/{model,service,handler,service_test,handler_test}.go`, `internal/app/app.go`, `docs/TESTPLAN.md`, swagger |
| 1 | FE | done (verified) | contract v1 | ctx_22b88493a3cd | `src/types/admin.ts`, `src/hooks/use-feature-flags.ts`, `src/lib/maintenance.ts`, `src/proxy.ts`, `src/app/[locale]/maintenance/**`, `src/app/[locale]/admin/config/page.tsx`, `src/messages/{vi,en}.json`, `tests/unit/**`, `tests/e2e/maintenance.spec.ts`, `docs/test-cases.md` |
| 2 | QA | done (PASS) | BE done + FE done | ctx_685dbdaa94c7 | conformance (mock vs real BE) + gates + QA checkpoint |
| 3 | Orchestrator | final review done | QA PASS | - | checkpoints + acceptance report; human commit pending |

Status notes:

- Attempt 1 dispatches (`ctx_749d802d1f67` BE, `ctx_15164ea7014e` FE) stopped before any code changes: default opencode free model hit the free usage limit; retried with `opencode-go/deepseek-v4.1-flash` (see `sessions.md`).
- Orchestrator verification after impl: BE `go test -short ./internal/appsettings/...` + `go vet ./...` PASS; FE type-check, lint (0 errors), targeted vitest 50/50, maintenance e2e 2/2 PASS.
- QA: Product PASS; conformance PASS; all runnable gates PASS (full FE `pnpm test` 809 tests, `pnpm build`, BE build/vet/tests). Env-blocked only: Go `-race` (missing gcc/cgo), golangci-lint config schema mismatch (pre-existing), live BE curl (no BE running).
- Risk review: focused orchestrator review of `internal/appsettings/service.go`, `src/lib/maintenance.ts`, `src/proxy.ts` — no blocking findings (subagent reviewer task was cancelled).
- Next: human review + commit/push per repo (workers did not commit).
