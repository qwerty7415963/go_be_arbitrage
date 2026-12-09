# Telegram HFT Order Digest — Contract v1.2

> **Status:** Approved (user request 2026-12-09)
> **Scope:** BE-only delivery aggregation for high-frequency order churn.
> No public API changes.

## 1. Problem

High-frequency wallets emit order/cancel events faster than Telegram's
per-chat limit (~1 message/second). Fills are much rarer and must stay
individual. Digest settings must be admin-configurable at runtime, not baked
into environment variables.

## 2. Behavior

- **Fills are always individual**: `position_opened`, `position_closed`
  (including TP/SL closes) are never digested.
- **Order lifecycle events** (`limit_placed`, `close_limit_placed`,
  `order_canceled`, `tp_placed`, `sl_placed`) are individual for normal
  wallets.
- A wallet becomes **HFT** when it emits more than
  `hft_order_threshold` order events in a rolling minute (default 20). It
  stays HFT for `hft_hold_seconds` (default 300s) after the last burst.
- HFT order events are buffered per `(user_id, chat_id, wallet)` for
  `digest_window_seconds` (default 20s). At window expiry:
  - `<= min_events` entries (default 2) are delivered as original messages;
  - otherwise one order digest is enqueued, grouped by `(kind, coin, side)`,
    up to `max_groups` (default 6) plus a `+N more` line.
- Non-order intents (deposits, withdrawals, liquidation warnings) are
  delivered immediately.
- Digest rows use dedup key
  `user:<id>:digest:<wallet>:<window_start_unix>`.
- In-memory rate/digest state is flushed on shutdown.

## 3. Admin API

No env variables. Settings are stored in `app_settings` and applied to the
running dispatcher immediately (no restart).

`GET/PATCH /v1/admin/telegram/settings` (JWT + admin):

```json
{
  "max_wallets_per_user": 50,
  "digest_window_seconds": 20,
  "hft_order_threshold": 20,
  "hft_hold_seconds": 300
}
```

- `digest_window_seconds`: `0..3600`; `0` disables the order digest.
- `hft_order_threshold`: `1..1000` order events/minute.
- `hft_hold_seconds`: `30..86400`.

The same values are exposed in `GET/PATCH /v1/admin/settings` as
`telegram_digest_window_seconds`, `telegram_hft_order_threshold`,
`telegram_hft_hold_seconds`.

Defaults when no row exists: `20`, `20`, `300`.

## 4. Tests

- Unit: HFT threshold/hold classification; fills bypass the digest; digester
  grouping, dedup, window expiry; VI/EN rendering; admin settings getters,
  setters, validation, and multi-callback update.
- Integration: HFT order flush inserts exactly one digest row with the window
  dedup key; fills insert individual rows; normal-wallet orders insert
  individual rows.
