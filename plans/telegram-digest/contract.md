# Telegram Digest Delivery — Contract v1.0

> **Status:** Approved (user request 2026-12-09)
> **Scope:** BE-only delivery aggregation. No public API changes.

## 1. Problem

High-frequency wallets emit order/fill events faster than Telegram's per-chat
limit (~1 message/second). Per-event messages create an unbounded outbox
backlog; old rows expire and are never delivered.

## 2. Behavior

- Digestible categories: `order_algo_fills` intents (`limit_placed`,
  `close_limit_placed`, `order_canceled`, `tp_placed`, `sl_placed`,
  `position_opened`, `position_closed`).
- Non-digestible intents (deposits, withdrawals, liquidation warnings) are
  delivered immediately as before.
- Digestible intents are buffered per `(user_id, chat_id, wallet)` for a
  configurable window (default 20s).
- At window expiry:
  - If the bucket has `<= min_events` entries (default 2), each entry is
    delivered as its original per-event message.
  - Otherwise one summary message is enqueued: counts grouped by
    `(kind, coin, side)`, summed size, summed net PnL for closes, up to
    `max_groups` groups (default 6) plus a `+N more` line.
- Digest rows use dedup key `user:<id>:digest:<wallet>:<window_start_unix>`.
- In-memory buckets are flushed on shutdown.
- Links, group label, locale, and wallet resolution follow the existing
  dispatcher behavior.

## 3. Configuration

| Env | Default | Meaning |
|---|---|---|
| `ARBITRAGE_TELEGRAM_DIGEST_WINDOW` | `20s` | aggregation window; `0` disables digest |
| `ARBITRAGE_TELEGRAM_DIGEST_MIN_EVENTS` | `2` | at or below this count, send individual messages |
| `ARBITRAGE_TELEGRAM_DIGEST_MAX_GROUPS` | `6` | max grouped lines per digest |

## 4. Tests

- Unit: digester grouping, in-window dedup, window expiry, per-wallet buckets,
  digest data aggregation, VI/EN rendering.
- Integration: dispatcher digest flush inserts exactly one outbox row with the
  window dedup key; low-count buckets insert individual rows.
