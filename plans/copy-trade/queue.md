# Copy Trade — Queue

Contract: `plans/copy-trade/contract.md` v1.0.1 (migration number corrected; no API change).

| batch | owner | status | depends_on | files |
|---|---|---|---|---|
| 1 | BE | done (verified) | contract v1.0.1 | `migrations/000058_copy_trade.*`, `internal/copytrade/**`, notify hook, cmd/httpserver wiring, `docs/TESTPLAN.md`, swagger |
| 1 | FE | done (verified) | contract v1.0.1 | `tests/fixtures/copy-trade/**`, `src/services/copyTrade.ts`, `src/features` + `copy-trade` pages, wallet-detail control, i18n, e2e, `docs/test-cases.md` |
| 2 | QA | queued | BE done + FE done | conformance (mock vs real BE) + gates + e2e |

## Status notes

- **BE**: build ✅, vet ✅, unit ✅, `internal/auth` ✅ (DB up), integration ✅, Go e2e ✅ (full `-tags=e2e ./...`). Lint ✅ via `--no-config` (fixed 2 errcheck `tx.Rollback`). Env: Postgres :5433 (docker) + migrations applied. Still pending: `-race` (no gcc/CGO) → CI. Repo `.golangci.yml` v1 vs golangci-lint v2.15 → CI needs config migration (pre-existing). See `plans/copy-trade/checkpoints.md`.
- **FE**: type-check ✅, lint 0 errors ✅, full `pnpm test` 746 ✅, copy-trade e2e 3/3 ✅, trader-detail e2e 7/7 ✅.
- **Next**: optional QA conformance (copy-trade has no dedicated conformance spec yet); otherwise human review + commit.
- v1.0.1 is a doc-only correction (migration `000057`→`000058`); no worker rerun required.
