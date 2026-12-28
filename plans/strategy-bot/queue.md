# Strategy Bot — Queue

Contract: `plans/strategy-bot/contract.md` v1.2 (D5 amend + P1 clarifications §4.8).

| batch | owner | status | depends_on | files |
|---|---|---|---|---|
| 1 (P1a — foundation) | BE | done (verified) | contract v1.1 | `tools/strategy-compiler/**`, `go.mod`/`go.sum` (wazero), `migrations/000065_strategy_bot.*`, `internal/strategybot/{abi,compile,wasm,broker}/**`, `internal/strategybot/testdata/**` |
| 2 (P1b — replay + API) | BE | done (verified) | batch 1, contract v1.2 | `internal/strategybot/replay/**`, `internal/strategybot/data/**`, `internal/strategybot/{model,repository,service,handler}.go`, `internal/app/app.go`, `internal/httpserver/routes.go`, swagger, integration/e2e |
| 8 (fix owner scoping — smoke) | BE | done (verified) | contract v1.4 §4.9 | handler/repo/service scope theo `user_id`; migration `000068_strategy_bot_owner_scope.*`; tests; smoke self-register JWT |
| 3 (QA P1–P4) | QA | partial — orchestrator re-verified per batch; env-blocked items listed | batches 1–7 | gates (type-check/lint/vet/build/unit), conformance FE↔BE, DB integration/e2e (BLOCKED: no PostgreSQL/Docker) |
| 4 (P2) | BE | done (verified) | P1 done | data groups + onTick + indicators + multi-TF (§5 contract) |
| 5 (P3) | BE | done (verified) | P2 done | live + durable state (§6 contract) |
| 6 (P4a — FE UI) | FE | done (verified) | ABI + P1–P3 API | services/types + screens (editor, backtest, sessions, coverage) + i18n + tests |
| 7 (P4b — FE conformance) | FE | done (verified) | batch 6 | browser wasm executor + SBOT-C-01..C-03 |

## Batch 1 scope (P1a) — chi tiết (DONE)

- `tools/strategy-compiler/`: `package.json` pin `assemblyscript@0.28.21` + `package-lock.json` +
  `compile.mjs` + `build-fixtures.mjs`. `node_modules` gitignored.
- `internal/strategybot/abi`: Candle 48B / Tape 40B / intent JSON / strings + `ABI.md` (exact ABI frozen).
- `internal/strategybot/compile`: `Compiler` + `NodeCompiler` (temp dir, 30s timeout, deterministic sha256, `compiler_version`, `schema_version`).
- `internal/strategybot/wasm`: wazero host (P1 imports/exports per `ABI.md`), 64 MiB cap, timeout watchdog, injectable clock, risk gate (`PreTradeEvaluator` → `risk.Engine.EvaluatePreTrade`), single write path `emit_intent → risk → SubmitIntent`.
- `internal/strategybot/broker`: `ExecutionAdapter` + `SimulationBroker` (`FeeModel` default 5 bps, `FallbackBpsModel`, next-bar-open, market only).
- `internal/strategybot/testdata`: `sma_cross.asc/.wasm`, `ohlcv_btcusdt_1h.json`, `sma_cross_expected.json` (8 intents), probe/oom/spin helpers.
- `migrations/000065_strategy_bot.{up,down}.sql`: schema §4.2 (8 tables).

## Batch 2 scope (P1b) — chi tiết

- `internal/strategybot/replay`: backtest engine — series provider (OHLCV), bar iterator (no lookahead),
  warmup window, injected clock (bar ts), `SimulationBroker` integration, ledger (cash/position/equity),
  trades, metrics (`total_return`, `win_rate`, `profit_factor`, `max_drawdown`, `sharpe`, `trade_count`).
  Determinism: run 2× → identical. SBOT-U-20..U-23, SBOT-D-01 (backtest-level).
- `internal/strategybot/data`: OHLCV store repo (upsert, range query, coverage) + klines collector
  (reuse existing exchange/HTTP patterns; at least one venue supported) — SBOT-I-03.
- `internal/strategybot` root: `model.go`, `repository.go`, `service.go`, `handler.go`; routes `/v1/bot`
  (§4.3) with JWT + tenant scoping; DTOs §4.4; validation & error envelope theo repo convention.
- Wiring: `internal/app/app.go`, `internal/httpserver/routes.go`, swagger endpoints list, `swag init`.
- Tests: handler tests, integration (`-tags=integration`) repo + migration 000065, e2e (`-tags=e2e`)
  create → compile → backtest → GET result. SBOT-I-01..I-05, SBOT-E-01..E-03.
- Batch 1 open questions resolved in contract §4.8 (enums, limit rejected, on_intent_result REJECT only, sync backtest).

## Batch 4 scope (P2) — chi tiết

