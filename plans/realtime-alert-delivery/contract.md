# Realtime Alert Delivery — Phase 3 Contract v1.1

> **Status:** Approved — v1.1  
> **Date:** 2026-12-02  
> **Canonical:** `go_be_arbitrage/plans/realtime-alert-delivery/contract.md`  
> **Mirror:** `FE_arbitrage/plans/realtime-alert-delivery/contract.md` (byte-identical)  
> **Change control:** any change requires human approval + version bump + mirror sync. Workers are read-only on this file.  
> **Implementation gate:** v1.1 is approved; implementation is authorized by the Phase 3 v1.1 work order.

## 1. Scope & precedence

### 1.1 Goal

Deliver **live** fill notifications for all followed/group wallets without one user-specific Hyperliquid WebSocket subscription per wallet. Reserve the small user-specific subscription budget for order/cancel/TP-SL visibility on a priority subset.

Realtime fill notify is **always on** for every environment. There is no `ARBITRAGE_REALTIME_FILL_NOTIFY_ENABLED` feature flag.

### 1.2 In scope

- Public `trades` WS detection using `users: [buyer, seller]`.
- Notify watched-set matching for group/follow Telegram targets.
- One REST enrichment per wallet per coalesced fill batch.
- Live-only fill delivery: no historical replay and no downtime gap recovery.
- Priority user-subscription group for `userFills` + `orderUpdates`.
- Subscription budget, ack/error detection, counters, and admin status.
- Ignore `userFills` snapshots so subscribing/reconnecting does not emit old fills.
- Always-on configuration with no fill-notify feature flag.

### 1.3 Out of scope

- No changes to scanner ranking, ROI, group analytics, period metrics, or equity.
- No new public API; no new FE screen.
- No replacement of the group-alert evaluator. Group threshold/event alerts remain DB-driven.
- No order/cancel/TP-SL notifications for wallets outside the priority group.
- No gap backfill, cursor table, or historical notification replay.
- No recovery of fills that happened while the notifier was down.
- No increase of `ARBITRAGE_INCREMENTAL_CANARY_PERCENT`.

### 1.4 Dependencies

- An active Telegram binding is required for a user to receive Telegram messages.
- Telegram bot token and username must be configured for the notifier to start.
- The Hyperliquid live client must be available to build the realtime matcher.
- Phase 1 alert watermark/outbox correctness and Phase 2 outbox retry/dead-letter semantics remain prerequisites for production.

### 1.5 Precedence

Hard rules > `AGENTS.md` > this contract > task instructions.

## 2. Verified baseline (code, HEAD `7fd1d08`)

| Item | Current reality |
|---|---|
| Public `trades` channel | `TradeStream` subscribes one public trade feed per coin; `DefaultMaxCoins=300`; comment records universe ~234. |
| `trades` payload | `WsTrade.users` is `[buyer, seller]`; confirmed by official docs and `parseTradeFrame`/`parseTradeFillFrame`. |
| `TradeStream.onFills` | Exists and is wired to `WSActivityService`; that service filters by `ActivityHub.IsWatched` = browser subscribers only, not notify targets. |
| User WS feeds | `UserStream` sends `userFills` + `orderUpdates`; only 2 feeds. |
| Subscription ack | `Subscribe` sends frames and waits within the configured ack timeout. |
| Error frame | `TradeStream` logs `channel:"error"`; `UserStream.dispatch` ignores it. |
| Watcher state | `WatcherManager.bootstrap` can set `ConnLive` without a successful ack. |
| Subscription total | No aggregate counter or startup budget check below 1000. |
| Telegram wallet cap | `telegram_max_wallets_per_user` default `50`, range 1..1000; this is a per-user group cap, not a WS user cap. |
| Priority group | Exists (`internal/realtime/priority.go`); `P=8`. |
| Historical gap implementation | Removed in v1.1; legacy `notify_fill_cursor` table is dropped. |

## 3. Definitions

