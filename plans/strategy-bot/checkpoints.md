# Strategy Bot — Checkpoints

## Impl checkpoint — go_be_arbitrage (Batch 1 / P1a foundation)

- Feature: `strategy-bot` (Batch 1 — P1a foundation only)
- Contract version: v1.1 (later v1.2 clarifications §4.8)
- Branch: `feat/strategy-bot-be`
- Commit SHA: pending (human commits)
- Files changed: `go.mod`/`go.sum` (+wazero v1.12.0), `.gitignore` (+node_modules, un-ignore strategybot testdata); new: `tools/strategy-compiler/*`, `internal/strategybot/{abi,compile,wasm,broker}/**`, `internal/strategybot/testdata/**`, `migrations/000065_strategy_bot.{up,down}.sql`
- Endpoints implemented: none (Batch 2)
- Tests run:
  - `go test -short -count=1 ./internal/strategybot/...` → PASS (abi, broker, compile, wasm)
  - `go vet ./...` → PASS; `go build ./...` → PASS; `gofmt -l internal/strategybot` → clean
  - `npm run build:fixtures` (tools/strategy-compiler) → PASS (compiler 0.28.21; 4 wasm fixtures; 8 expected SMA-cross intents)
  - `-race` → BLOCKED (CGO_ENABLED=0, no gcc on Windows box) — env, pre-existing
  - `golangci-lint` → not runnable (repo `.golangci.yml` v1 vs installed v2) — env, pre-existing
  - Migration up/down not applied (no PostgreSQL/Docker running)
- Evidence: `internal/strategybot/abi/ABI.md`; `tools/strategy-compiler/compile.mjs`; `internal/strategybot/wasm/{session,host,options}.go`; `internal/strategybot/broker/{broker,simulation}.go`; `internal/strategybot/testdata/*`
- TESTPLAN coverage: SBOT-U-01..U-14, U-16..U-19, SBOT-D-01 (runtime-level), D-02/D-03. Deferred to Batch 2: SBOT-U-20..U-23, backtest-level D-01, SBOT-I-*, SBOT-E-*.
- Known risks: production Docker needs Node or compile sidecar; wazero has no stable fuel API → per-call timeout watchdog; AS runtime `env.abort` implemented as trap hook (documented, no broker access); SimulationBroker rejects limit intents; migration SQL not executed yet.
- Open questions → resolved in contract v1.2 §4.8.
- Session: `ses_d6dae3aa9ffePLErW230gJHNlQ`

## Impl checkpoint — go_be_arbitrage (Batch 2 / P1b replay + API)

- Feature: `strategy-bot` (Batch 2 — P1b: replay engine, OHLCV data/collector, strategy/backtest API wiring)
- Contract version: v1.2 (§4.3, §4.4, §4.8)
- Branch: `feat/strategy-bot-be`
- Commit SHA: pending (human commits)
- Files changed: `internal/app/app.go`, `internal/httpserver/routes.go`, `internal/httpserver/swagger_sync_test.go`, `internal/domain/errors.go` (BOT-001..007), `docs/docs.go` + `docs/swagger.{json,yaml}` (regenerated), `migrations/000065_strategy_bot.up.sql` (§4.8 CHECK enums), `internal/strategybot/wasm/host.go` (additive log lines); new: `internal/strategybot/{model,repository,service,handler}.go` + tests + `integration_test.go`, `internal/strategybot/replay/{replay.go,replay_test.go}`, `internal/strategybot/data/{timeframe.go,ohlcv.go,klines.go,klines_test.go,ohlcv_integration_test.go}`, `e2e_strategy_bot_test.go`
- Endpoints implemented (JWT, tenant-scoped, `/v1/bot`): POST/GET/PUT/DELETE strategies, GET strategy detail, POST compile (BOT-002 422 / BOT-003 503), POST backtest (sync, ≤ 20,000 bars, 201), GET backtests/:id, GET data/coverage
- Tests run (orchestrator re-verified):
  - `go test -short -count=1 ./internal/strategybot/... ./internal/httpserver/... ./internal/domain/...` → PASS
  - `go build ./...`, `go vet ./...`, `gofmt -l internal/strategybot` → clean
  - `swag init -g cmd/server/main.go -o docs` → PASS (large reformat diff from installed swag version)
  - `-race` → ENV BLOCKED (CGO off); integration/e2e → BLOCKED (no PostgreSQL/Docker); golangci-lint → ENV (config v1/v2 mismatch)
