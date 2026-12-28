# HyperScan AI — System Design (Current State)

> **Last verified:** 2026-12-25 (BE 322644f, FE 6d2fcdb)  
> **Canonical:** `go_be_arbitrage/docs/SYSTEM_DESIGN.md`  
> **Mirror:** `FE_arbitrage/docs/SYSTEM_DESIGN.md`  
> **Production refs:** BE `7fd1d08`, FE `a2be3ce`  
> **Scope:** current implementation, not a future-state proposal.

---

## 1. Product overview

HyperScan AI is an arbitrage intelligence and trader-tracking platform:

- Scan perpetual DEX traders by performance metrics.
- Track wallets, groups, and follows.
- Monitor open positions, equity, activity, and funding spread.
- Show trader/group analytics and bucket overviews.
- Send Telegram alerts for followed wallets and groups.
- Authenticate by wallet (SIWE) or email/password.

Repositories:

| Repo | Stack | Role |
|---|---|---|
| `go_be_arbitrage` | Go 1.27.1, Gin, pgx, PostgreSQL | API, sync workers, analytics, auth, Telegram |
| `FE_arbitrage` | Next.js 16.3.5, React 19, TypeScript, Tailwind 4 | Web UI, wallet connect, charts, tables |

---

## 2. Runtime topology

```text
Internet
  :80/:443
     |
   Traefik (Dokploy, Let's Encrypt)
     |-- hyperscanai.xyz      -> frontend :3000
     |-- api.hyperscanai.xyz  -> backend public listener :8080

Tailnet (100.64.0.0/10)
  |-- 100.77.189.117:8081 -> backend admin listener
  |-- 100.77.189.117:3000 -> Dokploy
  |-- 100.77.189.117:5000 -> Dokploy
  |-- SSH (current: key-only public; Tailnet also works)
```

VPS:

- Ubuntu 24.04, 4 vCPU, 8 GB RAM.
- Public IP `167.86.127.90`, Tailscale IP `100.77.189.117`.
- Docker Swarm + Dokploy + Traefik.
- Public firewall: `80/443` (and currently `22` key-only).
- `8080/8081/3000/5000` are blocked from the public interface by firewall/DOCKER-USER.
- `8081/3000/5000` are allowed from `tailscale0`.

Other workloads on the same VPS (not part of this repo):

- `signaldesk`
- `sslbot`
- `sslflow`
- `tracking_trade` (`deploy-api`, `deploy-postgres`, `deploy-redis`)
- Dokploy/Postgres/Redis/Traefik

These share CPU/disk with HyperScan; they are not sandboxed from host-level failures.

---

## 3. Backend architecture

> **Deep dive:** `go_be_arbitrage/docs/BE_ARCHITECTURE.md` — package map, request lifecycle, sync pipeline, incremental state machines, workers, data model, failure modes.

### 3.1 Layers

```text
cmd/server
  -> internal/app (wiring, workers)
     -> internal/httpserver (public + admin listeners, middleware)
        -> handlers
           -> services
              -> repositories
                 -> PostgreSQL
```

Key packages:

- `internal/auth`: email/password, SIWE wallet auth, JWT, refresh tokens, Turnstile.
- `internal/trader`: discovery, registry, sync, fills, positions, equity, wallet events, overview, bucket read models, WebSocket.
- `internal/tradergroup`: groups, members, analytics, alerts.
- `internal/traderfollow`: follows, aliases, notify preferences.
- `internal/telegram`: bot, linking, notifications.
- `internal/storage`: retention, audit, opportunities.
- `internal/fundingarbitrage`: funding spread API.
- `internal/assetlogo`: logo resolution/cache.
- `internal/appsettings`: admin-configurable settings.
- `internal/copytrade`: copy-trade configs, signals, fills, watch slots, mark store.
- `internal/strategybot`: strategy bots, artifacts, sessions, backtests.
- `internal/search`: search suggestions.
- `internal/notificationpref`: notification preferences.
- `internal/realtime`: realtime status/fill matching.
- `internal/notify`: notify supervisor/dispatcher/worker.
- `internal/unifiedstate`: unified state reads.
- `internal/orderbook`: orderbook reads.
- `internal/opportunity`: opportunities.
- `internal/strategy`: strategy logic.
- `internal/risk`: risk checks.
- `internal/execution`: execution engine.
- `internal/reconciliation`: reconciliation.
- `internal/market`: market reads.
- `internal/collector`: data collector.