- **Notify watched set**: distinct `(venue_id, wallet_address)` from `trader_group_members` + `trader_follows` where notification is enabled and the owner has an active Telegram binding. This is the set used by `WatchedWallets`.
- **Priority wallet**: a wallet selected for user-specific `userFills` + `orderUpdates` feeds. Priority count is `P`.
- **Public fill path**: detection from `trades` for every notify-watched wallet; fill detail comes from one REST call.
- **Priority path**: direct `userFills`/`orderUpdates` for the priority subset; includes order/cancel/TP-SL.
- **Live-only**: only fills observed after the matcher starts are delivered. Startup, restart, and resubscribe do not query or replay historical fills.
- **Fill identity**:
  ```text
  fill_key = venue_id | wallet_address | coin | tid | trade_time_ms
  ```
  `tid` alone is not sufficient: Hyperliquid documents `tid` as a 50-bit hash and recommends `(block_time, coin, tid)` for global uniqueness.
- **Notification identity**:
  ```text
  user_id | fill_key
  ```
  One Telegram outbox row per user per fill key.
- **Exactly once**: at most one successful Telegram delivery per `user_id | fill_key`; duplicates are suppressed by the unique outbox dedup key.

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
9. Do not persist or advance a fill cursor. Every live batch is independent.

The public path must never create one user-specific subscription per watched wallet.

### 4.2 Priority path

- Priority wallets use exactly two user-specific feeds: `userFills` and `orderUpdates`.
- `userFills` supplies fill details directly (`dir`, `closedPnl`, `fee`, `oid`, `crossed`); it is the preferred source for priority fills.
- `orderUpdates` supplies live order placement/cancel/TP-SL state.
- Priority fill notifications use the same `fill_key` and outbox dedup as the public path; the public matcher must not create a duplicate row.
- Priority selection: `P=8`; see §4.6 for ordering.

### 4.3 Snapshot handling

- `userFills` frames with `isSnapshot=true` are ignored for both browser fan-out and Telegram notify.
- Browser bootstrap continues to use the REST snapshot (`wallet.bootstrap.*`), which is not a notify event.
- Reconnect/resubscribe snapshots are also ignored; fills missed while disconnected are not recovered.
- `orderUpdates` must not emit historical notifications. If the upstream sends an initial snapshot, the implementation must filter it before it reaches the notifier.

### 4.4 Browser watchers

- Browser `WalletWatcher` must not create an extra user-specific subscription unless the wallet is in the priority set.
- Non-priority browser wallets receive public-path fill activity; they do not receive order/cancel/TP-SL realtime events.
- This is a known product limitation and must be explicit in the FE-facing contract/limitation section.

### 4.5 Known limitations

- Outside priority: fill notification only; no order/cancel/TP-SL.
- Public-path fill notification waits for one REST enrichment call; latency depends on REST budget.
- No historical market replay. Fills during server downtime are **lost** and are not backfilled.
- If REST cannot return the exact fill after bounded retries, no incomplete notification is sent; the event is counted and logged.
- A fill that occurs immediately before a user follows/enables notify can still be delivered if the target set is evaluated after the follow commit. The window is bounded by the coalescing window plus REST enrichment latency.
- Multiple users may follow the same wallet at different times; later followers receive only fills observed after they become an active target.

### 4.6 Priority selection (D6 confirmed)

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

### 5.1 No cursor table

- Realtime fill delivery is live-only. No `notify_fill_cursor` table is used.
- Add migration `000047_drop_notify_fill_cursor`:
  ```sql
  -- up
  DROP TABLE IF EXISTS notify_fill_cursor;

  -- down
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
  CREATE INDEX IF NOT EXISTS idx_notify_fill_cursor_updated
      ON notify_fill_cursor (updated_at);
  ```
- Do not edit migration `000045`; it remains historical. `000047` drops its table for new deployments.
- Down migration exists only for rollback; it does not restore old cursor rows.

### 5.2 No historical seeding

