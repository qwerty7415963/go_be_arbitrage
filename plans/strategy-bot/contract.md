# Strategy Bot (TS → WASM) — Contract v1

> **Status:** Draft — chờ human approve.
> **Date:** 2026-12-20
> **Canonical:** `go_be_arbitrage/plans/strategy-bot/contract.md`
> **Mirror:** `FE_arbitrage/plans/strategy-bot/contract.md` (byte-identical, verify SHA-256)
> **Change control:** human approval + version bump + mirror sync. Workers read-only.
>
> Đây là feature **mới (additive)**, KHÔNG đụng `internal/strategy` (config-driven) hiện có.
> Backend sở hữu ABI + runtime; Frontend (P4) theo contract + ABI frozen.

---

## 1. Goal & principles

Cho user viết strategy bằng cú pháp TypeScript-subset (AssemblyScript), compiler biên thành
WebAssembly, chạy trên **một runtime duy nhất** (wazero nhúng trong Go BE). Backtest và live
dùng chung strategy code, indicators, data interface và state management. Hai môi trường khác
nhau chỉ khác **ExecutionAdapter** (SimulationBroker vs ExchangeBroker). Risk Engine nằm ngoài
script.

### 1.1 Bất biến (invariants — vi phạm là lỗi chặn)

- **I-1 (risk gate):** strategy chỉ có đúng một đường ghi lệnh = `emit_intent`. Không có bất kỳ
  host function nào chạm trực tiếp broker; mọi intent đi qua `risk.Engine.EvaluatePreTrade`.
- **I-2 (determinism):** mọi host function đọc data là pure; clock injectable (backtest dùng bar
  timestamp, không dùng wall-clock); run backtest 2 lần trên cùng input → byte-identical.
- **I-3 (durable state):** WASM memory không phải nguồn lưu trữ lâu dài. Go BE sở hữu durable
  state; reconciliation với exchange là bước bắt buộc trước khi live session được giao dịch lại.
- **I-4 (no side effects in sandbox):** wazero không mount filesystem/network/clock thật; chỉ expose
  ABI §2. Memory cap 64 MiB; execution có watchdog (timeout + instruction metering ở compile).

### 1.2 Decisions (đã chốt)

| ID | Decision |
|----|----------|
| D1 | Host = `wazero` nhúng trong Go BE (`internal/strategybot/wasm`). |
| D2 | Ngôn ngữ = AssemblyScript (TS-subset). Indicator + data access = host functions (Go). User vẫn tự viết indicator thuần AS qua raw series (§2.4). |
| D3 | Data 3 nhóm: (a) OHLCV ← collector klines mới; (b) Order Flow ← tự ghi forward-only (reuse `internal/orderbook`) + backfill free optional; (c) Derivatives ← `funding_rates` đã có. |
| D4 | Mô hình thực thi = Hybrid: `onBar` (được đặt lệnh) + `onTick` (chỉ update state/order-flow). |
| D5 | Compile = `Compiler` interface trong Go; backend mặc định chạy **`asc` (AssemblyScript) qua Node subprocess** (pin `assemblyscript@0.28.21`). `asc` là chương trình JS, không có `asc.wasm` độc lập — wazero chỉ là runtime strategy. FE compile thử (browser bundle) để chạy paper nhanh; publish → BE re-compile chuẩn + verify SHA-256. Xem §4.7. |
| D6 | State = Durable Checkpoint + Event Replay + Exchange Reconciliation + transactional outbox + idempotency key + client order ID + state schema versioning. |
| D7 | Phạm vi = single-instrument; instrument + venue chọn được ở cấp session/backtest. Intent **leg-agnostic** (Go mở rộng symbol-level intent → legs). |
| D8 | Fee = tự động từ `venue_fee_schedule` (seed sẵn, override được). Slippage = `ImpactModel` (tự động khi có book) hoặc `FallbackBpsModel` (ước lượng per venue/instrument) — xem §4.5. |
| D9 | Fill timing mặc định = market order fill ở **next bar open** (primary TF) ± slippage + taker fee. |

---

## 2. Cross-cutting ABI (FROZEN — FE editor & BE runtime cùng tuân thủ)

> Đổi ABI = contract bump vX+1 (theo Orchestrator v2 §3). Mọi change phải mirror.

### 2.1 Module & convention

