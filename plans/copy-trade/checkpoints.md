## BE impl checkpoint

**Feature:** Copy trade (paper) — BE
**Contract:** `plans/copy-trade/contract.md` v1.0.1 (endpoints §7, DTOs §8, model §3, flows §4, math §5)
**Date:** 2026-12-09
**Branch:** none (working tree only; no commits/branches per M1)
**Commit SHA:** pending (human commits later)

### Files changed

Tracked:

| File | Change |
|---|---|
| `internal/app/app.go` | Construct/wire `copytrade` service; `OnFillIntent` hook; telegram `Callback`; signal-expiry loop; feature flag `CopyTradeEnabled` |
| `internal/config/config.go` | `CopyTradeEnabled` flag + config plumbing |
| `internal/httpserver/routes.go` | Mount `copytrade.Handler` under `/v1` (JWT) |
| `internal/httpserver/swagger_sync_test.go` | Swagger sync for new routes |
| `internal/notify/dispatcher.go` | `SetFillHandler` hook invoked on `position_opened`/`position_closed` intents (contract §4.1) |
| `internal/telegram/bot.go` | Inline "Copy" button callback routing |
| `internal/telegram/sender.go` | Manual copy message send |
| `docs/TESTPLAN.md` | Copy-trade unit/handler/integration/e2e cases |
| `docs/docs.go`, `docs/swagger.json`, `docs/swagger.yaml` | `swag init` regenerated |

New (untracked):

- `internal/copytrade/{model.go, engine.go, repository.go, service.go, handler.go}` + tests (`engine_test.go`, `handler_test.go`, `repository_integration_test.go`, `service_test.go`)
- `migrations/000058_copy_trade.up.sql`, `migrations/000058_copy_trade.down.sql`
- `plans/copy-trade/` (contract, queue, sessions, checkpoints)

> Note: contract labels the migration `000057_copy_trade`, but `000057_sync_batch_indexes` already exists, so it lands as `000058_copy_trade` (documented in the migration header and corrected in contract v1.0.1).

### Endpoints implemented (contract §7)

- `GET/POST /v1/copy/accounts`
- `GET/PATCH /v1/copy/accounts/:id`, `POST /v1/copy/accounts/:id/reset`
- `GET /v1/copy/accounts/:id/positions`, `GET /v1/copy/accounts/:id/fills`
- `GET/POST /v1/copy/configs`, `PATCH/DELETE /v1/copy/configs/:id`
- `GET /v1/copy/configs/:id/signals`
- `GET /v1/copy/signals`, `POST /v1/copy/signals/:id/execute`
- `POST /v1/copy/telegram/callback` (HMAC-signed, no JWT)

Core logic (contract §4–§6): `MapAction`, `TargetNotional` (FIXED/PCT_EQUITY/RATIO), `Qty`, `Margin`, `UnrealizedPnL`, `LiquidationPrice`, `Fee`, `RealizedPnL`, `Equity`, `UsedMargin`, `FreeMargin`, `DecideHedge` (opposite-direction skip when hedge off); signal dedup `UNIQUE(config_id, source_tid, coin)`; transactional row-lock on account mutations; HMAC sign/verify + callback; pending-signal expiry.

### Tests run

| Command | Result |
|---|---|
| `go build ./...` | ✅ pass |
| `go vet ./...` | ✅ pass |
| `go test -short -count=1 ./internal/copytrade/...` | ✅ pass (0.298s) |
| `go test -short -race -count=1 ./internal/copytrade/...` | ⏸ blocked — `-race requires cgo`; no gcc in this env (needs C toolchain / CI) |
| `go test -tags=integration -count=1 -p 1 ./internal/copytrade/...` | ✅ pass (Postgres :5433, migrations applied) |
| `go test -tags=e2e -count=1 -p 1 ./...` | ✅ pass (all packages) |
| `go test -short -count=1 ./internal/auth/...` | ✅ pass (DB available) |
| `golangci-lint run --no-config ./internal/copytrade/...` | ✅ 0 issues — repo `.golangci.yml` is v1 schema vs installed v2.15, so ran with default linters; fixed 2 errcheck `tx.Rollback` findings |

### `git diff --stat` (tracked)

```
 docs/TESTPLAN.md                         |   59 +
 docs/docs.go                             | 4306 +++++++++++++++-----------
 docs/swagger.json                        | 4321 +++++++++++++++-----------
 docs/swagger.yaml                        |  758 +++-
 internal/app/app.go                      |  116 +-
 internal/config/config.go                |    6 +
 internal/httpserver/routes.go            |    7 +-
 internal/httpserver/swagger_sync_test.go |   15 +
 internal/notify/dispatcher.go            |   13 +
 internal/telegram/bot.go                 |   79 +-
 internal/telegram/sender.go              |   18 +
```
(+ new `internal/copytrade/`, `migrations/000058_copy_trade.*`, `plans/copy-trade/`.)

### Known risks

- `-race` invariant checks still pending: no gcc in this Windows env; run with `CGO_ENABLED=1` in CI.
- Repo `.golangci.yml` (v1 schema) vs installed golangci-lint v2.15: `--no-config` (default linters) = 0 issues on `internal/copytrade`. The v1.62 binary can't target Go 1.27; a strict temp v2 config (check-blank/check-type-assertions) surfaces ~138 findings across pre-existing packages (notify/telegram/app/config/httpserver) — i.e. the repo is not a clean baseline under the full ruleset. A config v1→v2 migration + baseline is a separate pre-existing infra task.
- Integration + Go e2e verified against Postgres :5433; concurrency/double-copy dedup covered by the integration suite.

### Open questions

- Confirm feature-flag default (off) is acceptable for staging bring-up.
- Confirm mark-price source used by `WithMarkProvider` is the intended one for unrealized/liq.
