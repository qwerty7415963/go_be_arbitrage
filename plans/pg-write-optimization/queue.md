# Queue — pg-write-optimization (contract v1.0)

| Batch | Phase | Owner | Status | Depends on | Scope / files |
|---|---|---|---|---|---|
| B1 | Phase 1 — baseline, observability, PG tuning | BE-impl | done — commit `804692a` | — (contract approved) | Contract §3: baseline evidence, `scripts/` tuning/sampler artifacts, docs tuning lines. **Incident:** duplicate postmaster ~30s during `docker restart` (Swarm); see checkpoints.md. |
| B2 | Phase 2 — Go ingestion refactor | BE-impl | impl complete (uncommitted) | B1 verified + committed | Contract §4: fills/wallet events/equity/trades batching, mark persist, SyncWallet cleanup, incremental audit/tests. Tests: `gofmt` clean, `go vet` clean, `go test -short -count=1 ./internal/trader/... ./internal/copytrade/...` green; integration compile green; DB unavailable in this env so integration/e2e not run. |
| B3 | Phase 3 — migrations: dedup hash index, proven index drops, fill-buffer weekly partitions | BE-impl | impl complete (uncommitted) | B2 verified + committed (`481842c`); PG stats ≥72h; proof gates | `phase3-contract.md` v1.0; migrations 000072-000074; code changes fills/partitions/retention; DB unavailable in this env (integration/e2e/migrations not run); 3C deferred pending evidence |
| B4 | Phase 4 — final measurement, docs, cleanup | BE-impl / orchestrator | pending | B3 verified + committed | Contract §6/§7. |

Notes:
- No FE worker (contract: no API/DTO/FE changes; mirror none).
- No QA dispatch unless human requests; BE worker reports impl checkpoint, orchestrator records in `checkpoints.md`.
- Worker does not commit/push; commit handled per human authorization after each phase.
- Working tree has unrelated uncommitted strategy-bot work — do not touch/stage it.
