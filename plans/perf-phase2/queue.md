# Perf Phase 2 — Queue

Contract: `plans/perf-phase2/contract.md` v1.0 (frozen 2026-12-22).

| batch | owner | status | depends_on | dispatch | files |
|---|---|---|---|---|---|
| 1 | BE-impl | done (impl checkpoint; unit/vet/integration pass; race via Docker) | contract v1.0 | `ctx_81b8e952d1bc` (`task_d1feba83ec4c`); retry 3 succeeded | `migrations/000070_perf_wallet_cashflow.{up,down}.sql`, `internal/tradergroup/{repository.go,cashflow_repo.go,cashflow_worker.go,cashflow_test.go,cashflow_integration_test.go}`, `internal/app/app.go`, `perf/k6/lib/thresholds.js`, `perf/README.md`, `docs/TESTPLAN.md` (PERF-P2 cases), `plans/perf-phase2/checkpoints.md` |
| 2 | QA (coordinator-run) | done (Go gates + k6 small-seed validation; canonical full-seed rerun pending Phase3 baseline) | BE-impl done + test DB available | coordinator | gofmt/vet/short/unit/integration pass; race via Docker pass; smoke/live/writes pass; all.js 100% checks; `watchlist_list` borderline (p95 534ms vs 500 target), `group_compare` not comparable (seed 5×100 vs baseline 5×50) |
| 3 | Orchestrator | done (code committed/pushed `1b78e84`; app signature fix `34c9e21`; docs + Phase3 handoff) | batch 2 | - | `docs/PERFORMANCE.md` Phase2 validation appended; canonical perf baseline to run first in Phase3 |

Rules:
- Workers and QA never commit or push.
- Cold overview-series/bucket query work, group-summary read model, 400-day `period=ALL` support, and FE work are Phase 3+ out of scope.
- Contract changes require orchestrator + human freeze; workers must stop if ambiguous.