### 3.2 Two HTTP listeners

**Public listener `:8080`**

Purpose: public and user-facing API.

- `/health`, `/ready`
- `/v1/auth/*`
  - register/login/refresh, wallet nonce/verify
  - me/logout/change-password, wallet link/list/unlink
- `/v1/public/venues`, `/v1/funding/arbitrage`
- `/v1/market/*` reads
- `/v1/orderbook/*` reads + WebSocket
- `/v1/unified/*` reads + WebSocket
- `/v1/traders/*` search/detail/read + activity WebSocket
- `/v1/trader-groups/*`
- `/v1/copy/*` (JWT; gated by `copy_trade_enabled` flag; callback HMAC no JWT)
- `/v1/bot/*` (JWT)
- `/v1/opportunities/*` (note: `POST /v1/opportunities/scan` and `DELETE /v1/opportunities/:id` are currently unauthenticated)
- `/v1/notification-preferences`
- `/v1/search/suggest`
- `/v1/instruments`, `/v1/instruments/tradable`, `/v1/instruments/:id`
- `/v1/venue-instruments`
- `/v1/trader-follows/*`
- `/v1/telegram/*`
- `/v1/assets/logos/:assetId`

Admin/trading routes are **not registered** on this listener; they return 404.

**Admin listener `:8081`**

Purpose: admin/trading operations only.

- `/v1/admin/*` (JWT+admin at engine level), including `/v1/admin/traders/*` watched markets, `/v1/admin/realtime/status`, `/v1/admin/copy/watch-slots`, `/v1/admin/assets/logos*`, `/v1/admin/settings`, `/v1/admin/telegram/settings`, `/v1/admin/perp-dexes`
- `/v1/venues`
- instrument/venue-instrument writes
- `/v1/orderbook/resync`
- `/v1/market/subscribe`
- `/v1/storage/*`
- `/v1/strategies/*`, `/v1/risk/*`, `/v1/executions/*`, `/v1/reconciliation/*`
- `/swagger/*`

Access requirements:

1. Must be reachable via Tailscale.
2. Must present a valid JWT.
3. JWT role must be `admin`.

### 3.3 Middleware

- Request ID.
- Structured request logger.
- CORS exact origins only.
- Locale (`Accept-Language`, `?lang=`).
- JWT auth.
- Admin role guard.
- Rate limits (auth/wallet/refresh and general).
- Timeouts for long public reads.

---

## 4. Authentication & session design

### 4.1 Login methods

- **Email/password**
  - bcrypt hash.
  - Public registration.
  - CAPTCHA required in production (Cloudflare Turnstile).
- **Wallet SIWE**
  - Nonce generated server-side, short TTL.
  - SIWE domain validated.
  - Signature verified (EIP-191).
  - Nonce consumed atomically.
  - New wallet creates a user with role `user`.

### 4.2 Tokens

- Access token: JWT HS256, ~15 minutes.
- Refresh token: opaque random, hashed at rest, ~7 days.
- Refresh rotation on use; reuse revokes the token family.
- Refresh token is stored in a `__Host-refresh` cookie:
  - `HttpOnly`
  - `Secure`
  - `SameSite=Lax`
  - `Path=/`
- Access token is kept in frontend memory only; not localStorage.
- Frontend refreshes on 401 with a single-flight queue and one retry.

### 4.3 Registration/CAPTCHA

- Backend verifies Turnstile server-side.
- Production is configured to require CAPTCHA.
- **Current blocker:** Turnstile site/secret keys are not yet set in production, so registration currently returns `AUTH-017`.
- No email verification is implemented.

### 4.4 Roles

- `user`: scanner, groups, follows, watchlist, Telegram.
- `admin`: everything on the admin listener.

Admin endpoints are also network-restricted to Tailscale; app-level JWT+role is still required.

---

## 5. Data model

### 5.1 Auth

| Table | Purpose |
|---|---|
| `users` | email/wallet users, role, status |
| `wallet_addresses` | linked wallets per user |
| `wallet_nonces` | SIWE nonces (single-use, TTL) |
| `refresh_tokens` | hashed refresh tokens, family/rotation fields |
| `app_settings` | admin-configurable settings |
| `telegram_bindings` | Telegram link bindings |
| `user_notification_preferences` | notification prefs |
| `asset_logo_registry` | logo cache registry |
| `history_events` | history events |
| `market_watchlist` | market watchlist |