- Import module name: `env`. Export module: default (single instance).
- Số: `f64` (price/qty), `i64` (timestamp ms, seq), `i32` (length/index/status).
- String: UTF-8, `(ptr, len)`; write ra linear memory do strategy quản lý (hoặc Go cấp buffer).
- Timestamp: Unix **milliseconds** (`i64`).

### 2.2 Imports (Go cung cấp, AS gọi)

Clock / context:
- `now_ms() -> i64` — injectable clock.

OHLCV series (multi-timeframe):
- `candles_count(sym_ptr, sym_len, tf_ptr, tf_len) -> i32`
- `get_candles(sym_ptr, sym_len, tf_ptr, tf_len, from, count, out_ptr) -> i32` (bulk vào memory)

Order Flow:
- `book_depth(sym_ptr, sym_len) -> i32`
- `book_bid(sym_ptr, sym_len, level) -> f64` · `book_bid_qty(...) -> f64`
- `book_ask(...)` · `book_ask_qty(...)`
- `book_imbalance(sym_ptr, sym_len, depth) -> f64`
- `tape_count(sym_ptr, sym_len, from_ts) -> i32` · `get_tape(sym_ptr, sym_len, from_ts, out_ptr) -> i32`
- `cvd(sym_ptr, sym_len, from_ts) -> f64`

Derivatives:
- `funding_rate(sym_ptr, sym_len, tf_ptr, tf_len) -> f64`
- `open_interest(sym_ptr, sym_len) -> f64`
- `mark_price(sym_ptr, sym_len) -> f64`

Built-in indicators (Go tính; period/index tham số):
- `ind_sma(sym, tf, period, index) -> f64` · `ind_ema` · `ind_rsi(period, index)` · `ind_macd(...)`
  · `ind_atr(period, index)` · `ind_bollinger(...)`

Account / position (read-only):
- `position_qty(sym) -> f64` · `position_avg_price(sym) -> f64` · `position_unrealized_pnl(sym) -> f64`
- `account_equity() -> f64` · `account_balance() -> f64` · `account_leverage() -> f64`

Trading (đường ghi DUY NHẤT, đi qua risk gate):
- `emit_intent(ptr, len) -> i32` — trả intent id (dương) hoặc lỗi (âm)
- `cancel_intent(intent_id) -> i32`
- `close_position(sym_ptr, sym_len) -> i32`

Params / log:
- `get_param(name_ptr, name_len) -> f64` · `get_param_bool(...) -> i32`
- `log(level, ptr, len)`

### 2.3 Exports (AS cung cấp, Go gọi)

- `on_init() -> i32`
- `on_bar(sym_ptr, sym_len, tf_ptr, tf_len, ts_ms: i64) -> i32`
- `on_tick(event_ptr, event_len) -> i32`
- `on_order_update(ptr, len) -> i32`
- `on_intent_result(ptr, len) -> i32`
- `get_state_size() -> i32`
- `serialize_state(out_ptr) -> i32` (trả length)
- `restore_state(ptr, len) -> i32`
- `get_schema_version() -> i32`

### 2.4 Memory layout (contract)

- `Candle` (48 bytes, packed): `open:f64, high:f64, low:f64, close:f64, volume:f64, ts:i64`.
- `Tape` (40 bytes): `price:f64, qty:f64, ts:i64, side:i32, aggressor:i32` (+ padding).
- Intent (JSON, symbol-level — leg-agnostic seam; Go mở rộng → legs theo session binding):
  ```json
  { "type": "market"|"limit", "side": "buy"|"sell", "symbol": "BTCUSDT",
    "quantity": 0.1, "limit_price": 0, "client_ref": "s-1" }
  ```
- Event (JSON) cho `on_tick`/`on_order_update`/`on_intent_result`: `{ "type": ..., ... }` — xem §4.6.

---

## 3. Phase map (dependency DAG)

```
  ABI §2 (frozen)  ──┬──▶ P1 (runtime + paper backtest, OHLCV/onBar)
                     ├──▶ P2 (data groups + onTick + indicators + multi-TF)
                     ├──▶ P3 (live: ExchangeBroker + durable state)  ← phụ thuộc P1
                     └──▶ P4 (FE editor + UI)                        ← phụ thuộc ABI + P1 API
```

- P1, P2 là nền (chạy tuần tự). P3 phụ thuộc P1. P4 (FE) chạy song song sau khi ABI + API P1 freeze.
- Mỗi phase là một đơn vị dispatch độc lập (BE worker riêng, QA riêng, checkpoint riêng).
- Mock/conformance: reference AS strategies cố định (§8.6) — FE (P4) và BE (P1+) phải ra intent
  sequence giống hệt trên cùng dataset.

