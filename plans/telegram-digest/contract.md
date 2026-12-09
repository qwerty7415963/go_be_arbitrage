# Telegram HFT Order Digest — Contract v1.1

> **Status:** Approved (user request 2026-12-09)
> **Scope:** BE-only delivery aggregation for high-frequency order churn.
> No public API changes.

## 1. Problem

High-frequency wallets emit order/cancel events faster than Telegram's
per-chat limit (~1 message/second). Fills are much rarer and must stay
individual.

## 2. Behavior

- **Fills are always individual**: `position_opened`, `position_closed`
  (including TP/SL closes) are never digested.
- **Order lifecycle events** (`limit_placed`, `close_limit_placed`,
  `order_canceled`, `tp_placed`, `sl_placed`) are individual for normal
  wallets.
- A wallet becomes **HFT** when it emits more than
  `ARBITRAGE_TELEGRAM_HFT_ORDER_THRESHOLD` order events in a rolling minute
  (default 20). It stays HFT for `ARBITRAGE_TELEGRAM_HFT_HOLD` (default 5m)
  after the last burst.
- HFT order events are buffered per `(user_id, chat_id, wallet)` for
  `ARBITRAGE_TELEGRAM_DIGEST_WINDOW` (default 20s). At window expiry:
  - `<= min_events` entries (default 2) are delivered as original messages;
  - otherwise one order digest is enqueued, grouped by `(kind, coin, side)`,
    up to `max_groups` (default 6) plus a `+N more` line.
- Non-order intents (deposits, withdrawals, liquidation warnings) are
  delivered immediately.
- Digest rows use dedup key
  `user:<id>:digest:<wallet>:<window_start_unix>`.
- In-memory rate/digest state is flushed on shutdown.

## 3. Configuration

| Env | Default | Meaning |
|---|---|---|
| `ARBITRAGE_TELEGRAM_DIGEST_WINDOW` | `20s` | HFT order digest window; `0` disables |
| `ARBITRAGE_TELEGRAM_DIGEST_MIN_EVENTS` | `2` | at or below this count, send individual order messages |
| `ARBITRAGE_TELEGRAM_DIGEST_MAX_GROUPS` | `6` | max grouped lines per digest |
| `ARBITRAGE_TELEGRAM_HFT_ORDER_THRESHOLD` | `20` | order events/minute before a wallet is treated as HFT |
| `ARBITRAGE_TELEGRAM_HFT_HOLD` | `5m` | how long a wallet stays HFT after a burst |

## 4. Tests

- Unit: HFT threshold/hold classification; fills bypass the digest; digester
  grouping, dedup, window expiry; VI/EN rendering.
- Integration: HFT order flush inserts exactly one digest row with the window
  dedup key; fills insert individual rows; normal-wallet orders insert
  individual rows.