- Evidence: `internal/strategybot/replay/replay.go` (SBOT-U-20..U-23, D-01), `internal/strategybot/data/klines.go` (SBOT-I-03), `internal/strategybot/{service,handler}.go` + tests, `e2e_strategy_bot_test.go` (SBOT-E-01..03), TESTPLAN cases SBOT-U-20..U-23/I-01..I-05/E-01..E-03
- Known risks: integration/e2e not executed against live DB; compile needs Node + assemblyscript@0.28.21 in prod (BOT-003 if missing); artifact sha256 global UNIQUE → content-addressed reuse; backtest synchronous ≤ 20k bars; backtest_runs timestamps use wall-clock (not part of deterministic Result); swagger reformat diff; `-race`/lint env-blocked.
- Open questions: none blocking (FE list shape = plain array + `meta`; artifact reuse semantics — to confirm at P4).
- Session: `ses_d6dae3aa9ffePLErW230gJHNlQ`

## Impl checkpoint — go_be_arbitrage (Batch 4 / P2 data + onTick + indicators + multi-TF)

- Feature: `strategy-bot` (Batch 4 — P2)
- Contract version: v1.2 → v1.3 clarifications §5.4
- Branch: `feat/strategy-bot-be`
- Commit SHA: pending (human commits)
- Files changed: new `internal/strategybot/indicators/**`, `internal/strategybot/wasm/p2*.go`, `internal/strategybot/data/{orderflow*,providers.go}`, `internal/strategybot/replay/replay_p2_test.go`, `migrations/000066_strategy_bot_p2.{up,down}.sql`, `internal/strategybot/abi/events.go`, P2 testdata fixtures; modified `abi/{abi.go,ABI.md}`, `wasm/{options,session,host}.go`, `broker/{broker,simulation}.go`, `replay/replay.go`, `data/ohlcv.go`, `internal/strategybot/{model,repository,service,service_p2,handler}.go`, `tools/strategy-compiler/build-fixtures.mjs`, regenerated docs/swagger.
- Endpoints: no new routes; `GET /v1/bot/data/coverage` extended; backtest uses P2 ticks/book ImpactModel/multi-TF/derivatives when data exists.
- Tests run (orchestrator re-verified): `go test -short -count=1 ./internal/strategybot/... ./internal/httpserver/...` PASS (incl. indicators); `go build ./...`, `go vet ./...`, `gofmt` clean; `npm run build:fixtures` PASS (rsi_meanrev 11 intents, breakout 12 intents). `-race`/integration/e2e/lint env-blocked as before.
- TESTPLAN coverage: SBOT-U-30..U-42 (parity, raw layout, onTick ignored, tick order, recorder top-N/interval/aggressor/retention, ImpactModel walk/property/fallback, multi-TF no lookahead, reference strategies expected intents).
- Known risks: background recorder daemon wiring deferred to P3 (§5.4); coverage lists OHLCV rows only; backtest preload caps (tape 100k, snapshots 50k, extra TFs ≤ 20k); ImpactModel falls back when depth insufficient; indicators warmup sentinel 0; breakout symmetric; 000066 not applied live.
- Session: `ses_d6dae3aa9ffePLErW230gJHNlQ`

## Impl checkpoint — go_be_arbitrage (Batch 5 / P3 live + durable state)

