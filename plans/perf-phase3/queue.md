# Perf Phase 3 — Queue

Contract: `plans/perf-phase3/contract.md` v1.0 (frozen 2026-12-23).

| batch | owner | status | depends_on | dispatch | files |
|---|---|---|---|---|---|
| 1 | BE-impl | dispatched (awaiting report) | contract v1.0 | `ctx_ef38d61a0517` (`task_7c1626716961`) | `migrations/000071_perf_phase3.{up,down}.sql`, `internal/tradergroup/{repository.go,group_summary_repo.go,group_summary_worker.go,*_test.go}`, `internal/app/app.go`, `internal/trader/overview_repo.go` + tests, bucket projector/service (only if needed), `perf/k6/{cold.js,lib/thresholds.js}`, `perf/README.md`, `docs/TESTPLAN.md` (PERF-P3 cases), `plans/perf-phase3/checkpoints.md` |
| 2 | QA | queued | BE-impl done + test DB available | pending | contract conformance + gofmt/vet/short/race/integration gates + cold/read-model correctness |
| 3 | Orchestrator | pending | QA PASS | - | canonical 10×50 baseline first, full k6 smoke/all/live/writes + cold run, `docs/PERFORMANCE.md`, acceptance report, human commit/push |

Rules:
- Workers and QA never commit or push.
- Phase 3 is BE-only: group summary read model + cold overview series/bucket optimization. `period=ALL` stays partial/ROI null; group compare unchanged.
- No CI workflow changes (local/manual perf only).
- Contract changes require orchestrator + human freeze v1.1; workers must stop if ambiguous.
