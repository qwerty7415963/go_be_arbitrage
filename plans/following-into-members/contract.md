# Following ↔ Group Members Unification — Contract v1.0

> **Status:** Approved — v1.0
> **Date:** 2026-12-07
> **Canonical:** `go_be_arbitrage/plans/following-into-members/contract.md`
> **Mirror:** `FE_arbitrage/plans/following-into-members/contract.md` (byte-identical)
> **Change control:** any change requires human approval + version bump + mirror sync.

## 1. Goal

- The Watchlist (`/groups`) drops the global **Following** tab; the group **Members** tab becomes the per-group following management surface.
- Restore the bidirectional invariant:
  - **membership ⇒ follow**: adding a wallet to a group always follows it.
  - **follow ⇒ membership**: a follow only exists while the wallet belongs to ≥1 of the user's groups.
- "Unfollow in group A" removes the wallet from **group A only**; if it belongs to other groups it stays there and stays followed. If A was the last group, the follow is deleted.

## 2. Decisions

| ID | Decision |
|----|----------|
| D1 | `AddMembers` upserts the follow together with the membership in one transaction. Existing follows keep their notify/alias. |
| D2 | `RemoveMembers` deletes the follow only when the wallet is no longer a member of any of the user's groups. |
| D3 | Global unfollow (`DELETE /v1/trader-follows`, `DELETE /v1/trader-follows/:venue/:address`) stops following entirely: deletes the follow **and** removes the wallet from all of the user's groups, emitting membership removal events. |
| D4 | `GET /v1/trader-groups/:id/members` exposes `notify_enabled`. `is_followed` stays for compatibility (always true after backfill/enforcement). |
| D5 | Add-to-group no longer offers an optional "also follow" toggle; following is implicit. |
| D6 | Existing data is backfilled by migration `000055`. |
| D7 | FE: the Members follow filter and the per-member follow/unfollow control are removed. "Remove member" is the group-scoped unfollow. Notify and add-to-group are retained. |
| D8 | Wallet-detail unfollow copy changes to state that the wallet is removed from all groups. |

## 3. API contract

### 3.1 `POST /v1/trader-groups/:id/members`

- For each valid item: insert membership (unchanged) **and** upsert
  `trader_follows (user_id, venue_id, wallet_address, notify_enabled=TRUE)`
  with `ON CONFLICT (user_id, venue_id, wallet_address) DO NOTHING`, in the same transaction.
- Adding a member always follows the wallet.
- Response unchanged `{added, skipped}`.

### 3.2 `DELETE /v1/trader-groups/:id/members`

- Delete memberships (unchanged) and, per removed wallet, delete the follow iff it is no longer a member of any of the user's groups. Same transaction.
- Response unchanged `{removed}`.

### 3.3 `DELETE /v1/trader-follows` / `DELETE /v1/trader-follows/:venue/:address`

- Deletes the follow (unchanged) **and** deletes the wallet's memberships across all of the user's groups, writing `group_membership_events` (`removed`) per group.
- Response unchanged `{unfollowed}`.

### 3.4 `GET /v1/trader-groups/:id/members`

- `MemberRow` gains `notify_enabled` (bool). All other fields unchanged.
- `is_followed` remains in the payload (true after enforcement).

### 3.5 Swagger

`swag init -g cmd/server/main.go -o docs` after handler/model changes.

## 4. Data & migration

### 4.1 Migration `000055_follow_group_members`

Up (idempotent, data-only):

```sql
INSERT INTO trader_follows (user_id, venue_id, wallet_address, notify_enabled, created_at, updated_at)
SELECT g.user_id, m.venue_id, m.wallet_address, TRUE, MIN(m.added_at), NOW()
FROM trader_group_members m
JOIN trader_groups g ON g.id = m.group_id
GROUP BY g.user_id, m.venue_id, m.wallet_address
ON CONFLICT (user_id, venue_id, wallet_address) DO NOTHING;
```

Down: no-op (`SELECT 1;`) — data backfill is not reversible without losing provenance.

## 5. FE behavior

- `/groups`: no Following tab; Groups only (the `?view` param is ignored/removed).
- Group detail → Members:
  - No follow filter. Rows show notify toggle, add-to-group, edit note, remove member.
  - No follow/unfollow toggle.
  - Remove member = remove from this group; last-group removal auto-unfollows (BE).
- `AddToTraderGroupModal`: "Also follow these wallets" removed.
- Wallet detail unfollow copy: removes the wallet from all groups.
- `listGroupMembers` requests `page_size=100` (server default was 20). Server-side pagination is a follow-up.

## 6. Acceptance

- Adding a member always creates a follow.
- Removing from the last group deletes the follow; removing from one of several keeps the follow.
- Global unfollow removes the wallet from all groups and deletes the follow.
- Members response includes `notify_enabled`.
- No Following tab in the FE; Members has no follow filter/toggle; notify + add-to-group work.
- No orphan follows (follow ⇒ membership) and no unfollowed members (membership ⇒ follow).

## 7. Testing

- BE: integration `AddMembers` creates follow; `RemoveMembers` last/multi-group; `Unfollow` removes memberships + events; migration `000055` idempotent; `ListMembers` notify; handler/swagger.
- FE: unit group detail (no filter, notify, add-to-group, remove), add modal (no "Also follow"), groups page (no Following tab); e2e groups/follow specs; `docs/test-cases.md`.