---

## 4. Phase 1 — Core runtime + paper backtest (single-TF, OHLCV-only)

### 4.1 Scope

- `internal/strategybot/wasm`: instantiate `.wasm` qua wazero, cấp ABI host functions, watchdog.
- `internal/strategybot/abi`: encode/decode Candle/intent, string, memory contract.
- `internal/strategybot/compile`: `Compiler` interface + `NodeCompiler` (`asc` qua Node subprocess, pin version) → `.wasm` + SHA-256 (§4.7).
- `internal/strategybot/broker`: interface `ExecutionAdapter` + `SimulationBroker`.
- `internal/strategybot/replay`: backtest engine (single TF, bar iterator, warmup, clock).
- `internal/strategybot/data`: OHLCV collector (klines) + store.
- Risk gate wiring (reuse `internal/risk`).
- CRUD strategy + compile + backtest endpoints (§4.3).

**Out of scope P1:** onTick, order-flow/derivatives host functions, multi-TF, built-in indicators,
live execution, checkpoint/replay. (Nằm ở P2/P3.)

### 4.2 Migrations (P1)

```
strategy_bots        (id UUID PK, tenant_id UUID FK, name TEXT, symbol TEXT,
                      source TEXT, params JSONB, status TEXT, mode TEXT,
                      artifact_id UUID NULL, created_by UUID, created_at, updated_at)

strategy_artifacts   (id UUID PK, strategy_id UUID FK, source TEXT, wasm BYTEA,
                      sha256 TEXT UNIQUE, compiler_version TEXT, schema_version INT,
                      created_at)

backtest_runs        (id UUID PK, strategy_id UUID FK, tenant_id UUID, status TEXT,
                      params JSONB, started_at, finished_at, metrics JSONB)

backtest_trades      (id UUID PK, run_id UUID FK, seq INT, ts TIMESTAMPTZ, symbol TEXT,
                      side TEXT, qty NUMERIC, price NUMERIC, fee NUMERIC, pnl NUMERIC)

backtest_equity      (run_id UUID FK, ts TIMESTAMPTZ, equity NUMERIC)

venue_fee_schedule   (venue_id UUID PK, taker_bps INT NOT NULL, maker_bps INT NOT NULL,
                      updated_at)

instrument_liquidity (venue_id UUID, instrument_id UUID, avg_spread_bps NUMERIC,
                      avg_impact_bps NUMERIC, updated_at, PRIMARY KEY(venue_id, instrument_id))

ohlcv                (venue_id UUID, symbol TEXT, timeframe TEXT, ts TIMESTAMPTZ,
                      o NUMERIC, h NUMERIC, l NUMERIC, c NUMERIC, v NUMERIC,
                      PRIMARY KEY(venue_id, symbol, timeframe, ts))
```

### 4.3 Endpoints (P1)

| Method | Path | Auth | Description |
|--------|------|------|-------------|
| POST | `/v1/bot/strategies` | JWT | Tạo strategy (name, symbol, source, params) |
| GET | `/v1/bot/strategies` | JWT | List strategies (tenant) |
| GET | `/v1/bot/strategies/:id` | JWT | Chi tiết + artifact meta |
| PUT | `/v1/bot/strategies/:id` | JWT | Sửa source/params |
| DELETE | `/v1/bot/strategies/:id` | JWT | Xoá |
| POST | `/v1/bot/strategies/:id/compile` | JWT | Compile source → artifact (SHA-256) |
| POST | `/v1/bot/strategies/:id/backtest` | JWT | Chạy backtest (params §4.4) |
| GET | `/v1/bot/backtests/:id` | JWT | Kết quả: metrics + equity + trades |
| GET | `/v1/bot/data/coverage` | JWT | Symbol/timeframe nào có OHLCV |

### 4.4 DTOs (P1)

- `CreateStrategyRequest` / `UpdateStrategyRequest`: `{ name, symbol, source, params? }`.
- `BacktestRequest`: `{ strategy_id, venue_id, instrument_id, symbol, timeframe, from, to,
    initial_equity, fee_model?, slippage_model?, slippage_bps? }`
  - `fee_model = "venue"` (default, tự động từ `venue_fee_schedule`).
  - `slippage_model = "bps"` (P1 fallback; `slippage_bps` override, nếu thiếu lấy
    `instrument_liquidity.avg_impact_bps`). `"impact"` reserved cho P2.
