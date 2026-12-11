# Copy Trade (Paper) — Contract v2.0 (Draft)

> **Status:** Approved for implementation. **Cutover EXECUTED on test DB** (epoch 2, flag OFF = kill switch). v2 core engine/FE/tests implemented 2026-12-11; remaining pre-flag items and review are in §17.
> **Date:** 2026-12-10
> **Canonical:** `go_be_arbitrage/plans/copy-trade/contract.md` (v2 supersedes v1.0.1 for the new model)
> **Mirror:** `FE_arbitrage/plans/copy-trade/contract.md` (byte-identical)
> **Change control:** human approval + version bump + mirror sync. Workers read-only.
>
> v1.0.1 remains the spec for the **legacy** behavior used when the feature flag is OFF **before cutover**.
> v2.0 is the spec for the **new model** used after cutover (flag ON). After cutover, flag OFF = engine pause (kill switch), not legacy.

---

## 1. Goal & scope

Same paper-only goal as v1, plus: realistic execution (guard, slippage, fees), signal grouping, account-level risk limits, epoch/reset ledger, subscription capacity management.

In scope (new in v2):

- Entry price guard (N11), per-config `strict | off`.
- Realistic price model (D2): open strict at trader price; close/reduce at mark ± adverse; guard off at mark ± adverse.
- Configurable taker fee per account (N10).
- Signal grouping by order (D9) with VWAP and component fills.
- Proportional close (N5) — exact formula pending (see Open items).
- Account-level risk limits (D8).
- Epoch model + reset with params (D10) and cutover migration (D1).
- Source-of-truth ledger for realized PnL from `paper_fills` (N2).
- Subscription budget / watch slots (N1).
- Manual approval queue (D5) + audit.
- Fills merged into Activity (D7) for the current epoch; epoch history keeps a Fills tab.

Out of scope (backlog, unchanged): real/venue execution, funding, TP-SL / limit-order copying, same trader copied into multiple accounts (one config per trader per user is kept), historical replay of pre-v2 contributions, per-user slot quotas, notify priority by created_at, grandfathering.

---

## 2. Decisions

| ID | Decision |
|----|----------|
| D1 | Feature flag gates the **new model**. Pre-cutover flag OFF = legacy v1 flow intact. Post-cutover flag OFF = engine pause (kill switch), UI read-only. Cutover sets `entry_guard='strict'` on every existing config; new configs default `strict`. |
| D2 | Price model: open strict (guard pass) = trader price + taker fee (no slippage); close/reduce = mark ± 5 bps adverse + taker fee; guard off = mark ± 5 bps adverse + taker fee for open and close. |
| D3 | `existing_positions_mode = 'new_only'` (default). Other modes backlog. |
| D4 | Two caps: `max_notional_per_signal` (per signal) and `max_notional_per_position` (per coin/side position, cumulative). |
| D5 | Manual trigger = in-app approval queue (pending signals) + Telegram notification channel, with audit (actor + time). |
| D6 | Net position per coin/side + contribution attribution per config. **D6b = A**: `position_contributions`; close attributed to the source config (the config whose trader produced the signal), FIFO within that config, capped at its contribution; excess → `SKIPPED CONFIG_CONTRIBUTION_EXCEEDED`. |
| D7 | Fills merged into Activity (filter "fills") for current epoch; epoch history keeps a separate Fills tab. |
| D8 | Account-level risk limits (full spec §7). |
| D9 | Signal grouping by `(wallet, coin, side, order_id)` with dir protection; debounce tail 250ms / max 1000ms; per-config `{0,250,500,1000}`. |
| D10 | Epoch + reset with params + `paper_account_resets` ledger. |
| N1 | Subscription budget: global per-IP `user_sub_ceiling=10`; `persistent_slots=7` (copy+notify shared), `viewer_slots=2`, `reserve=1`. Slot per source wallet; atomic reservation; no eviction. |
| N2 | `paper_fills` is the canonical ledger for realized PnL/fees; positions are derived open state. |
| N4 | Mark price = Hyperliquid `allMids` via `hlLive.FetchAllMids`, refreshed every 5s (cache TTL 5s), persisted to `mark_snapshot`; stale threshold 60s. Fallbacks: open guard stale → skip; close uses last mark + `mark_stale`; reset/cutover with no mark ever → entry (`entry_fallback`, PnL 0). |
| N5 | Proportional close = A: `qty = source_config_contribution_size × (group_close_size / abs(start_position_of_first_fill))`, floor to coin step, capped at the source config contribution and position size; full trader close → close all; missing baseline → `SKIPPED NO_POSITION_BASELINE`; dust below step → `SKIPPED DUST_BELOW_STEP` (except full close). |
| N7 | Backfilled/replayed fills pass through the entry price guard. |
| N8 | Dispatcher + expiry workers start at boot unconditionally; runtime `EngineState` = RUNNING or PAUSED. |
| N9 | Polling refresh + post-mutation invalidation (no copy WS in this version). |
| N10 | Account-scoped `fee_schedule`; default taker **5 bps** (conservative; Hyperliquid perps base tier 0 = 4.5 bps noted as reference); user-configurable taker in bps (0..1000). |
| N11 | Entry price guard: `strict` or `off` (tolerance removed). |

