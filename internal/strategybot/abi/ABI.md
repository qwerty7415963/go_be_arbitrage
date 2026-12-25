# Strategy Bot Wasm ABI (contract v1.1 §2 — P1 surface)

Frozen boundary between AssemblyScript strategies (compiled through `tools/strategy-compiler`,
`assemblyscript@0.28.21`) and the Go runtime (`internal/strategybot/wasm`, wazero).

## 1. Module & conventions

- Host import module name: **`env`**. Guest export module: default single instance (`strategy`).
- Numeric types: `f64` prices/quantities, `i64` Unix timestamps in milliseconds, `i32` lengths,
  pointers, indices and status/return codes.
- Strings: UTF-8 bytes addressed by a `(ptr, len)` pair of wasm `i32` values. Guest strings passed
  to the host must be valid UTF-8 and entirely inside linear memory; the host validates both.
- All multi-byte numeric memory layouts are **little-endian**.
- Memory cap: 64 MiB (`1024` pages of 64 KiB) enforced by wazero (`WithMemoryLimitPages(1024)`).
  There is no WASI, filesystem, network, env or wall-clock access. The only clock is the host
  import `now_ms()` backed by an injectable clock.

## 2. Memory layouts (contract §2.4)

### Candle — 48 bytes, packed

| Offset | Size | Type | Field |
|---|---|---|---|
| 0  | 8 | f64 | `open` |
| 8  | 8 | f64 | `high` |
| 16 | 8 | f64 | `low` |
| 24 | 8 | f64 | `close` |
| 32 | 8 | f64 | `volume` |
| 40 | 8 | i64 | `ts` (Unix ms) |

### Tape — 40 bytes, packed

| Offset | Size | Type | Field |
|---|---|---|---|
| 0  | 8 | f64 | `price` |
| 8  | 8 | f64 | `qty` |
| 16 | 8 | i64 | `ts` (Unix ms) |
| 24 | 4 | i32 | `side` |
| 28 | 4 | i32 | `aggressor` |
| 32 | 8 | —   | reserved padding (zero) |

`side`/`aggressor` enum values are P2 semantics; P1 freezes only the byte layout.

### Intent — UTF-8 JSON

```json
{ "type": "market"|"limit", "side": "buy"|"sell", "symbol": "BTCUSDT",
  "quantity": 0.1, "limit_price": 0, "client_ref": "s-1" }
```

Validation (`abi.ParseIntent`):

- `type` ∈ {`market`, `limit`}; `side` ∈ {`buy`, `sell`} (lowercase, exact).
- `symbol` non-empty valid UTF-8.
- `quantity` finite and `> 0`.
- `limit_price` finite and `>= 0`; when `type == "limit"`, `limit_price > 0`.
- `client_ref` optional UTF-8 string.
- Unknown fields and trailing bytes after the JSON object are rejected.

### Event — UTF-8 JSON for `on_intent_result`

On a risk rejection (or broker rejection) the host delivers:

```json
{ "type": "intent_result", "intent_id": 3, "status": "REJECT",
  "reasons": ["insufficient balance"], "client_ref": "s-1" }
```

`reasons` and `client_ref` are omitted when empty. `status` is `"REJECT"` (P1 only emits REJECT
events; accepted submissions are not echoed back in P1).

## 3. Host imports (`env`) — provided by Go, called by the strategy

