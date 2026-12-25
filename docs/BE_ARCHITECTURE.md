# HyperScan AI — Backend Architecture (Deep Dive)

> **Last verified:** 2026-12-25  
> **Repo:** `go_be_arbitrage`  
> **Production ref:** BE `7fd1d08`  
> **Reading goal:** understand the backend without reading every Go file.  
> **Companion:** `docs/SYSTEM_DESIGN.md` (full system, FE + VPS).  
> **Code excerpts:** abridged for orientation (ellipses omit validation/scanning); the referenced files are authoritative.

---

## 1. Backend in one page

The backend is a single Go service with two HTTP listeners and a set of background workers:

```text
                    ┌──────────────────────────────┐
                    │        Go process            │
                    │                              │
 Internet ──443──►  │  public HTTP :8080           │
                    │    auth / scanner / groups   │
                    │    follows / funding / WS    │
                    │                              │
 Tailnet ──8081──►  │  admin HTTP :8081            │
                    │    admin / trading / storage │
                    │    swagger                   │
                    │                              │
                    │  background workers:         │
                    │    discovery / sync          │
                    │    funding collector         │
                    │    alerts / retention        │
                    │    Telegram / logo / WS      │
                    └──────────────┬───────────────┘
                                   │
                              PostgreSQL 16
```

Core properties:

- One binary: `cmd/server`.
- One PostgreSQL database.
- No Redis usage in application code (the deployed Redis container is currently unused).
- Single backend replica.
- Public traffic goes through Traefik; admin traffic is restricted to Tailscale.
- Long-running analytics are precomputed/read-modeled; wallet detail tabs are live/on-demand.
- The system is designed around **idempotent recompute**, not blind incremental counters.

---

## 2. Process and startup model

### 2.1 Entry point

`cmd/server/main.go`:

1. Loads `.env` (`godotenv`).
2. Loads config from environment.
3. Loads i18n messages.
4. Handles subcommands:
   - `migrate up|down|version|force|goto`
   - `admin reset-password`
   - `trader backfill-incremental-state`
5. Builds `app.New(cfg)`.
6. Runs `application.Run()`.

Migrations are **not automatic** on server start. They are explicit.

### 2.2 Startup sequence in `app.New`

1. Create logger.
2. Connect PostgreSQL pool.
3. Create auth service/repository; ensure configured admin exists.
4. Create domain services:
   - venue, instrument
   - market, orderbook, unified state
   - storage, retention
   - funding arbitrage
   - opportunity, strategy, risk, execution, reconciliation
5. Create trader services:
   - registry/repository
   - group repository
   - follow repository
   - trader service + caches
   - discovery service
   - sync service
   - bucket projector (may be disabled)
   - activity hub/WebSocket
6. Create Telegram/notify services.
7. Create funding collector.
8. Build public and admin HTTP engines.
9. Return `App`.

### 2.3 Startup sequence in `app.Run`

Workers are started as goroutines:

- funding collector
- opportunity scanner
- refresh-token cleanup
- retention cleanup
- asset-logo resolver/prewarm/cleanup
- trader discovery
- trader sync
- group alert evaluator
- WS trade discovery/harvest
- overview snapshot worker
- bucket projector (no-op if disabled)
- Telegram bot/polling
- notify supervisor/dispatcher/worker
- public + admin HTTP server

Shutdown:

- receives SIGINT/SIGTERM
- stops HTTP servers
- stops logo resolver
- cancels worker context
- closes PostgreSQL pool

There is no distributed coordination layer. The process is designed for one replica; adding replicas would require replacing in-memory caches/limits and coordinating locks.

---

## 3. Package map

| Package | Responsibility | Start reading |
|---|---|---|
| `cmd/server` | process entrypoint/subcommands | `main.go` |
| `internal/app` | dependency wiring, workers, lifecycle | `app.go` |
| `internal/httpserver` | public/admin engines, route registration, timeouts | `server.go`, `routes.go` |
| `internal/httpserver/middleware` | auth, CORS, locale, logger, rate limit, request ID | `auth.go`, `ratelimit.go` |
| `internal/auth` | email/password, SIWE, JWT, refresh tokens, CAPTCHA | `service.go`, `web3.go` |
| `internal/trader` | registry, discovery, sync, fills, analytics, live detail, overview, buckets, WS | `sync.go`, `service.go` |
| `internal/tradergroup` | groups, members, analytics, alerts | `handler.go`, `repository.go` |
| `internal/traderfollow` | independent follows, alias, notify preference | `repository.go` |
| `internal/notify` | alert outbox/dedup/dispatch | `repository.go`, `worker.go` |
| `internal/telegram` | bot linking, messages, sender | `handler.go`, `sender.go` |
| `internal/market` | market data ingestion | `handler.go`, `service.go` |
| `internal/orderbook` | orderbook read model + WS | `handler.go`, `handler_ws.go` |
| `internal/unifiedstate` | unified instrument state + depth | `handler.go` |
| `internal/fundingarbitrage` | funding spread API | `service.go`, `handler.go` |
| `internal/opportunity` | opportunity scanner | `engine.go` |
| `internal/strategy` | strategy engine | `service.go` |
| `internal/risk` | risk policies/kill switch | `service.go` |
| `internal/execution` | execution engine | `service.go` |
| `internal/reconciliation` | reconciliation runs | `service.go` |
| `internal/storage` | opportunities/audit/replay/retention | `retention_service.go` |
| `internal/venue` | venue registry | `service.go` |
| `internal/instrument` | canonical/venue instruments | `service.go` |
| `internal/assetlogo` | logo resolution/cache/storage | `resolver.go` |
| `internal/appsettings` | admin-configurable settings | `service.go` |
| `internal/copytrade` | copy trade configs/signals/fills | `service.go` |
| `internal/strategybot` | strategy bots/backtests/sessions | `service.go` |
| `internal/search` | search suggestions | `service.go` |
| `internal/notificationpref` | notification preferences | `service.go` |
| `internal/realtime` | realtime fill matcher/status | `handler.go` |
| `internal/hyperliquid` | upstream Hyperliquid clients/WS | `client.go`, `live.go` |
| `internal/collector` | funding collector | `collector.go` |
| `internal/config` | env config + validation | `config.go` |
| `internal/database` | pgx pool + migrations | `database.go`, `migrate.go` |
| `internal/domain` | error codes/types | `errors.go` |
| `internal/api` | response envelope/helpers | `response.go` |
| `internal/logger` | structured logging | `logger.go` |

---

## 4. HTTP architecture

### 4.1 Two engines, two listeners

`internal/httpserver.Server` owns:

- `publicEngine` + `publicServer`
- `adminEngine` + `adminServer`

Public listener:

- Port `ARBITRAGE_PORT` (default 8080).
- Trusted proxies from `ARBITRAGE_TRUSTED_PROXIES`.
- Public/auth/user routes.
- No admin routes registered.

Admin listener:

- Port `ARBITRAGE_ADMIN_PORT` (default 8081).
- `SetTrustedProxies(nil)`.
- Applies JWT + `RequireRole("admin")` at the engine level.
- All admin/trading/storage/swagger routes.
- Intended to be reachable only over Tailscale.

### 4.2 Middleware order

Public:

```text
RequestID
  -> Logger
    -> CORS
      -> Locale
        -> route-specific:
           JWT (where required)
           rate limit (auth/wallet)
           timeout (long reads)
```

Admin:

```text
RequestID
  -> Logger
    -> CORS
      -> JWT
        -> RequireRole("admin")
          -> Locale
            -> routes
```

### 4.3 Route surface

**Public**

```text
/health
/ready
/v1/ping

/v1/auth/*
  register, login, refresh
  wallet/nonce, wallet/verify
  me, logout, change-password
  wallet/link, wallet/list, wallet/unlink

/v1/public/venues
/v1/funding/arbitrage
/v1/opportunities/*

/v1/market/trades
/v1/market/ticker
/v1/market/funding
/v1/market/subscriptions

/v1/orderbook/depth
/v1/orderbook/health
/v1/orderbook/tradable
/v1/orderbook/ws

/v1/unified/instruments
/v1/unified/instruments/:id
/v1/unified/instruments/:id/depth
/v1/unified/health
/v1/unified/ws

/v1/instruments
/v1/instruments/tradable
/v1/instruments/:id
/v1/venue-instruments

/v1/traders/*          search/detail/read + /v1/traders/ws
/v1/trader-groups/*
/v1/trader-follows/*
/v1/telegram/*
/v1/assets/logos/:assetId
```

**Admin**

```text
/v1/venues/*
/v1/instruments/* (writes)
/v1/venue-instruments (writes)
/v1/market/subscribe
/v1/orderbook/resync
/v1/admin/traders/*
/v1/admin/telegram/settings
/v1/admin/perp-dexes
/v1/admin/settings
/v1/admin/assets/logos/*
/v1/storage/*
/v1/strategies/*
/v1/risk/*
/v1/executions/*
/v1/reconciliation/*
/swagger/*
```

### 4.4 Error envelope

Success:

```json
{ "success": true, "data": ... , "meta": ... }
```

Error:

```json
{
  "success": false,
  "error": {
    "code": "AUTH-003",
    "message": "...",
    "details": null,
    "request_id": "..."
  }
}
```

Error codes are domain constants (`AUTH-*`, `COMMON-*`, `TRADER-*`, etc.). i18n translates by `MessageKey` or code.

### 4.5 Timeouts and limits

- HTTP read timeout: 15s.
- HTTP write timeout: 90s (long upstream reads).
- Idle timeout: 60s.
- Trader public reads use a 55s route timeout.
- Wallet sync timeout: 10 minutes.
- Auth rate limits:
  - register: 3/hour/IP + 10/day/IP
  - login: 5/min/IP + 10/hour/email
  - wallet nonce/verify: 10/min/IP + 5/min/address
  - refresh: 30/min/IP
- General authenticated limit: 120/min/user/IP.
- Buckets are in-memory per process.

### 4.6 CORS

- Exact `ARBITRAGE_CORS_ORIGINS` only.
- No wildcard with credentials.
- `Vary: Origin`.
- Public CORS middleware is applied to public listener; admin listener also has CORS config but is intended for Tailscale/CLI use.

---

## 5. Authentication and session architecture

### 5.1 Email/password

- `POST /v1/auth/register`
- `POST /v1/auth/login`
- bcrypt hashing.
- Role defaults to `user`.
- Public registration; production requires Turnstile.
- Login errors are generic to avoid account enumeration.
- Password policy: minimum 8 in code; registration handler/model enforces 8..128.

### 5.2 Wallet/SIWE

Flow:

```text
POST /v1/auth/wallet/nonce
  -> server generates random nonce, stores (address, chain, TTL)
  -> frontend builds SIWE message
  -> wallet signs
POST /v1/auth/wallet/verify
  -> parse SIWE
  -> validate domain + chain + time window
  -> find nonce (address/chain)
  -> verify EIP-191 signature
  -> atomically mark nonce used
  -> find/create user + wallet
  -> issue session
```

New wallet users get role `user`.

Linked wallets:

- `POST /v1/auth/wallet/link`
- `GET /v1/auth/wallet/list`
- `DELETE /v1/auth/wallet/:wallet_id`
- Cannot unlink the last wallet.

### 5.3 JWT access token

Claims:

- `user_id`
- `tenant_id`
- `role`
- `typ = access`
- `iss = arbitrage-platform`
- `sub = user_id`
- `aud = arbitrage-api`
- `jti`
- `iat/nbf/exp`

Validation:

- HMAC only.
- Issuer/audience checked.
- 15-minute default lifetime.

### 5.4 Refresh token

- Opaque random token, not a JWT.
- SHA-256 hash stored in `refresh_tokens`.
- Family/rotation fields:
  - `family_id`
  - `rotated_at`
  - `replaced_by_hash`
- Atomic rotation:
  - revoke old row
  - insert new row in same family
- Reuse of an already-rotated token → revoke family.
- Cookie:
  - production: `__Host-refresh`
  - `HttpOnly; Secure; SameSite=Lax; Path=/`
  - no `Domain`
- Login/register/wallet verify set the cookie.
- Refresh reads cookie; logout clears it.

### 5.5 Admin

- Admin user is seeded from `ARBITRAGE_ADMIN_EMAIL`/`ARBITRAGE_ADMIN_PASSWORD` if missing.
- Admin routes require role `admin`.
- Network layer additionally limits them to Tailscale.
- There is no app-level MFA.

### 5.6 CAPTCHA

- `internal/auth/turnstile.go` + `internal/captcha/turnstile.go`.
- Registration requires `captcha_token`.
- Server verifies with Cloudflare Turnstile.
- Production is configured to require CAPTCHA.
- Current production blocker: Turnstile site/secret keys are not configured, so registration returns `AUTH-017`.

---

## 6. Trader domain

This is the core of the backend.

### 6.1 Mental model

```text
trader_registry
  = "wallets we know about" (one row per venue + wallet)

trader_sync_state
  = "where each wallet's sync is" (cursor/status/retry/flags)

trader_fill_buffer
  = "raw fills recently fetched" (short-lived staging)

trader_daily_stats
  = "durable per-day aggregates"

trader_trades
  = "durable reconstructed closed cycles"

trader_period_metrics
  = "1D/7D/30D/ALL scanner metrics"

trader_positions / summary / snapshots
  = "current and historical position/equity state"

trader_wallet_event
  = "activity events (opened/increased/reduced/closed)"

read models
  = "precomputed payloads for overview/buckets/groups"
```

### 6.2 Discovery

`DiscoveryService`:

- Runs every 15 minutes.
- Fetches Hyperliquid leaderboard (limit 500).
- Upserts discovered wallets into `trader_registry`.
- Source is `leaderboard` / `ws_trade` / `both` / `manual`.
- WS trade discovery also harvests counterparties from the public trade stream.
- `traderDiscoveryLimit = 500`.

### 6.3 Sync queue and state

`SyncService.SyncAll`:

1. Load due wallets from `trader_registry` + `trader_sync_state`.
2. Pending/never-synced wallets first.
3. Hot wallets every pass; cold wallets at `ColdInterval`.
4. Errored wallets respect exponential backoff.
5. Fan out with `Workers=4`.
6. At the end, optionally trigger bucket refresh.

`SyncWallet` per wallet:

```text
EnsureSyncState
  -> determine start (full lookback or cursor)
  -> fetch fills
  -> upsert fills into trader_fill_buffer
  -> recompute affected daily stats/trades
  -> project wallet events
  -> update sync cursor/status
  -> refresh equity/positions if due
  -> daily position snapshot
  -> recalc period metrics
  -> purge old fill buffer
```

### 6.4 Sync options

`DefaultSyncOptions`:

| Option | Default |
|---|---|
| Full lookback | 365d |
| Purge retention | 60d |
| Stale after | 24h |
| Leaderboard ref fresh | 24h |
| Wallet timeout | 10m |
| Workers | 1 (production overrides to 4) |
| Cold after | 7d |
| Cold interval | 24h |
| Portfolio interval | 24h |
| Incremental overlap | 5m |
| Incremental canary | 100 (production currently 5) |

### 6.5 Fill buffer

`trader_fill_buffer`:

- One row per `(venue, wallet, market, exchange_tid)`.
- Insert is idempotent: `ON CONFLICT DO NOTHING`.
- Cursor fields: `filled_at`, `exchange_tid`.
- Retention is enforced by sync purge, not the global retention worker.
- The buffer is staging only; durable analytics are in daily/period/trade tables.

### 6.6 Trade reconstruction, daily stats, and period metrics

#### 6.6.1 Fill-to-cycle reconstruction

`internal/trader/reconstruct.go` implements a deterministic cycle model over raw fills:

1. Sort fills by `(FilledAt, Tid)`; ties are broken by exchange trade id.
2. Maintain a signed position per market. `BUY` adds quantity; `SELL` subtracts.
3. Maintain one `OpenCycle` per market while the position is non-zero.
4. Emit a `CompletedTrade` when the position reaches zero, or when a sign flip closes the old side.
5. Persist the still-open cycle as `CycleState` for incremental runs.

Per-fill classification:

| Before | After | Meaning | Effect |
|---|---|---|---|
| `0` | non-zero | open from flat | add opening leg |
| same sign, `abs(after) > abs(before)` | larger | increase | add opening leg |
| same sign, `abs(after) < abs(before)`, `after != 0` | smaller | reduce | add closing leg |
| non-zero | `0` | flat | add closing leg, emit trade |
| non-zero | opposite sign | flip | close `abs(before)` and emit old cycle, then open `abs(after)` as a new cycle |

The flip fill is a special case:

- The entire fill's volume, `closedPnl`, fee, and fill count are attributed to the **old** cycle.
- The new cycle receives only the opening quantity and notional at the flip price.
- This matches the existing legacy semantics; it is not two independent fills.

`CompletedTrade` fields:

- `Volume = Σ abs(qty * price)` over all fills in the cycle.
- `PnL = Σ closedPnl` over all fills in the cycle.
- `Fees = Σ fee`.
- `Net = PnL - Fees`.
- `Win` means `Net > 0`; `Breakeven` means `Net == 0`; otherwise loss.
- `EntryPrice = Σ(open qty * price) / Σ(open qty)`; null if no opening leg.
- `ExitPrice = Σ(close qty * price) / Σ(close qty)`; null if no closing leg.
- `Size = Σ open qty`, falling back to `Σ close qty` for truncated histories.
- `OpenTime` is the first fill in the cycle; `CloseTime` is the fill that flattened or flipped it.

Close time is the attribution time. A cycle opened on one day and closed on another contributes PnL, win/loss, and holding time to the **close day**. Funding is tracked separately and never changes win/loss.

History truncation is explicit: if the buffer starts mid-position, the first cycle starts at the first available fill. Entry price/size may be wrong or null for that synthetic cycle; this is a documented limitation, not repaired by inventing fills.

Implementation excerpt (`internal/trader/reconstruct.go`):

```go
func ApplyTradeFills(state map[string]*CycleState, fills []Fill) ([]CompletedTrade, map[string]*CycleState) {
    ordered := append([]Fill(nil), fills...)
    sort.SliceStable(ordered, func(i, j int) bool {
        if ordered[i].FilledAt.Equal(ordered[j].FilledAt) {
            return ordered[i].Tid < ordered[j].Tid
        }
        return ordered[i].FilledAt.Before(ordered[j].FilledAt)
    })

    pos := map[string]float64{}
    open := map[string]*OpenCycle{}
    for m, st := range state {
        if st == nil {
            continue
        }
        pos[m] = st.Pos
        if st.Open != nil {
            oc := *st.Open
            open[m] = &oc
        }
    }

    var out []CompletedTrade
    emit := func(m string, c *OpenCycle, at time.Time) {
        out = append(out, CompletedTrade{
            Market: m, Long: c.Long, OpenTime: c.Open, CloseTime: at,
            Volume: c.Volume, PnL: c.PnL, Fees: c.Fees, Fills: c.Fills,
            EntryPrice: avgPrice(c.OpenNotional, c.OpenQty),
            ExitPrice:  avgPrice(c.CloseNotional, c.CloseQty),
            Size:       cycleSize(c.OpenQty, c.CloseQty),
        })
    }

    for _, f := range ordered {
        if f.Quantity == 0 {
            continue
        }
        q := f.Quantity
        if !f.Buy {
            q = -q
        }
        before := pos[f.Market]
        after := before + q
        qtyAbs := abs(f.Quantity)
        notional := qtyAbs * f.Price

        c := open[f.Market]
        if c == nil {
            c = &OpenCycle{Market: f.Market, Long: q > 0, Open: f.FilledAt}
            open[f.Market] = c
        }
        c.Volume += abs(f.Quantity * f.Price)
        c.PnL += f.ClosedPnL
        c.Fees += f.Fee
        c.Fills++

        if before != 0 && sgn(after) != sgn(before) {
            closePortion := abs(before)
            openPortion := abs(after)
            c.CloseQty += closePortion
            c.CloseNotional += closePortion * f.Price
            emit(f.Market, c, f.FilledAt)
            delete(open, f.Market)
            if after != 0 {
                nc := &OpenCycle{Market: f.Market, Long: after > 0, Open: f.FilledAt}
                nc.OpenQty += openPortion
                nc.OpenNotional += openPortion * f.Price
                open[f.Market] = nc
            }
        } else if before == 0 {
            c.OpenQty += qtyAbs
            c.OpenNotional += notional
        } else if abs(after) > abs(before) {
            c.OpenQty += qtyAbs
            c.OpenNotional += notional
        } else {
            c.CloseQty += qtyAbs
            c.CloseNotional += notional
            if after == 0 {
                emit(f.Market, c, f.FilledAt)
                delete(open, f.Market)
            }
        }
        pos[f.Market] = after
    }

    next := map[string]*CycleState{}
    for m, p := range pos {
        st := &CycleState{Market: m, Pos: p}
        if oc, ok := open[m]; ok {
            st.Open = oc
        }
        if st.Open != nil || p != 0 {
            next[m] = st
        }
    }
    return out, next
}

func (t CompletedTrade) Net() float64       { return t.PnL - t.Fees }
func (t CompletedTrade) Win() bool          { return t.Net() > 0 }
func (t CompletedTrade) Breakeven() bool    { return t.Net() == 0 }
func (t CompletedTrade) HoldingSeconds() float64 {
    return t.CloseTime.Sub(t.OpenTime).Seconds()
}
```

`ReconstructTrades` is the stateless wrapper: `ApplyTradeFills(nil, fills)`. `recomputeAffectedIncremental` calls the stateful version with `trader_wallet_cycle_state` rows.

#### 6.6.2 Daily rollup and recompute

`RollupDay` mixes two different clocks by design:

- Trade count, win/loss, realized PnL, gross profit/loss, long/short counts, holding time, and `last_trade_at` come from trades **closed** on that UTC day.
- Volume and fees come from fills **executed** on that UTC day.

Consequences:

- A position opened on day 1 and closed on day 2 has its volume counted on day 1 and its PnL counted on day 2.
- Period volume and period PnL therefore do not describe exactly the same cohort of trades. ROI fallback (`pnl / volume`) inherits this boundary effect.
- `trader_daily_stats.last_trade_at` is a close-time timestamp, not a fill timestamp.

`recomputeAffected`:

1. Compute affected days from all fetched fills inside the 60-day purge window.
2. Load the full buffered fill range once and reconstruct cycles, so cross-day cycles stay whole.
3. Add the close day of every emitted trade to the affected-day set.
4. For each affected day, load that day's fills, call `RollupDay`, upsert `trader_daily_stats`, and replace `trader_trades` for that day.
5. Leave days older than the purge cutoff untouched.

The operation is idempotent: rerunning with the same buffer produces the same daily rows and trades. `ReplaceTradesForDay` is a delete/insert per day, not an incremental counter.

Implementation excerpt (`internal/trader/reconstruct.go`, `sync.go`):

```go
func RollupDay(venueIDOfDay, addr string, day time.Time, fills []Fill, trades []CompletedTrade) *DailyStats {
    _ = venueIDOfDay
    _ = addr
    s := &DailyStats{StatDate: day.UTC().Truncate(24 * time.Hour)}
    var pnl, fees, volume, grossProfit, grossLoss, holdSum float64
    var holdN int64
    var lastTrade *time.Time

    for _, t := range trades {
        net := t.Net()
        s.TradeCount++
        switch {
        case t.Breakeven():
            s.BreakevenCount++
        case t.Win():
            s.WinCount++
        default:
            s.LossCount++
        }
        pnl += net
        if net > 0 {
            grossProfit += net
        } else if net < 0 {
            grossLoss += net
        }
        if t.Long {
            s.LongCount++
            if t.Win() {
                s.LongWins++
            }
        } else {
            s.ShortCount++
            if t.Win() {
                s.ShortWins++
            }
        }
        holdSum += t.HoldingSeconds()
        holdN++
        ct := t.CloseTime
        if lastTrade == nil || ct.After(*lastTrade) {
            lastTrade = &ct
        }
    }

    for _, f := range fills {
        volume += abs(f.Quantity * f.Price)
        fees += f.Fee
    }

    s.RealizedPnL = &pnl
    s.Fees = fees
    s.Volume = &volume
    s.GrossProfit = &grossProfit
    s.GrossLoss = &grossLoss
    s.HoldingTimeSecSum = holdSum
    s.HoldingTimeSecCount = holdN
    s.LastTradeAt = lastTrade
    return s
}
```

Affected-day selection in `recomputeAffected`:

```go
cutoff := now.Add(-s.opts.PurgeRetention)
daySet := map[string]bool{}
for _, f := range fetched {
    if f.FilledAt.Before(cutoff) {
        continue
    }
    daySet[f.FilledAt.UTC().Truncate(24*time.Hour).Format("2006-01-02")] = true
}

all, err := s.repo.LoadBufferFills(ctx, s.venueID, addr, cutoff, now.Add(time.Second))
if err != nil {
    return err
}
byCloseDay := map[string][]CompletedTrade{}
for _, t := range ReconstructTrades(all) {
    if t.CloseTime.Before(cutoff) {
        continue
    }
    key := t.CloseTime.UTC().Truncate(24 * time.Hour).Format("2006-01-02")
    byCloseDay[key] = append(byCloseDay[key], t)
    daySet[key] = true
}

for key := range daySet {
    day, _ := time.Parse("2006-01-02", key)
    day = day.UTC()
    dayFills, err := s.repo.LoadBufferFills(ctx, s.venueID, addr, day, day.Add(24*time.Hour))
    if err != nil {
        return err
    }
    row := RollupDay("", addr, day, dayFills, byCloseDay[key])
    row.VenueID = s.venueID
    row.WalletAddress = addr
    if err := s.repo.UpsertDailyStats(ctx, row); err != nil {
        return err
    }
    if err := s.repo.ReplaceTradesForDay(ctx, s.venueID, addr, day, byCloseDay[key]); err != nil {
        return err
    }
}
```

#### 6.6.3 Period aggregation

`recalcAll` always rebuilds four rows: `1D`, `7D`, `30D`, `ALL`.

Lookbacks:

| Period | Window | Leaderboard source |
|---|---|---|
| `1D` | 24 hours | `day` |
| `7D` | 7 days | `week` |
| `30D` | 30 days | `month` |
| `ALL` | 365 days | `allTime` |

`ALL` is a 365-day rolling window, **not** lifetime history.

The lookback is converted to a UTC date when querying `trader_daily_stats`: `stat_date >= from-date AND stat_date <= now-date`. The effective window is therefore whole calendar days, inclusive, not an exact duration:

- `1D` can cover nearly 48 hours.
- `7D` can cover up to 8 calendar dates.
- The same date-inclusive boundary applies to `ListEquityDaily`.

`recalcPeriod` loads the daily rows, sums them, and writes one `trader_period_metrics` row. Formulas:

| Field | Formula / source |
|---|---|
| `trade_count` | `Σ daily.trade_count` (includes breakeven) |
| `realized_pnl` | `Σ daily.realized_pnl`; always the computed value |
| `pnl` (display) | fresh leaderboard window PnL if available, else `realized_pnl` |
| `pnl_source` | `leaderboard` when leaderboard PnL is fresh, else `computed` |
| `roi_source` | `leaderboard` when leaderboard ROI is fresh, else `fallback` |
| `volume` | `Σ daily.volume` |
| `gross_profit` | `Σ daily.gross_profit` (positive nets) |
| `gross_loss` | `Σ daily.gross_loss` (negative nets) |
| `win_rate` | `100 * wins / (wins + losses)`; breakeven excluded; `NULL` if no decided trades |
| `profit_factor` | `gross_profit / abs(gross_loss)`; `NULL` if gross loss is `NULL` or zero, no losing trades, or fewer than 10 trades; never `Inf`/`NaN` |
| `avg_trade_pnl` | `realized_pnl / trade_count`; `NULL` if no trades |
| `avg_holding_time_sec` | `Σ holding_time_sec_sum / Σ holding_time_sec_count`; `NULL` if no closed trades |
| `long_count` / `long_wins` | `Σ daily` |
| `short_count` / `short_wins` | `Σ daily` |
| `last_trade_at` | max daily `last_trade_at` |
| `max_drawdown_pct` | see §6.6.4 |
| `as_of` | success: now; stale/error: last successful fills sync when available, otherwise now |
| `data_status` | `ready`, `stale`, `error`, or `syncing` |
| `is_partial` | propagated from truncated upstream fetch |
| `calculation_version` | `1` (`CurrentCalculationVersion`) |