- Feature: `strategy-bot` (Batch 5 — P3)
- Contract version: v1.3 (§6 + §5.4)
- Branch: `feat/strategy-bot-be`
- Commit SHA: pending (human commits)
- Files changed: new `internal/strategybot/state/{models,store,memory,checkpoint,outbox,reconcile,state_test}.go`, `internal/strategybot/broker/{exchange,exchange_test}.go`, `internal/strategybot/{service_sessions,session_runtime,repository_sessions,service_sessions_test}.go`, `internal/strategybot/data/{recorder_service,recorder_service_test}.go`, `migrations/000067_strategy_bot_p3.{up,down}.sql`, `testdata/ack_probe.{asc,wasm}`; modified `internal/strategybot/{service,model,handler,handler_test,integration_test}.go`, `data/orderflow.go`, `internal/execution/{model,engine}.go` (additive optional ClientOrderID), `internal/domain/errors.go` (BOT-008..010), `internal/app/app.go` (execution gateway + recorder daemon), `internal/httpserver/swagger_sync_test.go`, `e2e_strategy_bot_test.go`, `tools/strategy-compiler/build-fixtures.mjs`, regenerated docs/swagger.
- Endpoints (JWT, tenant-scoped): `POST /v1/bot/strategies/:id/start` (201 SessionDetail; live fails closed BOT-008/BOT-010 without reconciler), `POST /v1/bot/strategies/:id/stop` (200), `GET /v1/bot/sessions/:id` (200).
- Tests run (orchestrator re-verified): `go test -short -count=1 ./internal/strategybot/... ./internal/httpserver/... ./internal/domain/... ./internal/execution/` PASS (incl. new `state`); `go build ./...`, `go vet ./...`, `gofmt` clean; `npm run build:fixtures` PASS. `-race`/integration/e2e/lint env-blocked as before.
- TESTPLAN coverage: SBOT-U-50..U-58, SBOT-I-07, SBOT-E-04 (+ §5.4 RecorderService daemon).
- Known risks: integration/e2e + 000067 not executed live; LIVE fails closed until a production Reconciler/exchange adapter is wired; `executions.strategy_instance_id` FK needs bot→strategy_instances mapping for real execution writes; paper pending orders are in-memory (not re-queued after crash); live fills between commits persisted on next commit/stop; GetSession/Resume loads full event history (cursoring to tighten); recorder daemon has no default subscriptions (`AddSubscription` hook).
- Open questions: bot→strategy_instances mapping; production reconciler/exchange adapter config; stop-on-no-active-session 404 vs 409.
- Session: `ses_d6dae3aa9ffePLErW230gJHNlQ`

## Impl checkpoint — FE_arbitrage (Batch 6 / P4a FE UI + API wiring)

- Feature: `strategy-bot` (Batch 6 — P4a)
- Contract version: v1.3
- Branch: `feat/strategy-bot-fe`
- Commit SHA: pending (human commits)
- Files changed: `package.json` (+monaco-editor 0.52.2), `pnpm-lock.yaml`, `sidebar-nav.tsx`, `src/messages/{en,vi}.json`, `docs/test-cases.md`; new `src/types/strategy-bot.ts`, `src/services/strategyBot.ts`, `src/lib/strategy-bot.ts`, `src/hooks/use-strategy-bot.ts`, `src/components/shared/strategy-bot/**`, `src/app/[locale]/(protected)/strategy-bot/**` (list, [id] editor, [id]/backtests/[runId], sessions/[sessionId], coverage), `tests/fixtures/strategy-bot/sample.ts`, unit tests (7 files), `tests/e2e/strategy-bot.spec.ts`
- Screens wired to `/v1/bot/*` (all P1–P3 endpoints; DTOs mirrored from BE model.go/swagger.json): list+create, editor (Monaco) + compile/publish + backtest form, backtest results (metrics, equity SVG, trades), session monitor (polling, start/stop), coverage.
- Tests run: `pnpm type-check` PASS (orchestrator re-ran); targeted vitest PASS (orchestrator: 7 files/53 tests; worker full: 106 files/872 tests); Playwright e2e 7/7 with mocked `/api/v1/bot/**` on PW_PORT=3000. `pnpm lint` 0 errors (pre-existing warnings).
- Known risks: Monaco worker/CSP only dev-verified (prod build not exercised); default Playwright port 3001 blocked by existing dev server on 3000; venue/instrument inputs are raw UUIDs (no list endpoint under /v1/bot); queries retry:false; e2e mocks BE (not live integration).
- Open questions: Batch 7 conformance (SBOT-C-01..03) queued; session events/logs not in SessionDetail → not rendered; FE route naming `/strategy-bot/*` chosen (not in contract).
- Session: `ses_d6d65d8c0ffes415Qq6Pky6gm2`

## Impl checkpoint — FE_arbitrage (Batch 7 / P4b conformance)