| Name | wasm signature | Semantics |
|---|---|---|
| `now_ms` | `() -> i64` | Injected clock in Unix ms. Backtests inject bar timestamps (I-2); never wall-clock in backtest. |
| `candles_count` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32) -> i32` | Number of bars available for `(symbol, timeframe)`, `0` if unknown, `-1` if the string args are invalid/out of bounds. |
| `get_candles` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, from i32, count i32, out_ptr i32) -> i32` | Writes up to `count` packed `Candle`s starting at index `from` into `out_ptr`; returns the number written (clamped to available bars; `0` when `from >= total`). Errors: `-1` invalid `out_ptr` range (`out_ptr + n*48` out of memory), `-2` invalid string args or negative `from`/`count`. |
| `emit_intent` | `(ptr i32, len i32) -> i32` | The **only** write path (I-1). Parses/validates intent JSON, assigns an intent id. Returns `> 0` intent id, `0` when dropped (warmup window: no risk call, no broker call, no callback, no error), `< 0` error (`-1` bad memory, `-3` invalid intent JSON/schema, `-4` `on_intent_result` callback delivery failed, `-5` fail-closed when risk/adapter unavailable). |
| `get_param` | `(name_ptr i32, name_len i32) -> f64` | Numeric strategy parameter by name; missing/unparseable param or invalid name bytes → `0`. |
| `log` | `(level i32, ptr i32, len i32)` | Logs a UTF-8 message. Levels: `0` debug, `1` info, `2` warn, `3` error. Invalid bytes are ignored. |
| `abort` | `(msg_ptr i32, file_ptr i32, line i32, col i32)` | AssemblyScript runtime trap hook (emitted by `--runtime stub`). Records the abort and returns; the guest immediately executes `unreachable`, so the host call fails with a trap error. It is runtime plumbing, **not** part of contract §2.2 data/trading ABI and never touches the broker. |

`emit_intent` flow (risk gate, invariant I-1):

1. Warmup drop → return `0` (nothing evaluated, nothing emitted).
2. Parse/validate JSON → on error return `-3`.
3. Assign intent id `id` (monotonic per session starting at 1).
4. Evaluate risk through the host `PreTradeEvaluator` (wraps
   `risk.Engine.EvaluatePreTrade`). Only `Action == APPROVE` passes. A nil/unsupported result
   fails closed.
5. On risk FAIL: call guest export `on_intent_result` with the `REJECT` event above; **do not**
   call the broker. Return `id`.
6. On risk PASS: call `ExecutionAdapter.SubmitIntent` exactly once. If the adapter returns an
   error or `Accepted == false`, call `on_intent_result` with `REJECT` and the reason; return `id`.
7. No host import touches the broker directly; the only call site is step 6.

## 4. Guest exports — provided by AssemblyScript, called by Go (contract §2.3)