Implementation excerpt (`internal/trader/sync.go`):

```go
func (s *SyncService) recalcAll(ctx context.Context, addr string, now time.Time, partial bool, lastSuccess *time.Time, failed bool) error {
    status := DataReady
    asOf := now
    switch {
    case failed:
        status = DataError
        if lastSuccess != nil {
            asOf = *lastSuccess
        }
    case lastSuccess == nil:
        status = DataSyncing
    case now.Sub(*lastSuccess) > s.opts.StaleAfter:
        status = DataStale
        asOf = *lastSuccess
    }
    var errs []error
    for _, period := range []string{Period1D, Period7D, Period30D, PeriodALL} {
        if err := s.recalcPeriod(ctx, addr, period, now, partial, status, asOf); err != nil {
            log.Printf("recalcPeriod %s failed for %s: %v", period, addr, err)
            errs = append(errs, err)
        }
    }
    return errors.Join(errs...)
}

func (s *SyncService) recalcPeriod(ctx context.Context, addr, period string, now time.Time, partial bool, status DataStatus, asOf time.Time) error {
    from := now.Add(-periodLookbacks[period])
    days, err := s.repo.ListDailyStats(ctx, s.venueID, addr, from, now)
    if err != nil {
        return err
    }
    m := &PeriodMetrics{
        VenueID: s.venueID, WalletAddress: addr, Period: period,
        AsOf: asOf.UTC(), DataStatus: status, IsPartial: partial,
        CalculationVersion: CurrentCalculationVersion,
    }
    if len(days) == 0 {
        return s.repo.UpsertPeriodMetrics(ctx, m)
    }

    var trades, wins, losses int64
    var pnl, volume, gp, gl, holdSum float64
    var holdN int64
    var lastTrade *time.Time
    for _, d := range days {
        trades += d.TradeCount
        wins += d.WinCount
        losses += d.LossCount
        if d.RealizedPnL != nil {
            pnl += *d.RealizedPnL
        }
        if d.Volume != nil {
            volume += *d.Volume
        }
        if d.GrossProfit != nil {
            gp += *d.GrossProfit
        }
        if d.GrossLoss != nil {
            gl += *d.GrossLoss
        }
        holdSum += d.HoldingTimeSecSum
        holdN += d.HoldingTimeSecCount
        if d.LastTradeAt != nil && (lastTrade == nil || d.LastTradeAt.After(*lastTrade)) {
            t := *d.LastTradeAt
            lastTrade = &t
        }
    }

    tc := trades
    m.TradeCount = &tc
    m.RealizedPnL = &pnl
    m.PnL = s.resolvePnL(ctx, addr, period, &pnl, now)
    m.Volume = &volume
    m.GrossProfit = &gp
    m.GrossLoss = &gl
    m.WinRate = WinRatePct(wins, losses)
    m.ProfitFactor = ProfitFactor(&gp, &gl)
    m.AvgTradePnL = AvgTradePnL(&pnl, trades)
    m.AvgHoldingTimeSec = AvgHoldingSec(holdSum, holdN)
    m.LastTradeAt = lastTrade

    var lw, sw, lc, sc int64
    for _, d := range days {
        lw += d.LongWins
        sw += d.ShortWins
        lc += d.LongCount
        sc += d.ShortCount
    }
    m.LongWins, m.ShortWins, m.LongCount, m.ShortCount = &lw, &sw, &lc, &sc
    m.ROI = s.resolveROI(ctx, addr, period, &pnl, &volume, now)
    if curve, err := s.repo.ListEquityDaily(ctx, s.venueID, addr, from, now); err == nil {
        m.MaxDrawdownPct = MaxDrawdownPct(curve)
    }
    return s.repo.UpsertPeriodMetrics(ctx, m)
}

func (s *SyncService) resolveROI(ctx context.Context, addr, period string, pnl, volume *float64, now time.Time) *float64 {
    window, ok := LBWindowForPeriod[period]
    if ok {
        if ref, err := s.repo.GetLeaderboardRef(ctx, s.venueID, addr, window); err == nil &&
            ref != nil && ref.ROI != nil && now.Sub(ref.FetchedAt) <= s.opts.LBRefFresh {
            v := *ref.ROI * 100
            return &v
        }
    }
    return FallbackROIPct(pnl, volume)
}

func (s *SyncService) resolvePnL(ctx context.Context, addr, period string, realized *float64, now time.Time) *float64 {
    window, ok := LBWindowForPeriod[period]
    if ok {
        if ref, err := s.repo.GetLeaderboardRef(ctx, s.venueID, addr, window); err == nil &&
            ref != nil && ref.PnL != nil && now.Sub(ref.FetchedAt) <= s.opts.LBRefFresh {
            v := *ref.PnL
            return &v
        }
    }
    return realized
}
```

The metric helpers are literal (`internal/trader/reconstruct.go`):

```go
func WinRatePct(wins, losses int64) *float64 {
    if wins+losses == 0 {
        return nil
    }
    v := 100 * float64(wins) / float64(wins+losses)
    return &v
}

func ProfitFactor(grossProfit, grossLoss *float64) *float64 {
    if grossProfit == nil || grossLoss == nil || *grossLoss == 0 {
        return nil
    }
    gl := *grossLoss
    if gl < 0 {
        gl = -gl
    }
    v := *grossProfit / gl
    return &v
}

func FallbackROIPct(pnl, volume *float64) *float64 {
    if pnl == nil || volume == nil || *volume == 0 {
        return nil
    }
    v := 100 * *pnl / *volume
    return &v
}
```

Source precedence is deliberately mixed:

- **Display PnL**: fresh leaderboard `PnL` wins; otherwise computed realized PnL.
- **Realized PnL**: always computed from daily stats; used for reconciliation.
- **ROI**: fresh leaderboard `ROI * 100` wins; otherwise `100 * realized_pnl / volume`.
- Freshness for both passthroughs is 24 hours (`LBRefFresh`).

Therefore a single row can contain leaderboard PnL with fallback ROI based on realized PnL. Consumers must not assume `roi == pnl / volume` or `pnl == realized_pnl`. The fallback formula is stamped v1 and must be versioned if changed.

Status behavior:

- Fetch success: `ready`, `as_of = now`.
- Fetch failure: `error`; metrics are recomputed from the last known daily rows and `as_of` stays at the last successful fills sync when one exists.
- No successful sync yet and no failure: `syncing`. A first fetch failure is `error`, not `syncing`.
- Last successful sync older than `StaleAfter` (24h): `stale`, `as_of` stays at the last success.
- Empty window: a row is still written with nil metrics and the current status, rather than deleting the row.

#### 6.6.4 Equity and drawdown

Equity comes from the venue portfolio endpoint (`day`, `week`, `month`, `allTime` account-value series):

- Samples are grouped by UTC day.
- `start_equity` = first sample; `end_equity` = last sample; `peak_equity` = max sample.
- `daily_return = end_equity / start_equity - 1`; null when start is zero.
- `net_cash_flow` is always `NULL`: deposits/withdrawals cannot be derived from account value alone, so returns and drawdown conflate cash flows with performance.
- The equity job is auxiliary: portfolio failures are logged and do not fail the fills sync. Equity can lag fills by the portfolio refresh interval (24h).
- Intraday "day" samples are stored separately in `trader_equity_intraday` for wallet detail; scanner drawdown does not use them.

`MaxDrawdownPct`:

- Input is the ordered list of stored `end_equity` values, not `peak_equity` and not individual trades.
- Tracks the running peak; computes `(peak - value) / peak * 100`; keeps the maximum.
- Example: `100 -> 120 -> 90` gives `25.0`.
- Empty curve: `NULL`; non-declining curve: `0`.
- Missing equity days are skipped.
- If the equity-history query fails, drawdown stays `NULL`; the error is ignored and does not fail the period write.
- Because only daily end values are used, intraday drawdown is understated; because cash flows are not adjusted, deposits/withdrawals distort the result.
- This is account-level mark-to-market drawdown, not trade-level drawdown.

Implementation excerpt (`internal/trader/equity.go`):

```go
func AggregateEquityDaily(points []EquityPoint) map[string]EquityDay {
    byDay := map[string][]EquityPoint{}
    for _, p := range points {
        key := p.Time.UTC().Truncate(24 * time.Hour).Format("2006-01-02")
        byDay[key] = append(byDay[key], p)
    }
    out := map[string]EquityDay{}
    for key, pts := range byDay {
        sort.SliceStable(pts, func(i, j int) bool { return pts[i].Time.Before(pts[j].Time) })
        day, _ := time.Parse("2006-01-02", key)
        d := EquityDay{Date: day.UTC()}
        peak := pts[0].Value
        for _, p := range pts {
            if p.Value > peak {
                peak = p.Value
            }
        }
        s, e := pts[0].Value, pts[len(pts)-1].Value
        d.StartEquity, d.EndEquity, d.PeakEquity = &s, &e, &peak
        if s != 0 {
            r := e/s - 1
            d.DailyReturn = &r
        }
        out[key] = d
    }
    return out
}

func MaxDrawdownPct(values []float64) *float64 {
    if len(values) == 0 {
        return nil
    }
    peak := values[0]
    maxDD := 0.0
    for _, v := range values[1:] {
        if v > peak {
            peak = v
        }
        if peak > 0 {
            if dd := (peak - v) / peak * 100; dd > maxDD {
                maxDD = dd
            }
        }
    }
    return &maxDD
}
```

Equity writer (`syncEquity`) only persists when the portfolio interval has elapsed:

```go
if s.portfolio != nil && (state.LastPortfolioSyncAt == nil ||
    now.Sub(*state.LastPortfolioSyncAt) >= s.opts.PortfolioInterval) {
    s.syncEquity(ctx, addr, now)
}
```

### 6.7 Incremental wallet events

State table: `trader_wallet_event_state`.

Fields:

- `net_position`
- `last_filled_at`
- `last_filled_tid`

Flow per market:

1. Load state.
2. If missing:
   - If old events exist: initialize net position from `SUM(size_delta)`.
   - If no events but fills exist: full rebuild that market.
   - Else start at 0.
3. If a new fill is older/equal to the cursor: rebuild that market.
4. Otherwise classify only new fills from the state position.
5. Insert events idempotently by `dedup_key`.
6. Update state.

Event types:

- `position_opened`
- `position_increased`
- `position_reduced`
- `position_closed`

Sign-flip behavior is the current legacy behavior: no event is emitted for the flip itself; the position state moves to the new side.

### 6.8 Incremental trade cycles

State table: `trader_wallet_cycle_state`.

Fields include:

- net position
- open flag/direction/time
- volume/pnl/fees/fills
- open/close qty/notional
- last fill cursor

Flow per market:

1. Load cycle state.
2. If missing, initialize from the buffer (60d) by replaying fills.
3. Apply new fills with `ApplyTradeFills`.
4. Upsert newly completed trades.
5. Update cycle state.
6. Recompute affected days from day fills + day trades.

`recomputeAffectedIncremental` is used when the canary + feature flags allow it. The full-buffer `recomputeAffected` remains the fallback.

### 6.9 Reprocessing safety

`trader_sync_state.needs_reprocess` is the dirty marker:

- Set when a wallet has new fills or a previous projection/recompute failed.
- If set, sync retries even when no new fills are inserted.
- Cleared only after projection/trade/daily recompute succeed.

This avoids the classic failure: fill inserted, projection failed, next sync sees `inserted=0` and skips forever.

### 6.10 Current incremental rollout

Production flags:

```env
ARBITRAGE_WALLET_EVENTS_INCREMENTAL=true
ARBITRAGE_TRADE_RECONSTRUCT_INCREMENTAL=true
ARBITRAGE_INCREMENTAL_CANARY_PERCENT=5
ARBITRAGE_SYNC_OVERLAP=5m
```

- 5% of wallets use incremental paths.
- 95% still use full recompute paths.
- Late/out-of-order fills force a fallback.
- `trader_wallet_event_state` was backfilled to 713,882 rows.
- `trader_wallet_cycle_state` was partially backfilled (~64k); missing wallets initialize lazily.

### 6.11 Live wallet detail

Wallet detail tabs are **not** served from sync tables:

- positions
- activity
- balances
- fills
- orders
- transfers
- performance

They use `OnDemandClient` backed by the `hlLive` Hyperliquid client:

- separate pacer (200ms floor)
- concurrency ~4
- 12s per-request timeout
- TTL cache (12s)
- single-flight per key
- stale-cache fallback with `data_status=error` instead of 500

Scanner search and period metrics use synced tables; detail tabs are live.

### 6.12 Activity WebSocket / watchers

#### 6.12.1 WalletWatcher lifecycle

- `/v1/traders/ws?wallet=...`
- One refcounted `WalletWatcher` per normalized address.
- `browserRefs` counts browser WebSocket subscribers; `retained` counts non-browser subscribers such as the Telegram notifier.
- First browser subscriber or first `Retain` creates the watcher, starts the upstream 4-feed subscription, and runs the gated REST bootstrap.
- Further subscribers share the same watcher and the same upstream subscription.
- Last `Unsubscribe`/`Release` tears it down when both refcounts reach zero.
- `OnFill`/`OnOrder` are no-ops if the address has no live watcher.
- Observer fan-out is non-blocking: `observerCh` capacity 1024, overflow drops and increments `ObserverDropped`.
- WS is currently public read; origin checks/rate limits are a hardening area.

`WalletWatcher` and manager state (`internal/trader/watcher.go`):

```go
type WalletWatcher struct {
    addr string
    mu   sync.Mutex
    browserRefs  int
    retained     int
    bootstrapped bool
    state        ConnectionState
    snapshot     WalletSnapshot
    upstreamSubscribeCalls int
    stopCh                 chan struct{}

    positionTimer      *time.Timer
    positionPending    bool
    positionRefreshing bool
    lastPositionDTO    *PositionSnapshotDTO

    channels   map[string]bool
    droppedSeq int64
}

type WatcherManager struct {
    mu       sync.Mutex
    hub      *ActivityHub
    live     OnDemandClient
    upstream UpstreamDialer
    watchers map[string]*WalletWatcher
    gate     chan struct{}

    upstreamSubscribes int64
    resyncs            int64

    positionProvider PositionSnapshotProvider
    service          activityProvider

    observerMu   sync.Mutex
    observers    []func(WalletEvent)
    observerCh   chan WalletEvent
    observerDrop int64
}
```