- No startup seeding, cursor initialization, or relationship-based lookback.
- A user who follows/enables notify starts receiving only live fills from that point onward.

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
- Startup validation must fail startup with a structured error if `TOTAL >= 1000` or `P >= 10`; no silent partial subscribe.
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
- On reconnect, user feeds may send a new `userFills` snapshot; ignore it per §4.3.

## 8. REST enrichment and weight budget

Every public-path fill needs exact REST data: `dir`, `closedPnl`, `fee`, `oid`, `crossed`, `side`, `startPosition`.

- One `userFillsByTime` call per wallet per coalesced batch; no call per fill hint.
- Coalescing window: `1s`; max fills per batch: `50`. Over-batch hints split into multiple jobs, never dropped.
- The REST call must include `2m` overlap around the hint time to survive timestamp truncation.
- Filter response by `fill_key`; if not found, retry with bounded backoff/overlap; after cap, increment `fill_enrichment_dropped`.
- Never send an incomplete fill (missing `closedPnl`/fee/dir) unless a contract-defined degraded message is approved.
- REST work runs in a bounded queue, not on the WS read goroutine.
- Weight budget: official Hyperliquid REST limit is 1200 weight/min/IP; `userFillsByTime` has weight 20 plus additional weight per 20 returned items.
- Internal budget: `900` weight/min, concurrency `2`, fill overlap `2m`; queue waits when budget is exhausted.
- `429` must not block the WS loop; requeue with `retry_after` and count.

## 9. No gap recovery

Realtime fill delivery intentionally has no gap recovery.