| Name | wasm signature | Semantics |
|---|---|---|
| `on_init` | `() -> i32` | Called once by `wasm.NewSession` after instantiation. `0` = ok, non-zero = init failure. |
| `on_bar` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, ts_ms i64) -> i32` | Called once per primary-timeframe bar. `ts_ms` is the bar open timestamp in Unix ms. `0` = ok, non-zero = strategy error returned to the caller. |
| `on_tick` | `(event_ptr i32, event_len i32) -> i32` | P2 (not called by P1 runtime; optional export in P1, ignored if missing). |
| `on_order_update` | `(ptr i32, len i32) -> i32` | P3 (optional in P1, ignored if missing). |
| `on_intent_result` | `(ptr i32, len i32) -> i32` | Receives the `intent_result` JSON event. Optional in P1; if missing the host skips the callback. |
| `get_state_size` | `() -> i32` | Durable state byte length; must be `>= 0`. If missing, `StateSize/SerializeState/RestoreState` return a missing-export error. |
| `serialize_state` | `(out_ptr i32) -> i32` | Writes up to `get_state_size()` bytes at `out_ptr`, returns bytes written (`>= 0`; `< 0` error). |
| `restore_state` | `(ptr i32, len i32) -> i32` | Restores state from `len` bytes at `ptr`. `0` = ok, non-zero = error. |
| `get_schema_version` | `() -> i32` | Required. Must be `SchemaVersion = 1` for the P1 ABI; returned in `compile.Artifact.SchemaVersion`. |

### Runtime helper export (compiler-provided, not part of frozen §2.3)

`tools/strategy-compiler` always compiles with `--exportRuntime`, which exports:

| Name | wasm signature | Semantics |
|---|---|---|
| `__new` | `(size i32, id i32) -> i32` | AssemblyScript allocator. The host calls `__new(n, 0)` to allocate guest buffers for `on_intent_result` payloads and `serialize_state`/`restore_state`. |

When `__new` is absent (strategy not compiled by this toolchain), the host falls back to a
best-effort scratch region grown at the end of linear memory. Strategies should be compiled with
`tools/strategy-compiler/compile.mjs` which enables `--exportRuntime`.

## 5. Compiler flags and artifact metadata

`compile.mjs` invokes `assemblyscript@0.28.21` (`asc`) with:

```
--optimize --noAssert --runtime stub --exportRuntime --noColors
```

The Go `NodeCompiler` adds `--baseDir <tempdir> --outFile <tempdir>/strategy.wasm` and always
names the entry `strategy.ts`, so identical source yields identical wasm bytes and SHA-256
(deterministic build, §4.7). Artifact metadata:

- `sha256`: lowercase hex SHA-256 of the wasm bytes.
- `compiler_version`: `assemblyscript` package version (`0.28.21`).
- `schema_version`: value returned by the wasm `get_schema_version()` export, probed through
  wazero at compile time.

## 6. Sandbox limits & watchdog (wazero v1.12)

- Memory: `wazero.NewRuntimeConfig().WithMemoryLimitPages(1024)` = 64 MiB hard cap. Exceeding it
  fails the guest `memory.grow`; the AssemblyScript allocator traps. The Go session aborts
  gracefully (module closed, typed error, no panic).
- Watchdog: wazero v1.12 has **no stable instruction-metering/fuel API**. The real watchdog is a
  per-call context timeout with `WithCloseOnContextDone(true)`, which inserts periodic checks in
  interpreter and compiler code so a runaway loop is interrupted when the deadline passes. The
  module is closed and the session is marked aborted. Default per-call timeout is 2 s
  (`Configurable` via `wasm.Options.CallTimeout`).
- No WASI, filesystem, network, environment variables or host clock are mounted into the wasm
  runtime.

---

## 7. P2 extensions (contract v1.2 §5 — frozen additive surface)

P1 imports/exports and their semantics are unchanged. P2 adds the imports below on the
same `env` module (all still exposed through `abi.HostImportNames()`), plus runtime
support for the already-frozen `on_tick` / `on_order_update` exports.

### 7.1 Trading call-context invariant (D4)

`emit_intent`, `cancel_intent` and `close_position` are trading writes. They are only
honored while the host is executing `on_bar` (and not in the warmup window). In
`on_init`, `on_tick` or `on_order_update` they are **ignored**: the host logs a warning,
performs no risk evaluation, no broker call and no callback, and returns `0` to the
guest. A strategy can therefore never trade from a tick.

### 7.2 Order-flow imports

All order-flow values are scoped to the **current injectable clock** (`now_ms()`):
the host never exposes snapshots or trades with `ts > now_ms()`.

| Name | wasm signature | Semantics |
|---|---|---|
| `book_depth` | `(sym_ptr i32, sym_len i32) -> i32` | Number of common price levels per side (`min(len(bids), len(asks))`) in the latest book snapshot with `ts <= now_ms()`; `0` if none. |
| `book_bid` | `(sym_ptr i32, sym_len i32, level i32) -> f64` | Bid price at 0-based `level` (best first); `0` if missing/out of range. |
| `book_bid_qty` | `(sym_ptr i32, sym_len i32, level i32) -> f64` | Bid quantity at `level`; `0` if missing. |
| `book_ask` | `(sym_ptr i32, sym_len i32, level i32) -> f64` | Ask price at `level`; `0` if missing. |
| `book_ask_qty` | `(sym_ptr i32, sym_len i32, level i32) -> f64` | Ask quantity at `level`; `0` if missing. |
| `book_imbalance` | `(sym_ptr i32, sym_len i32, depth i32) -> f64` | `(sum(bid_qty[0:depth]) - sum(ask_qty[0:depth])) / (sum(bid_qty) + sum(ask_qty))` over the top `depth` levels; `0` when depth <= 0 or denominator is 0. |
| `tape_count` | `(sym_ptr i32, sym_len i32, from_ts i64) -> i32` | Count of tape trades with `from_ts <= ts <= now_ms()`, ordered ascending by ts. `-1` on invalid string memory/UTF-8. |
| `get_tape` | `(sym_ptr i32, sym_len i32, from_ts i64, out_ptr i32) -> i32` | Writes packed 40-byte `Tape` records (layout §2, little-endian) for trades `from_ts <= ts <= now_ms()` into `out_ptr`, clamped to the bytes available in linear memory; returns number written (`-1` invalid memory/out_ptr, `-2` invalid args). Call `tape_count` first to size the buffer. |
| `cvd` | `(sym_ptr i32, sym_len i32, from_ts i64) -> f64` | Cumulative volume delta over the visible tape window `ts >= from_ts`: `sum(qty for side==buy) - sum(qty for side==sell)`. |

`Tape` P2 enum semantics: `side` `0 = buy`, `1 = sell` (aggressor side); `aggressor`
`1 = active/taker print`, `0 = passive/maker print`. Trade-tape DB rows keep
`side TEXT ("buy"|"sell")` and `aggressor BOOLEAN`; the host maps them to these ints.

### 7.3 Derivatives imports

All values are "as of" `now_ms()`; `0` when no visible record exists.

| Name | wasm signature | Semantics |
|---|---|---|
| `funding_rate` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32) -> f64` | Latest funding rate for `(symbol, timeframe)` with `observed_at <= now_ms()`. |
| `open_interest` | `(sym_ptr i32, sym_len i32) -> f64` | Latest open interest for `symbol` with `observed_at <= now_ms()`. |
| `mark_price` | `(sym_ptr i32, sym_len i32) -> f64` | Latest mark price for `symbol` with `observed_at <= now_ms()`. |