### 5.2 Market/trading core

| Table | Purpose |
|---|---|
| `venues` | DEX/venue registry |
| `instruments` | canonical instruments |
| `venue_instruments` | venue-specific instrument mapping |
| `market_trades`, `market_tickers`, `funding_rates` | market data |
| `opportunities` | scanner results |
| `audit_events` | audit trail |

### 5.3 Trader scanner

| Table | Purpose |
|---|---|
| `trader_registry` | canonical wallet registry per venue |
| `trader_sync_state` | per-wallet sync cursor/status, `needs_reprocess` |
| `trader_fill_buffer` | raw fills staging (short retention) |
| `trader_daily_stats` | per-wallet/day stats |
| `trader_market_daily_stats` | per-market daily stats |
| `trader_trades` | reconstructed completed trades |
| `trader_period_metrics` | 1D/7D/30D/ALL metrics |
| `trader_positions` | current open positions |
| `trader_position_summary` | current account value/margin |
| `trader_position_snapshot_daily` | daily position snapshots |
| `trader_equity_daily` | daily equity |
| `trader_equity_intraday` | intraday equity samples |
| `trader_wallet_event` | position opened/increased/reduced/closed events |
| `trader_wallet_event_state` | incremental event projection state |
| `trader_wallet_cycle_state` | incremental trade-cycle state |
| `trader_incremental_backfill_progress` | checkpoint for state backfill |

### 5.4 Groups / follows / alerts

| Table | Purpose |
|---|---|
| `trader_groups` | user-owned groups |
| `trader_group_members` | group membership |
| `group_membership_events` | add/remove history |
| `group_alerts` | alert definitions |
| `group_alert_events` | triggered alerts + read state |
| `trader_follows` | independent follow list + alias + notify flag |
| `trader_group_summaries` | group summary read model |
| `trader_overview_series_snapshots` | overview series snapshots |
| `trader_wallet_cashflow_state` | cashflow projection state |
| `trader_wallet_daily_cashflow` | daily cashflow |

### 5.5 Read models

| Table | Purpose |
|---|---|
| `trader_bucket_detail` | precomputed bucket detail payload |
| `trader_bucket_members` | bucket wallet rows |
| `trader_bucket_markets` | bucket market rows |
| `trader_bucket_counts` | bucket counts |
| `trader_bucket_projector_state` | projector watermark/status |
| `trader_overview_snapshots` | overview snapshots |

### 5.5b Copy trade (tables)

`copy_configs`, `copy_signals`, `copy_signal_fills`, `copy_watch_slots`, `fee_schedule`, `mark_snapshot`, `paper_accounts`, `paper_positions`, `paper_fills`, `paper_account_resets`, `position_contributions`, `migration_state`

### 5.5c Strategy bot (tables)

`strategy_bots`, `strategy_artifacts`, `strategy_sessions`, `strategy_events`, `strategy_checkpoints`, `strategy_intent_outbox`, `backtest_runs`, `backtest_equity`, `backtest_trades`, `ohlcv`, `instrument_liquidity`, `venue_fee_schedule`, `ob_snapshots`, `trade_tape`

### 5.5d Partitioned tables

`trader_fill_buffer`, `trader_wallet_event`, `trader_trades` (monthly/weekly RANGE partitions per migrations 054/074).

### 5.6 Current data volume (approx.)

- `trader_wallet_event`: ~18M rows
- `trader_fill_buffer`: ~31.9M rows
- `trader_trades`: ~6.3M rows
- `trader_equity_daily`: ~4.8M rows
- `trader_registry`: ~150k active wallets

---

## 6. Trader data pipeline

### 6.1 High-level flow

```text
Venue leaderboard / WS discovery
  -> trader_registry
  -> sync queue (trader_sync_state)
  -> fetch fills + portfolio + positions
  -> trader_fill_buffer
  -> reconstruct trades + daily stats
  -> period metrics
  -> wallet events / activity
  -> bucket read models / overview snapshots
  -> API / WebSocket / alerts
```

### 6.2 Sync workers

