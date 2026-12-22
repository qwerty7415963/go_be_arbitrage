# Perf Phase 1 — Queue

Contract: `plans/perf-phase1/contract.md` v1.0 (frozen 2026-12-21).

| batch | owner | status | depends_on | dispatch | files |
|---|---|---|---|---|---|
| 1 | BE-impl | done (impl checkpoint recorded; retry 2) | contract v1.0 | `ctx_8f00a5b96a27` (`task_389c69b5765f`); attempt 1 `ctx_2ab7be799626` stopped (provider stall, no edits) | `internal/trader/overview_service.go`, `overview_series_snapshot_repo.go`, `service.go` cache fields, `migrations/000069_perf_overview_series_snapshots.{up,down}.sql`, `internal/traderfollow/repository.go`, `internal/tradergroup/repository.go`, related `*_test.go`, `perf/k6/lib/thresholds.js`, `perf/README.md`, `docs/TESTPLAN.md` (PERF-P1 cases), `plans/perf-phase1/checkpoints.md` |
| 2 | QA | done (PASS after BE clone fix) | BE-impl done | initial `ctx_a32c43c51ca8`/`task_8f7f7318e5b8` FAIL (cache alias); re-verify `ctx_141a81449e8e`/`task_569d0b3b5e81` PASS | code review + targeted unit/integration/race gates; QA checkpoint |
| 3 | Orchestrator | done (ACCEPTED; commit/push next) | QA PASS | - | full k6 smoke/all.js/live/writes baseline passed, `docs/PERFORMANCE.md` updated, acceptance report recorded |

Rules:
- Workers and QA never commit or push.
- Phase 2 (group-list live transfer/cash-flow decoupling, persisted transfers/read model, cold aggregate/index rewrite) is **not** frozen in this contract; do not start it in batch 1.
- Contract changes require orchestrator + human freeze v1.1; workers must stop if ambiguous.
