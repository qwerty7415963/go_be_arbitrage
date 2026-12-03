# Trader Alias Unification & Bucket Address Cell — Contract v1.0

> **Status:** Approved — v1.0
> **Date:** 2026-12-03
> **Canonical:** `go_be_arbitrage/plans/trader-alias-unification/contract.md`
> **Mirror:** `FE_arbitrage/plans/trader-alias-unification/contract.md` (byte-identical)
> **Change control:** any change requires human approval + version bump + mirror sync. Workers are read-only on this file.

## 1. Scope & precedence

Hard rules > `AGENTS.md` > this contract > task instructions.

### 1.1 Goal

- Keep exactly **one alias per wallet per user**: `trader_follows.alias` (set when following / in Watchlist).
- Remove the group-scoped alias (`trader_group_members.alias`) from the database, API, UI, and alert text.
- Make the bucket-detail wallets table address cell match the wallet scanner: avatar initial, alias/display name, shortened address + copy button, and data-status dot.

### 1.2 In scope

- DB migration to drop `trader_group_members.alias` and add `trader_bucket_members.data_status`.
- Remove group alias from group member/position APIs, validation, repository SQL, search, clone, and Telegram alert wallet labels.
- Include the group name in group-origin Telegram alerts; leave non-group notifications unchanged.
- Add `alias` (current user's follow alias) and `data_status` to the bucket wallets response.
- `OptionalJWT` on the trader read routes so bucket wallets can resolve the caller's follow aliases.
- FE bucket address cell and FE group-detail alias removal.
- Swagger, TESTPLAN, test-cases, unit/handler/integration/e2e updates.

### 1.3 Out of scope

- No new alias storage, no alias history, no alias sharing across users.
- No migration of existing group aliases into follow aliases (data loss accepted).
- No change to `trader_registry.display_name` ingestion.
- No change to bucket membership, period semantics, or Positioning chart ranges.
- No change to the note field (`trader_group_members.note` remains).

### 1.4 Decisions

| ID | Decision |
|----|----------|
| D1 | The only user alias is `trader_follows.alias`. |
| D2 | Group aliases are dropped, not migrated; existing group alias data is lost. |
| D3 | Display priority everywhere: **follow alias > registry `display_name` > short address**. |
| D4 | Anonymous bucket-wallet callers receive `alias = null`; `display_name` still applies. |
| D5 | Trader read routes use `OptionalJWT`: no token = anonymous; valid token = `user_id` set; invalid/expired token = 401. |
| D6 | `data_status` for a bucket wallet comes from its `trader_period_metrics` row for the requested period; null when no row. |
| D7 | Status dot colors match the scanner; a null status renders no dot. |
| D8 | Group-origin Telegram alerts must include the group name (`trader_groups.name`). Non-group (wallet follow) notifications do not include a group name. |

## 2. API contract

### 2.1 `GET /v1/traders/overview/buckets/{kind}/{id}/wallets`

Auth: `OptionalJWT` (see D5). Existing query params (`venue`, `period`, `sort`, `dir`, `page`, `limit`) unchanged.

Response item (`BucketWalletRow`) keeps existing fields and adds:

| Field | Type | Notes |
|-------|------|-------|
| `alias` | `string \| null` | Authenticated caller's `trader_follows.alias` for this wallet; null when anonymous or unset. |
| `data_status` | `"ready" \| "stale" \| "error" \| "syncing" \| null` | From the wallet's period metrics row; null when absent. |

- Alias lookup is scoped to the requested page only (no N+1, no full follow list).
- `display_name` continues to come from `trader_registry`.
- Adding fields is backward compatible for existing clients.

### 2.2 Group member APIs (breaking)

Remove `alias` from group member requests and responses. `note` is unchanged.

| Surface | Change |
|---------|--------|
| `POST /v1/trader-groups/{id}/members` body `MemberInput` | `{ venue, wallet_address, note? }` (no `alias`) |
| `PATCH /v1/trader-groups/{id}/members` body `UpdateMemberInput` | `{ venue, wallet_address, note? }` (no `alias`) |
| `GET /v1/trader-groups/{id}/members` `MemberRow` | `alias` removed |
| `GET /v1/trader-groups/{id}/positions` `PositionWallet` | `alias` removed |
| Group member search | no longer matches on alias |
| Group clone/duplicate | does not copy alias |

`MemberRow.display_name` keeps the existing server-resolved priority: follow alias > registry `display_name`.

### 2.3 Alert text

**Group alerts (Telegram):** the body must include the group name (`trader_groups.name`) because the notification originates from a group. Format:

`<group_name> · Alert <alert.Name>: <type> <coin> — <wallet label>`

- `<alert.Name>` stays as today.
- `<wallet label>` resolves as `COALESCE(follow.alias, registry.display_name, wallet_address)`; group alias is never read.
- Threshold alerts use the same group-name prefix.

**Non-group notifications** (wallet follow fills/orders): unchanged, no group name prefix.

`enqueueTelegram` may fetch the group name alongside the existing `notify_enabled` check.

### 2.4 Swagger

`swag init -g cmd/server/main.go -o docs` after handler/model changes.

## 3. Data model & migration

### 3.1 Migration `000050`

Up:

```sql
ALTER TABLE trader_group_members DROP COLUMN IF EXISTS alias;
ALTER TABLE trader_bucket_members ADD COLUMN IF NOT EXISTS data_status TEXT NULL;
```

Down (data is irreversible):

```sql
ALTER TABLE trader_bucket_members DROP COLUMN IF EXISTS data_status;
ALTER TABLE trader_group_members ADD COLUMN IF NOT EXISTS alias TEXT NULL;
```

Notes:
- Group alias values are deleted by the up migration; the down migration only restores an empty column.
- `trader_bucket_members.data_status` mirrors the four period-metric statuses; null is allowed.

### 3.2 Bucket read model

- The projector writes `data_status` from the member's `trader_period_metrics` row (same period as the bucket).
- Live fallback and read-model queries both return `data_status`.
- `data_status` is null when the wallet has no period row (e.g. account-bucket wallets without that period).

### 3.3 Follow alias enrichment

- The bucket-wallets handler reads `optionalUserID(c)`.
- When `userID != uuid.Nil`, the service resolves `trader_follows.alias` for `(venue, addresses in the current page)` and sets `alias`.
- No alias lookup when anonymous.

## 4. FE behavior

### 4.1 Bucket detail wallets address cell

- Left: circular avatar with the first character of `alias ?? display_name ?? wallet_address`.
- Line 1: `alias ?? display_name` (omitted when both empty).
- Line 2: `CopyAddress` shortened form + status dot.
- Status dot uses scanner classes for `data_status`; no dot when null.
- Full address text is removed from the cell.

### 4.2 Group detail

- Remove the alias column, inline alias editor, `editAlias` state, alias search term, and `alias` in mutation payloads.
- Keep note editing and venue/wallet/metrics columns.
- Group positions display `display_name` (already follow-alias-first server-side); `GroupPositionWallet.alias` type field removed.

### 4.3 Types/services

- Remove group alias from `TraderMember`, `MemberInput`, `GroupPositionWallet` FE types and group service payloads.
- Keep `FollowedWallet.alias` and follow preference APIs unchanged.
- Add `alias`, `data_status` to `BucketWalletRow` FE type.

## 5. Edge cases & errors

- Anonymous bucket caller: `alias` null, cell falls back to `display_name`/address, status dot may still render.
- No period row: `data_status` null, no dot.
- Blank/whitespace follow alias: treated as null.
- Invalid/expired JWT on an OptionalJWT route: 401; FE refresh flow applies.
- Old group alias values disappear immediately after migration; no UI path to read/write them.
- Note remains independent and is unaffected.

## 6. Testing requirements

### BE
- Unit/handler: group add/update/list/search without alias; bucket wallets with `alias` and `data_status`; anonymous vs authenticated; invalid-token 401.
- Integration: migration up/down; read-model `data_status` round-trip; follow alias enrichment scoped to page; group alias column absent.
- E2E: group member flow without alias; bucket wallets returns follow alias for the caller and null for anonymous; no group alias in responses.
- Update `docs/TESTPLAN.md`; regenerate swagger.

### FE
- Unit: bucket address cell priority and status-dot rendering; group page has no alias editor; types compile.
- E2E: bucket detail address cell matches expectations; group edit only note.
- Update `docs/test-cases.md`.

## 7. Acceptance criteria

- `trader_group_members` has no `alias` column; no API/UI/alerts reference group alias.
- Bucket wallets response includes `alias` and `data_status`; anonymous callers get `alias = null`.
- Bucket address cell visually matches the scanner (avatar, name, short address + copy, status dot).
- Display priority is follow alias > registry `display_name` > short address.
- Group detail still supports note editing; follow alias remains editable via follow preferences.
- `go vet`, targeted/full tests per tier, `pnpm type-check`, and relevant E2E pass.

## 8. Rollout & rollback

- Destructive migration: existing group alias data cannot be recovered.
- Down migration restores the column empty; application code rolled back would see null aliases.
- No feature flag.
