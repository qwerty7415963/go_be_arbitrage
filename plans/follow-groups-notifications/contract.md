# Follow ↔ Group Unification & Notification Preferences — Contract v1.0

> **Status:** Approved — v1.2 (v1.0 implemented; v1.1 recorded as-built resolutions of §1.4 D9 / §5.2; v1.2 adds the existing-data backfill in §1.4 D10 / §3.3)
> **Date:** 2026-12-04
> **Canonical:** `go_be_arbitrage/plans/follow-groups-notifications/contract.md`
> **Mirror:** `FE_arbitrage/plans/follow-groups-notifications/contract.md` (byte-identical)
> **Change control:** any change requires human approval + version bump + mirror sync. Workers are read-only on this file.
>
> **Changelog:** v1.1 — resolved the v1.0 contradiction between the fixed liquidation dedup key and the >10% re-arm hysteresis (D9); clarified that deposit/withdrawal events are emitted on transfer ingestion (fetch-scoped), not by a continuous poller. v1.2 — added migration `000053` to backfill pre-existing orphan follows (followed but in no group) into a default `Main` group, closing the gap left by "no backfill". v1.3 — a member-level follow mute now also gates group Telegram delivery for that wallet.

## 1. Scope & precedence

Hard rules > `AGENTS.md` > this contract > task instructions.

### 1.1 Goal