---

## 3. Feature flag & engine states

- `copy_trade_enabled` (app_settings, admin-controlled, `GET /v1/public/features`).
- **Pre-cutover**, flag OFF: legacy v1 pipeline (ingest → execute at trader fill price, 0.0005 fee). No epoch/guard/risk applied.
- **Post-cutover**, flag ON: v2 engine.
- **Post-cutover**, flag OFF: `EngineState=PAUSED`. The copy engine stops opening/increasing signals; manual close / close-on-manual-signal still allowed; UI read-only (banner "copy paused"). The legacy engine is never re-run on epoch-2 data.

---

## 4. Domain model (v2)

Additive migrations (runs regardless of flag). Columns added with defaults so legacy code keeps working.

```
paper_accounts      + current_epoch INT NOT NULL DEFAULT 1
copy_configs        + entry_guard TEXT NOT NULL DEFAULT 'off'
                      CHECK (entry_guard IN ('strict','off'))
                    + existing_positions_mode TEXT NOT NULL DEFAULT 'new_only'
                    + group_window_ms INT NOT NULL DEFAULT 250
                    + max_notional_per_signal NUMERIC(30,12) NOT NULL DEFAULT 0   -- was max_notional_usd
                    + max_notional_per_position NUMERIC(30,12) NOT NULL DEFAULT 0
                    + over_capacity BOOL NOT NULL DEFAULT FALSE
                    + winding_down BOOL NOT NULL DEFAULT FALSE
                    + source_state TEXT NULL   -- 'live' | 'source_unavailable' | 'over_capacity' | NULL

copy_signals        + epoch INT NOT NULL DEFAULT 1
                    + source_oid BIGINT NULL
                    + group_seq INT NOT NULL DEFAULT 0
                    + trader_vwap NUMERIC(30,12) NULL
                    + reason_code TEXT NULL     -- structured reason
                    + status: add 'CANCELLED_BY_RESET'
                    (unique (config_id, source_tid, coin) kept for v1; v2 adds
                     unique (config_id, source_oid, group_seq))

copy_signal_fills   (id UUID PK, signal_id UUID FK, tid BIGINT, coin, side,
                     size NUMERIC(30,12), price NUMERIC(30,12),
                     UNIQUE (config_id, tid))        -- config_id denormalized for the unique

paper_positions     + epoch INT NOT NULL DEFAULT 1
                    + source_config_id UUID NULL     -- config attribution (N3)
                    + UNIQUE (account_id, coin, side) kept in v1;
                      replaced at cutover contract-1 step by a partial unique
                      (account_id, epoch, coin, side) WHERE status='OPEN'

paper_fills         + epoch INT NOT NULL DEFAULT 1
                    + kind TEXT NOT NULL DEFAULT 'trade'   -- trade | reset_close
                    + trader_price NUMERIC(30,12) NULL
                    + mark NUMERIC(30,12) NULL
                    + price_vs_trader_bps NUMERIC(12,4) NULL  -- positive = better than trader
                    + mark_stale BOOL NOT NULL DEFAULT FALSE
                    + price_source TEXT NULL                 -- mark | entry_fallback | trader

paper_account_resets (account_id UUID, epoch_from INT, epoch_to INT, at, actor,
                      params JSONB, snapshot JSONB, idempotency_key TEXT,
                      UNIQUE (account_id, idempotency_key))

position_contributions (id UUID PK, account_id UUID FK, epoch INT,
                        config_id UUID FK, coin, side,
                        size NUMERIC(30,12), entry_price NUMERIC(30,12),
                        realized_pnl NUMERIC(30,12) DEFAULT 0,
                        opened_at, closed_at NULL,
                        INDEX (account_id, epoch, coin, side))   -- D6/D6b attribution;
                        -- FIFO within a config; authoritative for close + per-config stats

fee_schedule        (account_id UUID PK, taker_bps INT NOT NULL DEFAULT 5
                     CHECK (taker_bps BETWEEN 0 AND 1000),
                     maker_bps INT NOT NULL DEFAULT 2, updated_at)   -- N10 (bps)

mark_snapshot       (venue_id UUID, coin TEXT, mark NUMERIC(30,12),
                     at TIMESTAMPTZ, source TEXT DEFAULT 'hyperliquid_allmids',
                     PRIMARY KEY (venue_id, coin))   -- latest known mark (N4);
                     -- freshness = now() - at; stale threshold 60s

copy_watch_slots    (scope_type TEXT, scope_key TEXT, wallet TEXT, slot_group TEXT,
                     state TEXT, created_at, released_at,   -- N1
                     UNIQUE (scope_type, scope_key, wallet))

migration_state     (id TEXT PK, account_id UUID, step TEXT, status TEXT, detail JSONB,
                     updated_at)                            -- D1 cutover job
```

