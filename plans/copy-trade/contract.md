# Copy Trade (Paper) — Contract v1.0.1

> **Status:** Approved — v1.0.1
> **Date:** 2026-12-09
> **Canonical:** `go_be_arbitrage/plans/copy-trade/contract.md`
> **Mirror:** `FE_arbitrage/plans/copy-trade/contract.md` (byte-identical)
> **Change control:** any change requires human approval + version bump + mirror sync. Workers are read-only on this file.

## 1. Goal & scope

Copy-trading on **paper (virtual) accounts**, driven by **followed wallets**. Two triggers: **AUTO** (auto-copy on each qualifying fill) and **MANUAL** (a "Copy" button delivered via Telegram and on the FE). v1 is paper-only — no real exchange orders, no real money.

In scope:

- Paper accounts (multi-account), perp-margin ledger with leverage, unrealized PnL, liquidation. **Funding skipped.**
- Copy configs: one config per followed wallet per user (**1 trader → 1 account**); an account may copy many traders.
- Sizing modes `FIXED` / `PCT_EQUITY` / `RATIO` with a `max_notional_usd` cap.
- Hedge mode per account (default off).
- Telegram manual copy via inline button; FE manual copy via a signal list.

Out of scope: real/venue execution, funding, TP-SL / limit-order copying, same trader copied into multiple accounts, partial fills, historical replay.

## 2. Decisions

| ID | Decision |
|----|----------|
| D1 | Copy source = followed-wallet fills (`position_opened` / `position_closed` intents from `internal/notify`). |
| D2 | v1 is paper-only. |
| D3 | Multi-account; each account may copy multiple traders. |
| D4 | 1 trader → 1 account: `copy_configs` unique on `(user_id, venue_id, wallet_address)`. |
| D5 | Sizing: `FIXED` | `PCT_EQUITY` | `RATIO` + `max_notional_usd` cap. |
| D6 | Perp-margin ledger (leverage, unrealized PnL, liquidation); funding skipped in v1. |
| D7 | Copy only open/close fills; ignore limit-place / TP-SL / cancel. |
| D8 | Copy at the trader's fill price; no slippage. |
| D9 | Unfollow / disable stops future copies; open paper positions stay open. |
| D10 | Insufficient margin → `SKIPPED` (recorded), never partial-fill. |
| D11 | Manual Telegram button executes the config's sizing into its account; no config → no button. |
| D12 | Dedicated paper ledger; do **not** reuse `internal/execution`. |
| D13 | Hedge OFF (default): skip opposite-direction copy until the existing position closes. Hedge ON: allow both sides. |
| D14 | Paper ledger is virtual, so hedge is always mechanically supported; venue position-mode is validated only when LIVE copy is added later. |

## 3. Domain model

New module `internal/copytrade` (copy engine + config + paper ledger). Tables (migration `000058_copy_trade`; `000057` is already `sync_batch_indexes`):

