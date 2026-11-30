# Realtime Alert Delivery — Phase 3 Contract v1.0

> **Status:** Approved — v1.0  
> **Date:** 2026-11-29  
> **Canonical:** `go_be_arbitrage/plans/realtime-alert-delivery/contract.md`  
> **Mirror:** `FE_arbitrage/plans/realtime-alert-delivery/contract.md` (byte-identical)  
> **Change control:** any change requires human approval + version bump + mirror sync. Workers are read-only on this file.  
> **Implementation gate:** contract is frozen; no production config/migration and no code until a separate Phase 3 work order is issued.

## 1. Scope & precedence

### 1.1 Goal

Deliver fill notifications for **all** followed/group wallets without requiring one user-specific Hyperliquid WebSocket subscription per wallet, while reserving the small user-specific subscription budget for order/cancel/TP-SL visibility on a priority subset.

### 1.2 In scope

- Public `trades` WS detection using `users: [buyer, seller]`.
- Notify watched-set matching for group/follow Telegram targets.
- One REST enrichment per wallet per coalesced fill batch.
- Priority user-subscription group for `userFills` + `orderUpdates`.
- Subscription budget, ack/error detection, counters, and admin status.
- Gap backfill after reconnect/restart using bounded REST `userFillsByTime`.
- Feature flag, rollback, test plan.

### 1.3 Out of scope

- No changes to scanner ranking, ROI, group analytics, period metrics, or equity.
- No new public API; no new FE screen.
- No replacement of the group-alert evaluator. Group threshold/event alerts remain DB-driven.
- No order/cancel/TP-SL notifications for wallets outside the priority group.
- No replay of the entire public market after disconnect.
- No production config/migration execution in this phase.
- No increase of `ARBITRAGE_INCREMENTAL_CANARY_PERCENT`.

### 1.4 Dependencies

- Phase 1 alert watermark/outbox correctness must be approved and deployed before enabling this in production.
- Phase 2 outbox retry/dead-letter semantics must be approved; this contract uses `telegram_outbox` dedup but does not redefine its retry policy.
- If Phase 1/2 are not live, Phase 3 may be implemented behind `ARBITRAGE_REALTIME_FILL_NOTIFY_ENABLED=false` for tests only.

### 1.5 Precedence

Hard rules > `AGENTS.md` > this contract > task instructions.

## 2. Verified baseline (code, HEAD `7fd1d08`)

| Item | Current reality |
|---|---|
| Public `trades` channel | `TradeStream` subscribes one public trade feed per coin; `DefaultMaxCoins=300`; comment records universe ~234. |
| `trades` payload | `WsTrade.users` is `[buyer, seller]`; confirmed by official docs and `parseTradeFrame`/`parseTradeFillFrame`. |
| `TradeStream.onFills` | Exists and is wired to `WSActivityService`; that service filters by `ActivityHub.IsWatched` = browser subscribers only, not notify targets. |
| User WS feeds | `UserStream` currently sends `userFills` + `orderUpdates`; only 2 feeds. |
| 4-feed constant | `WalletSubscriptionSet` lists `userFills/orderUpdates/userFundings/userNonFundingLedgerUpdates` but is not used by `UserStream`. |
| Subscribe ack | `Subscribe` sends frames, returns `nil`, and does not wait for ack. |
| Error frame | `TradeStream` logs `channel:"error"`; `UserStream.dispatch` ignores it. |
| Watcher state | `WatcherManager.bootstrap` ignores `Subscribe` error and can set `ConnLive` without ack. |
| Subscription total | No aggregate counter or startup budget check below 1000. |
| Telegram wallet cap | `telegram_max_wallets_per_user` default `50`, range 1..1000; this is a per-user group cap, not a WS user cap. |
| Priority group | Does not exist yet. |

## 3. Definitions