Down migrations only for additive steps; contract-1 (unique replacement) down fails if duplicate `(account_id, coin, side)` rows exist, with an export instruction.

---

## 5. Signal, grouping, and price model

### 5.1 Ingest → group (D9)

- Ingest `position_opened` / `position_closed` fills with `oid`, `tid`, `coin`, `side`, `size`, `price`, `start_position`.
- Group key `(config, wallet, coin, side, order_id)` with **dir protection**: a reversal (open and close in the same order) splits into two signals, close first then open.
- Debounce tail 250ms, max wait 1000ms; configurable `group_window_ms ∈ {0,250,500,1000}`. `0` = legacy one-fill-one-signal.
- Late fill after a group is emitted → new signal `group_seq++`; never rewrite history.
- `signal.trader_vwap = Σ(size_i × price_i) / Σ size_i`; component fills stored in `copy_signal_fills` (unique `(config_id, tid)`).
- `tid` remains the per-fill idempotency key.

### 5.2 Entry price guard (N11)

- Modes `strict | off`; default `strict` for new configs; cutover forces `strict` on existing configs (can switch to `off` later).
- Applies only to open/increase signals (including any future position sync); never to close/reduce/liquidation/manual close/reset.
- Reference = `trader_vwap`; current = mark at detection (after grouping window).
  - LONG allowed when `mark <= trader_vwap`; SHORT allowed when `mark >= trader_vwap`.
- Fail → `SKIPPED` `PRICE_WORSE_THAN_TRADER` with `{trader_price, mark, diff_bps}`.
- Mark stale → `SKIPPED` `RISK_MARK_STALE`.
- Evaluated once at detection; skipped signals are not retried. Manual re-evaluates at approval.
- Backfilled fills (N7) pass through the guard.

### 5.3 Execution price (D2 + N11)

Let `adverse = 5 bps`. For a **buy** fill price = `ref × (1 + adverse)`; for a **sell** fill price = `ref × (1 − adverse)`.

| Case | Fill price | Fee |
|------|-----------|-----|
| strict, open, pass | `trader_vwap` (no slippage) | taker |
| strict, open, fail | skip (`PRICE_WORSE_THAN_TRADER`) | — |
| guard off, open | `mark` adverse ±5 bps | taker |
| close/reduce (any guard) | `mark` adverse ±5 bps | taker |
| liquidation | `mark` (no slippage) | taker |
| reset_close / cutover | `mark` (no slippage) | **none** |

- `price_vs_trader_bps` stored on open fills: `(trader − fill)/trader × 1e4` (buy) or `(fill − trader)/trader × 1e4` (sell); positive = better than trader. In `strict` it is 0; in `off` it may be negative.

### 5.4 Sizing (D4, D5)