### 7.4 Built-in indicators

`index` is the **absolute 0-based index** into the visible `(sym, tf)` series
(`0 <= index < candles_count`). Only bars with `ts <= current primary bar ts` are
visible (see §7.7). Invalid `index`, non-positive period or insufficient warmup bars
return `0` (consistent across Go and AssemblyScript references). P2 formulas:

- `ind_sma`: arithmetic mean of closes over `[index-period+1, index]`.
- `ind_ema`: seed at `index == period-1` with SMA of the first `period` closes; then
  `EMA_i = close_i * k + EMA_{i-1} * (1-k)`, `k = 2/(period+1)`.
- `ind_rsi`: Wilder RSI(period) over closes; first value at `index == period` from
  average gain/loss of the first `period` changes; then Wilder smoothing. `RSI = 100`
  when average loss is `0` and average gain is non-zero, `50` when both are zero,
  otherwise `100 - 100/(1 + avgGain/avgLoss)`.
- `ind_atr`: true range `max(high-low, |high-prevClose|, |low-prevClose|)` (bar 0 uses
  `high-low`); first ATR at `index == period-1` is the mean of TR[0..period-1], then
  Wilder smoothing `ATR_i = (ATR_{i-1}*(period-1) + TR_i)/period`.
- `ind_macd`: EMAs of closes (`fast`, `slow`); MACD line = EMA(fast) - EMA(slow) from
  `index >= max(fast,slow)-1`; signal = EMA(signal) over the MACD-line values starting
  at that first valid index (valid from `max(fast,slow)-1 + signal-1`); histogram =
  line - signal. Zero before warmup.