- Feature: `strategy-bot` (Batch 7 — FE conformance SBOT-C-01..C-03)
- Contract version: v1.3 (§7.2 + §2 ABI)
- Branch: `feat/strategy-bot-fe`
- Commit SHA: pending (human commits)
- Files changed: `docs/test-cases.md` (+61), `src/proxy.ts` (+`'wasm-unsafe-eval'` in CSP script-src), `tests/unit/proxy.test.ts` (+9); new `src/lib/strategy-bot-wasm-host.ts`, `tests/unit/conformance/strategy-bot.conformance.test.ts`, `tests/e2e/strategy-bot-conformance.spec.ts`, `tests/fixtures/strategy-bot/README.md`, `tests/fixtures/strategy-bot/conformance/**` (10 BE fixtures copied read-only; SHA-256 documented)
- Tests run: `pnpm type-check` PASS (orchestrator); conformance + proxy vitest 2 files/20 tests PASS (orchestrator); worker full: 107 files/878 tests, Playwright 10/10 (3 real-Chromium wasm conformance + 7 UI). `pnpm lint` 0 errors.
- Evidence: SBOT-C-01 sma_cross 8 intents, SBOT-C-02 rsi_meanrev 11 intents, SBOT-C-03 breakout 12 intents — identical to BE expected JSON (Node + Chromium); determinism (2 runs identical); warmup drops all intents; export/import surface check.
- Known risks: `browser-host.js` classic-script mirror of TS host (must update both on ABI change); `wasm-unsafe-eval` added to prod CSP; host accepts schema-valid intents (no risk-reject simulation; conformance scope = intent parity); FE fixtures pinned to BE commit `7de2150`; `pnpm build` not run (dev server on :3000); e2e needs `PW_PORT=3000`.
- Open questions: in-browser `asc` compile / "Check" button (§7.1) NOT implemented — documented open item.
- Session: `ses_d6d65d8c0ffes415Qq6Pky6gm2`

## Verification — Docker `-race` + PostgreSQL (2026-12-20, orchestrator)

Env: Docker Desktop on Windows; image `golang:1.27.1` (race) and `gonode:1.27.1-22.24.0` (Go 1.27.1 + Node 22.24.0, for compile paths); test DB `arbitrage-postgres-test` (postgres:16-alpine, host port 5433), reached from containers via `ARBITRAGE_DB_HOST=host.docker.internal ARBITRAGE_DB_PORT=5433` (user/pass/db `test/test/arbitrage_test`).

- `go test -race -short -count=1 ./internal/strategybot/... ./internal/httpserver/... ./internal/domain/... ./internal/execution/` → **PASS** (all 13 packages ok).
- `go test -race -short -count=1 ./...` (full repo, DB reachable) → **PASS**, exit 0, no FAIL (previously `internal/auth` failed without DB; passes with DB).
- Migrations `000065–000067` applied to test DB: v64 → v67 (not dirty); all 14 tables present (`strategy_bots`, `strategy_artifacts`, `backtest_runs`, `backtest_trades`, `backtest_equity`, `venue_fee_schedule`, `instrument_liquidity`, `ohlcv`, `ob_snapshots`, `trade_tape`, `strategy_sessions`, `strategy_checkpoints`, `strategy_events`, `strategy_intent_outbox`).
- **Bug found + fixed**: `migrations/000065_strategy_bot.down.sql` failed on rollback (`cannot drop table strategy_bots because other objects depend on it`) due to circular FK (`strategy_bots.artifact_id` ↔ `strategy_artifacts.strategy_id`). Fix: `ALTER TABLE IF EXISTS strategy_bots DROP CONSTRAINT IF EXISTS strategy_bots_artifact_id_fkey;` first, then drop `strategy_artifacts` before `strategy_bots`. DB recovered with `migrate force 64`; verified `migrate down 3` → v64 clean (0 new tables) → `migrate up` → v67.
- `go test -tags=integration -race -count=1 ./internal/strategybot/...` (gonode image + DB) → **PASS** (root 14.2s; `TestIntegrationStrategyBot_CompileBacktestFlow`, `_RiskFailNoFill`, `_ArtifactTamperRejected`, `_RepositoryTenantScopeAndDefaults`, `_SessionStoreAndOutbox` all executed + PASS — Node compile ran in-container).
- `go test -tags=e2e -race -count=1 -run TestE2E_StrategyBot .` (gonode image + DB) → **PASS** (4/4: CreateCompileBacktestGet, NoJWT, BacktestNoData, StartStopSession).
- Remaining env-only: `golangci-lint` (repo `.golangci.yml` v1 vs installed v2 syntax), `pnpm build` (dev server lock on :3000) — not related to `-race`.

## Acceptance report — strategy-bot (P1–P4)