`SyncService` runs on a **1m** scheduler tick (hot interval from admin setting `trader_sync_hot_interval_seconds`, default **1800s**; cold `trader_portfolio_cold_interval_seconds`, default **259200s**; batch `trader_sync_batch_size`, default **100**) with **4 workers**:

- Fetch new fills (with overlap).
- Upsert fills into `trader_fill_buffer`.
- Recompute affected daily stats/trades.
- Project wallet events.
- Update sync cursor/status.
- Refresh equity/positions on their own intervals.
- Purge fill buffer past retention.

### 6.3 Incremental projection (current)

Feature flags in production:

```env
ARBITRAGE_WALLET_EVENTS_INCREMENTAL=true
ARBITRAGE_TRADE_RECONSTRUCT_INCREMENTAL=true
ARBITRAGE_INCREMENTAL_CANARY_PERCENT=5
ARBITRAGE_SYNC_OVERLAP=5m
```

Behavior:

- Only newly inserted fills are processed.
- Event state per wallet/market tracks net position + last fill cursor.
- Trade cycle state per wallet/market tracks the open cycle.
- Daily stats/trades recompute only affected days.
- `trader_sync_state.needs_reprocess` retries partial failures.
- Late/out-of-order fills fall back to a market rebuild.
- Full projection remains the fallback path.
- Canary is currently **5% of wallets**; the rest use the old full path.

Backfill state:

- Event state was backfilled from existing events: **713,882 rows**.
- Cycle state was partially backfilled (~64k rows); missing wallets initialize lazily when they next receive fills.
- The global Go backfill command was stopped because it was slow; safe to rerun later:

```text
arbitrage-be trader backfill-incremental-state --batch-size 500 --workers 4
```

### 6.4 Bucket overview read model

- Precomputed bucket detail/members/markets power overview pages.
- The bucket projector is currently **disabled** in production:
  ```env
  ARBITRAGE_BUCKET_PROJECTOR_ENABLED=false
  ```
- Bucket detail API serves the existing read model, even if stale, instead of doing a live recompute.
- Account bucket queries now use `trader_position_summary` instead of scanning `trader_equity_daily`.
- Bucket wallets are capped at 1000.

### 6.5 Current known data issues

- `trader_wallet_event` is much larger than its 90-day retention target; retention cleanup has not fully kept up.
- `trader_fill_buffer` is large (~31.9M); retention is short but sync load is high.
- Bucket read model freshness is limited while the projector is disabled.
- Hyperliquid upstream returns `429` during heavy sync; the client backs off, but sync passes can be slow.

---

## 7. Background workers

| Worker | Cadence | Notes |
|---|---|---|
| Trader discovery | 15 min | Leaderboard refresh |
| Trader sync | 1m scheduler tick / 4 workers | Hot `trader_sync_hot_interval_seconds` (default 1800s), cold `trader_portfolio_cold_interval_seconds` (default 259200s), batch `trader_sync_batch_size` (default 100) |
| Trader WS refresh | 1 h | Hyperliquid trade stream refresh |
| Funding collector | ~30 s | Hyperliquid/Binance/Variational/Extended |
| Funding arbitrage cache | 30 s | API read cache |
| Opportunity scanner | ~1 s | Scanner engine |
| Group alert evaluator | 60 s | In-app + Telegram alerts |
| Overview snapshot worker | app setting, default 900 s | `app_settings` |
| Bucket projector | 30 min | **Currently disabled** |
| Retention cleanup | 24 h | Deletes old market/trader data |
| Refresh-token cleanup | 1 h | Expired/revoked tokens |
| Asset-logo cleanup/prewarm | 24 h | Logo cache/storage |
| Realtime fill matcher | continuous | Realtime fills |
| Notify supervisor/dispatcher/worker | continuous | Notification delivery |
| Telegram bot | continuous | Telegram bot |
| Copy-trade mark store | continuous | Mark store |
| Copy-trade service + signal expiry | continuous | Copy trade |
| Group cashflow worker | continuous | Group cashflow |
| Group summary worker | continuous | Group summary |
| Group alert evaluator | 60 s | In-app + Telegram alerts |
| Group event alerts | 60 s | Event alerts |
| Bucket projector | 30 min | Flag-gated |
| Logo prewarm | 24 h | Asset logos |

Redis is deployed in the arbitrage stack but **not used by the current Go application**. It is reserved for future distributed rate limiting/session work.

