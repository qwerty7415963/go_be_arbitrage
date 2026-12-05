# Queue — follow-groups-notifications

Contract: `plans/follow-groups-notifications/contract.md` v1.0 (frozen).

## Batch 1 (parallel)

### BE (`go_be_arbitrage/`)
Branch: `feat/follow-groups-notifications-be`

1. Migration `000052_notification_preferences` (up+down) per contract §3.1.
2. Follow ↔ group atomic: `traderfollow` handler/store/repo accept optional `group_id`; follow + `trader_group_members` insert in one tx; default group resolution + lazy-create `Main` (§2.2, §4).
3. Seed `Main` group at registration: `auth/service.go` Register + `auth/web3.go` Verify (§3.2).
4. Group delete guard: `GROUP-004` last-group rejection (§2.3, §1.4 D4). Add `ErrCodeGroupLast`.
5. Notification preferences: `internal/notificationpref` (or similar) repo+handler; `GET/PATCH /v1/notification-preferences`; route wiring (§2.1).
6. Notify pipeline: category mapping + per-user preference filtering in dispatcher; new `liquidation_warning`, `deposit`, `withdrawal` intents + event emission (§5).
7. Tests (unit/handler/integration/e2e) + TESTPLAN + swagger.

### FE (`FE_arbitrage/`)
Branch: `feat/follow-groups-notifications-fe`

1. Settings page: tabs Preferences + Alerts; move Telegram connection to Alerts; "TELEGRAM ONLY" badge (§6.1).
2. Notification preferences service + hook + type; three toggles wired to endpoint (§6.2).
3. Follow group-selector dialog on all follow entry points (§6.3).
4. Services/hooks/types: `followWallet(s)`, `useWalletFollowActions`, `useFollowMutations` accept `groupId` (§6.4).
5. i18n keys en+vi; `GROUP-004` error text (§6.5).
6. Unit + e2e; update test-cases.

## Done
- (none)