- ABI §2.2 extensions (document exact signatures in `internal/strategybot/abi/ABI.md`, keep P1 surface):
  order-flow (`book_depth`, `book_bid`, `book_bid_qty`, `book_ask`, `book_ask_qty`, `book_imbalance`,
  `tape_count`, `get_tape`, `cvd`), derivatives (`funding_rate`, `open_interest`, `mark_price`),
  built-in indicators (`ind_sma`, `ind_ema`, `ind_rsi`, `ind_macd`, `ind_atr`, `ind_bollinger`),
  account/position reads (`position_qty`, `position_avg_price`, `position_unrealized_pnl`,
  `account_equity`, `account_balance`, `account_leverage`), `cancel_intent`, `close_position`.
- Runtime: `on_tick` + `on_order_update` exports; **onTick cannot trade** (`emit_intent` inside
  `on_tick` ignored + warn); P1 behavior unchanged.
- `internal/strategybot/indicators`: Go built-ins + parity tests (`SBOT-U-30..U-32`).
- `internal/strategybot/data`: order-flow recorder (`ob_snapshots`, `trade_tape`; top-N, 5–10s
  interval, retention) reading `internal/orderbook` / market trades; derivatives accessor
  (`funding_rates`); migration `000066_*` for `ob_snapshots`, `trade_tape`.
- `internal/strategybot/replay`: intra-bar tick replay (`on_tick`), multi-TF provider (no lookahead
  `secondary.ts ≤ bar.ts`), `ImpactModel` fill (walk book) + fallback to `FallbackBpsModel` when
  no book data; backtest path uses tick + multi-TF when data exists.
- Coverage endpoint extension: order-flow + derivatives availability.
- Reference fixtures: `rsi_meanrev.asc`, `breakout.asc` (custom indicator from raw series) + expected
  intent sequences; update `npm run build:fixtures`.
- Tests: SBOT-U-30..U-42.

## Batch 5 scope (P3) — chi tiết

- `ExchangeBroker` mapping symbol-level intent → `internal/execution` `ExecutionIntent` legs via
  session binding (`venue_id`, `instrument_id`, `venue_account_id`); live fills → `on_order_update`.
- `strategy_sessions` (PAPER / LIVE_MANUAL / LIVE_AUTO), checkpoint/events/outbox tables
  (migration `000067_*`), checkpoint serialize/restore + event replay, reconciliation before resume,
  transactional outbox + idempotency key + client order ID, state schema versioning.
- Endpoints: POST `/v1/bot/strategies/:id/start`, POST `/v1/bot/strategies/:id/stop`,
  GET `/v1/bot/sessions/:id`. Tests: SBOT-U-50..U-58, SBOT-I-07, SBOT-E-04.

## Batch 6 scope (P4a) — FE UI + API wiring

- Types + service `src/services/strategyBot.ts` (or repo convention) cho toàn bộ `/v1/bot/*` đã
  implement ở BE (xem contract §4.3, §4.4, §6 + `go_be_arbitrage/docs/swagger.json` cho DTO chính xác):
  strategies CRUD, compile, backtest, backtests/:id, data/coverage, sessions start/stop/get.
- Screens: strategy list; strategy detail/editor (Monaco) + compile/publish; backtest form
  (venue/instrument/timeframe/range/fee/slippage) + results (equity chart, trades table, metrics);
  session monitor (status/position/PnL/logs); data coverage view.
- States: loading/empty/error/partial/stale. i18n keys cả `en.json` + `vi.json`. Không hardcode text.
- Fixtures `tests/fixtures/strategy-bot/**`, vitest unit tests, e2e spec cho interactive components.
- `docs/test-cases.md` update (FE repo).

## Batch 7 scope (P4b) — FE conformance

- Browser wasm executor/compiler (`assemblyscript` browser bundle hoặc prebuilt wasm fixtures) chạy
  reference strategies (`sma_cross`, `rsi_meanrev`, `breakout`) và so intent sequence với BE
  (SBOT-C-01..C-03). Lưu fixture kết quả BE vào `tests/fixtures/strategy-bot/`.

## Batch 8 scope (fix owner scoping) — chi tiết

- Bug từ smoke `GET /api/v1/bot/strategies` với JWT user tự đăng ký: `tenant_id=""` → `getTenantID` fail → 403 `AUTH-005`.
- Theo contract §4.9 (v1.4): scope `/v1/bot/*` theo JWT `user_id` (owner = `strategy_bots.created_by`), giống copytrade.
- Migration `000068_strategy_bot_owner_scope.{up,down}.sql`: `DROP NOT NULL` cho `tenant_id` ở `strategy_bots`, `backtest_runs`, `strategy_sessions`; index owner `(created_by, created_at DESC)`.
- Repository/service/handler: filter theo `created_by`; runs/sessions/checkpoints/events/outbox scope qua join `strategy_bots`; bỏ yêu cầu `tenant_id` ở handler; giữ `tenant_id` best-effort nếu claim có.
- Tests: cập nhật handler/service/integration/e2e; thêm case JWT không tenant → 200 `[]`; owner A không thấy/sửa của owner B.