- Grouped target notional per signal:
  - `FIXED`: `sizing_value`.
  - `PCT_EQUITY`: `sizing_value/100 × equity`.
  - `RATIO`: `sizing_value × (group_trader_size × trader_vwap)`.
- Caps: `target = min(target, max_notional_per_signal)` (per signal); then check `max_notional_per_position` against the cumulative position notional after this signal (see §7 risk order). Both 0 = unlimited.
- `qty = target / fill_price`; `margin = notional / leverage` (leverage_override or account leverage).
- Order budget (per `(config, source_oid)`): for FIXED and PCT_EQUITY, total copied notional per order ≤ `sizing_value` (Fixed) / per-group equity budget (PCT). Excess → `SKIPPED ORDER_BUDGET_EXHAUSTED`. Not applied to closes or RATIO. Guard skips do not consume budget.
- Reason codes for caps: `MAX_NOTIONAL_PER_SIGNAL`, `MAX_NOTIONAL_PER_POSITION` (checked in §7 order).

### 5.5 Proportional close (N5 = A)

- Baseline: `start_position` of the first fill in the group (from the trader fill). `baseline = |start_position|`.
- `ratio = group_close_size / baseline` (full close when `ratio >= 1 - epsilon`).
- `copy_close_qty = source_config_contribution_size × ratio`, then:
  - floor to the coin `quantity_step`;
  - cap at the source config's open contribution (D6b) and at the current position size;
  - full trader close → close the entire copy position (including dust).
- Missing/zero/ambiguous `start_position` → `SKIPPED NO_POSITION_BASELINE` (no inference).
- `copy_close_qty <= 0` after rounding and not a full close → `SKIPPED DUST_BELOW_STEP`.
- Closes are **not** sized by FIXED/PCT_EQUITY/RATIO and **not** subject to the order budget.
- Partial-close accounting fix (required): after reducing `qty` at `exit`:
  - `remaining_size = pos.size - qty`;
  - `remaining_notional = remaining_size × pos.entry_price` (**not** `pos.notional − qty×exit`);
  - `remaining_margin = remaining_notional / pos.leverage`;
  - `realized = qty × (exit − entry) × dir_sign − fee`;
  - update `paper_positions` size/notional/margin/realized and `paper_fills` in one transaction.
- `equity` after close must equal `cash + Σ unrealized` for surviving positions (invariant test).

### 5.6 Close attribution (D6b = A)

- A position is net per `(account, epoch, coin, side)` for display/risk; `position_contributions` is the authoritative per-config share.
- On open/add: upsert a contribution for the signal's config (same config/coin/side/epoch merged; entry price is size-weighted).
- On reduce/close: attribute to the **source config** of the signal (the config whose trader produced it):
  - reduce that config's contribution FIFO across its contribution rows;
  - cap at the contribution's current size; if the requested close exceeds it → `SKIPPED CONFIG_CONTRIBUTION_EXCEEDED` for the excess (do not silently take another config's share);
  - realized PnL is allocated to the reduced contribution/config (per-config stats).
- `paper_positions.source_config_id` is optional (single-contribution fast path); `position_contributions` remains authoritative when a position has multiple configs.
- Hedge ON: separate contributions per side; no cross-side attribution.
- UI/API: position view shows the net position; stats/detail can expand contributions per config/trader.
- Epoch 1 is not rebuilt (fills-only history); contributions start at epoch 2.

### 5.7 Hedge rules (unchanged)

- Hedge OFF: open opposite an existing open side → skip `opposite_position_open`; reduce with no same-side position → skip `no_matching_position`.
- Hedge ON: LONG and SHORT coexist; each side has its own position/contributions.

---

## 6. Source-of-truth ledger (N2)

- `paper_fills` is the canonical ledger for realized PnL and fees.
- `account.realized_pnl = Σ paper_fills.realized_pnl WHERE account, epoch = current_epoch`.
- `paper_positions` holds derived open state only; its `realized_pnl` column is legacy (flag-OFF path) and ignored by v2 summaries.
- Per-config PnL = `Σ paper_fills.realized_pnl GROUP BY config_id` (epoch-scoped).
- Reset / reopen never mutate realized (epoch model removes the v1 `ON CONFLICT ... realized_pnl=0` problem).

---

## 7. Account-level risk limits (D8)

Scope: account. Each limit nullable (unlimited) + a master switch.

Defaults for accounts created **after** the feature flag is on:

- Exposure: total notional (|long|+|short| at mark) ≤ 200% equity, and never above `leverage × 100%` equity (FE warns if configured above leverage).
- Per-coin notional: ≤ 25% equity (|long|+|short|).
- Max open positions: 10 (each coin/side = one position).
- Daily loss: 5% of day-start equity.
- Total drawdown: 20% from peak equity since last reset.

Existing accounts: limits `null` (disabled), behavior unchanged; FE shows a setup banner.

Breach behavior:

- Exposure / per-coin / position count → skip open/increase with `RISK_EXPOSURE` / `RISK_COIN_NOTIONAL` / `RISK_MAX_POSITIONS` (never shrink the signal in this version).
- Daily loss / drawdown → auto-pause opening (`paused_by = daily_loss | drawdown`).
- Never block close/reduce or manual close. No auto-flatten (`pause_and_flatten` = backlog).
- Pause all: account-level state `paused_by = manual | daily_loss | drawdown`; the user-level "pause all" button is a bulk action, not a separate state.

Day / drawdown rules:

- Day reset at 00:00 UTC; baseline = equity at 00:00 UTC (or at account creation/reset mid-day).
- New day auto-resumes only if `paused_by = daily_loss`; drawdown and manual must be re-enabled manually.
- Equity includes unrealized PnL and fees (requires N4 mark). Stale mark (>60s) on any open position → skip new opens with `RISK_MARK_STALE`.

Warnings:

- 80% threshold (configurable) for exposure / daily loss / drawdown; one notification per window; re-arm only after the metric drops below 70%. In-app first; Telegram optional via outbox (stable dedup key).

Evaluation:

- Serialized per account (row lock / transaction); evaluated after the signal; boundary inclusive (equal allowed).
- Order: pause → stale mark → price guard → daily/drawdown → exposure → per-coin notional → position count → config max notional → order budget. First failing reason wins.
- State stored: `paused_by`, `paused_at`, `day_start_equity` + `day_key`, `peak_equity`, warning levels sent. Reset clears these **except manual pause** (D10-f overrides D8 reset wording).

---

## 8. Subscription budget & watch slots (N1)

- Global per-IP `user_sub_ceiling = 10` (configurable; documented Hyperliquid limit).
- `persistent_slots = 7` (copy + notify shared), `viewer_slots = 2`, `reserve = 1` (reconnect overlap). A single `SubscriptionBudget` enforces ceiling + per-group cap. Viewer cannot take persistent slots and vice versa. No eviction; group full → block.
- Slot = source wallet (multiple configs/users for the same wallet share one slot). Atomic reservation in a transaction (`copy_watch_slots`).
- Create/enable config for a wallet without a slot when persistent is full → `409 COPY_CAPACITY_REACHED {used,total}`; the enable toggle rolls back to its previous state.
- Release a slot when the wallet has **no enabled config AND no open contribution**; in the meantime the config is `winding_down` (only closes; FE shows a manual close button).
- Notify wallets beyond the group limit are `over_capacity`: follow is not rejected, but there is no user-specific subscription (REST/on-demand only), no eviction, banner + admin report.
- `source_unavailable`: subscription rejected / no ack within 10s, or WS unresponsive for 30s → config `source_unavailable` (FE banner, block new opens, manual close still allowed). A quiet wallet (no fills) is NOT unavailable. "live" is only shown after confirmation.
- Copy watch-set is independent of Telegram.
- Metrics: slots used/total per group; rejection count by reason.

---

## 9. Epoch, reset, and cutover (D10 + D1)

### 9.1 Epoch model

- `paper_accounts.current_epoch`; positions/fills/signals/equity snapshots carry `epoch`.
- Reset increments epoch; never mutates/deletes old data.
- Current UI filters to current epoch; a History tab lists old epochs. Stats (win rate, drawdown, peak) are per epoch.

### 9.2 Reset (D10)