- `BacktestResult`: `{ run_id, status, metrics: { total_return, win_rate, profit_factor,
    max_drawdown, sharpe, trade_count }, equity: [...], trades: [...] }`.

### 4.5 Fill model (P1 — `FallbackBpsModel` + fee)

- Market order: fill price = `next_bar_open × (1 ± slippage_bps/1e4) × (1 ± taker_bps/1e4)`
  (dấu phụ thuộc side: buy cộng, sell trừ).
- Fee từ `venue_fee_schedule.taker_bps` (D8). Slippage từ `instrument_liquidity.avg_impact_bps`
  hoặc `slippage_bps` override.
- `emit_intent` trong warmup window → dropped (không tính, không báo lỗi).

### 4.6 Test expectations (P1) — chi tiết ở `docs/TESTPLAN.md` (§Strategy Bot)

- Unit: ABI encode/decode Candle/intent; risk gate (strategy không bypass được — không có
  import nào chạm broker); fill model math (fee/slippage theo side); warmup drop; determinism.
- Integration: compile sample AS → backtest synthetic OHLCV → assert trades/equity; artifact hash
  verify (tamper → reject); risk FAIL chặn intent.
- E2E: create → compile → backtest → GET kết quả qua API.
- Conformance: reference strategy "SMA cross" → intent sequence cố định (dùng cho P4 đối chiếu).

### 4.7 Compile backend (P1 — Node `asc` subprocess; runtime vẫn wazero)

> **Lý do:** AssemblyScript `asc` là chương trình JS (chạy trên Node hoặc browser qua import-map),
> không tồn tại `asc.wasm` độc lập. `wazero` là runtime execute strategy, không phải compiler host.

- `tools/strategy-compiler/`: package Node riêng, pin `assemblyscript@0.28.21` + `package-lock.json`
  commit cùng; `compile.mjs` (CLI):
  `node compile.mjs <source.ts> <out.wasm>` → exit 0 + ghi `.wasm`; exit != 0 + stderr có dòng lỗi.
- Go `compile.Compiler` interface: `Build(ctx, source) (Artifact, error)`;
  `NodeCompiler` gọi `node tools/strategy-compiler/compile.mjs` (temp dir, timeout 30s, kill nếu quá).
- Deterministic build: cùng source → cùng `.wasm` (verify: compile 2 lần → SHA-256 bằng nhau).
- Artifact lưu `sha256`, `compiler_version` (assemblyscript version), `schema_version` (từ
  `get_schema_version()` export của wasm).
- Nếu `node` không có trong PATH → trả lỗi rõ ràng (`compile_backend_unavailable`), không panic.
- **Known risk (production):** Docker runtime `alpine` chưa có Node → cần thêm `nodejs` vào image
  hoặc chạy compile sidecar khi triển khai. Ghi chú trong checkpoint.

### 4.8 P1 clarifications (v1.2)

- Enums: `strategy_bots.status` ∈ `DRAFT|COMPILED|DISABLED` (default `DRAFT`);
  `strategy_bots.mode` ∈ `PAPER|LIVE_MANUAL|LIVE_AUTO` (default `PAPER`, chỉ `PAPER` dùng ở P1);
  `backtest_runs.status` ∈ `PENDING|RUNNING|COMPLETED|FAILED` (default `PENDING`).
- P1 `SimulationBroker` chỉ hỗ trợ `market` intents; `limit` → rejected (`ErrUnsupportedOrderType`).
  Limit handling để sau (P2/P3).
- `on_intent_result` JSON schema theo `internal/strategybot/abi/ABI.md`; P1 chỉ phát `REJECT`.
  Callback `ACCEPT/SUBMITTED` để sau (P2/P3).
- Exact host import/export signatures theo `internal/strategybot/abi/ABI.md` (đã freeze cho P1).
- Backtest ở P1 chạy đồng bộ trong request `POST .../backtest` (bounded data range), lưu run +
  trades + equity rồi trả run id; `GET /v1/bot/backtests/:id` đọc kết quả.

### 4.9 Owner scoping (v1.4 — fix self-registered users)

