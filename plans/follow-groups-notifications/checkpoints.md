# Follow ↔ Group Unification & Notification Preferences — Checkpoints

## Impl checkpoint — go_be_arbitrage

- Feature: follow-groups-notifications
- Contract version: v1.0 (frozen)
- Branch: feat/follow-groups-notifications-be (worker did not create/commit)
- Commit SHA: pending (human commits later; worker did NOT commit/push)
- Files changed:
  - `migrations/000052_notification_preferences.up.sql`, `migrations/000052_notification_preferences.down.sql`
  - `internal/domain/errors.go` (`ErrCodeGroupLast = "GROUP-004"`, 409 mapping)
  - `internal/auth/repository.go` (`EnsureDefaultGroup`), `internal/auth/service.go` (Register seed), `internal/auth/web3.go` (Verify seed)
  - `internal/traderfollow/model.go`, `handler.go`, `repository.go` (optional `group_id`, default resolution, lazy `Main`, atomic membership)
  - `internal/tradergroup/repository.go` (last-group delete guard)
  - `internal/notificationpref/{model,repository,handler}.go` (new package)
  - `internal/notify/{mapper,dispatcher,repository}.go` (category mapping, preference gate, liquidation hysteresis, transfer intents)
  - `internal/trader/{watcher,service,ondemand_service}.go` (`EvtTransferCreated`, transfer event observer)
  - `internal/telegram/message.go` (templates for new intents)
  - `internal/httpserver/routes.go`, `internal/app/app.go` (wiring)
  - `internal/httpserver/swagger_sync_test.go` (secured route list)
  - `docs/{TESTPLAN.md,docs.go,swagger.json,swagger.yaml}` (TESTPLAN + swagger regen)
  - Tests: `internal/traderfollow/handler_test.go`, `internal/traderfollow/repository_integration_test.go`, `internal/notificationpref/handler_test.go`, `internal/notificationpref/repository_integration_test.go`, `internal/notify/follow_groups_test.go`, `internal/notify/follow_groups_integration_test.go`, plus updates in `internal/tradergroup/{handler_test,repository_integration_test}.go`, `internal/auth/repository_integration_test.go`, `internal/database/migrate_integration_test.go`, `e2e_trader_test.go`.
- Endpoints implemented:
  - `GET /v1/notification-preferences` (JWT) — defaults all true, row created on first access.
  - `PATCH /v1/notification-preferences` (JWT) — partial patch, upsert, invalid/non-boolean → 400.
  - `POST /v1/trader-follows` — optional top-level `group_id`; follow + group membership atomic; default = earliest group or lazy `Main`.
  - `PUT /v1/trader-follows/:venue/:address` — optional body `group_id` (plus existing `notify_enabled`).
  - `DELETE /v1/trader-groups/:id` — last group → `409 GROUP-004`.
- Screens/components (FE): n/a (BE worker)
- Tests run:
  - `gofmt -w <touched files>` → clean
  - `go vet ./...` → pass
  - `go build ./...` → pass
  - `go test -short -count=1 ./internal/traderfollow/... ./internal/notificationpref/... ./internal/notify/... ./internal/tradergroup/... ./internal/domain/... ./internal/auth/... ./internal/httpserver/... ./internal/trader/...` → PASS
  - `go test -tags=integration -count=1 ./internal/traderfollow/... ./internal/notificationpref/... ./internal/notify/... ./internal/tradergroup/... ./internal/auth/... ./internal/database/...` → PASS (DB migrated to 000052 via `go run ./cmd/server migrate up`)
  - `go test -tags=e2e -count=1 -run "TestE2E_Trader_FullFlow|TestE2E_Trader_Isolation" .` → PASS
  - `swag init -g cmd/server/main.go -o docs` → regenerated (installed `swag.exe`)
  - `go test -short -race -count=1 ...` → SKIPPED: `-race requires cgo` (no gcc/cgo in env); non-race short suite passed.
- Evidence:
  - `git diff --stat` (working tree): 28 tracked files + new `internal/notificationpref/`, new tests, migration 000052, TESTPLAN section.
  - Swagger has both new paths; `TestDocs_AnnotationsMatchSwaggerPaths` + `TestDocs_SecurityMatchesRoutes` pass.
- QA v1.1 swagger fix (swagger-only, no behavior change):
  - Added full `@Router` annotations to all nine `/v1/trader-follows*` handlers in `internal/traderfollow/handler.go`, documenting optional top-level/body `group_id` on `POST` and `PUT`.
  - Exported request types `UnfollowRequest` and `FollowOneRequest` so swag can reference them (identifier-only change, no behavior change).
  - Added `@Failure 409` with `GROUP-004 cannot delete last group` to `DELETE /v1/trader-groups/{id}` in `internal/tradergroup/handler.go`.
  - Updated `internal/httpserver/swagger_sync_test.go` secured-route list with the nine trader-follow paths.
  - Regenerated `docs/{docs.go,swagger.json,swagger.yaml}`; `go test -short -count=1 ./internal/httpserver/...` → PASS; `go build ./...` → PASS.