- **Notify watched set**: distinct `(venue_id, wallet_address)` from `trader_group_members` + `trader_follows` where notification is enabled and the owner has an active Telegram binding. This is the set used by `WatchedWallets`.
- **Priority wallet**: a wallet selected for user-specific `userFills` + `orderUpdates` feeds. Priority count is `P`.
- **Public fill path**: detection from `trades` for every notify-watched wallet; fill detail comes from one REST call.
- **Priority path**: direct `userFills`/`orderUpdates` for the priority subset; includes order/cancel/TP-SL.
- **Fill identity**:
  ```text
  fill_key = venue_id | wallet_address | coin | tid | trade_time_ms
  ```
  `tid` alone is not sufficient: Hyperliquid documents `tid` as a 50-bit hash and recommends `(block_time, coin, tid)` for global uniqueness.
- **Notification identity**:
  ```text
  user_id | fill_key
  ```
  One Telegram outbox row per user per fill key. Current `user:<uid>:fill:<tid>` keys are legacy and must not be used for new public-path rows.
- **Exactly once**: at most one successful Telegram delivery per `user_id | fill_key`; duplicates are suppressed by the unique outbox dedup key.
- **Gap**: interval between the last cursor `(trade_time, tid)` and reconnect/bootstrap time.

## 4. Data flow

### 4.1 Public fill path (all notify-watched wallets)

1. `TradeStream.onFills` receives `[]WSTradeFill` from public `trades`.
2. Normalize `Buyer` and `Seller`; skip malformed addresses.
3. If buyer is watched, create hint `{wallet: buyer, tid, coin, trade_time, side: BUY}`.
4. If seller is watched and not self-trade, create hint `{wallet: seller, tid, coin, trade_time, side: SELL}`.
5. Enqueue hints into a per-wallet coalescing map (`1s` window, max 50 fills per job).
6. For each wallet batch, enqueue one REST job to fetch `userFillsByTime`.
7. Filter the REST result to the exact `fill_key`; map to the existing `WalletEvent`/`Intent` shape.
8. Dispatch through the existing `Coalescer` → `Dispatcher` → `telegram_outbox` path.
9. Advance the wallet cursor only after every current target is inserted or dedup-suppressed.

The public path must never create one user-specific subscription per watched wallet.

### 4.2 Priority path

- Priority wallets use exactly two user-specific feeds: `userFills` and `orderUpdates`.
- `userFills` supplies fill details directly (`dir`, `closedPnl`, `fee`, `oid`, `crossed`); it is the preferred source for priority fills.
- `orderUpdates` supplies order placement/cancel/TP-SL state.
- Priority fill notifications use the same `fill_key` and outbox dedup as the public path; the public matcher must not create a duplicate row.
- Priority selection: `P=8`; see §4.5 for ordering.

### 4.3 Browser watchers

- Browser `WalletWatcher` must not create an extra user-specific subscription unless the wallet is in the priority set.
- Non-priority browser wallets receive public-path fill activity; they do not receive order/cancel/TP-SL realtime events.
- This is a known product limitation and must be explicit in the FE-facing contract/limitation section.

### 4.4 Known limitations

- Outside priority: fill notification only; no order/cancel/TP-SL.
- Public-path fill notification waits for one REST enrichment call; latency depends on REST budget.
- No historical market replay; gap recovery is per-wallet REST only.
- If REST cannot return the exact fill after bounded retries, no incomplete notification is sent; the event is counted and logged.

### 4.5 Priority selection (D6 confirmed)

`P = 8`. The priority set is a deterministic prefix of the notify-watched set:

1. Wallets with an active Telegram group alert first:
   - group `notify_enabled = true`;
   - owner has an active `telegram_bindings` row;
   - at least one enabled `group_alerts` row with `notify_telegram = true`.
2. Then remaining notify-watched wallets (follow or group notification with active binding).
3. Within each tier, oldest relationship first:
   - follow: `trader_follows.created_at`;
   - group membership: `trader_group_members.added_at`;
   - use the minimum applicable timestamp.
4. Final tie-breaker: `wallet_address ASC`.