- Params: `keep_configs` (default true), `keep_history` (default true), `starting_equity` (optional; replaces `starting_balance`, must be > 0 in range; absent = keep). No `reset_realized`.
- `keep_configs=false` → soft-delete configs. `keep_history=false` → hard delete, only after typing the account name to confirm.
- Closes open positions at mark → fills `kind='reset_close'` in the old epoch; no fee, no slippage; not counted in win rate / profit factor / order count. Mark stale → last known mark + `mark_stale`; never had a mark → entry price (PnL 0), `price_source='entry_fallback'`.
- Account locked (same lock as risk checks). Only signals with source fill time ≥ new epoch start are copied. Pending manual signals → `CANCELLED_BY_RESET`.
- Risk state: clear peak equity, day-start equity, warning levels, and daily/drawdown pause; **keep manual pause**.
- Invariant: `equity(end of old epoch) == equity displayed just before reset`.
- `paper_account_resets` row per reset with `Idempotency-Key` (client UUID generated when opening the reset dialog; server generates if missing), unique `(account_id, idempotency_key)`.

### 9.3 Cutover migration (D1)

- **Schema migration** (additive) runs regardless of flag.
- **Data cutover** is a one-time, idempotent job, NOT run automatically at deploy; only when approved and the flag is ON. `migration_state` records per-account progress; idempotency key `'migration-d1-{account_id}'`.
- Steps: contract-1 = replace `UNIQUE (account_id, coin, side)` with partial unique `(account_id, epoch, coin, side) WHERE status='OPEN'`; close open positions at mark (`reset_close`); write `paper_account_resets`; epoch → 2; recompute epoch-1 realized from `paper_fills`; set `entry_guard='strict'` on every config.
- Epoch-2 capital: `starting_balance` unchanged; `cash_balance = starting_balance`; `realized = 0`.
- Epoch-1 realized standard = `paper_fills`. Unmatched fills → realized 0 + `unmatched` flag, listed in the report with the delta vs old `paper_positions`. No inference, no `position_contributions` rebuild for epoch 1 (totals per account and per config only).
- Epoch-1 history = fills only; `history_reconstructed=true`; report lists non-reconstructible parts.
- After cutover it is **one-way**: flag OFF = engine pause (kill switch), UI read-only; the legacy engine is never run on epoch 2.
- Rollback: code rollback before cutover is safe. Down migration for the schema-add step only; contract-1 down only when no duplicate rows, otherwise fails with an export instruction.
- **Cutover gate (read-only DB verification):** before running cutover, verify counts. Stop and ask if: >1 user, >3 accounts, >10 configs, >1000 `paper_fills`, or data older than 90 days.

---

## 10. Fee schedule (N10)

- Account-scoped `fee_schedule`. **Confirmed default `taker_bps = 5`** (0.05%, conservative); Hyperliquid perps base tier 0 is 4.5 bps (0.045%) and is noted as the reference.
- Copy always fills as taker (open + close) at `taker_rate = taker_bps / 1e4`.
- User can configure `taker_bps` per account (validated 0..1000). `maker_bps` stored for display/backlog only.
- No tier / volume / staking / HIP-3 simulation in this version (backlog).

---

## 11. Manual approval queue (D5)

- PENDING signals = the queue. Grouped signals are shown as one queue entry (D9-f); a late fill creates a new pending signal.
- Approve / reject / batch actions; each approval records `actor` (user id) + time (audit).
- Telegram is the notification channel (inline button still supported); the in-app queue is the primary surface.
- TTL default 60s (`COPY_SIGNAL_TTL`); expired → `EXPIRED`; reset cancels pending → `CANCELLED_BY_RESET`.
- Guard re-evaluated at approval; FE warns before approving if the price has worsened.

---

## 12. Runtime, mark price & freshness (N4, N8, N9)

### N4 — Mark price & snapshots

- Source: Hyperliquid `allMids` via `hlLive.FetchAllMids` (`internal/hyperliquid/live.go`); one refresh loop every **5s**, cache TTL 5s.
- Persist latest mark per `(venue_id, coin)` in `mark_snapshot` (`mark`, `at`, `source`); update on every refresh.
- `mark_age = now() - at`; **stale** when `mark_age > 60s`.
- Open/increase guard: stale mark → `SKIPPED RISK_MARK_STALE`.
- Close/reduce: allowed with a stale mark; use the last known mark and set `mark_stale=true` on the fill.
- Reset/cutover: use the saved `mark_snapshot` (no live provider required). If no mark was ever recorded for a position → use its entry price, `price_source='entry_fallback'`, PnL 0 (report it).
- Liquidation: evaluated lazily on read/next event against a **fresh** mark (age ≤ 60s); on breach force-close at mark, taker fee, no slippage, signal `FAILED liquidated`. Stale mark skips liquidation evaluation (surface stale status) instead of false-triggering.
- Fetch failures: keep the last mark (becomes stale); log/metric; do not fabricate a price.