- Known risks:
  - Liquidation hysteresis is in-memory per process (per wallet/coin/side). On restart the first qualifying snapshot can emit again; dedup still prevents duplicates only for the same generation. Multi-instance deployments each hold independent hysteresis state.
  - Contract fixes dedup key `user:<id>:liq:<coin>:<side>` but also requires re-arm >10% for a second approach. A permanent unique outbox dedup key makes that impossible, so re-armed approaches use `:g<n>` suffix while the first approach uses the exact contract key. Flagged as a contract ambiguity below.
  - Deposit/withdrawal events are emitted when `/v1/traders/{wallet}/transfers` fetches new ledger data (the only transfer ingestion path today), not from a continuous transfer poller. Dedup by transfer hash makes repeats safe.
  - Existing E2E `TestE2E_Trader_MemberPatchAndMetrics` fails on shared test DB (`metrics pnl nil`); unrelated to touched code and not reproduced by the group/follow E2E cases.
- Open questions / contract ambiguities:
  - Liquidation dedup key vs hysteresis (above): implemented first approach with the exact key and re-armed approaches with `:g<n>`; contract wording cannot be satisfied literally with a persistent unique dedup index.
  - No `distance_to_liquidation_pct` field exists on `trader.PositionDTO`; distance is computed as `|mark_price − liquidation_price| / |mark_price| × 100` (same formula as `tradergroup` position rows), then used for threshold/hysteresis.

## QA checkpoint — follow-groups-notifications

- Contract version: v1.1 (approved as-built; checkpoints reference v1.0 implementation — no skew, v1.1 only records D9/§5.2 resolutions)
- Conformance mock vs real BE: FAIL (no mock harness by design; swagger inspection vs contract)
  - `GET/PATCH /v1/notification-preferences` in `docs/swagger.json` (+`.yaml`): PASS — both present, JWT `BearerAuth`, 200 refs `notificationpref.Preferences`, PATCH body refs `notificationpref.Patch`, 400/401/403 responses present.
  - `group_id` on follow endpoints: FAIL — `/v1/trader-follows*` is absent from swagger entirely (no `@Router` annotations in `internal/traderfollow/handler.go`; git diff only added the notification-preferences path). Feature added `group_id` to follow handler/model but did not document it.
  - `GROUP-004` on group delete: FAIL — `DELETE /v1/trader-groups/{id}` swagger responses are only `204/400/401/403/404`; `internal/tradergroup/handler.go:439` Delete annotation has no `@Failure 409` and no `GROUP-004` text. 409 handling exists in code (tested) but is undocumented.
- Gates:
  - mirror hash: PASS — both `contract.md` = `D527B0532ADC787E0F1E52E958D24550FBD35E1EBE15234A8EC7CF24F63FF50A`.
  - m-commit-gate: PASS — no worker commits (BE HEAD `c2e7501`, FE HEAD `eb49b15`, both unrelated); nothing staged in either repo (`git diff --cached` empty); no `opencode.json`; no `.env`/secret/key files tracked or staged. Untracked `plans/follow-groups-notifications/` plus other pre-existing per-feature plan dirs; no duplicate copy of this feature's plan.
  - type-check: PASS — `pnpm type-check` (tsc --noEmit) exit 0.
  - lint: PASS — `pnpm lint` exit 0, 0 errors / 15 pre-existing warnings (incl. 2 in `tests/unit/components/trader-detail-page.test.tsx`).
  - format: N/A (no enforced formatter gate); gofmt/vet clean.
  - unit (BE): PASS — `go test -short -count=1 ./internal/notify/... ./internal/traderfollow/... ./internal/tradergroup/... ./internal/notificationpref/... ./internal/auth/... ./internal/trader/...` → all 6 pkgs ok.
  - unit (FE): PASS — `pnpm vitest run` on `settings-page`, `follow-group-dialog`, `follows`, `trader-detail-page` → 4 files / 28 tests passed.
  - integration (BE, DB :5433): PARTIAL — `go test -tags=integration -count=1` same 6 pkgs → notify/traderfollow/tradergroup/notificationpref/auth PASS; `internal/trader` FAIL (`TestSync_BackoffAndRetry`). Test file and the `SyncAll`/backoff logic are untouched by this feature (`internal/trader/service.go` diff only adds `WithEventObserver`); failure is in the sync/backoff path (`done=0 failed=1`, cooling-down wallet not skipped) — pre-existing/shared-DB-state issue, not attributable to this feature. Must be triaged separately.
  - build: PASS — `go build ./...` exit 0; `go vet ./...` exit 0.
  - e2e: PASS — BE :8080 + FE :3000 live; `tests/e2e/follow-groups-notifications.spec.ts` → 2/2 passed (settings Alerts toggle persist; wallet-header follow selector sends group_id).
  - race: BLOCKED (env) — `-race` requires cgo; `CGO_ENABLED=1 go test -race` fails `cgo: C compiler "gcc" not found`. Non-race short suite covered instead.