- Contract version: v1.3 (mirror SHA-256 equal both repos `0E258C5D…`)
- BE commit: pending — branch `feat/strategy-bot-be` (worktree uncommitted; base `7de2150`) — batches 1, 2, 4, 5
- FE commit: pending — branch `feat/strategy-bot-fe` (worktree uncommitted; base `6d2fcdb`) — batches 6, 7
- QA result: orchestrator re-verified per batch — BE `go test -short -count=1 ./internal/strategybot/... ./internal/httpserver/... ./internal/domain/... ./internal/execution/` PASS; `go build ./...`, `go vet ./...`, `gofmt` clean; FE `pnpm type-check` PASS, targeted vitest PASS (full worker runs: BE unit across packages, FE 878 tests + e2e 10/10); conformance SBOT-C-01..03 PASS (Node + Chromium). **Docker verification (2026-12-20):** full `go test -race -short ./...` PASS; migrations 000065–000067 applied v64→v67 and down/up roundtrip PASS (fixed down-migration FK bug in 000065); `go test -tags=integration -race ./internal/strategybot/...` PASS; `go test -tags=e2e -race -run TestE2E_StrategyBot .` PASS. Still env-only: `golangci-lint` config v1/v2 mismatch, `pnpm build` (dev server lock).
- Risk review: money/concurrency/migrations/auth touched — see Known risks in batches 2/4/5/6/7 (LIVE fails closed without Reconciler/exchange adapter; execution FK mapping; CSP change; pending paper orders in memory).
- Open issues: (1) deploy Node runtime or compile sidecar for `asc`; (2) ~~DB migrations 000065–000067 apply + integration/e2e run~~ DONE via Docker (test DB at v67); (3) browser `asc` compile/Check button; (4) bot→strategy_instances mapping + production reconciler/exchange adapter; (5) session events/logs endpoint; (6) swagger reformat diff from installed swag version.
- Recommendation: human review + commit/push per repo; run integration/e2e in env with PostgreSQL + CGO before production.
- Feature dir: `plans/strategy-bot/` (contract, queue, sessions, checkpoints)

## Impl checkpoint — go_be_arbitrage (Batch 8 — owner scoping fix, contract v1.4 §4.9)

- Trigger: smoke `GET http://localhost:3000/api/v1/bot/strategies?page=1&page_size=20` with self-registered JWT → 403 `AUTH-005` (JWT `tenant_id=""` because `users.tenant_id` NULL).
- Files: new `migrations/000068_strategy_bot_owner_scope.{up,down}.sql`, `internal/strategybot/service_owner_test.go`; modified `internal/strategybot/{repository,repository_sessions,service,service_sessions,session_runtime,handler}.go`, `state/{models,store,memory,outbox}.go`, tests (`handler_test`, `service_test`, `service_sessions_test`, `integration_test`, `e2e_strategy_bot_test`).
- Scope: `/v1/bot/*` now keyed on JWT `user_id` (`strategy_bots.created_by`); `tenant_id` nullable + stored best-effort only; runs/sessions/checkpoints/events/outbox joined via `strategy_bots.created_by`; handler needs only `user_id`; migration `000068` drops NOT NULL on tenant_id (3 tables) + owner index.
- Tests (worker): migrate up 67→68 → down 1 → 67 → up → 68 (clean); `go test -short ./internal/strategybot/... ./internal/httpserver/... ./internal/domain/...` PASS; `-tags=integration ./internal/strategybot/...` PASS; `-tags=e2e -run TestE2E_StrategyBot .` PASS 5/5 (new `SelfRegisteredNoTenantFlow`); vet/build/gofmt clean.
- Orchestrator verification: `go test -short` PASS; Docker `go test -race -tags=integration ./internal/strategybot/...` (gonode image + DB) PASS; supervised BE rebuilt/restarted on :8080; smoke via FE proxy: register → `GET /api/v1/bot/strategies` **200 `[]`**, `POST` **201**, list shows row (smoke row deleted afterwards); test DB at v68 (not dirty).
- Known risks: `000068.down.sql` drops owner-only rows (`tenant_id IS NULL`) by design; `StrategyDetail.tenant_id` stays zero UUID for owner-only users (DTO unchanged); content-addressed artifact metadata keeps original `strategy_id`; coverage remains platform-wide.
- Session: `ses_d6dae3aa9ffePLErW230gJHNlQ`