### N8 — workers

- `notify.Dispatcher` and the copy signal expiry worker start at boot unconditionally.
- `EngineState` (RUNNING | PAUSED) gates ingest and opening; expiry/day-rollover continue regardless.
- Pre-cutover flag OFF → legacy path. Post-cutover flag OFF → PAUSED (kill switch).

### N9 — FE refresh

- Polling is primary (no copy WS in this version). Intervals: account 20s, positions 20s, signals/activity 15s, fills 15s (added), configs 30s.
- All mutations (create/update/reset/execute/approve/toggle) invalidate related queries and update optimistically where safe.
- Fills auto-refresh via interval fixes the v1 "realized but no fills yet" gap.

---

## 13. API contract (v2 additions/changes)

Base `/v1/copy`, JWT user auth.

Accounts:
- `POST /v1/copy/accounts/:id/reset` body: `{ keep_configs?, keep_history?, starting_equity?, idempotency_key? }`.
- `GET /v1/copy/accounts/:id/history` → epochs list.
- `GET /v1/copy/accounts/:id/stats` → per-epoch/per-config stats (win rate, drawdown, peak, price-guard skip rate, average price improvement, "PnL from entry improvement").
- `GET /v1/copy/accounts/:id/risk` → limits + pause state.

Configs:
- `POST/PATCH /v1/copy/configs` add: `entry_guard`, `existing_positions_mode`, `group_window_ms`, `max_notional_per_signal`, `max_notional_per_position`.
- Enable toggle may return `409 COPY_CAPACITY_REACHED {used,total}`; the FE reverts the toggle.

Signals:
- `POST /v1/copy/signals/:id/approve` / `:id/reject` (manual queue).
- `GET /v1/copy/signals` returns grouped signals + `copy_signal_fills`.

Fees:
- `GET/PATCH /v1/copy/accounts/:id/fees` → `{ taker_bps, maker_bps }`.

Watch slots (admin):
- `GET /v1/admin/copy/watch-slots` → used/total per group + rejections (metric).

Feature flag (public):
- `GET /v1/public/features` → `{ copy_trade_enabled }`.

---

## 14. FE behavior (v2 highlights)

- Account detail: horizontal summary strip (Equity, PnL total, Realized, Unrealized, Win rate, Max drawdown) + equity chart (needs epoch snapshots); tabs **Positions | Activity | Configs** (Fills merged into Activity for current epoch, per D7).
- Positions table: mark price, ROE%, opened time, source (config/trader), LONG/SHORT badge, colored PnL, per-coin precision, Close / Close all.
- Configs: name/alias + address (copy) + trader link; summary; stats (PnL contribution, copied/skipped, latest signal); Edit; toggle; source health; guard badge.
- Activity: one row per grouped signal with plain-language description + USD; trader price vs copy fill price + latency; status chips; skip reason + suggested action; filters (trader/status); local time + UTC tooltip.
- Config dialog: trader summary card; searchable wallet combobox; target account; sizing descriptions + live preview; collapsible "Advanced" (existing_positions_mode, execution, risk, group window, max notional, leverage override, entry guard).
- Edit account dialog: starting balance, leverage (slider), hedge mode with impact description.
- Reset dialog: summary (positions to close at mark, estimated PnL, epoch name, configs kept), param checkboxes, idempotency.
- Feature flag OFF (post-cutover): read-only banner, manual close only.

---

## 15. Tests

Behavioral (no implementation peeking), including property-based:

- Price guard: for `strict`, every open fill satisfies `long fill ≤ trader_price`, `short fill ≥ trader_price` on random price streams; open fill equals trader price; close/reduce/liquidation never blocked by guard; guard skip does not consume order budget; manual re-evaluates at approval.
- Price model: close = mark ± 5bps adverse; reset_close has no fee/slippage and does not affect win rate / profit factor / order count; `equity(end epoch) == equity before reset`; mark stale → last mark + mark_stale; no mark ever → `entry_fallback` (PnL 0).
- Sizing/close: grouped VWAP; order budget for FIXED/PCT; late fill creates new group without double-copy; replay dedup; boundary (equal cap allowed); small sizes (0.0011 BTC) never round to 0.
- Risk: exposure/per-coin/position limits; daily loss / drawdown pause; manual pause not auto-resumed; UTC day rollover; account created mid-day; concurrent signals (one lock); stale mark; warning once per window + re-arm below 70%; existing accounts unchanged after migration.
- Slots: concurrent reservation of the last slot → exactly one wins; same-wallet configs always allowed; slot release after no enabled config + no open contribution; over-capacity never auto-disables old configs; rejected subscription → `source_unavailable`.
- Cutover: idempotent (running twice does not double-close); stops over threshold; epoch-1 realized from `paper_fills` with unmatched fills not inferred; contract-1 down fails with a message when duplicates exist; every config becomes `strict` (and can be switched back to `off`); flag OFF after cutover = engine paused, UI read-only.

---

## 16. Resolved confirmations (B5)

1. **Default fee:** `taker_bps = 5` (0.05%); 4.5 bps Hyperliquid base tier 0 is reference only.
2. **Config-cap reason codes:** `MAX_NOTIONAL_PER_SIGNAL`, `MAX_NOTIONAL_PER_POSITION`; checked in the §7 order.
3. **Liquidation:** close at mark, taker fee, no slippage; stale mark skips liquidation evaluation (no false trigger).
4. **Manual approval re-eval:** under `strict`, re-evaluate the guard at approval; if it fails → `SKIPPED PRICE_WORSE_THAN_TRADER` (no override); FE warns before approving. Under `off`, execute at mark ± 5 bps adverse.
5. **Adverse convention:** buy fill = `mark × (1 + 5bps)`; sell fill = `mark × (1 − 5bps)`.
6. **`price_vs_trader_bps`:** signed; positive = better than trader; `strict` = 0; `off` may be negative; stats include signed values (average may be negative).
7. **Warning windows:** per UTC day for daily loss; per drawdown episode for drawdown; per UTC day for exposure/coin/position counts. One notification per metric per window; re-arm only below 70%.
8. **Execution order:** pause → mark stale → price guard → daily/drawdown → exposure → coin notional → position count → config max notional → order budget; price-guard skip does not consume budget.
9. **D6b/N4/N5:** resolved as recorded in the decisions table and §5.5–§5.6/§12.

## 17. Open items

1. **Cutover: EXECUTED on test DB (2026-12-10).**
   - Account `0e3c03dd-…` moved to epoch 2: `cash_balance = starting_balance = 10000`, `realized = 0`; 1 open BTC position closed via `reset_close` (`entry_fallback`, no fee/slippage); epoch-1 realized from `paper_fills` = `0.230100707961`, delta vs old positions = 0; `paper_account_resets` + `migration_state` written; both configs set to `entry_guard='strict'`.
   - Feature flag is **OFF** (kill switch) until the v2 engine is implemented and verified.
   - Schema: `000059_copy_trade_v2_expand` (up/down); cutover command: `go run ./cmd/server copy-cutover [-apply]`.
2. **Implementation status (2026-12-11):** v2 core implemented — schema 000059-000064 applied to test DB; guard/price model, D9 grouping (debounce/VWAP/group_seq/component fills), N5 proportional close + D6b contributions, N4 mark/stale, D8 risk limits/pause/defaults, D5 approve/reject audit, D10 epoch reset + keep flags + idempotency, N1 copy watch-slot reservation/release/admin report, grouped-signal component fills, account epoch history, fee schedule API, order budget, manual position close, and FE v2 risk/manual/advanced-config/history/close UI. Unit + integration + copy-trade E2E pass. Feature flag remains OFF (kill switch).
3. **Remaining before flag ON:** notify-side watch-slot integration/over_capacity banner, epoch stats API + FE equity chart, warning notifications (80%/70% re-arm), and final review (lint pre-existing config issue noted).

## 18. Version

- v1.0 — Draft, 2026-12-09.
- v1.0.1 — 2026-12-09. Approved. Migration number corrected to `000058_copy_trade`.
- v2.0 - 2026-12-10. Approved for implementation (D1-D10, N1-N11, B1-B5). Cutover executed on test DB (epoch 2, flag OFF); core engine/FE/tests implemented (section 17).