```
paper_accounts  (id UUID PK, user_id UUID FK, name TEXT, starting_balance NUMERIC(30,12),
                 cash_balance NUMERIC(30,12), leverage NUMERIC(8,2) DEFAULT 3,
                 hedge_mode BOOL DEFAULT FALSE, status TEXT DEFAULT 'ACTIVE'
                 CHECK (status IN ('ACTIVE','ARCHIVED')),
                 created_at, updated_at, reset_at)

copy_configs    (id UUID PK, user_id UUID FK, paper_account_id UUID FK, venue_id UUID FK,
                 wallet_address TEXT CHECK (wallet_address = lower(wallet_address)),
                 trigger_mode TEXT CHECK (trigger_mode IN ('AUTO','MANUAL')),
                 sizing_mode TEXT CHECK (sizing_mode IN ('FIXED','PCT_EQUITY','RATIO')),
                 sizing_value NUMERIC(30,12), max_notional_usd NUMERIC(30,12) DEFAULT 0,
                 leverage_override NUMERIC(8,2) NULL, enabled BOOL DEFAULT TRUE,
                 created_at, updated_at,
                 UNIQUE (user_id, venue_id, wallet_address))

copy_signals    (id UUID PK, config_id UUID FK, account_id UUID FK, source_tid BIGINT,
                 coin TEXT, side TEXT, size NUMERIC(30,12), price NUMERIC(30,12),
                 dir TEXT CHECK (dir IN ('open','close')),
                 status TEXT CHECK (status IN ('PENDING','EXECUTED','SKIPPED','FAILED','EXPIRED')),
                 reason TEXT NULL, created_at, executed_at NULL,
                 UNIQUE (config_id, source_tid, coin))            -- idempotency / dedup

paper_positions (id UUID PK, account_id UUID FK, coin TEXT, side TEXT CHECK (side IN ('LONG','SHORT')),
                 size NUMERIC(30,12), entry_price NUMERIC(30,12), leverage NUMERIC(8,2),
                 margin NUMERIC(30,12), notional NUMERIC(30,12), liquidation_price NUMERIC(30,12) NULL,
                 status TEXT DEFAULT 'OPEN' CHECK (status IN ('OPEN','CLOSED')),
                 opened_at, closed_at NULL, realized_pnl NUMERIC(30,12) DEFAULT 0,
                 UNIQUE (account_id, coin, side))                 -- supports hedge (two rows per coin)

paper_fills     (id UUID PK, account_id UUID FK, config_id UUID FK, signal_id UUID NULL,
                 source_tid BIGINT, source_wallet TEXT, coin TEXT, side TEXT, dir TEXT,
                 size NUMERIC(30,12), price NUMERIC(30,12), notional NUMERIC(30,12),
                 fee NUMERIC(30,12), realized_pnl NUMERIC(30,12), created_at)
```

Indexes: `copy_configs(venue_id, wallet_address)` (signal lookup), `copy_signals(account_id, created_at DESC)`, `paper_fills(account_id, created_at DESC)`, `paper_positions(account_id, status)`.

Migration is additive. Down = drop the five tables (no data restoration).

## 4. Signal & execution flow

### 4.1 Ingest

The copy engine consumes fill intents (`position_opened` / `position_closed`) from the notify fan-out (hook point: `internal/notify/dispatcher.go`, confirmed at implementation). Each intent carries `coin`, `side`, `size`, `price`, `dir`, `tid`, `wallet`.

### 4.2 Lookup

For each fill, find enabled `copy_configs` for `(venue_id, wallet_address)`. v1: at most one config per trader (D4). If none, nothing to do.

### 4.3 Create signal (idempotent)

Insert `copy_signals` with `UNIQUE (config_id, source_tid, coin)`. On conflict → already handled; skip. A signal is the single copy attempt and doubles as the activity feed.

- `AUTO` config: execute immediately (status → `EXECUTED` / `SKIPPED` / `FAILED`).
- `MANUAL` config: create `PENDING`, send a Telegram message with a "Copy" inline button referencing the signal. Pending signals expire after `TTL` (default 60s) → `EXPIRED`.

### 4.4 Mirror-action mapping

Trader fill → paper action:

| dir | side | paper action |
|-----|------|--------------|
| open | BUY  | open/add LONG |
| open | SELL | open/add SHORT |
| close | SELL | reduce LONG |
| close | BUY  | reduce SHORT |

Hedge rules:

- **Hedge OFF** (net position, one side per coin):
  - "open/add" opposite to an open position → `SKIPPED` (`opposite_position_open`).
  - "reduce" with no same-side open position → `SKIPPED` (`no_matching_position`).
  - "reduce" is capped at current size (close to zero, no auto-reversal; remainder ignored).
- **Hedge ON**: open/add creates a second side if needed; reduce targets the same side only.
- No auto-reversal in v1.

### 4.5 Execute (open / reduce)

For a successful execution, write `paper_fills`, update `paper_positions` and `paper_accounts.cash_balance` in **one transaction** with `SELECT ... FOR UPDATE` on the account row. Apply fee. On reduce, realize PnL.

## 5. Sizing & margin math

- `equity = cash_balance + Σ unrealized_pnl`
- `unrealized = (mark − entry) × size` (LONG) or `(entry − mark) × size` (SHORT)
- Sizing target notional:
  - `FIXED`: `sizing_value`
  - `PCT_EQUITY`: `sizing_value / 100 × equity`
  - `RATIO`: `sizing_value × (trader_size × price)`