1. **Follow always belongs to a group.** Remove the concept of an independent follow. When a user follows a wallet, the follow is created together with a group membership (atomic). The UI always shows a group selector on follow (default: the user's default group).
2. **Every user has a default group `Main`.** Seeded at registration; lazily ensured on follow for pre-existing users. Groups can be renamed/deleted freely, but a user must always keep at least one group (deleting the last group is rejected).
3. **Per-user notification preferences.** Add global per-type toggles — Liquidation warnings, Order & algo fills, Deposits & withdrawals — that actually gate which Telegram notifications the notify pipeline sends.
4. **Settings page refactor.** Restructure the Settings page into tabs (Preferences + Alerts only). Move Telegram connection into the Alerts tab and add the per-type notification toggles there.

### 1.2 In scope

- DB migration: `user_notification_preferences` table.
- DB migration: `000053` backfill of pre-existing orphan follows into a default `Main` group (see §3.3).
- Seed `Main` group at registration (email + web3) and lazy-ensure on follow.
- Follow endpoints accept an optional `group_id`; follow + membership created atomically.
- `DELETE /v1/trader-groups/:id` rejects deletion of the user's last group.
- `GET/PATCH /v1/notification-preferences` endpoints.
- Notify pipeline: category mapping + per-user preference filtering before Telegram enqueue; new `liquidation_warning`, `deposit`, `withdrawal` intents + their event emission.
- FE: Settings tabs (Preferences/Alerts), Telegram connection relocated to Alerts, per-type notification toggles; follow group-selector dialog on all follow entry points.
- Swagger, TESTPLAN, test-cases, unit/handler/integration/e2e updates.

### 1.3 Out of scope

- **Discord connection** (explicitly dropped).
- Other Settings tabs from the reference screenshot: Sounds, Quick Trade, News, Security (only Preferences + Alerts are built).
- In-app (non-Telegram) delivery of follow notifications — preferences gate Telegram delivery only.
- Backfilling groups for existing users who have neither follows nor groups (nothing to attach; lazy-create on first follow covers future use).
- Group membership changes on unfollow: unfollow keeps the wallet in its groups (unchanged).
- Changes to group-level alerts (`group_alerts`) and their `notify_in_app`/`notify_telegram` semantics.

### 1.4 Decisions

| ID | Decision |
|----|----------|
| D1 | Follow is never independent: creating a follow always also adds the wallet to a group, in one transaction. |
| D2 | The default group is named `Main` and is created at registration (email + web3). There is **no** `is_default`/`is_main` flag — `Main` is just the first group; it can be renamed/deleted like any group. |
| D3 | `group_id` on the follow endpoint is **optional**. Omitted → use the user's default group = earliest-created group; if the user has no group, create `Main` first (lazy-ensure). |
| D4 | A user must always have ≥1 group. `DELETE /v1/trader-groups/:id` returns `GROUP-004` when the target is the user's only group. |
| D5 | Notification preference defaults are all `true` (opt-out). |
| D6 | Preferences gate **Telegram outbox delivery** only; the watcher still watches all watched wallets regardless of preferences. |
| D7 | Category → intent mapping is fixed (see §5.1). |
| D8 | Liquidation warning threshold: `distance_to_liquidation_pct <= 5.0`, re-armed with 5pt hysteresis (re-arm when `> 10.0`). |
| D9 | Because the outbox dedup key is permanently unique, a fixed liquidation key cannot re-fire after re-arm. Resolution: the first approach uses the exact key `user:<id>:liq:<coin>:<side>`; each re-armed approach (generation `g>0`) uses `user:<id>:liq:<coin>:<side>:g<n>`. Hysteresis state is in-memory per process (documented limitation). |
| D10 | Existing data is migrated, not left orphaned: migration `000053` gives every user with follows (but no group) a `Main` group and attaches every follow that is in none of the user's groups to that user's earliest-created group (idempotent). This is a one-time backfill; lazy-ensure still covers future follows. |
| D11 | Per-member mute: `trader_follows.notify_enabled = FALSE` suppresses **both** follow and group Telegram delivery for that wallet, even when `trader_groups.notify_enabled = TRUE`. The group-level toggle still gates all members. |

## 2. API contract

All routes JWT-gated (parity with existing follow/group/telegram routes).

### 2.1 Notification preferences

**`GET /v1/notification-preferences`**

Response `200`:

```json
{
  "success": true,
  "data": {
    "liquidation_warnings": true,
    "order_algo_fills": true,
    "deposits_withdrawals": true,
    "updated_at": "2026-12-04T00:00:00Z"
  }
}
```

Semantics: on first access the row is created with defaults (all `true`). Returns the current row.

**`PATCH /v1/notification-preferences`**

Request (partial, at least one field):

```json
{ "liquidation_warnings": false }
```

Response `200`:

```json
{ "success": true, "data": { "liquidation_warnings": false, "order_algo_fills": true, "deposits_withdrawals": true, "updated_at": "..." } }
```

- Unknown fields are ignored. Invalid boolean → `400` validation error.
- Upserts the row if absent.

### 2.2 Follow endpoints (group-aware)

**`POST /v1/trader-follows`** (bulk follow)

Request adds `group_id`:

```json
{
  "wallets": [ { "venue": "hyperliquid", "wallet_address": "0x…" } ],
  "notify_enabled": true,
  "group_id": "<uuid>"        // optional, see D3
}
```

- `group_id` must be owned by the caller: not found → `GROUP-001`; not owned → `GROUP-003`.
- For each wallet: create/upsert follow (existing behavior) **and** insert into `trader_group_members` for the resolved group, in the same transaction.
- Response unchanged: `{ "success": true, "data": { "followed": N, "skipped": M } }`.
- `skipped` semantics unchanged (already-followed wallet) — but membership is still ensured for the resolved group.

**`PUT /v1/trader-follows/:venue/:address`** (single follow)

Request body now accepts `group_id` alongside `notify_enabled`:

```json
{ "notify_enabled": true, "group_id": "<uuid>" }
```

Semantics identical to bulk for that one wallet.

`DELETE /v1/trader-follows` / `DELETE /v1/trader-follows/:venue/:address` / `PATCH /v1/trader-follows/:venue/:address/preferences` are **unchanged** (unfollow does not remove group membership).

### 2.3 Group delete guard

**`DELETE /v1/trader-groups/:id`**

- If the caller owns exactly one group and this is it → `409` with code `GROUP-004` (`cannot delete last group`).
- Otherwise unchanged.

New error constant in `internal/domain`: `ErrCodeGroupLast ErrorCode = "GROUP-004"`.

### 2.4 Telegram status

`GET /v1/telegram/status` is **unchanged**. `groups_enabled` keeps its current meaning (count of `notify_enabled` groups). The FE "TELEGRAM ONLY" badge is derived from `connected` (only Telegram channel exists; Discord is out of scope).

### 2.5 Swagger

`swag init -g cmd/server/main.go -o docs` after handler/model changes.

## 3. Data model & migration

### 3.1 Migration `000052_notification_preferences`

Up:

```sql
CREATE TABLE IF NOT EXISTS user_notification_preferences (
    user_id              UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    liquidation_warnings BOOLEAN NOT NULL DEFAULT TRUE,
    order_algo_fills     BOOLEAN NOT NULL DEFAULT TRUE,
    deposits_withdrawals BOOLEAN NOT NULL DEFAULT TRUE,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

Down:

```sql
DROP TABLE IF EXISTS user_notification_preferences;
```

No destructive data; down is safe.

### 3.2 Default `Main` group seeding (code, no group migration)

- Email registration (`internal/auth/service.go` `Register`) and web3 registration (`internal/auth/web3.go` `Verify`) create the `Main` group for the new user immediately after the user row is created (best-effort within the registration transaction where possible; a failed seed must not fail registration — wrap in a transaction or swallow a seed error).
- Lazy-ensure (D3) inside the follow repository: if the resolved `group_id` is empty and the user has no group, insert `Main` first.
- **Existing data is backfilled by migration `000053` (§3.3)**, not solely by lazy-ensure (lazy-ensure only runs on new follows and would leave pre-existing orphan follows violating the invariant).

### 3.3 Migration `000053_backfill_follow_groups` (existing data)

Up (idempotent, data-only):

```sql
-- (1) Users who have follows but no group get a default "Main" group.
INSERT INTO trader_groups (user_id, name, description)
SELECT DISTINCT f.user_id, 'Main', ''
FROM trader_follows f
WHERE NOT EXISTS (SELECT 1 FROM trader_groups g WHERE g.user_id = f.user_id);

-- (2) Attach every follow that is in none of the user's groups to the
--     user's earliest-created group.
INSERT INTO trader_group_members (group_id, venue_id, wallet_address, added_at, updated_at)
SELECT dg.id, f.venue_id, f.wallet_address, NOW(), NOW()
FROM trader_follows f
JOIN LATERAL (
    SELECT g.id FROM trader_groups g WHERE g.user_id = f.user_id
    ORDER BY g.created_at ASC, g.id ASC LIMIT 1
) AS dg ON TRUE
WHERE NOT EXISTS (
    SELECT 1 FROM trader_group_members m
    JOIN trader_groups g2 ON g2.id = m.group_id
    WHERE g2.user_id = f.user_id
      AND m.venue_id = f.venue_id
      AND m.wallet_address = f.wallet_address
)
ON CONFLICT (group_id, venue_id, wallet_address) DO NOTHING;
```

Down: no-op (`SELECT 1;`) — data backfill is not reversible without losing provenance.

Note: the `UNIQUE(user_id, name)` constraint means `Main` is only inserted for users whose group set is empty, so there is no collision.

## 4. Follow repository changes (BE)

- `Repository.Follow(ctx, userID, items, groupID uuid.UUID)` gains a group resolution step inside the existing transaction:
  1. Resolve `groupID`: if zero, select earliest `trader_groups.id` by `created_at`; if none, insert `Main` and use its id.
  2. After the `trader_follows` upsert, `INSERT INTO trader_group_members (group_id, venue_id, wallet_address, added_at, updated_at) VALUES (…) ON CONFLICT (group_id, venue_id, wallet_address) DO NOTHING`.
- `Store` interface and `Handler` (`Follow`, `FollowOne`) are updated to parse and pass `group_id`.
- `MemberInput` keeps its shape; `group_id` lives at the request top level (not per-member).

## 5. Notify pipeline semantics

### 5.1 Category → intent mapping

| Preference | Intent kinds |
|------------|--------------|
| `order_algo_fills` | `limit_placed`, `close_limit_placed`, `tp_placed`, `sl_placed`, `order_canceled`, `position_opened`, `position_closed` |
| `liquidation_warnings` | `liquidation_warning` (new) |
| `deposits_withdrawals` | `deposit`, `withdrawal` (new) |

### 5.2 New intents + event emission

- **`liquidation_warning`** — emitted from position snapshots (`EvtPositionUpdated`) when a position's distance-to-liquidation `|mark − liq| / |mark| × 100` falls to `<= 5.0` (D8). Data: `coin`, `side`, `size`, `entry_price`, `mark_price`, `liquidation_price`, `distance`. Dedup: first approach uses `user:<id>:liq:<coin>:<side>`; re-armed approaches use `:g<n>` (D9). Hysteresis re-arms when distance rises `> 10.0`.
- **`deposit` / `withdrawal`** — emitted from the transfer ingestion path (`Service.Transfers`, the source backing `/v1/traders/:address/transfers`) when newly fetched ledger data contains transfers. `deposit` when `is_deposit = true`, else `withdrawal`. Data: `coin`/`token`, `amount`, `usdc_value`, `time`, `hash`. Dedup key `user:<id>:transfer:<hash>` so repeated fetches never double-send. Limitation: emission is fetch-scoped (fires when transfers for a wallet are fetched), not a continuous poller.

### 5.3 Filtering

- `dispatchCoalesced` (or `Dispatch`) resolves the target user's preferences (new `Repository.NotificationPreferences(ctx, userID)` returning the 3 bools, defaults `true` when no row) and skips enqueueing the Telegram outbox row when the intent's category is disabled.
- `TargetsForWallet` group rows require `COALESCE(trader_follows.notify_enabled, TRUE) = TRUE`, so a muted member receives no group Telegram alerts.
- `WatchedWallets` and `WatchedWalletDetails` apply the same group-membership filter, so a muted member is not watched for Telegram delivery; the group-level `notify_enabled` still gates all members.

## 6. FE behavior

### 6.1 Settings page (`settings/page.tsx`)

- Replace the single-column layout with a **tab bar** containing exactly two tabs: **Preferences** and **Alerts** (the other four screenshot tabs are out of scope and not rendered).
- **Preferences tab**: existing Theme toggle (keep the existing `settings`/`common` translation keys). Telegram language/locale setting optional; not required.
- **Alerts tab**:
  - **Connections** section: move the existing Telegram connect/status/disconnect/re-link UI here (unchanged logic, keys under `notifications`). Render the "Your account" row with a `TELEGRAM ONLY` badge derived from `telegram status.connected`.
  - **Notifications** section: three toggles bound to the notification preferences endpoint — Liquidation warnings, Order and algo fills, Deposits and withdrawals. Toggling PATCHes the preference; disabled while the mutation is pending or when unauthenticated.

### 6.2 Notification preferences plumbing

- New `src/services/notification-preferences.ts`: `getNotificationPreferences()` and `updateNotificationPreferences(input)`.
- New hook `src/hooks/use-notification-preferences.ts` with `useNotificationPreferences` (query) + `useUpdateNotificationPreferences` (mutation, invalidating the query).
- Type `NotificationPreferences` in `src/types/trader.ts` (or a new type file): `{ liquidation_warnings: boolean; order_algo_fills: boolean; deposits_withdrawals: boolean; updated_at?: string }`.

### 6.3 Follow group selector

- On **follow** (not-followed state), opening follow must present a **group-selector dialog** instead of immediately mutating:
  - Lists the user's groups (radio list, reuse `listTraderGroups`). Preselect the first group; if the wallet is already in ≥1 group, preselect the first of those.
  - Inline "create new group" (reuse `createTraderGroup`). Default label: `Main`.
  - Confirm → call follow with the selected `group_id`.
- Apply this to every follow entry point:
  - Wallet detail header (`client-detail-page.tsx` → `WalletStatementHeader`).
  - Scanner bulk follow (`traders/page.tsx` via `useFollowMutations`).
  - Group detail follow (`groups/[groupId]/page.tsx`).
  - `AddToTraderGroupModal`: its "Also follow these wallets" path must pass the modal's selected `group_id` to follow (follow now targets that group). The checkbox label may stay, but follow is no longer group-less.
- Unfollow flow is unchanged (no group removal).

### 6.4 Services/hooks/types

- `followWallets(wallets, notifyEnabled?, groupId?)` and `followWallet(venue, wallet, notifyEnabled?, groupId?)` gain an optional `groupId`; body includes `group_id` when provided.
- `useWalletFollowActions.follow` and `useFollowMutations.follow` accept and forward `groupId`.
- `follow` mutation onSuccess keeps invalidating `['trader-groups']` (membership changed).

### 6.5 i18n

- Add keys under `settings` and `notifications` (en + vi) for: tab labels (`preferencesTab`, `alertsTab`), connection section title, `telegramOnly` badge, the three notification toggle labels + descriptions, group selector dialog labels (`chooseGroup`, `createNewGroup`, `confirm`), and error text for `GROUP-004` (last group).

## 7. Edge cases & errors

- **No group yet** (pre-existing user): follow without `group_id` creates `Main` then adds membership (lazy-ensure).
- **Invalid/foreign `group_id`** on follow: `GROUP-001` (not found) / `GROUP-003` (not owned); no follow is created.
- **Delete last group**: `409 GROUP-004`; FE disables the delete action for the last group and surfaces the error otherwise.
- **Preferences absent**: `GET` and filter both fall back to all-`true`.
- **All preferences off**: user is still watched, but no Telegram outbox rows are enqueued for them.
- **Liquidation hysteresis**: a position hovering at the threshold emits exactly one warning per approach, re-armed after crossing `> 10%`.
- **Unfollow keeps group membership**: unchanged; `in_groups` continues to be derived read-only.
- **`not_in_groups` follow filter** becomes effectively empty because every follow is now in ≥1 group (behavioral note; filter is left in place).

## 8. Testing requirements

Tier: **L2** (new feature; migrations + auth + notify concurrency flagged for risk review).

### BE

- Unit: group resolution (explicit / default / lazy-create `Main`); category mapping; preference filtering; liquidation threshold + hysteresis; delete-last-group rejection.
- Handler: `GET/PATCH /v1/notification-preferences` (defaults, partial patch, invalid body); `POST/PUT` follow with `group_id` (valid, missing, foreign, none→lazy create); `DELETE` group last-group `GROUP-004`.
- Integration: migration up/down (incl. `000053` backfill: orphan follow → `Main` group, idempotent); follow+membership atomicity (rollback on failure); preferences upsert; seed-on-register creates `Main`.
- E2E: register → `Main` exists; follow with selector → membership + follow; delete all but one → last delete rejected; toggling a preference stops that category of Telegram outbox.
- Update `docs/TESTPLAN.md`; regenerate swagger.

### FE

- Unit: settings tab render (only Preferences/Alerts); notification toggle wiring; group selector preselect logic; follow service sends `group_id`.
- E2E: Settings → Alerts → toggles persist; follow from wallet header opens selector and follows into the chosen group.
- Update `docs/test-cases.md`.

## 9. Acceptance criteria

- Follow always creates a group membership atomically; no group-less follow path remains in FE or BE.
- New users get a `Main` group at registration; pre-existing orphan follows are backfilled into a `Main` group by migration `000053` (and future follows are covered by lazy-ensure).
- Deleting the last group returns `GROUP-004` and is blocked in the FE.
- `user_notification_preferences` exists with defaults all `true`; GET/PATCH round-trips; the notify pipeline skips disabled categories.
- A muted member (`trader_follows.notify_enabled = FALSE`) receives no follow or group Telegram alerts even when the group's `notify_enabled = TRUE`; re-enabling resumes delivery.
- Settings renders Preferences + Alerts tabs; Telegram connection lives under Alerts; three per-type toggles persist and gate real notifications.
- `go vet`, targeted tests per tier, `pnpm type-check`, and relevant E2E pass.

## 10. Rollout & rollback

- Migration is additive (new table); down migration drops it without data loss elsewhere.
- `Main` seed is code-only (registration + lazy-ensure); rolling back code removes future seeding but does not delete existing groups.
- Follow semantics change is forward-compatible (optional `group_id`); older FE clients that omit `group_id` still follow into the default group.
- No feature flag.