#### 6.12.2 Subscription registration

Browser subscription path (`SubscribeWithChannels`):

```go
func (m *WatcherManager) SubscribeWithChannels(wallet string, channels []string) *ActivityClient {
    wallet = strings.ToLower(strings.TrimSpace(wallet))
    c := m.hub.Subscribe(wallet, 256)

    m.mu.Lock()
    w, ok := m.watchers[wallet]
    if !ok {
        w = &WalletWatcher{addr: wallet, state: ConnDisconnected, stopCh: make(chan struct{}), channels: normalizeChannels(channels)}
        w.snapshot.Orders = map[int64]OrderDTO{}
        m.watchers[wallet] = w
    } else {
        if channels != nil {
            w.mu.Lock()
            w.channels = normalizeChannels(channels)
            w.mu.Unlock()
        }
        if w.channels == nil {
            w.mu.Lock()
            w.channels = defaultWatcherChannels()
            w.mu.Unlock()
        }
    }

    w.mu.Lock()
    if w.channels == nil {
        w.channels = defaultWatcherChannels()
    }
    w.browserRefs++
    needBootstrap := w.browserRefs == 1 && w.retained == 0 && !w.bootstrapped
    if !w.bootstrapped {
        needBootstrap = true
        w.bootstrapped = true
    }
    w.mu.Unlock()
    m.mu.Unlock()

    if needBootstrap {
        m.bootstrap(wallet, w)
    }
    return c
}
```

Notifier subscription path (`Retain`):

```go
func (m *WatcherManager) Retain(addr string) error {
    if m == nil {
        return nil
    }
    addr = strings.ToLower(strings.TrimSpace(addr))
    m.mu.Lock()
    w, ok := m.watchers[addr]
    if !ok {
        w = &WalletWatcher{addr: addr, state: ConnDisconnected, stopCh: make(chan struct{})}
        w.snapshot.Orders = map[int64]OrderDTO{}
        m.watchers[addr] = w
    }
    w.mu.Lock()
    w.retained++
    needBootstrap := !w.bootstrapped
    if needBootstrap {
        w.bootstrapped = true
    }
    w.mu.Unlock()
    m.mu.Unlock()
    if needBootstrap {
        m.bootstrap(addr, w)
    }
    return nil
}
```

Upstream subscription and bootstrap (`bootstrap`):

```go
func (m *WatcherManager) bootstrap(wallet string, w *WalletWatcher) {
    m.setState(w, ConnReconnect, "", nil)
    if m.upstream != nil {
        _ = m.upstream.Subscribe(context.Background(), wallet)
        m.mu.Lock()
        m.upstreamSubscribes++
        w.mu.Lock()
        w.upstreamSubscribeCalls++
        w.mu.Unlock()
        m.mu.Unlock()
    }

    m.setState(w, ConnResync, "", nil)
    select {
    case m.gate <- struct{}{}:
        snap := m.resyncSnapshot(wallet)
        <-m.gate
        m.mu.Lock()
        m.resyncs++
        m.mu.Unlock()
        w.mu.Lock()
        w.snapshot = *snap
        w.mu.Unlock()
        m.emitPositionSnapshot(wallet, w, snap, ConnResync)
        m.emitBootstrapChannels(wallet, w, snap)
        m.setState(w, ConnReconcile, "", nil)
        m.emit(wallet, EvtStateUpdated, map[string]any{"as_of": snap.AsOf}, ConnReconcile)
        m.setState(w, ConnLive, "", nil)
    default:
        m.setState(w, ConnReconnect, "gate_full_retry", nil)
        go func() {
            select {
            case m.gate <- struct{}{}:
                snap := m.resyncSnapshot(wallet)
                <-m.gate
                m.mu.Lock()
                m.resyncs++
                m.mu.Unlock()
                w.mu.Lock()
                w.snapshot = *snap
                w.mu.Unlock()
                m.emitPositionSnapshot(wallet, w, snap, ConnResync)
                m.emitBootstrapChannels(wallet, w, snap)
                m.setState(w, ConnReconcile, "", nil)
                m.emit(wallet, EvtStateUpdated, map[string]any{"as_of": snap.AsOf}, ConnReconcile)
                m.setState(w, ConnLive, "", nil)
            case <-w.stopCh:
            }
        }()
    }
}
```

`Release`/`Unsubscribe` decrement refcounts and, when both are zero, delete the watcher, close `stopCh`, and call `upstream.Unsubscribe`. `Reconnect` re-calls `upstream.Subscribe` after a transport failure and reruns the same gated REST resync.

Per-address event entry points (`OnFill`, `OnOrder`) validate that the watcher still exists, update the in-memory snapshot, then call `emit`:

```go
func (m *WatcherManager) OnFill(wallet string, fill FillDTO) {
    m.mu.Lock()
    w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
    m.mu.Unlock()
    if !ok {
        return
    }
    w.mu.Lock()
    w.snapshot.Fills = append([]FillDTO{fill}, w.snapshot.Fills...)
    if len(w.snapshot.Fills) > 500 {
        w.snapshot.Fills = w.snapshot.Fills[:500]
    }
    st := w.state
    w.mu.Unlock()
    m.emit(wallet, EvtFillCreated, fill, st)
    m.schedulePositionRefresh(wallet)
}
```

### 6.13 Overview and bucket read models

Tables:

- `trader_bucket_detail`
- `trader_bucket_members`
- `trader_bucket_markets`
- `trader_bucket_counts`
- `trader_bucket_projector_state`
- `trader_overview_snapshots`

`BucketProjector`:

- full rebuild for each bucket/period
- stores payloads
- has a 30-minute worker
- has an advisory lock/watermark
- currently **disabled** in production:
  ```env
  ARBITRAGE_BUCKET_PROJECTOR_ENABLED=false
  ```

When disabled:

- bucket detail serves stale read model instantly
- it does not compute live on request
- `trader_position_summary` is used for account bucket queries
- bucket wallet list is capped at 1000

Overview service:

- in-memory cache (15m)
- single-flight
- persists `trader_overview_snapshots`
- refreshed by the overview worker (default 900s)
- cold cache warm on startup

### 6.14 Scanner query and quality filtering

Endpoint: `POST /v1/traders/search`.

Request defaults (`SearchRequest.Normalize`):

- `period = 30D`
- `venue = hyperliquid`
- `sort_by = pnl`
- `sort_direction = desc`
- `limit = 50` (validated `1..100`)
- `page` absent → legacy keyset cursor path
- `page` present → numbered `LIMIT/OFFSET` path, `offset = (page-1)*limit`; any cursor is ignored
- Effective page is `1` when absent.

SQL shape (`internal/trader/search.go`):

```text
FROM trader_period_metrics p
JOIN trader_registry r
  ON r.venue_id = p.venue_id
 AND r.wallet_address = p.wallet_address
JOIN venues v
  ON v.id = p.venue_id
[JOIN trader_group_members gm
  ON gm.venue_id = p.venue_id
 AND gm.wallet_address = p.wallet_address
 AND gm.group_id = $group]
WHERE p.venue_id = $venue
  AND p.period = $period
  [AND optional filters]
ORDER BY p.<sort column> <dir> NULLS LAST, p.wallet_address ASC
```

Supported filters:

| Filter | SQL |
|---|---|
| `roi_min/max` | `p.roi >= / <=` |
| `win_rate_min/max` | `p.win_rate >= / <=`; 0..100 |
| `pnl_min/max` | `p.pnl >= / <=` |
| `volume_min/max` | `p.volume >= / <=`; non-negative |
| `profit_factor_min/max` | `p.profit_factor >= / <=`; non-negative |
| `trade_count_min/max` | `p.trade_count >= / <=` |
| `long_win_rate_min/max` | derived `100.0 * long_wins / NULLIF(long_count, 0)` |
| `short_win_rate_min/max` | derived `100.0 * short_wins / NULLIF(short_count, 0)` |
| `last_trade_after` | `p.last_trade_at >= $timestamp` |
| `group_id` | group membership join; requires auth and ownership |

Every range filter also adds `p.<column> IS NOT NULL`. The long/short expressions add `expr IS NOT NULL`. `trade_count_min = 1` is the simplest way to exclude wallets with no closed trades, but it is not a default.

Implementation excerpt (`internal/trader/search.go`):

```go
func searchFilter(req *SearchRequest, venueID uuid.UUID, groupID *uuid.UUID, ac *searchArgs) (from string, where []string, col, dir string) {
    v := ac.add(venueID)
    p := ac.add(req.Period)

    from = `FROM trader_period_metrics p
    JOIN trader_registry r ON r.venue_id = p.venue_id AND r.wallet_address = p.wallet_address
    JOIN venues v ON v.id = p.venue_id`
    if groupID != nil {
        g := ac.add(*groupID)
        from += fmt.Sprintf(`
    JOIN trader_group_members gm ON gm.venue_id = p.venue_id
        AND gm.wallet_address = p.wallet_address AND gm.group_id = %s`, g)
    }
    where = []string{fmt.Sprintf("p.venue_id = %s", v), fmt.Sprintf("p.period = %s", p)}

    rangeF := func(col string, min, max *float64) {
        if min == nil && max == nil {
            return
        }
        where = append(where, fmt.Sprintf("p.%s IS NOT NULL", col))
        if min != nil {
            where = append(where, fmt.Sprintf("p.%s >= %s", col, ac.add(*min)))
        }
        if max != nil {
            where = append(where, fmt.Sprintf("p.%s <= %s", col, ac.add(*max)))
        }
    }
    rangeF("roi", req.ROIMin, req.ROIMax)
    rangeF("win_rate", req.WinRateMin, req.WinRateMax)
    rangeF("pnl", req.PnLMin, req.PnLMax)
    rangeF("volume", req.VolumeMin, req.VolumeMax)
    rangeF("profit_factor", req.ProfitFactorMin, req.ProfitFactorMax)

    winExpr := func(count, wins string) string {
        return fmt.Sprintf("(CASE WHEN p.%s IS NULL OR p.%s = 0 THEN NULL "+
            "ELSE 100.0 * p.%s / p.%s END)", count, count, wins, count)
    }
    for _, f := range []struct {
        expr string
        min  *float64
        max  *float64
    }{
        {winExpr("long_count", "long_wins"), req.LongWinRateMin, req.LongWinRateMax},
        {winExpr("short_count", "short_wins"), req.ShortWinRateMin, req.ShortWinRateMax},
    } {
        if f.min == nil && f.max == nil {
            continue
        }
        where = append(where, f.expr+" IS NOT NULL")
        if f.min != nil {
            where = append(where, f.expr+" >= "+ac.add(*f.min))
        }
        if f.max != nil {
            where = append(where, f.expr+" <= "+ac.add(*f.max))
        }
    }

    if req.TradeCountMin != nil || req.TradeCountMax != nil {
        where = append(where, "p.trade_count IS NOT NULL")
        if req.TradeCountMin != nil {
            where = append(where, fmt.Sprintf("p.trade_count >= %s", ac.add(*req.TradeCountMin)))
        }
        if req.TradeCountMax != nil {
            where = append(where, fmt.Sprintf("p.trade_count <= %s", ac.add(*req.TradeCountMax)))
        }
    }
    if req.LastTradeAfter != "" {
        where = append(where, fmt.Sprintf("p.last_trade_at IS NOT NULL AND p.last_trade_at >= %s::timestamptz",
            ac.add(req.LastTradeAfter)))
    }

    col = metricColumn(req.SortBy)
    dir = "DESC"
    if req.SortDirection == "asc" {
        dir = "ASC"
    }
    return from, where, col, dir
}
```

Keyset query assembly (`internal/trader/search.go`):

```go
limit := ac.add(req.Limit + 1)
q := fmt.Sprintf(`SELECT %s
    %s WHERE %s ORDER BY %s LIMIT %s`,
    searchSelectCols, from, strings.Join(where, " AND "), orderBy(col, dir), limit)
```

Stable order helper:

```go
func orderBy(col, dir string) string {
    return fmt.Sprintf("p.%s %s NULLS LAST, p.wallet_address ASC", col, dir)
}
```

There is no quality predicate hidden in the query builder: the `WHERE` slice starts with only `venue_id` and `period`, then appends optional request filters.

Sort whitelist:

- `pnl`
- `roi`
- `win_rate`
- `volume`
- `trade_count`
- `last_trade` → `last_trade_at`

Implementation (`internal/trader/model.go`, `search.go`):

```go
var sortableColumns = map[string]string{
    "pnl":         "pnl",
    "roi":         "roi",
    "win_rate":    "win_rate",
    "volume":      "volume",
    "trade_count": "trade_count",
    "last_trade":  "last_trade_at",
}

func metricColumn(key string) string {
    if c, ok := sortableColumns[key]; ok {
        return c
    }
    return ""
}
```

`SearchRequest.Validate` rejects an unknown `sort_by` before the query builder runs, so the empty `metricColumn` result is not reachable from the public HTTP path. `metricColumn` performs a map lookup and never accepts a raw SQL fragment.

`profit_factor`, `avg_trade_pnl`, `max_drawdown_pct`, `realized_pnl`, and holding time are returned but cannot be sorted or filtered.

**Quality filtering: there is no backend default quality gate.**

The scanner does not add any of the following to the `WHERE` clause:

- `p.data_status = 'ready'`
- `p.is_partial = false`
- `p.trade_count >= N`
- `p.volume >= N`
- `r.status = 'active'`
- a minimum account age, last-trade recency, or calculation-version check

As a result, the default scanner can rank:

- syncing, stale, and error rows;
- partial rows from truncated upstream fetches;
- inactive registry wallets;
- wallets with zero or null trade counts;
- rows whose display PnL came from the leaderboard while ROI came from the fallback formula.

All of those fields are returned to the client (`data_status`, `is_partial`, `calculation_version`, `realized_pnl`), so the UI can badge or filter them client-side. The only server-side quality controls are the optional filters above.

Pagination behavior:

- Keyset path: `LIMIT limit+1`, derive `has_more`, seal `(sort value, wallet)` into an HMAC cursor.
- Offset path: runs a `COUNT(*)` with identical `FROM/WHERE`, then `LIMIT/OFFSET`; `total_pages = ceil(total/limit)`.
- The keyset path also runs the same `COUNT(*)` to populate `meta.total`, so both paths pay for a count query.
- Sort is always `<metric> DIR NULLS LAST, wallet ASC`; the wallet tiebreak prevents duplicate/missing rows across pages when the metric is tied or null.
- Group filters join `trader_group_members`; group ownership is verified before querying.