- **Bug:** user tự đăng ký (`POST /v1/auth/register`) có `users.tenant_id = NULL` → JWT `tenant_id=""`
  → handler `/v1/bot/*` gọi `getTenantID` fail → 403 `AUTH-005` cho mọi route.
- **Fix:** scope `/v1/bot/*` theo **JWT `user_id`** (owner), giống `internal/copytrade` / trader groups.
  `strategy_bots.created_by` là owner; `tenant_id` chỉ lưu best-effort nếu JWT có, KHÔNG dùng filter.
- Schema (migration `000068_strategy_bot_owner_scope.{up,down}.sql`):
  `tenant_id` của `strategy_bots`, `backtest_runs`, `strategy_sessions` → `DROP NOT NULL` (giữ FK);
  index owner `(created_by, created_at DESC)` trên `strategy_bots`.
- Repository/service/handler: filter `strategy_bots.created_by = userID`; runs/sessions/checkpoints/
  events/outbox scope qua join `strategy_bots.created_by`. Service params `tenantID` → `ownerID`
  (`userID`). Handler chỉ require `user_id` (middleware JWT), không require `tenant_id`.
- Test: JWT không tenant → list 200 `[]`; owner A không thấy/sửa được strategy của owner B;
  register → create → compile → backtest → GET → start/stop chạy end-to-end với user thường.

---

## 5. Phase 2 — Data groups + onTick + indicators + multi-TF

### 5.1 Scope

- `onTick` replay intra-bar (từ recorded trades/snapshots).
- Order-flow recorder: persist `ob_snapshots` (top-N, 5–10s) + `trade_tape` từ `internal/orderbook`.
- Derivatives host functions (funding/OI/mark) đọc `funding_rates`.
- Built-in indicators (`internal/strategybot/indicators`) + raw series cho custom indicator.
- Multi-timeframe alignment (strategy kéo `(sym,tf,index)`; `onBar` theo primary TF).
- `ImpactModel` fill (walk book) khi order-flow data có sẵn.
- Data coverage endpoint mở rộng (order flow/derivatives).

### 5.2 Migrations (P2)

```
ob_snapshots   (venue_id UUID, symbol TEXT, ts TIMESTAMPTZ, levels JSONB, PRIMARY KEY(venue_id, symbol, ts))
trade_tape     (venue_id UUID, symbol TEXT, ts TIMESTAMPTZ, price NUMERIC, qty NUMERIC,
                side TEXT, aggressor BOOL, PRIMARY KEY(venue_id, symbol, ts))
```

### 5.3 Test expectations (P2)

- Indicator parity Go↔AS (cùng input → cùng output trong tolerance 0); raw series đúng layout;
  onTick không được đặt lệnh (emit_intent trong onTick → ignored + log); multi-TF alignment;
  ImpactModel ≤ FallbackBps khi book mỏng (property test); recorder retention.

### 5.4 P2 clarifications (v1.3)

- Order-flow recorder: P2 cung cấp recorder + repo + retention + `SnapshotFromOrderBook` (reuse
  `internal/orderbook`); wiring recorder như background daemon vào stream live defer sang P3 (sessions).
- `GET /v1/bot/data/coverage`: additive fields (`order_flow`, `derivatives`, `snapshots`, `tapes`)
  trên các dòng OHLCV; symbol chỉ có order-flow mà không có OHLCV không liệt kê standalone.
- Built-in indicators trả `0` cho warmup/invalid input (sentinel thống nhất Go↔AS cho FE).
- `breakout.asc` = symmetric (buy khi close > prev high; sell khi close < prev low) — fixture chính thức.

---

## 6. Phase 3 — Live execution + durable state

### 6.1 Scope

- `ExchangeBroker`: map intent → `internal/execution` (ExecutionIntent legs) → pipeline
  CREATED→…→FILLED; client order ID + idempotency.
- Sessions: mode `PAPER` / `LIVE_MANUAL` / `LIVE_AUTO` (reuse concept từ `internal/strategy`).
- Durable state: checkpoint (`serialize_state`) + `strategy_events` log + replay sau cursor.
- Reconciliation bắt buộc trước khi resume live (orders/fills/positions/balances vs exchange).
- Transactional outbox cho intent (same transaction với state update) + idempotency key.
- State schema versioning (nâng cấp strategy → version bump + migrate checkpoint).

### 6.2 Migrations (P3)