Browser watchers never occupy priority slots. They use the public fill path; they do not create user-specific feeds outside the priority set. The priority set is recomputed on watched-set/binding changes and by the supervisor reconcile; no counter accumulation.

## 5. Schema and migration

### 5.1 New table

```sql
CREATE TABLE IF NOT EXISTS notify_fill_cursor (
    venue_id UUID NOT NULL,
    wallet_address TEXT NOT NULL CHECK (wallet_address = lower(wallet_address)),
    last_trade_time TIMESTAMPTZ NULL,
    last_coin TEXT NULL,
    last_tid BIGINT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);
```

- Small table; no alteration of `trader_wallet_event`, `trader_fill_buffer`, or `trader_trades`.
- Down migration: `DROP TABLE IF EXISTS notify_fill_cursor;`
- No partition needed.
- No retention worker required in Phase 3; cursor rows cascade with registry.

### 5.2 Cursor semantics

- Cursor is per `(venue_id, wallet_address)`, not per user.
- Ordering key: `(last_trade_time, last_coin, last_tid)`.
- On first watch with no cursor: initialize to `max(relationship_start, now - GAP_LOOKBACK)`; no full history.
- On restart: replay from cursor for every notify-watched wallet.
- On normal processing: advance only after all current target outbox inserts commit or are dedup-suppressed.
- If one target insert fails, keep the old cursor and retry; successful targets are protected by outbox dedup.
- If no target currently exists, advance cursor without writing outbox rows.

## 6. Subscription budget

Let:

- `N` = number of public `trades` coin subscriptions.
- `P` = number of priority wallets.
- `F` = user-specific feeds per priority wallet = 2 (`userFills`, `orderUpdates`).
- `TOTAL = N + P * F`.

Rules:

- `P`: **8** (D6 confirmed), hard cap `< 10` user-specific users.
- `N` current observed universe: ~234; existing hard cap `300`.
- `TOTAL` must be `< 1000`; warn at `900`.
- No browser watcher may add user-specific feeds outside the priority set.
- Startup validation must fail startup with a structured error if `TOTAL >= 1000` or `P >= 10` while realtime is enabled; no silent partial subscribe.
- At runtime, if `N` grows and exceeds the configured coin cap, refuse the additional coins, increment a counter, and log; existing subscriptions remain.
- User-specific unique users must be counted once per address even if both feeds are active.
- No code may set `ConnLive` for a feed that has not received a subscription ack.

Current static examples:

| Scenario | N | P | Total |
|---|---:|---:|---:|
| Observed universe, no priority | 234 | 0 | 234 |
| Observed universe, 8 priority | 234 | 8 | 250 |
| Max coin cap, 8 priority | 300 | 8 | 316 |

## 7. Ack, error, reconnect

### 7.1 Public `trades`

- Track state per coin: `pending`, `acknowledged`, `failed`, `rejected`.
- Wait for `channel:"subscriptionResponse"` (or a bounded ack timeout) before marking a coin subscribed.
- `channel:"error"` increments `ws_subscription_errors` and records coin/type; do not mark subscribed.
- Retry rejected/failed coins with capped backoff under the same subscription budget.
- On reconnect, resubscribe exactly the acknowledged coin set; do not duplicate.

### 7.2 Priority user feeds

- `UserStream` must parse `subscriptionResponse`, `error`, and the `userFills` channel.
- `Subscribe` must expose a failure/ack result; `WatcherManager.bootstrap` must not set `ConnLive` on send-only success.
- Failure states: `rejected` (server error), `timeout` (no ack), `transport` (dial/read).
- Count `unique_users` and `priority_subscriptions`; never exceed `P < 10`; `P=8` by contract.

## 8. REST enrichment and weight budget

Every public-path fill needs exact REST data: `dir`, `closedPnl`, `fee`, `oid`, `crossed`, `side`, `startPosition`.