---

## 8. Frontend architecture

### 8.1 Stack

- Next.js 16 App Router, React 19, TypeScript.
- `next-intl` with `vi` and `en`.
- Tailwind CSS 4 + shadcn/Base UI.
- TanStack Query for server state.
- Zustand for auth/theme/app state.
- wagmi + viem + WalletConnect for wallet auth.
- Recharts/hand-rolled SVG charts.

### 8.2 Main routes

| Route | Purpose |
|---|---|
| `/` | Locale redirect |
| `/[locale]` | Marketing landing |
| `/[locale]/funding-arbitrage` | Funding spread table |
| `/[locale]/traders` | Trader scanner |
| `/[locale]/traders/overview` | Trader overview buckets |
| `/[locale]/traders/overview/[kind]/[bucket]` | Bucket detail |
| `/[locale]/traders/[address]` | Wallet detail |
| `/[locale]/traders/markets/[market]` | Market detail |
| `/[locale]/groups` | Watchlist: Following / Groups |
| `/[locale]/groups/[groupId]` | Group detail |
| `/[locale]/groups/compare` | Group comparison |
| `/[locale]/settings` | Telegram/settings |
| `/[locale]/copy-trade` | Copy trade |
| `/[locale]/copy-trade/[accountId]` | Copy trade account |
| `/[locale]/strategy-bot` | Strategy bot |
| `/[locale]/strategy-bot/[id]` | Strategy bot detail |
| `/[locale]/strategy-bot/[id]/backtests/[runId]` | Backtest results |
| `/[locale]/strategy-bot/sessions/[sessionId]` | Session monitor |
| `/[locale]/strategy-bot/workspace` | Strategy workspace |
| `/[locale]/admin` | Admin dashboard |
| `/[locale]/admin/config` | Admin config |
| `/[locale]/admin/traders` | Admin traders |
| `/[locale]/admin/market-data` | Admin market data |
| `/[locale]/admin/assets` | Admin assets |
| `/[locale]/admin/engines` | Admin engines |
| `/[locale]/admin/audit` | Admin audit |
| `/[locale]/admin/login` | Admin login |
| `/[locale]/maintenance` | Maintenance |

### 8.3 API access

- Browser calls same-origin `/api/*`.
- `next.config.ts` rewrites `/api/:path*` to `BACKEND_URL`.
- Backend base is `https://api.hyperscanai.xyz`.
- API client:
  - Adds `Authorization: Bearer <memory access token>`
  - Adds `Accept-Language`
  - Adds `X-Request-ID`
  - Handles 401 → refresh cookie → retry once.
- No access/refresh tokens in localStorage.
- Admin UI uses `NEXT_PUBLIC_ADMIN_API_BASE_URL` (admin listener `:8081`, Tailscale-only) for `/v1/admin/*`; public calls same-origin `/api/*`.
- Admin auth login/refresh go through public auth endpoints; access token stays in memory.

### 8.4 Auth UX

- Wallet connect → SIWE → server session.
- Email/password register requires Turnstile widget.
- Register/login errors map to i18n messages.
- Unauthorized event clears session.

### 8.5 Security headers/CSP

- `src/proxy.ts` generates nonce and CSP.
- CSP allows Turnstile and WalletConnect verification frames.
- `unsafe-eval` is injected only when `NODE_ENV !== 'production'` so React dev mode works.
- Traefik adds HSTS, `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`.
- CSP `frame-ancestors 'none'`, `base-uri 'self'`, `object-src 'none'`.

---

## 9. Deployment

### 9.1 Actual source of truth

Production is deployed via **Dokploy**, not by the repo's `docker-compose.production.yml`.

- Dokploy application code dirs:
  - `/etc/dokploy/applications/arbitrage-backend-backend-n4qmof/code`
  - `/etc/dokploy/applications/hyperscannerai-frontend-ldgbei/code`
- Images are built locally on the VPS and updated with Docker Swarm.
- Traefik config is file-provider based:
  - `/etc/dokploy/traefik/traefik.yml`
  - `/etc/dokploy/traefik/dynamic/*.yml`

### 9.2 Public hosts

| Host | Target |
|---|---|
| `hyperscanai.xyz` | frontend service `:3000` |
| `api.hyperscanai.xyz` | backend public listener `:8080` |

