# Perf Phase 2 — Queue

Contract: `plans/perf-phase2/contract.md` v1.0 (frozen 2026-12-22).

| batch | owner | status | depends_on | dispatch | files |
|---|---|---|---|---|---|
| 1 | BE-impl | impl checkpoint recorded; unit/vet/integration pass, race verified via Docker `golang:1.27.1`; k6 perf gate pending | contract v1.0 | `ctx_81b8e952d1bc` (`task_d1feba83ec4c`) | `migrations/000070_perf_wallet_cashflow.{up,down}.sql`, `internal/tradergroup/{repository.go,cashflow_repo.go,cashflow_worker.go,cashflow_test.go,cashflow_integration_test.go}`, `internal/app/app.go`, `perf/k6/lib/thresholds.js`, `perf/README.md`, `docs/TESTPLAN.md` (PERF-P2 cases), `plans/perf-phase2/checkpoints.md` |
| 2 | QA | pending | BE-impl done + test DB available | - | migration/unit/integration/race gates + contract conformance |
| 3 | Orchestrator | pending | QA PASS | - | full k6 smoke/all.js on seeded perf DB + `docs/PERFORMANCE.md` |

Rules:
- Workers and QA never commit or push.
- Cold overview-series/bucket query work, group-summary read model, 400-day `period=ALL` support, and FE work are Phase 3+ out of scope.
- Contract changes require orchestrator + human freeze; workers must stop if ambiguous.