- One `userFillsByTime` call per wallet per coalesced batch; no call per fill hint.
- Coalescing window: `1s`; max fills per batch: `50`. Over-batch hints split into multiple jobs, never dropped.
- The REST call must include `2m` overlap around the hint time to survive timestamp truncation.
- Filter response by `fill_key`; if not found, retry with bounded backoff/overlap; after cap, increment `fill_enrichment_dropped`.
- Never send an incomplete fill (missing `closedPnl`/fee/dir) unless a contract-defined degraded message is approved.
- REST work runs in a bounded queue, not on the WS read goroutine.
- Weight budget: official Hyperliquid REST limit is 1200 weight/min/IP; `userFillsByTime` has weight 20 plus additional weight per 20 returned items.
- Internal budget: `900` weight/min, concurrency `2`, gap lookback `6h`, fill overlap `2m`; queue waits when budget is exhausted.
- `429` must not block the WS loop; requeue with `retry_after` and count.

## 9. Gap backfill

On bootstrap, reconnect, or process restart:

1. Read `notify_fill_cursor` for every notify-watched wallet.
2. If cursor exists, query `userFillsByTime` from `(last_trade_time - overlap)` to now.
3. Filter fills after `(last_trade_time, last_coin, last_tid)`.
4. Map and dispatch through the same path as live fills.
5. Advance cursor after target inserts.
6. If no cursor, initialize from follow/member creation time within the configured max lookback.
7. If gap exceeds max lookback, process the bounded window, set `partial_gap=true`, and log/count; do not replay the whole market.
8. Do not replay public `trades` history; use per-wallet REST only.

Crash safety:

- Outbox dedup makes replay idempotent.
- Cursor must not advance before the target outbox insert; otherwise a crash can lose a notification.
- If cursor advances after outbox and the process crashes before the next fill, replay dedup suppresses duplicates.

## 10. Admin status API

No public API changes. Add admin-only:

`GET /v1/admin/realtime/status`

Response (admin listener, JWT admin):

```json
{
  "enabled": true,
  "coin_subscriptions": 234,
  "priority_wallets": 8,
  "priority_subscriptions": 16,
  "total_subscriptions": 250,
  "subscription_warn": 900,
  "subscription_limit": 1000,
  "notify_watched_wallets": 50,
  "priority_unique_users": 8,
  "last_trade_at": "2026-11-29T10:00:00Z",
  "last_fill_processed_at": "2026-11-29T10:00:01Z",
  "fills_matched_total": 1234,
  "fills_enriched_total": 1200,
  "fills_enrichment_dropped_total": 2,
  "fills_deduped_total": 32,
  "rest_queue_depth": 0,
  "rest_weight_used_1m": 320,
  "rest_429_total": 0,
  "gap_backfills_total": 3,
  "gap_backfill_failures_total": 0,
  "failed_coin_subscriptions": [],
  "failed_priority_wallets": []
}
```

- `/health` and `/ready` unchanged.
- No FE screen is required for Phase 3; admin status is operational.
- Public realtime status/limitation badges, if needed, require a separate public API contract.

## 11. Configuration and feature flags

All defaults are off/safe; production env is not changed by this contract.

| Env | Default | Meaning |
|---|---|---|
| `ARBITRAGE_REALTIME_FILL_NOTIFY_ENABLED` | `false` | master flag; false = current behavior |
| `ARBITRAGE_REALTIME_PRIORITY_WALLETS` | `8` | priority count; must be `<10` |
| `ARBITRAGE_REALTIME_COALESCE_WINDOW` | `1s` | per-wallet REST coalescing |
| `ARBITRAGE_REALTIME_COALESCE_MAX_FILLS` | `50` | max fill hints per REST batch |
| `ARBITRAGE_REALTIME_REST_CONCURRENCY` | `2` | enrichment/gap worker concurrency |
| `ARBITRAGE_REALTIME_REST_WEIGHT_BUDGET` | `900` | per-minute REST weight budget below 1200 |
| `ARBITRAGE_REALTIME_GAP_LOOKBACK` | `6h` | max gap backfill |
| `ARBITRAGE_REALTIME_FILL_REST_OVERLAP` | `2m` | query overlap around cursor/hint |
| `ARBITRAGE_WS_SUBSCRIPTION_WARN` | `900` | warn counter threshold |
| `ARBITRAGE_WS_SUBSCRIPTION_MAX` | `1000` | hard limit |
| `ARBITRAGE_TRADES_COIN_CAP` | `300` | existing `DefaultMaxCoins`; may remain code constant |