- `target_notional = min(target_notional, max_notional_usd)` when `max_notional_usd > 0`
- `qty = target_notional / price`
- `margin = target_notional / leverage` (leverage = `leverage_override` or account `leverage`)
- `free_margin = equity − Σ margin(open positions)`
- Copy allowed iff `margin ≤ free_margin`; else `SKIPPED` (`insufficient_margin`)
- Fees: `fee = notional × fee_rate` (config constant, default taker `0.0005`)
- Reduce: `realized_pnl = qty_reduced × (exit − entry) × dir_sign − fee`
- Liquidation: `liquidation_price = entry × (1 − 1/leverage + maintenance_margin_ratio)` (LONG; mirrored for SHORT). Evaluated **lazily** against the latest available mark price on read/next-event; on breach → force-close, realized loss, signal `FAILED` (`liquidated`). Best-effort in v1 (no high-frequency liq engine).

## 6. Idempotency & concurrency

- Dedup key `(config_id, source_tid, coin)` guarantees one signal/copy per trader fill (double-click, auto+manual race).
- All balance/position mutations run in a single transaction with row locks; no partial fills.
- Invariants (must be tested): `equity = cash_balance + unrealized`; realized PnL correct; fee applied; no negative `cash_balance` from a copy that passed the margin check.

## 7. API contract

Base `/v1/copy`, JWT user auth, tenant = user.

### 7.1 Accounts

| Method | Path | Request | Response |
|---|---|---|---|
| GET | `/v1/copy/accounts` | `page`, `page_size` | `{ accounts: [PaperAccountSummary] }` |
| POST | `/v1/copy/accounts` | `{ name, starting_balance, leverage, hedge_mode }` | `PaperAccountSummary` |
| GET | `/v1/copy/accounts/:id` | — | `PaperAccountDetail` |
| PATCH | `/v1/copy/accounts/:id` | `{ name?, leverage?, hedge_mode?, status? }` | `PaperAccountSummary` |
| POST | `/v1/copy/accounts/:id/reset` | — | `PaperAccountSummary` |
| GET | `/v1/copy/accounts/:id/positions` | — | `{ positions: [PaperPosition] }` |
| GET | `/v1/copy/accounts/:id/fills` | `page`, `page_size` | `{ fills: [PaperFill] }` |

### 7.2 Configs

| Method | Path | Request | Response |
|---|---|---|---|
| GET | `/v1/copy/configs` | — | `{ configs: [CopyConfig] }` |
| POST | `/v1/copy/configs` | `{ paper_account_id, venue, wallet_address, trigger_mode, sizing_mode, sizing_value, max_notional_usd?, leverage_override? }` | `CopyConfig` |
| PATCH | `/v1/copy/configs/:id` | partial | `CopyConfig` |
| DELETE | `/v1/copy/configs/:id` | — | `{ removed: true }` |
| GET | `/v1/copy/configs/:id/signals` | `page`, `page_size`, `status?` | `{ signals: [CopySignal] }` |

### 7.3 Signals (manual copy)

| Method | Path | Request | Response |
|---|---|---|---|
| GET | `/v1/copy/signals` | `account_id?`, `status?`, `page`, `page_size` | `{ signals: [CopySignal] }` |
| POST | `/v1/copy/signals/:id/execute` | — | `CopySignal` (`EXECUTED` / `SKIPPED` / `FAILED`) |
| POST | `/v1/copy/telegram/callback` | HMAC-signed `{ signal_id, token }` | `{ ok: true }` |

## 8. DTOs

| DTO | Fields |
|---|---|
| `PaperAccountSummary` | `id`, `name`, `equity`, `cash_balance`, `unrealized_pnl`, `realized_pnl`, `leverage`, `hedge_mode`, `status`, `open_positions`, `created_at`, `reset_at` |
| `PaperAccountDetail` | `PaperAccountSummary` + `positions: [PaperPosition]` |
| `PaperPosition` | `id`, `coin`, `side`, `size`, `entry_price`, `leverage`, `margin`, `notional`, `liquidation_price`, `unrealized_pnl`, `realized_pnl`, `status`, `opened_at`, `closed_at` |
| `PaperFill` | `id`, `coin`, `side`, `dir`, `size`, `price`, `notional`, `fee`, `realized_pnl`, `source_wallet`, `source_tid`, `created_at` |
| `CopyConfig` | `id`, `paper_account_id`, `venue`, `wallet_address`, `trigger_mode`, `sizing_mode`, `sizing_value`, `max_notional_usd`, `leverage_override`, `enabled`, `created_at`, `updated_at` |
| `CopySignal` | `id`, `config_id`, `account_id`, `source_tid`, `coin`, `side`, `size`, `price`, `dir`, `status`, `reason`, `created_at`, `executed_at` |