```
strategy_sessions      (id UUID PK, strategy_id UUID FK, tenant_id UUID, mode TEXT, status TEXT,
                        venue_id UUID, instrument_id UUID, venue_account_id UUID,
                        started_at, ended_at)

strategy_checkpoints   (session_id UUID FK, schema_version INT, state BYTEA, event_cursor BIGINT,
                        created_at, PRIMARY KEY(session_id, schema_version, event_cursor))

strategy_events        (session_id UUID FK, seq BIGINT, type TEXT, payload JSONB,
                        PRIMARY KEY(session_id, seq))

strategy_intent_outbox (id UUID PK, session_id UUID FK, idempotency_key TEXT UNIQUE,
                        client_order_id TEXT, payload JSONB, status TEXT, attempts INT,
                        created_at, sent_at)
```

### 6.3 Test expectations (P3)

- Checkpoint → restart → replay → state giống hệt (deterministic); reconciliation mismatch →
  FAILED + báo human, không resume; outbox retry không trùng lệnh (idempotency); client order ID
  dedup; schema version bump migration; kill switch chặn intent (reuse `internal/risk`).

---

## 7. Phase 4 — FE editor + UI

### 7.1 Scope

- Editor (Monaco) + `asc` in-browser để compile/check nhanh.
- Strategy list/detail; compile + publish flow (BE re-compile + hash).
- Backtest form (venue/instrument/timeframe/range/fee/slippage) + kết quả (equity chart, trades table).
- Session monitor (status, position, PnL, logs) cho paper (và live nếu P3 xong).
- Data coverage view.

### 7.2 Conformance (FE vs BE)

- Reference AS strategies chạy ở FE (browser wasm) và BE (wazero) → intent sequence giống hệt.

---

## 8. Test expectations (full matrix)

> Chi tiết từng case ở `docs/TESTPLAN.md` (mục "Strategy Bot (TS → WASM)"). Tóm tắt:

| Tầng | Nội dung bắt buộc |
|------|-------------------|
| Unit | ABI encode/decode; indicator parity; risk gate (I-1); fill model (I-2); warmup; checkpoint/replay; outbox idempotency; sandbox limits (mem/fuel/timeout). |
| Integration | compile sample AS → backtest synthetic → assert; artifact hash verify; reconciliation; outbox dedup; collector store OHLCV. |
| E2E | create → compile → backtest → start paper session → verify fills/state qua API. |
| Conformance | reference strategies → identical intent sequence FE (P4) vs BE (P1+). |
| Determinism | backtest run 2× → byte-identical; live replay trên cùng data = cùng signal. |
| Parity | backtest vs live trên cùng data → cùng sequence intent (I-2). |

### 8.6 Reference strategies (mock/conformance fixture)

1. `sma_cross.asc` — SMA(20) cắt SMA(50) → market buy/sell.
2. `rsi_meanrev.asc` — RSI < 30 buy, RSI > 70 sell.
3. `breakout.asc` — close > high[−1] → buy (dùng raw series → custom indicator).

Mỗi reference đi kèm dataset synthetic cố định + expected intent sequence (JSON).

---

## 9. Version

- v1 — Draft, 2026-12-20. Phase map P1–P4, ABI §2 frozen.
- v1.1 — 2026-12-20. D5 amend: compile backend = Node `asc` subprocess (không có `asc.wasm`); runtime vẫn wazero. Thêm §4.7.
- v1.2 — 2026-12-20. P1 clarifications (§4.8): enums/status defaults, limit-intent rejected in P1, `on_intent_result` schema (ABI.md), ABI.md frozen, sync backtest in POST.
- v1.3 — 2026-12-20. P2 clarifications (§5.4): recorder daemon wiring → P3, coverage fields, indicator warmup sentinel `0`, breakout symmetric fixture.
- v1.4 — 2026-12-20. §4.9 owner scoping: `/v1/bot/*` scope theo JWT `user_id` (fix 403 AUTH-005 cho user tự đăng ký, tenant_id nullable) + migration `000068`.
- v1.5 - 2026-12-20. Response DTOs StrategySummary/StrategyDetail/SessionDetail no longer return tenant_id (storage best-effort unchanged; no operational impact).
- v1.6 - 2026-12-24. Bỏ data coverage khỏi API + UI: xóa `GET /v1/bot/data/coverage` (handler/service/repo delegate/DTO `CoverageItem`) và trang FE `/strategy-bot/coverage` (nav, service, hook, type, i18n). Tầng data `internal/strategybot/data` (`Coverage`) giữ nguyên.