Startup validation:

- `0 <= P < 10`; contract value `P=8`.
- `F=2` (`userFills`, `orderUpdates`).
- `N + 2P < 1000`.
- `WARN < MAX <= 1000`.
- invalid config while realtime enabled: fail startup with structured error; never start with a partial/silent subscription set.
- invalid config while realtime disabled: start normally and log that realtime is off.

## 12. Error handling and observability

Required counters/log fields:

- `realtime_enabled`
- `coin_subscriptions`, `priority_wallets`, `priority_subscriptions`, `total_subscriptions`
- `notify_watched_wallets`
- `ws_subscription_ack`, `ws_subscription_errors`, `ws_subscription_timeouts`
- `trades_frames`, `trades_fill_hints`
- `fills_matched`, `fills_enriched`, `fills_dropped`, `fills_deduped`
- `rest_queue_depth`, `rest_weight_used_1m`, `rest_429`
- `gap_backfills`, `gap_backfill_failures`
- `last_trade_at`, `last_fill_processed_at`

Logs must not contain full wallet addresses beyond the existing shortened/structured convention; no secrets.

## 13. Test expectations

### Unit

- `parseTradeFrame`/`parseTradeFillFrame`: `users=[buyer,seller]`, invalid rows skipped.
- Fill key builder includes venue, wallet, coin, tid, time.
- Subscription budget calculator: `N`, `P`, `F`, warn/hard limit.
- Ack/error state machine: no `Live` without ack.
- Coalescer: one REST job per wallet batch; no drop on bucket expiry.

### Integration (test DB + fake Telegram sender/WS)

- 50 watched wallets: public trade frames produce one outbox row per user/fill; no per-user subscription.
- Buyer and seller both watched: two targets; self-trade one target.
- Priority wallet: order update and fill; non-priority: fill only.
- REST 429: retries respect `retry_after`; no loss.
- REST returns missing tid: bounded retry then counted drop; no incomplete message.
- Crash between outbox insert and cursor update: replay produces no duplicate.
- Cursor gap: fills from cursor to now delivered once.
- Subscription near 1000: no new subscription; counter/log; existing feeds remain.

### Acceptance (Phase 3)

- 50 simulated watched wallets: every fill produces exactly one notification without per-wallet user subscriptions.
- Near 1000 subscriptions: no extra subscription; warning/counter, no silent failure.
- Close browser / restart process: fills during the gap are backfilled exactly once.
- No production DB/env/migration touched in test.

## 14. Rollout and rollback

1. Implement behind `ARBITRAGE_REALTIME_FILL_NOTIFY_ENABLED=false`.
2. Test DB + fake WS/REST/Telegram gates.
3. Staging/test with a small priority group `P=2`.
4. Human approves production enable; increase `P` stepwise only after counters are clean.
5. Rollback: set flag false; keep `notify_fill_cursor` table dormant; no destructive down migration unless approved.
6. Do not increase canary or change production config in this phase.

## 15. D6 resolution (human confirmed 2026-11-29)

1. Priority count: `8`.
2. Priority ordering: active Telegram group alert first; then remaining notify-watched wallets by oldest follow/membership time; wallet address as final tie-breaker.
3. Browser watchers: do not consume priority slots and do not create user-specific feeds outside the priority set.
4. REST: `900` weight/min, concurrency `2`, gap lookback `6h`, fill overlap `2m`; honor `retry_after` on 429.
5. Coalescing: `1s` window, max `50` fills per REST job.
6. Priority feeds: `userFills + orderUpdates`.

## 16. Version

- v1.0 — Approved, 2026-11-29. Contract frozen; implementation still requires a separate Phase 3 work order.
