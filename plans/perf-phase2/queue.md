# Perf Phase 2 — Queue

Contract: `plans/perf-phase2/contract.md` v1.0 (frozen 2026-12-22).

| batch | owner | status | depends_on | dispatch | files |
|---|---|---|---|---|---|
| 1 | BE-impl | dispatched (awaiting report; retry 3) | contract v1.0 | `ctx_c819e6115274` (`task_1993a14814fe`); attempt 1 `ctx_ac61cf31977a` stopped (provider stall, no edits); attempt 2 `ctx_2e89641929e0` stopped (provider stall, no edits) | `migrations/000070_perf_wallet_cashflow.{up,down}.sql`, `internal/tradergroup/repository.go`, `internal/tradergroup/cashflow_repo.go` (new), `internal/tradergroup/cashflow_worker.go` (new), related `*_test.go`, `internal/app/app.go` (wire/start/stop), `perf/k6/lib/thresholds.js`, `perf/README.md`, `docs/TESTPLAN.md` (PERF-P2 cases), `plans/perf-phase2/checkpoints.md` |
| 2 | QA | queued | BE-impl done | pending | code review + targeted unit/integration/race gates; k6 smoke/all.js on seeded 100k perf DB; QA checkpoint |
| 3 | Orchestrator | pending | QA PASS | - | final review, full k6 baseline, update `docs/PERFORMANCE.md`, acceptance report, human commit/push |

Rules:
- Workers and QA never commit or push.
- Phase 2 is Direction A only: group-list DB-only cash flows (180d lookback, 1h freshness, hybrid worker). Cold query/index work is **out of scope** (Phase 3).
- Contract changes require orchestrator + human freeze v1.1; workers must stop if ambiguous.