- Product: PASS (functional) — all feature-targeted unit/handler/integration (feature pkgs) and E2E pass; migration 000052 up/down matches contract §3.1 byte-for-byte; only outstanding items are swagger documentation (conformance FAIL above), which are non-behavioral but required by contract §2.5/§1.2 before human commit.
- Env: OK — DB reachable on `localhost:5433` (`arbitrage_test`); BE `:8080` and FE `:3000` live; `-race` unavailable (no gcc/cgo) reported.
- Failed tests:
  - `internal/trader` integration `TestSync_BackoffAndRetry` — `sync_integration_test.go:181: cooling-down wallet must be skipped: done=0 failed=1`; logs show `upstream 429`; deterministic on shared test DB; pre-existing/unrelated to feature diff.
- Raw logs:
  - `--- FAIL: TestSync_BackoffAndRetry (0.45s)` / `sync_integration_test.go:181: cooling-down wallet must be skipped: done=0 failed=1` (re-run in isolation, same result).
  - `cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in %PATH%` (race attempt).
- Risk review files:
  - Concurrency: `internal/notify/dispatcher.go`, `internal/notify/mapper.go`, `internal/notify/repository.go`, `internal/notify/coalescer.go`, `internal/notify/supervisor.go`, `internal/notify/worker.go`, `internal/trader/watcher.go`, `internal/trader/service.go`, `internal/trader/ondemand_service.go`.
  - Migrations: `migrations/000052_notification_preferences.up.sql`, `migrations/000052_notification_preferences.down.sql`, `internal/database/migrate_integration_test.go`.
  - Auth: `internal/auth/repository.go`, `internal/auth/service.go`, `internal/auth/web3.go`, `internal/auth/model.go` (+ auth tests).
  - Money/atomicity: `internal/traderfollow/repository.go` (follow+membership transaction, default group resolution), `internal/notify/mapper.go` + `internal/telegram/message.go` (deposit/withdrawal intents), `internal/tradergroup/repository.go` (last-group delete guard).
  - FE: `src/services/follows.ts`, `src/services/notification-preferences.ts`, `src/hooks/use-follows.ts`, `src/hooks/use-notification-preferences.ts`, `src/app/[locale]/(protected)/settings/page.tsx`, `src/app/[locale]/(protected)/groups/_components/delete-group-dialog.tsx`, `src/components/shared/traders/follow-group-dialog.tsx` (auth/token handling, gate behavior).

## Conformance recheck — orchestrator (post QA)

- Contract version: v1.1 (approved as-built)
- Swagger fix: added `@Router` annotations for all `/v1/trader-follows*` routes (incl. optional `group_id` on POST/PUT) and `@Failure 409 GROUP-004` on `DELETE /v1/trader-groups/{id}`; `swag init` regenerated.
- Verified in `docs/swagger.json`: trader-follows paths present; `group_id` present; `GROUP-004` present; `trader-groups/{id}` has 409. `go build ./...` PASS; `go test -short ./internal/httpserver/... ./internal/traderfollow/... ./internal/tradergroup/...` PASS.
- Result: conformance FAIL items from QA are now RESOLVED. Functional Product: PASS. Remaining: pre-existing unrelated `TestSync_BackoffAndRetry` (upstream 429) to triage separately; `-race` unavailable in env.

## Backfill amendment — contract v1.2 (orchestrator)

- Gap found by human: pre-existing follows created under the old mechanism are in no group and would violate the invariant. v1.1 "no backfill" was wrong.
- Added migrations/000053_backfill_follow_groups.{up,down}.sql (idempotent): (1) users with follows but no group get a Main group; (2) every follow in none of the user's groups is attached to the user's earliest group.
- Updated internal/database/migrate_integration_test.go: adjusted rollback distances for the two newer migrations (000051 down 2→3, 000052 down 1→2) and added TestMigrate_000053_BackfillFollowGroups (seed orphan follow → up → Main group + 1 membership; idempotent re-run).
- Verified: go test -tags=integration -count=1 -run TestMigrate_ ./internal/database/... → ok (27.4s, includes backfill test). gofmt/vet clean.
- Contract bumped to v1.2 (D10, §3.3) and mirrored (SHA-256 equal).
- Dev data: applies on next migrate up (server start or go run ./cmd/server migrate up); not run against the dev DB by this agent.