TLS: Let's Encrypt via Traefik. HTTP redirects to HTTPS.

### 9.3 Admin access

- Dokploy: `http://100.77.189.117:3000` / `:5000` over Tailscale.
- Admin API: `http://100.77.189.117:8081` over Tailscale.
- Admin API still requires JWT role `admin`.

### 9.4 Secrets

- JWT/admin/DB secrets were rotated after the hardening pass.
- Backend `.env` is mode `600`; `/etc/dokploy` is `755`.
- Production env is stored in Dokploy/service env, not just the code `.env`.
- **Still pending:** Turnstile keys and Telegram bot token rotation.

### 9.5 Database

- PostgreSQL 16, internal Docker service `arbitrage-postgres-mpxl0x`.
- Migration version: **74**.
- Current tuning (Phase 1 `ALTER SYSTEM`, persisted in PGDATA `postgresql.auto.conf`, 2026-12-24): `shared_buffers=2GB`, `effective_cache_size=5GB`, `maintenance_work_mem=512MB`, `effective_io_concurrency=200`, `random_page_cost=1.1`, `wal_compression=zstd`, `max_wal_size=4GB`, `min_wal_size=1GB`, `checkpoint_timeout=15min`, `wal_buffers=16MB`, `bgwriter_lru_maxpages=400`, `bgwriter_delay=100ms`, `autovacuum_naptime=30s`, `autovacuum_vacuum_scale_factor=0.05`, `autovacuum_vacuum_cost_limit=1500`, `idle_in_transaction_session_timeout=60s`; unchanged: `work_mem=4MB`, `synchronous_commit=on`.
- `pg_stat_statements` 1.10 installed and preloaded (`shared_preload_libraries='pg_stat_statements'`). Temporary profiling logging: `track_io_timing=on`, `log_min_duration_statement=500ms`, `log_checkpoints=on`, `log_lock_waits=on`.
- Ops artifacts: apply `scripts/pg_write_opt_phase1_tuning.sql`, then restart via the Swarm/Dokploy service (e.g. `docker service update --force arbitrage-postgres-mpxl0x`) — **never `docker restart` a Swarm task container** (it spawns a replacement task while the old container restarts → two postmasters on one PGDATA; incident recorded in `plans/pg-write-optimization/checkpoints.md`). Verify one running task/postmaster after restart. Sample with `scripts/pg_write_opt_sampler.sql`; evidence under `plans/pg-write-optimization/evidence/phase1/`. Rollback: `ALTER SYSTEM RESET <param>` (or `ALTER SYSTEM RESET ALL`) + restart via service; relax temporary logging at Phase 4.

---

## 10. Current production state

| Item | State |
|---|---|
| Backend | Running, 1 replica, image `arbitrage-backend-backend-n4qmof:latest` |
| Frontend | Running, 1 replica |
| Migration | 74 |
| Incremental wallet events | Enabled, canary 5% |
| Incremental trade/daily recompute | Enabled, canary 5% |
| Bucket projector | Disabled |
| Event state backfill | 713,882 rows |
| Cycle state backfill | Partial (~64k), lazy for the rest |
| Registration | Blocked until Turnstile keys are configured |
| Telegram token | Not rotated yet |
| Admin API | Tailscale-only, JWT+admin |
| Dokploy | Tailscale-only |
| Public API | Traefik only; direct `:8080` firewalled |
| CPU | Stable after incremental work; Hyperliquid 429s remain upstream issue |

---

## 11. Security posture

Implemented:

- Exact CORS origins.
- JWT access + rotating HttpOnly refresh cookie.
- SIWE nonce single-use.
- Admin/public listener split.
- Tailscale-only admin/Dokploy.
- Firewall + Docker user-chain rules.
- HSTS/security headers/rate limiting at Traefik.
- CSP nonce in Next.js.
- Secret rotation; restrictive file permissions.
- Turnstile CAPTCHA integration (waiting for keys).
- Admin-only destructive endpoints.

Still open:

- Turnstile site/secret keys.
- Telegram bot token rotation.
- No email verification.
- No app-level MFA (Tailscale is outer layer).
- Admin API uses plain HTTP inside Tailscale WireGuard.
- No Cloudflare/WAF/DDoS layer.
- No DB TLS (DB is internal Docker network).
- Public SSH remains key-only; Tailscale-only SSH is future work.
- Unauthenticated `POST /v1/opportunities/scan` and `DELETE /v1/opportunities/:id` on the public listener.

