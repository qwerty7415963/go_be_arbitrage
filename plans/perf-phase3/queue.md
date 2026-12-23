# Perf Phase 3 — Queue

Contract: `plans/perf-phase3/contract.md` v1.0 (frozen 2026-12-23).

| batch | owner | status | depends_on | dispatch | files |
|---|---|---|---|---|---|
| 1 | BE-impl | done (impl checkpoint; F1 version-guard fix + cold-series rewrite; unit/integration/race pass) | contract v1.0 | `ctx_ef38d61a0517` / `task_7c1626716961`; fix `ctx_825dece8c246`; cold `ctx_1e1c1cf4f1dd` | `migrations/000071_perf_phase3.{up,down}.sql`, `internal/tradergroup/{repository.go,group_summary_repo.go,group_summary_worker.go,*_test.go}`, `internal/app/app.go`, `internal/trader/overview_repo.go` + bucket projector/tests, `perf/k6/{cold.js,lib/thresholds.js}`, `perf/README.md`, `docs/TESTPLAN.md` (PERF-P3 cases), `plans/perf-phase3/checkpoints.md` |
| 2 | QA | done (PASS after F1 re-check and final cold-series re-verify) | BE-impl done + test DB available | initial `ctx_5875512d73fa` FAIL (F1); re-verify `ctx_5b4cd5608ba3` PASS; final `ctx_bbb929cb1f24` PASS | contract conformance + gofmt/vet/short/race/integration gates + cold/read-model correctness |
| 3 | Orchestrator | done (ACCEPTED; canonical baseline + cold gate PASS; commit/push next) | QA PASS | - | canonical 10×50 baseline, full k6 smoke/all/live/writes + cold run, `docs/PERFORMANCE.md`, acceptance report, commit/push |

Rules:
- Workers and QA never commit or push.
- Phase 3 is BE-only: group summary read model + cold overview series/bucket optimization. `period=ALL` stays partial/ROI null; group compare unchanged.
- No CI workflow changes (local/manual perf only).
- Contract changes require orchestrator + human freeze v1.1; workers must stop if ambiguous.