1. Matcher startup does not read a cursor and does not query historical fills.
2. Matcher restart does not query fills that happened while the process was down.
3. Reconnect does not replay missed public trades.
4. No `notify_fill_cursor` table, no `GAP_LOOKBACK`, no partial-gap state.
5. Fills missed during downtime are dropped; this is an accepted product limitation.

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
  "last_trade_at": "2026-12-02T10:00:00Z",
  "last_fill_processed_at": "2026-12-02T10:00:01Z",
  "fills_matched_total": 1234,
  "fills_enriched_total": 1200,
  "fills_enrichment_dropped_total": 2,
  "fills_deduped_total": 32,
  "rest_queue_depth": 0,
  "rest_weight_used_1m": 320,
  "rest_429_total": 0,
  "failed_coin_subscriptions": [],
  "failed_priority_wallets": []
}
```

- `/health` and `/ready` unchanged.
- No FE screen is required; admin status is operational.
- Gap counters are removed in v1.1.

## 11. Configuration and feature flags

Realtime fill notify is always on. There is no fill-notify master flag.

| Env | Default | Meaning |
|---|---|---|
| `ARBITRAGE_REALTIME_PRIORITY_WALLETS` | `8` | priority count; must be `<10` |
| `ARBITRAGE_REALTIME_COALESCE_WINDOW` | `1s` | per-wallet REST coalescing |
| `ARBITRAGE_REALTIME_COALESCE_MAX_FILLS` | `50` | max fill hints per REST batch |
| `ARBITRAGE_REALTIME_REST_CONCURRENCY` | `2` | enrichment worker concurrency |
| `ARBITRAGE_REALTIME_REST_WEIGHT_BUDGET` | `900` | per-minute REST weight budget below 1200 |
| `ARBITRAGE_REALTIME_FILL_REST_OVERLAP` | `2m` | query overlap around a live fill hint |
| `ARBITRAGE_WS_SUBSCRIPTION_WARN` | `900` | warn counter threshold |
| `ARBITRAGE_WS_SUBSCRIPTION_MAX` | `1000` | hard limit |
| `ARBITRAGE_TRADES_COIN_CAP` | `300` | existing `DefaultMaxCoins`; may remain code constant |

Removed in v1.1:

- `ARBITRAGE_REALTIME_FILL_NOTIFY_ENABLED`
- `ARBITRAGE_REALTIME_GAP_LOOKBACK`

Startup validation:

- `0 <= P < 10`; contract value `P=8`.
- `F=2` (`userFills`, `orderUpdates`).
- `N + 2P < 1000`.
- `WARN < MAX <= 1000`.
- Invalid realtime config fails startup with a structured error.
- If Telegram bot credentials are missing, the notifier does not start and startup logs a warning; the rest of the app still starts.

## 12. Error handling and observability

Required counters/log fields:

- `realtime_enabled`
- `coin_subscriptions`, `priority_wallets`, `priority_subscriptions`, `total_subscriptions`
- `notify_watched_wallets`
- `ws_subscription_ack`, `ws_subscription_errors`, `ws_subscription_timeouts`
- `trades_frames`, `trades_fill_hints`
- `fills_matched`, `fills_enriched`, `fills_dropped`, `fills_deduped`
- `rest_queue_depth`, `rest_weight_used_1m`, `rest_429`
- `last_trade_at`, `last_fill_processed_at`
- `userfills_snapshots_ignored`

Logs must not contain full wallet addresses beyond the existing shortened/structured convention; no secrets.

## 13. Test expectations

### Unit

- `parseTradeFrame`/`parseTradeFillFrame`: `users=[buyer,seller]`, invalid rows skipped.
- Fill key builder includes venue, wallet, coin, tid, time.
- Subscription budget calculator: `N`, `P`, `F`, warn/hard limit.
- Ack/error state machine: no `Live` without ack.
- Coalescer: one REST job per wallet batch; no drop on bucket expiry.
- `userFills` with `isSnapshot=true` emits no fill to sinks; live frame still emits.
- Matcher startup performs no historical REST query.
- Matcher live batch dispatches exactly the hinted fill; no cursor read/write.

### Integration (test DB + fake Telegram sender/WS)

- 50 watched wallets: public trade frames produce one outbox row per user/fill; no per-user subscription.
- Buyer and seller both watched: two targets; self-trade one target.
- Priority wallet: order update and fill; non-priority: fill only.
- Follow after matcher start: only fills observed after the follow produce outbox rows.
- Restart with existing follow: no outbox rows for fills that happened while the process was down.
- `userFills` snapshot on subscribe/reconnect: no outbox rows.
- REST 429: retries respect `retry_after`; no loss.
- REST returns missing tid: bounded retry then counted drop; no incomplete message.
- Subscription near 1000: no new subscription; counter/log; existing feeds remain.
- Migration `000047` up/down: table dropped and recreated.

### Acceptance (Phase 3 v1.1)

- 50 simulated watched wallets: every live fill produces exactly one notification without per-wallet user subscriptions.
- No notification is produced for historical fills at startup or after restart.
- Follow a wallet mid-run: only subsequent fills notify.
- Near 1000 subscriptions: no extra subscription; warning/counter, no silent failure.
- Downtime gaps are not replayed; this is documented and accepted.

## 14. Rollout and rollback

1. Deploy v1.1 with realtime notify always on.
2. Test DB + fake WS/REST/Telegram gates.
3. Staging/test with a small priority group `P=2`.
4. Human approves production enable; increase `P` stepwise only after counters are clean.
5. Rollback: revert the v1.1 code/migration; there is no fill-notify runtime flag.
6. Emergency stop: remove Telegram bot credentials and restart (notifier does not start).

## 15. D6 resolution (updated 2026-12-02)

1. Priority count: `8`.
2. Priority ordering: active Telegram group alert first; then remaining notify-watched wallets by oldest follow/membership time; wallet address as final tie-breaker.
3. Browser watchers: do not consume priority slots and do not create user-specific feeds outside the priority set.
4. REST: `900` weight/min, concurrency `2`, fill overlap `2m`; honor `retry_after` on 429.
5. Coalescing: `1s` window, max `50` fills per REST job.
6. Priority feeds: `userFills + orderUpdates`.
7. No gap recovery, no cursor table, no historical replay.
8. Realtime fill notify is always on; no master feature flag.

## 16. Version

- v1.0 — Approved, 2026-11-29. Initial signed contract.
- v1.1 — Approved, 2026-12-02. Always-on; remove feature flag, gap backfill, and `notify_fill_cursor`; ignore `userFills` snapshots; live-only delivery.