---

## 12. Known limitations / technical debt

1. Bucket projector is disabled; bucket read models can be stale.
2. Cycle state backfill is partial; first fill for an uninitialized wallet can trigger a heavier fallback.
3. Incremental path is only at 5% canary; needs monitoring before 100%.
4. `recomputeAffected` still loads the per-wallet fill buffer for affected wallets; it is gated to new-filled wallets but not fully incremental.
5. `trader_wallet_event` / `trader_fill_buffer` are very large; retention now drops old monthly/weekly partitions for `trader_fill_buffer`, `trader_wallet_event`, `trader_trades` (migrations 054/074); the DELETE path remains for safety/non-partitioned tables; monitor bloat/autovacuum in production.
6. Hyperliquid rate limits cause slow/failed sync passes; retries/backoff exist.
7. Dokploy auto-deploy is not configured; current deploy is manual build + `docker service update`.
8. Repo `docker-compose.production.yml` is stale relative to actual Dokploy env.
9. Other applications share the VPS and can affect CPU/disk/network.
10. Frontend test suite has 3 pre-existing failures in `groups-auth-gate` / `groups-notify-toggle`.

---

## 13. Recommended next steps

1. Add Turnstile site/secret keys; verify register/login flow in production.
2. Rotate Telegram bot token via BotFather.
3. Monitor canary 5% for 1–2 sync passes; then raise to 100%.
4. Complete cycle-state backfill and verify event/trade/daily parity.
5. Re-enable bucket projector after optimizing/rebuilding with the new account-value query.
6. Verify partition-drop retention for `trader_wallet_event` / `trader_trades` in production (migrations 054/074).
7. Use `pg_stat_statements` for index proof; monitor Phase 1 DB tuning (`shared_buffers`, autovacuum, zstd WAL) and relax temporary profiling logging at Phase 4.
8. Configure Dokploy auto-deploy or a documented deploy pipeline.
9. Add error/alert dashboards for sync duration, 429s, event projection lag, bucket freshness.
10. Move admin SSH/Dokploy fully behind Tailscale and add MFA/SSO if the admin surface grows.

---

## 14. Quick reference

### Ports

| Port | Exposure |
|---|---|
| 80/443 | Public via Traefik |
| 22 | Public key-only (current); Tailscale also |
| 8080 | Host-published but firewalled from public |
| 8081 | Tailscale only |
| 3000/5000 | Dokploy; Tailscale only |
| 5433 | Local test Postgres only |
| 5434 | Other stack Postgres; externally filtered |
| 6379 | Other stack Redis; externally filtered |

### Key env flags

```env
ARBITRAGE_MODE=release
ARBITRAGE_HOST=0.0.0.0
ARBITRAGE_PORT=8080
ARBITRAGE_ADMIN_HOST=0.0.0.0
ARBITRAGE_ADMIN_PORT=8081
ARBITRAGE_TRUSTED_PROXIES=10.0.1.0/24
ARBITRAGE_PUBLIC_ORIGIN=https://hyperscanai.xyz
ARBITRAGE_CORS_ORIGINS=https://hyperscanai.xyz
ARBITRAGE_COOKIE_SECURE=true
ARBITRAGE_CAPTCHA_ENABLED=true
ARBITRAGE_WALLET_EVENTS_INCREMENTAL=true
ARBITRAGE_TRADE_RECONSTRUCT_INCREMENTAL=true
ARBITRAGE_INCREMENTAL_CANARY_PERCENT=5
ARBITRAGE_SYNC_OVERLAP=5m
ARBITRAGE_BUCKET_PROJECTOR_ENABLED=false
```

### Common checks

```text
curl https://api.hyperscanai.xyz/health
curl -I https://hyperscanai.xyz/vi
curl http://100.77.189.117:8081/health   # tailnet, expects 401 without JWT
docker service ps arbitrage-backend-backend-n4qmof
docker service logs arbitrage-backend-backend-n4qmof --tail 100
docker exec <postgres-container> psql -U arbitrage -d arbitrage
```

### Local development

Backend:

```text
go run ./cmd/server
go test ./...
```

Frontend:

```text
pnpm install
pnpm dev
pnpm type-check
pnpm build
pnpm test
```