- `ind_bollinger`: middle = SMA(period); standard deviation = **population** std dev
  of the same window; upper = middle + mult*std, lower = middle - mult*std. Zero
  before warmup.

| Name | wasm signature |
|---|---|
| `ind_sma` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, period i32, index i32) -> f64` |
| `ind_ema` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, period i32, index i32) -> f64` |
| `ind_rsi` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, period i32, index i32) -> f64` |
| `ind_atr` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, period i32, index i32) -> f64` |
| `ind_macd` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, fast i32, slow i32, signal i32, index i32, line i32) -> f64` — `line`: `0=MACD` `1=signal` `2=histogram` |
| `ind_bollinger` | `(sym_ptr i32, sym_len i32, tf_ptr i32, tf_len i32, period i32, mult f64, index i32, band i32) -> f64` — `band`: `0=middle` `1=upper` `2=lower` |

### 7.5 Account / position (read-only)

Served by the host's `AccountProvider` (in backtests, the replay ledger marked at the
current close/tick price; defaults to `0` when unavailable).

| Name | wasm signature | Semantics |
|---|---|---|
| `position_qty` | `(sym_ptr i32, sym_len i32) -> f64` | Signed open position quantity for `symbol` (long > 0, short < 0). |
| `position_avg_price` | `(sym_ptr i32, sym_len i32) -> f64` | VWAP entry price of the open position for `symbol`; `0` when flat. |
| `position_unrealized_pnl` | `(sym_ptr i32, sym_len i32) -> f64` | `position_qty * (mark - avg_price)` at the current mark. |
| `account_equity` | `() -> f64` | `cash + position * mark`. |
| `account_balance` | `() -> f64` | Cash balance. |
| `account_leverage` | `() -> f64` | Effective account leverage (P2 replay: `1`). |

### 7.6 Cancel / close trading imports

| Name | wasm signature | Semantics |
|---|---|---|
| `cancel_intent` | `(intent_id i32) -> i32` | Cancels a still-pending intent previously accepted from `emit_intent`/`close_position`. Returns `0` when canceled, `HostErrNotCancelable (-6)` when the id is unknown, already filled/terminal, the adapter cannot cancel, or the call is outside `on_bar` (ignored + warning). |
| `close_position` | `(sym_ptr i32, sym_len i32) -> i32` | Builds a market intent for the opposite side of the current `position_qty(symbol)` (same quantity) and sends it through the same risk gate → broker path. Returns the intent id (`> 0`), `0` when flat/warmup/ignored in `on_tick`/`on_order_update`/`on_init`, `< 0` on error. |

### 7.7 Event JSON (on_tick / on_order_update) and multi-TF visibility

`on_tick` receives one JSON object per trade-tape tick, ordered ascending by `ts`
inside each primary bar `[bar.ts, nextBar.ts)`:

```json
{ "type": "trade", "ts": 1700000000123, "symbol": "BTCUSDT",
  "price": 100.5, "qty": 0.25, "side": "sell", "aggressor": true }
```

`on_order_update` receives simulated fills delivered by the backtest harness:

```json
{ "type": "order_update", "status": "FILLED", "symbol": "BTCUSDT",
  "side": "buy", "qty": 0.1, "price": 100.5, "fee": 0.05,
  "ts": 1700003600000, "client_ref": "s-1" }
```

Backtest bar processing order (P2): fill pending intents at bar open → `on_bar(bar.ts)` →
deliver intra-bar ticks to `on_tick` in ascending `ts` order → mark equity at bar close.
Fills also deliver `on_order_update` before the next `on_bar`.

Multi-timeframe lookahead guard: `candles_count`, `get_candles` and built-in indicators
for **any** `(symbol, timeframe)` expose only bars whose `ts <=` the current primary bar
timestamp (`on_bar ts_ms`; during intra-bar ticks the same primary-bar cutoff applies).
Secondary-timeframe bar indices are therefore always at or before the primary bar
timestamp (no future leak).