Index implications:

- Six btree indexes cover the sortable metrics: `(venue_id, period, <metric> DESC NULLS LAST, wallet_address)`.
- Range filters on non-leading columns are evaluated after the venue/period index scan; there is no separate filter index for every metric combination.
- The covering index `idx_period_metrics_cover` serves overview aggregates, not the full scanner projection.
- Because nulls sort last and null metrics are allowed, "top ROI" can contain rows with very small volume unless the caller also sets `volume_min` / `trade_count_min`.

---

## 7. Groups, follows, alerts

### 7.1 Groups

Tables:

- `trader_groups`
- `trader_group_members`
- `group_membership_events`
- `group_alerts`
- `group_alert_events`

Rules:

- Group is owner-scoped.
- Unknown group → 404; foreign group → 403.
- Membership is many-to-many: `(group, venue, wallet)`.
- Removing membership never deletes registry data.
- Group analytics are computed from the shared trader tables; there are **no per-group collectors or WS subscriptions**.
- Group stats use distinct wallets (no double-counting).
- Group list uses favorite ordering + stable sort.

#### 7.1.1 Group stats and ROI

`Repository.Stats` is owner-scoped and defaults to `30D`. Supported periods are `1D`, `7D`, `30D`, `90D`, and `ALL`; group `ALL` uses **400 days** (not the trader scanner's 365-day `ALL`).

Inputs:

- `trader_position_summary.account_value` (fallback: latest `trader_equity_daily.end_equity`)
- `trader_positions.unrealized_pnl` and absolute `position_value`
- `trader_sync_state.sync_status`, `last_positions_sync_at`
- `trader_daily_stats` realized PnL, volume, trade/win/loss counts, gross profit/loss
- `trader_equity_daily` start/end equity per wallet per UTC day
- optional transfer/ledger cash flows via `transferFetcher`

Group ROI is **time-weighted**, not the sum of member ROIs or `pnl / volume`:

1. Aggregate member start/end equity by UTC date.
2. Subtract that date's net external cash flow from the aggregate end equity.
3. Mark a day valid only when aggregate start equity is `> 0`.
4. Chain the daily returns: `product(1 + end/start - 1) - 1`.
5. Publish ROI only when **every** member has equity in the window and cash flows resolved (`allHaveEquity && flowsOK`); otherwise ROI and max drawdown are `nil`.
6. Build a rebased `roi_index` starting at 100 and compute max drawdown on that index series.

Group `ROI` and `TWRChain` are fractions (for example `0.12` = 12%), unlike trader period `roi`/`win_rate`, which are percentage points (`12.0`). `max_drawdown_pct` is percentage points. Group `win_rate` is also a fraction `wins / (wins + losses)`, breakeven excluded.

Implementation (`internal/tradergroup/calc.go`):

```go
func TWRChain(points []TWREquityPoint) *float64 {
    product := 1.0
    has := false
    for _, p := range points {
        if !p.Valid || p.Start <= 0 {
            continue
        }
        r := p.End/p.Start - 1.0
        product *= (1.0 + r)
        has = true
    }
    if !has {
        return nil
    }
    v := product - 1.0
    return &v
}
```

Period window and TWR construction (`internal/tradergroup/repository.go`):

```go
now := time.Now().UTC()
days := 30
switch period {
case trader.Period1D:
    days = 1
case trader.Period7D:
    days = 7
case trader.Period30D:
    days = 30
case "90D":
    days = 90
case trader.PeriodALL:
    days = 400
}
fromDay := now.AddDate(0, 0, -days).Truncate(24 * time.Hour)
toDay := now.Truncate(24 * time.Hour)

var points []TWREquityPoint
for d, v := range dayAgg {
    if d.Before(fromDay) {
        continue
    }
    if !v.has {
        continue
    }
    end := v.end - dayFlow[d]
    pt := TWREquityPoint{Date: d, Start: v.start, End: end, Valid: v.start > 0}
    points = append(points, pt)
}
sort.Slice(points, func(i, j int) bool { return points[i].Date.Before(points[j].Date) })
roi := TWRChain(points)
```

ROI gate and aggregate fields (`internal/tradergroup/repository.go`):

```go
if allHaveEquity && flowsOK {
    stats.ROI = roi
    stats.MaxDrawdownPct = maxDD
} else {
    stats.ROI = nil
    stats.MaxDrawdownPct = nil
}

if hasWinDen && (winSum+lossSum) > 0 {
    v := float64(winSum) / float64(winSum+lossSum)
    stats.WinRate = &v
}
if hasVolume {
    v := volumeSum
    stats.Volume = &v
}
if hasGL && glSum != 0 && lossSum > 0 && tradeCountSum >= 10 {
    v := gpSum / math.Abs(glSum)
    stats.ProfitFactor = &v
}
```

Notes:

- `ProfitFactor` requires a nonzero gross loss, at least one losing trade, and at least 10 trades.
- `Stats` builds `dayFlow` only when `transferFetcher` is configured; if cash-flow resolution fails, `flowsOK` becomes false and ROI/drawdown are withheld.
- Group list ROI uses the same `TWRChain` over aggregated equity days, but that path does not subtract ledger cash flows.
- Group `data_status` comes from `DeriveGroupStatus(memberCount, membersWithData, allReady, anyStale)`; see `calc.go`.

### 7.2 Follows

Table: `trader_follows`

- PK `(user_id, venue_id, wallet_address)`.
- Independent of groups.
- `notify_enabled` per follow.
- `alias` per follow.
- Backfilled from group members.
- Unfollow does not remove group membership.
- Delete group does not unfollow.

Alias precedence:

1. group alias
2. follow alias
3. registry display name
4. shortened address

### 7.3 Alerts and notification delivery

#### 7.3.1 Alert model

`group_alerts` is owner-scoped through `trader_groups`:

- `type` is constrained by the migration enum.
- `params` is JSONB.
- `enabled` gates evaluation.
- `cooldown_seconds` defaults to `300`, range `0..86400`.
- `notify_in_app` defaults to `true`.
- `notify_telegram` defaults to `false`.
- `last_condition_met`, `last_value`, `last_triggered_at`, and `last_evaluated_at` are mutable evaluator state.
- `UNIQUE (group_id, name)`.
- `group_alert_events` has `UNIQUE (dedup_key)` and `read_at`; events cascade from alert/group.

Types:

| Kind | Types |
|---|---|
| Threshold | `unrealized_pnl_above`, `unrealized_pnl_below`, `realized_pnl_reaches`, `roi_reaches`, `exposure_above`, `long_short_shift` |
| Event | `position_opened`, `position_closed`, `position_increased`, `position_reduced`, `wallet_added`, `wallet_removed`, `wallet_inactive`, `wallet_stale` |

`isThresholdType` is a **negative list**: it excludes the eight event types and treats everything else as a threshold alert. Adding a new event type requires updating this function; otherwise the new type falls through to `computeThresholdMetric`, returns no metric, and silently never triggers.

CRUD ownership is checked through alert → group → user. List/get returns unread event counts. Event reads use an HMAC-sealed `(triggered_at, id)` cursor. Mark-one/mark-all are idempotent. Deleting an alert cascades its events.

#### 7.3.2 Threshold evaluation

Worker: every 60 seconds, `EvaluateAll` then `EvaluateEventAlerts`; both are called with ignored errors.

Threshold flow:

1. Load all `enabled = TRUE` alerts.
2. Skip event types.
3. Compute one group-level metric:

| Type | Metric |
|---|---|
| `unrealized_pnl_above/below` | group `Stats().UnrealizedPnL` |
| `realized_pnl_reaches` | group `Stats(period).RealizedPnL`; period param defaults to `30D` |
| `roi_reaches` | group `Stats(period).ROI`; period defaults to `30D` |
| `exposure_above` | positions total `gross`, `net`, `long`, or `short` notional |
| `long_short_shift` | `net / gross * 100`; no metric when gross is zero |

4. Evaluate the threshold:
   - `unrealized_pnl_above` / `exposure_above`: `metric > threshold_usd` (fallback `threshold`)
   - `unrealized_pnl_below`: `metric < threshold_usd`
   - `realized_pnl_reaches` / `roi_reaches`: `metric >= threshold`, or `<=` when `direction=below`
   - `long_short_shift`: `abs(metric) >= abs(threshold_pct)`
5. Trigger only on a rising edge: `met && !last_condition_met`.
6. If cooldown is active, suppress the trigger; the condition is still recorded as met.
7. Insert an in-app event when `notify_in_app` is true.
8. Insert a Telegram outbox row when `notify_telegram` is true, the group has `notify_enabled`, and an active binding exists.
9. Persist `last_condition_met`, `last_value`, `last_triggered_at`, `last_evaluated_at`.

Implementation excerpt (`internal/tradergroup/alerts_eval_threshold.go`):

```go
func (r *Repository) evaluateThreshold(ctx context.Context, alert *GroupAlert) error {
    if !r.isThresholdType(alert.Type) {
        return nil
    }
    metric, ok, err := r.computeThresholdMetric(ctx, alert)
    if err != nil {
        return err
    }
    now := time.Now().UTC()
    met := ok && thresholdMet(alert.Type, alert.Params, metric)

    triggered := met && !alert.LastConditionMet
    if triggered && alert.CooldownSeconds > 0 && alert.LastTriggeredAt != nil {
        if now.Sub(*alert.LastTriggeredAt) < time.Duration(alert.CooldownSeconds)*time.Second {
            triggered = false
        }
    }

    if triggered {
        dedupKey := fmt.Sprintf("%s|%s|%d", alert.ID, alert.GroupID, now.Unix())
        payload := map[string]any{"alert_name": alert.Name, "type": alert.Type, "metric": metric}
        if th, has := paramFloat(alert.Params, "threshold"); has {
            payload["threshold"] = th
        }
        if th, has := paramFloat(alert.Params, "threshold_usd"); has {
            payload["threshold_usd"] = th
        }
        r.createAlertEvent(ctx, alert, alert.Type, payload, dedupKey)
        if alert.NotifyTelegram {
            _ = r.enqueueTelegram(ctx, alert, fmt.Sprintf("Alert %s triggered (value: %g)", alert.Name, metric), dedupKey)
        }
        t := now
        alert.LastTriggeredAt = &t
    }

    alert.LastConditionMet = met
    if ok {
        v := metric
        alert.LastValue = &v
    }
    t := now
    alert.LastEvaluatedAt = &t
    _, err = r.pool.Exec(ctx, `UPDATE group_alerts SET last_condition_met=$2, last_value=$3,
        last_triggered_at=$4, last_evaluated_at=$5, updated_at=NOW() WHERE id=$1`,
        alert.ID, met, alert.LastValue, alert.LastTriggeredAt, alert.LastEvaluatedAt)
    return err
}
```

Important semantics:

- A crossing that happens during cooldown is **not replayed** later. Because `last_condition_met` becomes `true` even when the trigger was suppressed, the alert will not fire again until the condition goes false and then true again.
- The first evaluation with `last_condition_met = false` can trigger immediately if the condition is already true. There is no baseline/backfill for threshold alerts.
- A metric-compute error leaves the alert state untouched and retries on the next tick.
- One alert's error does not stop the others; `EvaluateAll` returns the first error after processing all alerts.
- Threshold dedup key is `alert|group|unix-second`; in-app and Telegram share it. The real trigger control is the edge state, not the dedup key.
- Threshold Telegram insertion bypasses the dispatcher/coalescer and writes directly to `telegram_outbox`.

#### 7.3.3 Event-alert evaluation

Event flow:

1. Load all enabled alerts.
2. Skip threshold types.
3. On the first run (`last_evaluated_at IS NULL`), write `now` and return without scanning. There is no event backfill.
4. Query events newer than `last_evaluated_at`:
   - `position_opened|increased|reduced`: `trader_wallet_event` rows for current group members, optional `coin` filter.
   - `position_closed`: `trader_trades` rows with `closed_at > last_evaluated_at`.
   - `wallet_added|removed`: `group_membership_events` for the group.
   - `wallet_inactive`: for each member, `MAX(last_trade_at)` across `trader_period_metrics`; default 7 days.
   - `wallet_stale`: `trader_sync_state.sync_status` and `last_positions_sync_at`; default 60 minutes.
5. Apply per-subject cooldown by querying `MAX(triggered_at)` for dedup keys prefixed `alert|subject|`.
6. Insert in-app event and/or Telegram outbox row.
7. Advance `last_evaluated_at` at the end.

The full `evaluateEvents` function is reproduced in §7.3.6; it confirms the watermark behavior described below.

Implementation excerpt (`internal/tradergroup/alerts_eval_events.go`):

```go
func (r *Repository) EvaluateEventAlerts(ctx context.Context) error {
    rows, err := r.pool.Query(ctx, `SELECT id, group_id, user_id, name, type, params, enabled, cooldown_seconds,
        notify_in_app, notify_telegram, last_condition_met, last_value,
        last_triggered_at, last_evaluated_at, created_at, updated_at
        FROM group_alerts WHERE enabled = TRUE`)
    if err != nil {
        return nil // silent skip for this tick
    }
    defer rows.Close()

    var alerts []*GroupAlert
    for rows.Next() {
        var a GroupAlert
        // scan + JSON params ...
        alerts = append(alerts, &a)
    }
    rows.Close()

    for _, a := range alerts {
        if r.isThresholdType(a.Type) {
            continue
        }
        _ = r.evaluateEvents(ctx, a)
    }
    return nil
}

func (r *Repository) subjectCooldownOK(ctx context.Context, alert *GroupAlert, subject string, now time.Time) bool {
    if alert.CooldownSeconds <= 0 {
        return true
    }
    prefix := fmt.Sprintf("%s|%s|", alert.ID, subject)
    var last *time.Time
    err := r.pool.QueryRow(ctx, `SELECT MAX(triggered_at) FROM group_alert_events
        WHERE alert_id = $1 AND dedup_key LIKE $2`, alert.ID, prefix+"%").Scan(&last)
    if err != nil || last == nil {
        return true
    }
    return now.Sub(*last) >= time.Duration(alert.CooldownSeconds)*time.Second
}
```

Representative dedup keys from `evaluateEvents`:

```go
dedupKey := fmt.Sprintf("%s|%s|%d", alert.ID, subject, e.id) // wallet event

eventID := fmt.Sprintf("%s|%s|%s|%s", t.venueID.String(), subject, t.market,
    t.openedAt.UTC().Format(time.RFC3339Nano))
eventID = eventID + "|" + t.closedAt.UTC().Format(time.RFC3339Nano)
dedupKey := fmt.Sprintf("%s|%s|%s", alert.ID, subject, eventID) // closed trade

dedupKey := fmt.Sprintf("%s|%s|%d", alert.ID, subject, now.Unix()) // inactive/stale
```

Important semantics:

- `last_evaluated_at` is the watermark. Queries use strict `>`, so late-arriving rows with `occurred_at` at or before the watermark can be skipped. The watermark is taken at evaluation start, so a row inserted during evaluation with an older event time can be missed.
- `position_closed` depends on `trader_trades`, which is pruned after 60 days. A long evaluator outage can permanently lose close alerts outside that window.
- `position_*` alerts depend on `trader_wallet_event`, retained 90 days.
- `wallet_inactive` reads only period metrics; a wallet with no period row is treated as inactive.
- `wallet_stale` requires `sync_status = 'ready'` and a fresh `last_positions_sync_at`; cold wallets without position syncs can look stale by design.
- Per-subject cooldown is implemented with `group_alert_events` rows. If `notify_in_app = false`, no event row is written, so subject cooldown does **not** work for that alert. For `wallet_inactive` / `wallet_stale`, whose dedup key includes the current Unix second, this can enqueue repeated Telegram rows every evaluator tick.
- An error from the initial enabled-alert query returns `nil` from `EvaluateEventAlerts` (silent skip for that tick).
- Per-row scan errors in the initial alert query are skipped; per-alert evaluation errors are ignored by the top-level loop. A permanently failing query can repeat every minute without surfacing except in logs/metrics.
- Event dedup keys:
  - position events: `alert|subject|event-id`
  - closed trades: `alert|subject|venue|subject|market|opened_at|closed_at` (subject appears twice because the trade identity already includes it)
  - membership: `alert|subject|membership-event-id`
  - inactive/stale: `alert|subject|unix-second`

#### 7.3.4 Follow/watcher notification pipeline

The follow path is separate from group alert evaluation:

1. `notify.Supervisor` reconciles every 30 seconds.
2. `WatchedWallets` unions:
   - group members where `trader_groups.notify_enabled = TRUE` and the owner has an active Telegram binding;
   - follows where `trader_follows.notify_enabled = TRUE` and the user has an active Telegram binding.
3. The supervisor retains a `WalletWatcher` per desired address and releases watchers no longer desired.
4. Watchers create one upstream 4-feed subscription per address and bootstrap from REST.
5. `WatcherManager.emit` fans out to browser subscribers first, then enqueues to the observer channel; the dispatcher observer is one consumer.
6. `notify.MapWalletEvent` maps only:
   - `wallet.order.created` → limit/close-limit/TP/SL placed
   - `wallet.order.updated` → canceled
   - `wallet.fill.created` → position opened/closed
7. Other event kinds (connection state, position snapshot, funding, bootstrap channels) are intentionally ignored for Telegram.
8. `Coalescer` groups intents by `(wallet, coin, direction)` for 3 seconds. Multiple fills become one message with summed size, weighted average price, summed PnL, and summed fees. The dedup key is taken from the first item.
9. `Dispatcher.Dispatch` applies a per-user dedup key, checks `telegram_outbox`, renders the localized body, and inserts the outbox row.
10. `Worker` polls every 500 ms, sends pending rows, marks sent, or schedules retry.

Implementation excerpt (`internal/notify`):

```go
func (r *Repository) WatchedWallets(ctx context.Context) ([]string, error) {
    rows, err := r.pool.Query(ctx, `
        SELECT DISTINCT wallet_address FROM (
            SELECT m.wallet_address
            FROM trader_group_members m
            JOIN trader_groups g ON g.id = m.group_id
            JOIN telegram_bindings b ON b.user_id = g.user_id
            WHERE g.notify_enabled = TRUE AND b.status = 'active'
            UNION
            SELECT f.wallet_address
            FROM trader_follows f
            JOIN telegram_bindings b ON b.user_id = f.user_id
            WHERE f.notify_enabled = TRUE AND b.status = 'active'
        ) x`)
    if err != nil {
        return nil, err
    }
    defer rows.Close()
    out := []string{}
    for rows.Next() {
        var w string
        if err := rows.Scan(&w); err != nil {
            return nil, err
        }
        out = append(out, strings.ToLower(strings.TrimSpace(w)))
    }
    return out, rows.Err()
}

func (c *Coalescer) Add(i Intent) {
    c.mu.Lock()
    defer c.mu.Unlock()
    k := coalesceKeyOf(i)
    bk := k.Wallet + "|" + k.Coin + "|" + k.Dir
    now := time.Now()
    b, ok := c.buckets[bk]
    if ok && now.Sub(b.first) < c.window {
        b.items = append(b.items, i)
        return
    }
    c.buckets[bk] = &coalesceBucket{key: k, first: now, items: []Intent{i}}
}

func (d *Dispatcher) Enqueue(ev trader.WalletEvent) bool {
    if d == nil {
        return false
    }
    select {
    case d.events <- ev:
        return true
    default:
        return false
    }
}
```

Outbox worker (`internal/notify/worker.go`):

```go
func (w *Worker) RunOnce(ctx context.Context) error {
    if w == nil || w.repo == nil {
        return nil
    }
    rows, err := w.repo.ListPendingOutbox(ctx)
    if err != nil {
        return err
    }
    for _, row := range rows {
        attempts := row.Attempts + 1
        var sendErr error
        if w.sender != nil {
            sendErr = w.sender.SendMessage(ctx, row.ChatID, row.Body)
        }
        if sendErr == nil {
            _ = w.repo.MarkSent(ctx, row.ID)
            continue
        }
        backoff := time.Duration(1<<uint(attempts)) * time.Second
        if backoff > 5*time.Minute {
            backoff = 5 * time.Minute
        }
        next := time.Now().Add(backoff)
        _ = w.repo.MarkAttempt(ctx, row.ID, attempts, next, sendErr.Error())
    }
    return nil
}
```

Per-user dedup has an important consequence: the same fill for a user who has both a group and a follow (or multiple groups) resolves to the same `user:<id>:...` key. The first target wins; additional targets for that user are suppressed.

#### 7.3.5 Delivery guarantees and event-loss matrix

The notification system is **at-most-once in practice**, not exactly-once. Loss points:

| Stage | Mechanism | Result |
|---|---|---|
| No watcher | no Telegram binding, `notify_enabled=false`, or no follow/group | event is never produced; expected |
| Upstream gap | WS disconnect/reconnect; bootstrap snapshots are not replayed as notifications | fills/orders during the gap are missed |
| Observer fan-out | `WatcherManager.observerCh` capacity 1024, non-blocking send | event dropped; `ObserverDropped` counter increments |
| Dispatcher enqueue | `Dispatcher.events` capacity 1024, non-blocking send | `Enqueue` returns false; caller ignores it |
| Process crash | dispatcher channel or 3s coalescer is in memory | pending intents are lost |
| Coalescer expiry | `Add` replaces an expired but not-yet-flushed bucket | older items in that bucket are discarded |
| Target lookup | `TargetsForWallet` error ignored in `dispatchCoalesced` | all targets for that event are skipped |
| Outbox insert | `InsertOutbox` error ignored by the dispatcher | message is lost |
| Telegram send | retry only; max 5 attempts | row remains unsent forever; no dead-letter/terminal state |
| Dedup | sent and pending rows share the unique key | intentional duplicate suppression, including across targets/users |
| Worker sender missing | `sender == nil` makes `sendErr` nil | row is marked sent without sending |

Additional delivery facts:

- `telegram_outbox` unique partial index on `dedup_key` is the final duplicate guard; `HasDedupKey` is only a pre-check.
- The supervisor, dispatcher, and outbox worker start only when both `TELEGRAM_BOT_TOKEN` and `TELEGRAM_BOT_USERNAME` are configured. Group alert evaluation and in-app events still run without Telegram.
- Retry backoff is `2^attempts` seconds, capped at 5 minutes. A Telegram 429 `retry_after` pauses the whole worker and takes precedence over the backoff. After `attempts = 5`, `ListPendingOutbox` no longer selects the row.
- The worker sends newest rows first in bounded batches and paces each chat to one message per second so a backlog cannot starve fresh alerts.
- Fills stay individual. Only order-lifecycle events from HFT wallets (more than `hft_order_threshold` order events/min, held for `hft_hold_seconds`) are digested per user/chat/wallet over `digest_window_seconds` (default 20s); low-count buckets keep individual messages, larger buckets enqueue one summary row with a window dedup key (`user:<id>:digest:<wallet>:<window_start>`). These values are admin-configurable at runtime via `/v1/admin/telegram/settings` (and `/v1/admin/settings`) and applied without a restart. Deposits, withdrawals, and liquidation warnings stay immediate.
- Unsent rows older than one hour (`maxAge`) are expired with `attempts = 5` so stale order alerts never block current ones.
- There is no `FOR UPDATE SKIP LOCKED`; the worker assumes the single-replica deployment. Multiple replicas could send the same row concurrently.
- Sent/failed rows have no automated deletion; they accumulate until a retention job is added.
- Group threshold/event Telegram rows are inserted directly by `tradergroup`, not through the coalescer. Their only retry is the same outbox worker.
- In-app group alert events are retained by the retention worker (default 365 days). Follow notifications have no in-app event equivalent; they exist only as outbox rows.

#### 7.3.6 Full `evaluateEvents` (watermark proof)

Watermark conclusion, confirmed by the code below:

- `now` is captured once at the start of the evaluation.
- `lastEval` is read from `alert.LastEvaluatedAt`.
- Position and membership queries use strict `>` comparisons; closed trades use `closed_at > $1`.
- On the first run (`last_evaluated_at IS NULL`) the function writes `now` and returns without scanning.
- On every normal run, `last_evaluated_at` is advanced to the evaluation-start `now`, not to the maximum event timestamp observed.
- Therefore a row that becomes visible after the query but has an event time `<= now` is skipped on the next tick. The dedup key only suppresses duplicates among rows that were selected; it cannot recover a row that the watermark skipped.
- If a branch returns an error, the function returns before advancing the watermark; the next tick retries from the old watermark. The top-level caller ignores per-alert errors.

Full function (`internal/tradergroup/alerts_eval_events.go`):

```go
func (r *Repository) evaluateEvents(ctx context.Context, alert *GroupAlert) error {
    now := time.Now().UTC()
    if alert.LastEvaluatedAt == nil {
        ts := time.Now().UTC()
        _, err := r.pool.Exec(ctx, `UPDATE group_alerts SET last_evaluated_at=$2, updated_at=NOW() WHERE id=$1`, alert.ID, ts)
        if err != nil {
            return err
        }
        alert.LastEvaluatedAt = &ts
        return nil
    }
    lastEval := time.Time{}
    if alert.LastEvaluatedAt != nil {
        lastEval = *alert.LastEvaluatedAt
    }

    members, err := r.groupMembers(ctx, alert.GroupID)
    if err != nil {
        return err
    }

    triggeredAny := false
    coinFilter := stringParam(alert.Params, "coin", "")

    switch alert.Type {
    case "position_opened", "position_increased", "position_reduced":
        if len(members) == 0 {
            break
        }
        vids := make([]uuid.UUID, len(members))
        addrs := make([]string, len(members))
        for i, m := range members {
            vids[i] = m.venueID
            addrs[i] = m.addr
        }
        rows, err := r.pool.Query(ctx, `SELECT id, venue_id, wallet_address, coin, occurred_at
            FROM trader_wallet_event
            WHERE event_type = $1 AND occurred_at > $2
              AND (venue_id, wallet_address) IN (SELECT unnest($3::uuid[]), unnest($4::text[]))`,
            alert.Type, lastEval, vids, addrs)
        if err != nil {
            return err
        }
        type evRow struct {
            id       int64
            venueID  uuid.UUID
            addr     string
            coin     string
            occurred time.Time
        }
        var evs []evRow
        for rows.Next() {
            var e evRow
            if err := rows.Scan(&e.id, &e.venueID, &e.addr, &e.coin, &e.occurred); err != nil {
                rows.Close()
                return err
            }
            evs = append(evs, e)
        }
        rows.Close()
        if err := rows.Err(); err != nil {
            return err
        }
        for _, e := range evs {
            if coinFilter != "" && !strings.EqualFold(e.coin, coinFilter) {
                continue
            }
            subject := strings.ToLower(strings.TrimSpace(e.addr))
            if !r.subjectCooldownOK(ctx, alert, subject, now) {
                continue
            }
            payload := map[string]any{
                "wallet_address": subject,
                "venue_id":       e.venueID.String(),
                "coin":           e.coin,
                "event_type":     alert.Type,
            }
            dedupKey := fmt.Sprintf("%s|%s|%d", alert.ID, subject, e.id)
            r.createAlertEvent(ctx, alert, alert.Type, payload, dedupKey)
            if alert.NotifyTelegram {
                _ = r.enqueueTelegram(ctx, alert, fmt.Sprintf("Alert %s: %s %s — %s", alert.Name, alert.Type, e.coin, aliasFor(members, subject)), dedupKey)
            }
            triggeredAny = true
        }

    case "position_closed":
        if len(members) == 0 {
            break
        }
        vids := make([]uuid.UUID, len(members))
        addrs := make([]string, len(members))
        for i, m := range members {
            vids[i] = m.venueID
            addrs[i] = m.addr
        }
        rows, err := r.pool.Query(ctx, `SELECT venue_id, wallet_address, market, opened_at, closed_at
            FROM trader_trades
            WHERE closed_at > $1
              AND (venue_id, wallet_address) IN (SELECT unnest($2::uuid[]), unnest($3::text[]))`,
            lastEval, vids, addrs)
        if err != nil {
            return err
        }
        type tRow struct {
            venueID  uuid.UUID
            addr     string
            market   string
            openedAt time.Time
            closedAt time.Time
        }
        var trs []tRow
        for rows.Next() {
            var t tRow
            if err := rows.Scan(&t.venueID, &t.addr, &t.market, &t.openedAt, &t.closedAt); err != nil {
                rows.Close()
                return err
            }
            trs = append(trs, t)
        }
        rows.Close()
        if err := rows.Err(); err != nil {
            return err
        }
        for _, t := range trs {
            if coinFilter != "" && !strings.EqualFold(t.market, coinFilter) {
                continue
            }
            subject := strings.ToLower(strings.TrimSpace(t.addr))
            if !r.subjectCooldownOK(ctx, alert, subject, now) {
                continue
            }
            eventID := fmt.Sprintf("%s|%s|%s|%s", t.venueID.String(), subject, t.market, t.openedAt.UTC().Format(time.RFC3339Nano))
            // include closed_at to make unique
            eventID = eventID + "|" + t.closedAt.UTC().Format(time.RFC3339Nano)
            payload := map[string]any{
                "wallet_address": subject,
                "venue_id":       t.venueID.String(),
                "coin":           t.market,
                "event_type":     alert.Type,
            }
            dedupKey := fmt.Sprintf("%s|%s|%s", alert.ID, subject, eventID)
            r.createAlertEvent(ctx, alert, alert.Type, payload, dedupKey)
            if alert.NotifyTelegram {
                _ = r.enqueueTelegram(ctx, alert, fmt.Sprintf("Alert %s: %s %s — %s", alert.Name, alert.Type, t.market, aliasFor(members, subject)), dedupKey)
            }
            triggeredAny = true
        }

    case "wallet_added", "wallet_removed":
        if len(members) == 0 {
            // still group-level events; no member filter needed but keep
        }
        evType := "added"
        if alert.Type == "wallet_removed" {
            evType = "removed"
        }
        rows, err := r.pool.Query(ctx, `SELECT id, venue_id, wallet_address, created_at
            FROM group_membership_events
            WHERE group_id = $1 AND event_type = $2 AND created_at > $3`,
            alert.GroupID, evType, lastEval)
        if err != nil {
            return err
        }
        type mRow struct {
            id      int64
            venueID uuid.UUID
            addr    string
            created time.Time
        }
        var mrs []mRow
        for rows.Next() {
            var m mRow
            if err := rows.Scan(&m.id, &m.venueID, &m.addr, &m.created); err != nil {
                rows.Close()
                return err
            }
            mrs = append(mrs, m)
        }
        rows.Close()
        if err := rows.Err(); err != nil {
            return err
        }
        for _, m := range mrs {
            subject := strings.ToLower(strings.TrimSpace(m.addr))
            if !r.subjectCooldownOK(ctx, alert, subject, now) {
                continue
            }
            payload := map[string]any{
                "wallet_address": subject,
                "venue_id":       m.venueID.String(),
                "event_type":     alert.Type,
            }
            dedupKey := fmt.Sprintf("%s|%s|%d", alert.ID, subject, m.id)
            r.createAlertEvent(ctx, alert, alert.Type, payload, dedupKey)
            if alert.NotifyTelegram {
                _ = r.enqueueTelegram(ctx, alert, fmt.Sprintf("Alert %s: %s — %s", alert.Name, alert.Type, aliasFor(members, subject)), dedupKey)
            }
            triggeredAny = true
        }

    case "wallet_inactive":
        days := 7
        if v, ok := paramFloat(alert.Params, "days"); ok && v > 0 {
            days = int(v)
        }
        for _, m := range members {
            subject := strings.ToLower(strings.TrimSpace(m.addr))
            var lastTrade *time.Time
            _ = r.pool.QueryRow(ctx, `SELECT MAX(last_trade_at) FROM trader_period_metrics WHERE venue_id=$1 AND wallet_address=$2`,
                m.venueID, subject).Scan(&lastTrade)
            inactive := lastTrade == nil || now.Sub(*lastTrade) > time.Duration(days)*24*time.Hour
            if !inactive {
                continue
            }
            if !r.subjectCooldownOK(ctx, alert, subject, now) {
                continue
            }
            payload := map[string]any{
                "wallet_address": subject,
                "venue_id":       m.venueID.String(),
                "event_type":     alert.Type,
                "days":           days,
            }
            dedupKey := fmt.Sprintf("%s|%s|%d", alert.ID, subject, now.Unix())
            r.createAlertEvent(ctx, alert, alert.Type, payload, dedupKey)
            if alert.NotifyTelegram {
                _ = r.enqueueTelegram(ctx, alert, fmt.Sprintf("Alert %s: wallet inactive — %s", alert.Name, aliasFor(members, subject)), dedupKey)
            }
            triggeredAny = true
        }

    case "wallet_stale":
        minutes := 60
        if v, ok := paramFloat(alert.Params, "minutes"); ok && v > 0 {
            minutes = int(v)
        }
        for _, m := range members {
            subject := strings.ToLower(strings.TrimSpace(m.addr))
            var status string
            var lastSync *time.Time
            err := r.pool.QueryRow(ctx, `SELECT COALESCE(sync_status,''), last_positions_sync_at FROM trader_sync_state WHERE venue_id=$1 AND wallet_address=$2`,
                m.venueID, subject).Scan(&status, &lastSync)
            if err != nil {
                status = ""
                lastSync = nil
            }
            stale := status != "ready" || lastSync == nil || now.Sub(*lastSync) > time.Duration(minutes)*time.Minute
            if !stale {
                continue
            }
            if !r.subjectCooldownOK(ctx, alert, subject, now) {
                continue
            }
            payload := map[string]any{
                "wallet_address": subject,
                "venue_id":       m.venueID.String(),
                "event_type":     alert.Type,
                "minutes":        minutes,
            }
            dedupKey := fmt.Sprintf("%s|%s|%d", alert.ID, subject, now.Unix())
            r.createAlertEvent(ctx, alert, alert.Type, payload, dedupKey)
            if alert.NotifyTelegram {
                _ = r.enqueueTelegram(ctx, alert, fmt.Sprintf("Alert %s: wallet stale — %s", alert.Name, aliasFor(members, subject)), dedupKey)
            }
            triggeredAny = true
        }
    }

    // update last_evaluated_at (and last_triggered_at if triggered)
    var triggeredAt *time.Time
    if triggeredAny {
        t := now
        triggeredAt = &t
    }
    _, err = r.pool.Exec(ctx, `UPDATE group_alerts SET last_triggered_at = COALESCE($2, last_triggered_at),
        last_evaluated_at = $3, updated_at = NOW() WHERE id = $1`,
        alert.ID, triggeredAt, now)
    alert.LastEvaluatedAt = &now
    if triggeredAny {
        alert.LastTriggeredAt = triggeredAt
    }
    return err
}
```

---

## 8. Supporting domains

### 8.1 Funding arbitrage

- `funding_rates` + `venues`.
- Collector runs ~30s.
- Funding arbitrage cache TTL 30s.
- API `/v1/funding/arbitrage`, `/v1/public/venues`.
- Supports Hyperliquid, Binance, Variational, Extended.

### 8.2 Market data

- Raw/normalized event repositories.
- Market trades/tickers/funding.
- `marketService` manages subscriptions via connection/subscription managers.
- Public reads; admin `market/subscribe`.

### 8.3 Orderbook

- In-memory hub + persistence.
- Public reads + WS.
- Admin resync endpoint.

### 8.4 Unified state

- Unified instruments + executable depth.
- Public reads + WS.

### 8.5 Opportunity / strategy / risk / execution / reconciliation

- Opportunity scanner runs continuously.
- Strategy/risk/execution/reconciliation are admin-gated.
- They are currently more “engine scaffolding” than high-volume production flows; execution is not wired to a real venue in the same way trader sync is.
- Handlers enforce admin roles (some also at route middleware).

### 8.6 Storage / retention / audit

- Opportunity repository.
- Decision repository.
- Audit repository.
- Replay reader.
- Retention service.
- Manual retention cleanup is admin-only.

Retention defaults:

| Data | Max age |
|---|---|
| Raw market events | 7d |
| Market trades/tickers | 30d |
| Funding rates | 90d |
| System events | 90d |
| Trader daily/equity | 400d |
| Trader equity intraday | 14d |
| Trader trades | 60d |
| Trader wallet events | 90d |
| Group alert events | 365d |
| Position snapshots | 400d |

Fill buffer is purged by sync at 60d, not by this table.

### 8.7 Asset logos

- Local filesystem storage.
- TrustWallet/Logo.dev providers.
- Safe HTTP client with redirect host allowlist.
- Cache with ready/negative TTLs.
- Workers prewarm/cleanup daily.
- Admin refresh/list; public serve.

### 8.8 App settings

- `app_settings` key/value table.
- Telegram max wallets.
- Perp dex list.
- Overview snapshot interval.

---

## 9. Data model overview

### 9.1 ERD (logical)

```text
users 1──* wallet_addresses
users 1──* refresh_tokens
users 1──* trader_groups
users 1──* trader_follows

venues 1──* instruments? (via venue_instruments)
venues 1──* trader_registry
trader_registry 1──* trader_sync_state
trader_registry 1──* trader_fill_buffer
trader_registry 1──* trader_daily_stats
trader_registry 1──* trader_positions
trader_registry 1──* trader_position_summary
trader_registry 1──* trader_equity_daily
trader_registry 1──* trader_equity_intraday
trader_registry 1──* trader_trades
trader_registry 1──* trader_wallet_event
trader_registry 1──* trader_wallet_event_state
trader_registry 1──* trader_wallet_cycle_state

trader_groups 1──* trader_group_members
trader_groups 1──* group_alerts
group_alerts 1──* group_alert_events
```

### 9.2 Key constraints

- Trader tables use `(venue_id, wallet_address)` FK to `trader_registry`.
- Wallet addresses are lower-case.
- `trader_fill_buffer` unique `(venue_id, wallet_address, market, exchange_tid)`.
- `trader_trades` unique `(venue_id, wallet_address, market, opened_at, closed_at)`.
- `trader_wallet_event` unique `dedup_key`.
- Group membership unique per group/venue/wallet.
- Follows unique per user/venue/wallet.

### 9.3 Index strategy

- Registry by venue/address.
- Sync queue by status/last success.
- Fill buffer by wallet/time and wallet/market/time.
- Daily stats by wallet/date.
- Period metrics by venue/period + sortable metrics.
- Trades by wallet/closed_at.
- Wallet events by wallet/time and wallet/market/time.
- Groups by owner/favorite/name.
- Alerts by group/enabled.
- Bucket read models by bucket/period/range.

### 9.4 Query patterns

- pgxpool + hand-written SQL.
- Parameterized queries; `ANY($n)` for wallet arrays.
- Dynamic sort only through whitelists.
- Keyset/offset pagination.
- Read models avoid expensive per-request aggregation.
- Idempotent upserts (`ON CONFLICT`).
- `ReplaceTradesForDay` + `UpsertDailyStats` for deterministic recompute.

Current DB size/tuning (approx.):

- `trader_wallet_event` ~18M rows.
- `trader_fill_buffer` ~31.9M rows.
- `trader_trades` ~6.3M rows.
- `trader_equity_daily` ~4.8M rows.
- `trader_registry` ~150k active wallets.
- Phase 1 tuning (`ALTER SYSTEM`, 2026-12-24): `shared_buffers=2GB`, `effective_cache_size=5GB`, `maintenance_work_mem=512MB`, `effective_io_concurrency=200`, `random_page_cost=1.1`, `wal_compression=zstd`, `max_wal_size=4GB`, `min_wal_size=1GB`, `checkpoint_timeout=15min`, `wal_buffers=16MB`, `bgwriter_lru_maxpages=400`, `bgwriter_delay=100ms`, `autovacuum_naptime=30s`, `autovacuum_vacuum_scale_factor=0.05`, `autovacuum_vacuum_cost_limit=1500`, `idle_in_transaction_session_timeout=60s`; unchanged: `work_mem=4MB`, `synchronous_commit=on`.
- `pg_stat_statements` 1.10 installed/preloaded (`shared_preload_libraries='pg_stat_statements'`). Profiling logging: `track_io_timing=on`, `log_min_duration_statement=500ms`, `log_checkpoints=on`, `log_lock_waits=on`. Rollback: `ALTER SYSTEM RESET <param>` + restart; see `scripts/pg_write_opt_phase1_tuning.sql` and `plans/pg-write-optimization/`.

### 9.5 `trader_period_metrics` lifecycle and migrations

Purpose: the scanner read model. One row per `(venue_id, wallet_address, period)`, four periods per wallet. The scanner reads only this table; wallet detail does **not** read it.

Creation (`000022_trader_scanner.up.sql`):

- PK `(venue_id, wallet_address, period)`.
- FK `(venue_id, wallet_address)` → `trader_registry` with `ON DELETE CASCADE`.
- `period` check: `1D`, `7D`, `30D`, `ALL`.
- `data_status` check: `ready`, `syncing`, `stale`, `error`.
- `calculation_version` default `1`.
- Nullable metrics; `data_status` and `is_partial` are the only non-null status fields.
- Numeric types use the wide `NUMERIC(30,12)` convention except where noted.
- Initial btree indexes:
  - `(venue_id, period, pnl DESC NULLS LAST, wallet_address ASC)`
  - same for `roi`, `win_rate`, `volume`, `trade_count`, `last_trade_at`

DDL excerpt (`migrations/000022_trader_scanner.up.sql`):

```sql
CREATE TABLE IF NOT EXISTS trader_period_metrics (
    venue_id UUID NOT NULL,
    wallet_address TEXT NOT NULL,
    period TEXT NOT NULL CHECK (period IN ('1D', '7D', '30D', 'ALL')),
    as_of TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    pnl NUMERIC(30, 12) NULL,
    roi NUMERIC(20, 12) NULL,
    win_rate NUMERIC(8, 4) NULL,
    trade_count BIGINT NULL,
    volume NUMERIC(30, 12) NULL,
    gross_profit NUMERIC(30, 12) NULL,
    gross_loss NUMERIC(30, 12) NULL,
    profit_factor NUMERIC(20, 12) NULL,
    avg_trade_pnl NUMERIC(30, 12) NULL,
    long_count BIGINT NULL,
    long_wins BIGINT NULL,
    short_count BIGINT NULL,
    short_wins BIGINT NULL,
    max_drawdown_pct NUMERIC(10, 6) NULL,
    avg_holding_time_sec NUMERIC(20, 2) NULL,
    last_trade_at TIMESTAMPTZ NULL,
    data_status TEXT NOT NULL DEFAULT 'syncing'
        CHECK (data_status IN ('ready', 'syncing', 'stale', 'error')),
    calculation_version INT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (venue_id, wallet_address, period),
    FOREIGN KEY (venue_id, wallet_address)
        REFERENCES trader_registry (venue_id, wallet_address) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_trader_metrics_pnl
    ON trader_period_metrics (venue_id, period, pnl DESC NULLS LAST, wallet_address ASC);
CREATE INDEX IF NOT EXISTS idx_trader_metrics_roi
    ON trader_period_metrics (venue_id, period, roi DESC NULLS LAST, wallet_address ASC);
CREATE INDEX IF NOT EXISTS idx_trader_metrics_win_rate
    ON trader_period_metrics (venue_id, period, win_rate DESC NULLS LAST, wallet_address ASC);
CREATE INDEX IF NOT EXISTS idx_trader_metrics_volume
    ON trader_period_metrics (venue_id, period, volume DESC NULLS LAST, wallet_address ASC);
CREATE INDEX IF NOT EXISTS idx_trader_metrics_trade_count
    ON trader_period_metrics (venue_id, period, trade_count DESC NULLS LAST, wallet_address ASC);
CREATE INDEX IF NOT EXISTS idx_trader_metrics_last_trade
    ON trader_period_metrics (venue_id, period, last_trade_at DESC NULLS LAST, wallet_address ASC);
```

Later migrations:

```sql
-- 000023_trader_sync.up.sql
ALTER TABLE trader_period_metrics
    ADD COLUMN IF NOT EXISTS is_partial BOOLEAN NOT NULL DEFAULT FALSE;

-- 000024_trader_realized_pnl.up.sql
ALTER TABLE trader_period_metrics
    ADD COLUMN IF NOT EXISTS realized_pnl NUMERIC(30, 12) NULL;

-- 000027_widen_metrics.up.sql
ALTER TABLE trader_period_metrics
    ALTER COLUMN profit_factor TYPE NUMERIC(30, 12);

-- 000035_overview_perf_indexes.up.sql
CREATE INDEX IF NOT EXISTS idx_period_metrics_cover
    ON trader_period_metrics (venue_id, period)
    INCLUDE (wallet_address, pnl, realized_pnl, volume, long_count, short_count, data_status);

-- 000046_phase4_metric_sources.up.sql
ALTER TABLE trader_period_metrics
    ADD COLUMN IF NOT EXISTS pnl_source TEXT NULL
        CHECK (pnl_source IS NULL OR pnl_source IN ('leaderboard', 'computed'));
ALTER TABLE trader_period_metrics
    ADD COLUMN IF NOT EXISTS roi_source TEXT NULL
        CHECK (roi_source IS NULL OR roi_source IN ('leaderboard', 'fallback'));
ALTER TABLE trader_period_metrics
    ALTER COLUMN roi TYPE NUMERIC(30, 12);
```

Schema evolution:

| Migration | Change | Reason |
|---|---|---|
| `000022` | create table, PK/FK, six sort indexes | initial scanner cache |
| `000023` | add `is_partial BOOLEAN NOT NULL DEFAULT FALSE` | mark truncated upstream fills |
| `000024` | add `realized_pnl NUMERIC(30,12) NULL` | keep computed PnL next to display/leaderboard PnL |
| `000027` | widen `profit_factor` from `NUMERIC(20,12)` to `NUMERIC(30,12)` | real account values overflowed narrow numeric (`SQLSTATE 22003`) |
| `000035` | add `idx_period_metrics_cover` | overview aggregates without heap fetches |

`000027` also widens `trader_equity_daily.daily_return` to `NUMERIC(30,12)` for the same overflow reason.

Writer path:

- `SyncService.recalcAll` runs after daily stats/trades are recomputed.
- It writes all four period rows, not just the changed period.
- `UpsertPeriodMetrics` is `INSERT ... ON CONFLICT (venue_id, wallet_address, period) DO UPDATE`; all metric fields, `as_of`, `data_status`, `is_partial`, `calculation_version`, and `updated_at` are replaced.
- On a fetch failure, `recalcAll` still rewrites the four rows from the last known daily stats and flips `data_status = 'error'`; it does not delete metrics.
- On a successful empty window, it writes a row with nil metrics rather than deleting.
- `trader_period_metrics` is **not** pruned by the retention worker. It lives until the registry row is deleted (cascade) or the wallet is removed by dead-trader cleanup.

Read path:

- `Search` reads `trader_period_metrics` joined to registry/venue; optional group join.
- `ListDailyStats`/`ListEquityDaily` feed the writer.
- Live wallet detail reads upstream and does not use this table.
- Overview aggregates use the covering index and `data_status` distribution queries.

Operational properties:

- At ~150k registry rows, the table is roughly 600k rows (4 periods per wallet), plus wallets with partial history.
- Writes are four upserts per synced wallet; sync batches amplify this.
- Sort indexes are DESC/NULLS LAST to match scanner ordering; Postgres can scan them backward for `asc`.
- Range filters on `roi`, `pnl`, `volume`, etc. are applied after the `(venue, period)` index scan; there is no per-filter composite index.
- No partitioning or archive job exists for this table.
- Schema version in production is **44**; migrations are explicit (`migrate up`), never automatic on startup.

---

## 10. Background workers and caches

| Worker | Cadence | Function |
|---|---|---|
| Discovery | 15m | leaderboard → registry |
| Sync | 3h / 4 workers | fills → stats/events/equity/positions |
| WS trade discovery | 1h refresh | keep perp coin subscriptions current |
| Funding collector | ~30s | funding rates |
| Funding cache | 30s | API read cache |
| Opportunity scanner | ~1s | scanning loop |
| Group alerts | 60s | threshold + event alerts |
| Overview snapshot | app setting (900s) | recompute/persist overview |
| Bucket projector | 30m | read model rebuild (disabled) |
| Retention | 24h | delete old data |
| Refresh token cleanup | 1h | expired/revoked tokens |
| Logo cleanup | 24h | orphan files |

In-memory caches:

- `trader.Service` overview cache (15m).
- Bucket detail/members/markets caches (5m).
- Market detail/wallets/trades caches.
- On-demand live cache (12s).
- Funding arbitrage cache (30s).
- Rate-limit buckets.

No shared cache between replicas.

---

## 11. Concurrency and consistency

- One Go process.
- 4 sync workers.
- `pgxpool` shared pool.
- Per-service mutexes around maps.
- `singleflight` for duplicate expensive reads.
- Advisory lock only in bucket projector.
- Group alert evaluator is a single ticker.
- Incremental state updates use `SELECT ... FOR UPDATE` where implemented.
- The system is **eventually consistent**:
  - scanner data can be stale
  - wallet detail is live/cached
  - overview can be stale
  - Telegram notifications are outbox/async
- Idempotency is preferred over exactly-once:
  - fill unique key
  - event dedup key
  - daily/trade replace
  - state cursor

---

## 12. Failure handling

- Upstream Hyperliquid 429/timeouts:
  - sync records error/retry
  - live reads fall back to stale cache or `data_status=error`
- Missing trader tables/relations:
  - sync logs and continues; retries later
- Projection/recompute failure:
  - `needs_reprocess=true`; next sync retries
- Retention partial failure:
  - logs per-table partial result; next run retries
- Telegram failures:
  - notify worker retries/dedups/dead-letters depending on sender error type
- DB down:
  - app startup fails; runtime errors are logged
- No circuit breaker framework; upstream clients have pacing/backoff.

---

## 13. Observability

- Structured logger (`ARBITRAGE_LOG_FORMAT=json`).
- Request logs: status, method, path, query, latency, client IP, request ID.
- `X-Request-ID` propagated in responses and error bodies.
- `/health` checks DB connectivity.
- `/ready` checks registered dependencies.
- Sync counters: done/failed/latency (internal).
- Trader observability counters (`internal/trader/observe.go`).
- DB profiling: `pg_stat_statements` (preloaded) with `track_io_timing=on` and temporary slow-query logging (`log_min_duration_statement=500ms`).
- Missing: Prometheus metrics, distributed tracing.

---

## 14. Security posture (backend-specific)

Implemented:

- Exact CORS.
- JWT + rotating refresh cookie.
- SIWE nonce single-use.
- Admin/public listener split.
- Admin JWT+role.
- Tailscale network restriction for admin.
- Rate limits.
- CAPTCHA integration.
- Audit events for auth/admin actions.
- Parameterized SQL.
- Safe logo HTTP client.
- Body/header limits are a remaining hardening item.

Known gaps:

- Turnstile keys missing in production.
- No email verification.
- No app MFA.
- Admin API over HTTP inside Tailscale.
- No DB TLS (internal network).
- Logs may contain query strings; redaction is limited.
- No WAF/DDoS layer.

---

## 15. Testing strategy

- Unit tests per package (`go test ./...`).
- Handler tests with `httptest`.
- Integration tests with PostgreSQL (`-tags=integration` / test DB).
- E2E tests at repo root (`-tags=e2e`).
- Short mode skips DB-heavy tests.
- Frontend has separate vitest/playwright suite.
- Pre-existing failures: auth handler tests when test DB is down; 3 frontend group tests.

---

## 16. Deployment/runbook

Build:

```text
go build -o bin/arbitrage-be ./cmd/server
```

Migrate:

```text
arbitrage-be migrate up
arbitrage-be migrate version
```

Run locally:

```text
go run ./cmd/server
```

Production:

- Dokploy builds images on VPS.
- Backend service: `arbitrage-backend-backend-n4qmof`.
- Update image:
  ```text
  docker service update --force arbitrage-backend-backend-n4qmof
  ```
- Logs:
  ```text
  docker service logs arbitrage-backend-backend-n4qmof --tail 100
  ```
- Admin API:
  ```text
  http://100.77.189.117:8081
  ```
- Public API:
  ```text
  https://api.hyperscanai.xyz
  ```

Important: `docker-compose.production.yml` in the repo is not the actual deployment source. Dokploy stack/env is.

---

## 17. Known technical debt / risks

1. `trader_wallet_event` is far above its 90d retention target; retention/partitioning is needed.
2. `trader_fill_buffer` is large; sync and recompute can be I/O heavy.
3. Bucket projector is disabled; bucket read models can be stale.
4. Incremental rollout is at 5% canary; full validation pending.
5. Cycle-state backfill is partial; missing wallets use fallback.
6. `recomputeAffected` still reads the full per-wallet buffer for wallets with new fills.
7. Single replica: in-memory caches/rate limits are not shared.
8. No Redis usage yet.
9. No Prometheus/tracing.
10. Hyperliquid rate limits cause slow/failed sync passes.
11. `docker-compose.production.yml` is stale.
12. No automatic deploy pipeline/health gate beyond manual service update.
13. Other apps on the same VPS compete for CPU/disk.
14. Admin/Dokploy/SSH hardening can go further (Tailscale-only SSH, MFA).
15. Scanner has no default quality gate: no `data_status`, `is_partial`, trade-count, volume, or registry-status filter. Default rankings can include syncing/error/partial/zero-trade/inactive rows; callers must filter explicitly.
16. `ALL` period is a 365-day window, not lifetime. Display PnL and ROI can come from different sources (leaderboard vs realized fallback).
17. Period drawdown uses daily `end_equity` only; it ignores intraday troughs and does not adjust for deposits/withdrawals.
18. Notification delivery is at-most-once in practice: two 1024-capacity in-memory buffers, a 3s in-memory coalescer, ignored target/outbox-insert errors, and a 5-attempt outbox with no dead-letter.
19. Event alerts baseline on first run; the strict `last_evaluated_at` watermark can skip late rows, and per-subject cooldown depends on in-app event rows.
20. `isThresholdType` is a negative list; new event types must be added explicitly or they silently behave as non-triggering threshold alerts.

---

## 18. Code navigation guide

| If you want to understand… | Read… |
|---|---|
| Startup/wiring/workers | `internal/app/app.go` |
| Routes/listeners | `internal/httpserver/routes.go`, `server.go` |
| Middleware/rate limit/CORS | `internal/httpserver/middleware/*` |
| Login/SIWE/JWT/refresh | `internal/auth/*` |
| Trader sync | `internal/trader/sync.go` |
| Period metrics/writer | `internal/trader/sync.go`, `repository.go`, `equity.go` |
| Scanner search/quality | `internal/trader/search.go`, `model.go`, `service.go` |
| Fill buffer | `internal/trader/fills.go` |
| Trade reconstruction | `internal/trader/reconstruct.go` |
| Wallet events | `internal/trader/wallet_event_projector.go` |
| Incremental state backfill | `internal/trader/backfill.go` |
| Live wallet detail | `internal/trader/service.go`, `live_*.go`, `ondemand*.go` |
| Overview/buckets | `internal/trader/overview_*.go` |
| Activity WS/watcher | `internal/trader/activity*.go`, `watcher*.go` |
| Groups | `internal/tradergroup/*` |
| Follows | `internal/traderfollow/*` |
| Alerts/notify | `internal/tradergroup/alerts_*`, `internal/notify/*` |
| Retention | `internal/storage/retention_service.go` |
| Schema | `migrations/*.sql` |
| Config/env | `internal/config/config.go`, `.env.example` |
| Hyperliquid client | `internal/hyperliquid/*` |
| Funding collector | `internal/collector/*`, `internal/fundingarbitrage/*` |

---

## 19. Glossary

- **Registry**: known wallets per venue.
- **Sync**: process of fetching fills/portfolio and updating analytics.
- **Fill buffer**: temporary raw fills used to reconstruct analytics.
- **Cycle**: one position lifecycle from flat to flat.
- **Completed trade**: emitted cycle with entry/exit/PnL/fees.
- **Period metrics**: cached 1D/7D/30D/ALL metrics used by scanner (`ALL` = 365 days, not lifetime).
- **Wallet event**: opened/increased/reduced/closed activity row.
- **Follow**: user-level wallet subscription independent of groups.
- **Group**: user-defined collection of wallets for analytics/alerts.
- **Read model**: precomputed payload for fast UI reads.
- **Canary**: deterministic subset of wallets using the new incremental path.
- **needs_reprocess**: dirty flag for retrying projection/recompute.