## Status notes

- 2026-12-24: Bỏ data coverage (API + UI, contract v1.6): xóa `GET /v1/bot/data/coverage` + DTO `CoverageItem` + FE `/strategy-bot/coverage`; giữ tầng data `internal/strategybot/data` (`Coverage`). Swagger regen, README cập nhật, unit/handler/e2e liên quan đã gỡ; `go vet ./...` + `go test -short ./internal/strategybot/... ./internal/httpserver/...` PASS; FE `pnpm type-check` + vitest/e2e strategy-bot PASS.

- Contract v1.1: D5 amend (no independent `asc.wasm`; Node `asc` subprocess; wazero = runtime).
- Contract v1.2: §4.8 clarifications from Batch 1 open questions. Mirror SHA-256 synced.
- Batch 1 verified by orchestrator: `go test -short -count=1 ./internal/strategybot/...` PASS (abi, broker, compile, wasm); `gofmt` clean; `git check-ignore node_modules` OK.
- Batch 2 verified by orchestrator: `go test -short -count=1 ./internal/strategybot/... ./internal/httpserver/... ./internal/domain/...` PASS; `go build ./...`, `go vet ./...`, `gofmt` clean. Endpoints `/v1/bot/*` wired (JWT); swagger regenerated (large reformat diff from installed swag version — pre-existing env). Integration/e2e not executed (no PostgreSQL/Docker).
- Batch 4 (P2) verified: `go test -short` PASS (incl. `indicators`); fixtures rebuilt (rsi 11, breakout 12 intents).
- Batch 5 (P3) verified: `go test -short` PASS (incl. `state`); endpoints start/stop/sessions wired.
- P3 known risks to address at deploy: LIVE fails closed (needs Reconciler/exchange adapter), `executions.strategy_instance_id` mapping, DB migrations 000065-000067 not applied locally.
- Batch 6 (P4a, FE) verified by orchestrator: `pnpm type-check` PASS; targeted vitest 7 files/53 tests PASS (worker full run: 872 tests + e2e 7/7 with mocked `/api/v1/bot/**`). Screens `/strategy-bot`, `/strategy-bot/[id]`, `/strategy-bot/[id]/backtests/[runId]`, `/strategy-bot/sessions/[sessionId]`, `/strategy-bot/coverage`; `monaco-editor@0.52.2` added; i18n en+vi; `docs/test-cases.md` updated. Open: asc-in-browser compile + SBOT-C conformance = Batch 7; session events/logs not in DTO (not invented); venue/instrument raw UUID inputs (no list endpoint under /v1/bot).
- Batch 7 (P4b, FE) verified by orchestrator: `pnpm type-check` PASS; conformance + proxy vitest 2 files/20 tests PASS (worker full: 107 files/878 tests; Playwright e2e 10/10 incl. 3 real-Chromium wasm conformance). SBOT-C-01 8 intents, C-02 11 intents, C-03 12 intents — identical to BE expected JSONs in Node + Chromium. CSP `script-src` + `'wasm-unsafe-eval'` (prod wasm). In-browser `asc` compile/Check button NOT implemented (documented open item).
- Contract mirror SHA-256 verified equal in both repos (`0E258C5D…`).
- Batch 8 (owner scoping, contract v1.4 §4.9) verified: self-registered user (no tenant) → `GET /api/v1/bot/strategies` 200 `[]`, `POST` 201, list OK; migration 000068 applied (test DB v68); Docker `go test -race -tags=integration ./internal/strategybot/...` PASS. BE restarted supervised on :8080 (`bin/arbitrage-be.exe`).
- Docker verification (orchestrator, 2026-12-20): full `go test -race -short ./...` PASS (with test DB via `host.docker.internal:5433`); migrations 000065–000067 applied v64→v67, down/up roundtrip PASS after fixing circular-FK drop order in `migrations/000065_strategy_bot.down.sql`; `go test -tags=integration -race ./internal/strategybot/...` PASS (5 IT, Node compile in-container); `go test -tags=e2e -race -run TestE2E_StrategyBot .` PASS (4/4). Details in `checkpoints.md` §Verification.
- Env limits (pre-existing): `-race` needs CGO/gcc (CGO_ENABLED=0 on this Windows box); `golangci-lint` binary rejects repo `.golangci.yml` (v1 vs v2 config); no PostgreSQL/Docker running for integration/e2e.
- Branch BE: `feat/strategy-bot-be`. Workers không commit/push.