## 9. Validation

- `starting_balance > 0`; `leverage` in `[1, 50]`; `hedge_mode` bool.
- `trigger_mode` ∈ `{AUTO, MANUAL}`; `sizing_mode` ∈ `{FIXED, PCT_EQUITY, RATIO}`.
- `FIXED`: `sizing_value > 0`. `PCT_EQUITY`: `0 < sizing_value ≤ 100`. `RATIO`: `sizing_value > 0`.
- `max_notional_usd ≥ 0` (0 = no cap).
- `wallet_address` lowercase; must exist in the user's `trader_follows` (D1); `paper_account_id` owned by user.
- Errors: `400` validation, `401` no/invalid token, `403` not owner, `404` missing resource, `409` duplicate config (same trader already configured).

## 10. Pagination / sorting

List endpoints (`accounts`, `fills`, `signals`) use `page` (1-based) + `page_size` (default 20, max 100), ordered by `created_at DESC`. No cursor pagination in v1.

## 11. Caching / freshness

Account `equity`/`unrealized_pnl` are computed live on read (no cross-user cache). Positions/fills/signals read from DB. Pending signals expire after `COPY_SIGNAL_TTL` (default 60s).

## 12. Permissions

User-scoped only. A user can access only their own accounts, configs, signals, and fills. No admin surface in v1.

## 13. FE behavior & design

- **`/copy-trade`** (new, in `(protected)`): account overview as a horizontal portfolio strip per account (equity, PnL, open positions, auto/manual counts) + "New account".
- **`/copy-trade/[accountId]`**: equity rail (sticky), positions table, fills history, copy-config list (auto/manual + sizing), signal/activity feed.
- **`/traders/[address]`**: add a "Copy trade" control (dialog) to create/manage the config for that wallet.
- Data via TanStack Query + `services/`; v1 polls (no realtime WS for copy).
- Design language: "mirror/reflection" motif — source (trader) vs copy (your paper account) as a two-column reflection; skip/fail states first-class; sentence-case labels; reuse the existing lime/sage/teal tokens, adding copy-specific semantic tokens (`copy-auto` = accent teal, `copy-copied` = financial-positive, `copy-skipped` = warning, `copy-failed` = danger). Money numbers in tabular-nums. No decorative gradients, no SaaS-card-kit grid.

## 14. Test expectations

Tier **L3** (money/execution/concurrency/migrations — risk review auto-triggered).

- **Unit**: sizing (3 modes + cap), mirror-action mapping (open/close × side), hedge skip logic, margin/liq math, dedup key.
- **Handler**: every endpoint; auth/role/ownership; validation errors.
- **Integration**: transactional row-lock (concurrent double-copy → one execution), `UNIQUE(config_id, source_tid, coin)` dedup, migration up/down, reset archive.
- **E2E**: follow → auto copy creates a position; Telegram callback executes manual copy; insufficient margin → `SKIPPED`; reset restores balance.
- **Conformance**: mock vs real BE for the endpoints above.
- Docs: `docs/TESTPLAN.md` (BE), `docs/test-cases.md` (FE), `swag init` after handler changes.

## 15. Acceptance

- Followed wallet's open/close fill produces exactly one copy signal per config; auto executes, manual sends a Telegram button.
- Sizing honors mode + cap; insufficient margin → `SKIPPED`, never partial.
- Hedge OFF skips opposite direction; hedge ON holds both sides.
- Unfollow/disable stops new copies; open positions persist.
- Reset restores starting balance and archives positions/fills.
- Config uniqueness: one config per trader per user (409 on duplicate).

## 16. Rollout & rollback

Feature flag `COPY_TRADE_ENABLED` (default off) → enable on staging with a small set → human approve prod. Migration additive; rollback = revert code + down-migration (paper-only, no real fund impact).

## 17. Version

- v1.0 — Draft, 2026-12-09.
- v1.0.1 — 2026-12-09. Approved. Migration number corrected to `000058_copy_trade` (`000057` already used by `sync_batch_indexes`); no API/DTO change.
