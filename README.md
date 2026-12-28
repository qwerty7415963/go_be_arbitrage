# go_be_arbitrage

Go modular monolith arbitrage platform backend supporting CEX ↔ CEX, CEX ↔ Perp DEX, Perp DEX ↔ Perp DEX arbitrage.

## Quick Start

```bash
# Start PostgreSQL (Docker)
docker-compose -f docker-compose.test.yml up -d

# Run migrations
make migrate-up

# Start server
go run ./cmd/server
```

Server runs on `http://localhost:8080` by default.

## API Endpoints

### Auth
| Method | Path | Description |
|--------|------|-------------|
| POST | `/v1/auth/register` | Register new user |
| POST | `/v1/auth/login` | Login |
| POST | `/v1/auth/refresh` | Refresh JWT token |
| POST | `/v1/auth/logout` | Logout (requires JWT) |
| GET | `/v1/auth/me` | Get current user (requires JWT) |

### Auth — Web3 Wallet (EIP-4361)
| Method | Path | Auth | Description |
|--------|------|------|-------------|
| POST | `/v1/auth/wallet/nonce` | Public | Generate nonce for wallet signing |
| POST | `/v1/auth/wallet/verify` | Public | Verify SIWE signature → JWT (auto-create user) |
| POST | `/v1/auth/wallet/link` | JWT | Link wallet to existing account |
| DELETE | `/v1/auth/wallet/:wallet_id` | JWT | Unlink wallet from account |
| GET | `/v1/auth/wallet/list` | JWT | List user's linked wallets |

### Venues (Admin only)
| Method | Path | Description |
|--------|------|-------------|
| GET | `/v1/venues` | List venues |
| POST | `/v1/venues` | Create venue |
| GET | `/v1/venues/:id` | Get venue |
| PUT | `/v1/venues/:id` | Update venue |
| DELETE | `/v1/venues/:id` | Delete venue |

### Instruments
| Method | Path | Description |
|--------|------|-------------|
| GET | `/v1/instruments` | List instruments |
| GET | `/v1/instruments/tradable` | List tradable instruments |
| GET | `/v1/instruments/:id` | Get instrument |

### Market Data
| Method | Path | Description |
|--------|------|-------------|
| GET | `/v1/market/trades` | Recent trades |
| GET | `/v1/market/ticker` | Latest ticker |
| GET | `/v1/market/funding` | Latest funding rate |

### Order Book
| Method | Path | Description |
|--------|------|-------------|
| GET | `/v1/orderbook/depth` | L2 order book depth |
| GET | `/v1/orderbook/health` | Order book health status |
| GET | `/v1/orderbook/tradable` | Check if order book is tradable |
| POST | `/v1/orderbook/resync` | Request order book resync |
| **WS** | **`/v1/orderbook/ws`** | **Real-time order book updates** |

### Funding Arbitrage
| Method | Path | Description |
|--------|------|-------------|
| GET | `/v1/funding/arbitrage` | Funding arbitrage table |

> Pairs appear only for instruments mapped ACTIVE on **both** venues
> (`venue_instruments`) with **fresh** funding (<15 min, else `include_stale=true`).
> Funding sources: Binance, Extended, Variational (WS/REST adapters) +
> Hyperliquid (REST `metaAndAssetCtxs` poll, hourly) via the
> background collector. Collector stores on change (new row only when the rate
> differs or the last row is older than the 1h heartbeat); 90d retention trims
> the rest.

#### Query Parameters

| Param | Type | Required | Default | Description |
|-------|------|----------|---------|-------------|
| `venue_id` | UUID | Yes | — | Venue IDs (min 2, max 10), repeated or comma-separated |
| `sort` | string | No | `rate_8h_desc` | Sort by: `rate_1h_desc`, `rate_8h_desc`, `apr_desc`, `spread_desc` |
| `page` | int | No | 1 | Page number (takes priority over offset) |
| `limit` | int | No | 50 | Items per page (1-200) |
| `offset` | int | No | 0 | Offset (alternative to page) |
| `include_stale` | bool | No | false | Include stale funding data |
| `refresh` | bool | No | false | Force cache refresh |

#### Response Meta

```json
{
  "page": 1,
  "total_pages": 3,
  "limit": 50,
  "offset": 0,
  "has_more": true
}
```

### Unified State
| Method | Path | Description |
|--------|------|-------------|
| GET | `/v1/unified/instruments` | All unified instrument states |
| GET | `/v1/unified/instruments/:id` | Unified state for instrument |
| WS | `/v1/unified/ws` | Real-time unified state updates |


### Trader Scanner v1.1
| Method | Path | Auth | Description |
|--------|------|------|-------------|
| POST | `/v1/traders/search` | Public (optional Bearer) | Cursor-paginated scan: `period` 1D/7D/30D/ALL, `venue` (default hyperliquid), min/max filters (roi, win_rate, pnl, volume, trade_count, profit_factor, long/short win_rate), `last_trade_after`, `group_id`, `sort_by` (indexed only) + `sort_direction`, `limit` ≤ 100, opaque `cursor` |
| GET | `/v1/traders/:wallet?venue=&period=` | Public | Registry header + one period's metrics (`metrics_as_of`, `data_status` ready/syncing/stale/error); unknown wallet → 404 |
| GET/POST | `/v1/trader-groups` | **JWT required** | List / create (name unique per user, GROUP-002 on dup) |
| GET/PATCH/DELETE | `/v1/trader-groups/:id` | **JWT required** | Owner-scoped; delete keeps registry rows |
| GET/POST/DELETE | `/v1/trader-groups/:id/members` | **JWT required** | (venue, address) + alias/note; idempotent add; unknown wallet → 404 |

Pipeline: leaderboard discovery (top-500, every 15m) + WS trade discovery
(234 perp feeds, hourly meta refresh; counterparties harvested continuously)
→ per-wallet incremental fill sync (every 6h, cursor `fills_last_time/tid`,
backoff on errors) + equity curve sync (portfolio endpoint, daily rows) → daily rollup → period cache (the only table search
reads). Raw fills are staged then purged (never retained). Display PnL and
ROI = leaderboard window passthrough when fresh, else computed (realized sum
/ documented v1 ROI estimate); `realized_pnl` always carries the computed
fills-based sum for reconciliation (`calculation_version` stamps the formula).

Operations (spec §15): watch server logs for `discovery ...` / `sync finished
...` / `retention cleanup finished ...` lines (structured `key=value` fields)
and the counters behind `DiscoveryService.Stats()` / `SyncService.Stats()` —
alert on ≥3 consecutive discovery errors, sustained sync failure rate, or a
growing stale-wallet count (`trader_period_metrics` rows with old `as_of` /
`data_status='error'`). Sync scales via worker pool (default 4, shared venue
rate limiter), adaptive pacing on 429s, and hot/cold tiers (hot ≤7d trades →
normal cycle, cold → 24h). Retention runs on boot + every 24h (market tables per
short windows, trader daily/equity past 400d, fill buffer past 60d per sync); dead-wallet prune
(backfilled + zero fills/trades + no group + quiet 30d; re-enters via discovery);
manual trigger: `POST /v1/storage/retention/cleanup`.

## WebSocket: Order Book Real-time

### Connect

```javascript
const venueID = "your-venue-uuid";
const instrumentID = "your-instrument-uuid";
const ws = new WebSocket(
  `ws://localhost:8080/v1/orderbook/ws?venue_id=${venueID}&instrument_id=${instrumentID}&depth=10`
);
```

### Query Parameters

| Param | Type | Required | Description |
|-------|------|----------|-------------|
| `venue_id` | UUID | Yes | Venue ID |
| `instrument_id` | UUID | Yes | Instrument ID |
| `depth` | int | No | Depth levels (default 10, max 20) |

### Message Format

**Initial snapshot** (sent on connect):
```json
{
  "type": "snapshot",
  "data": {
    "venue_id": "574026f5-c6be-4447-be58-c1c978e80f76",
    "instrument_id": "...",
    "sequence": 12345,
    "best_bid": "50000.00",
    "best_ask": "50001.00",
    "bids": [
      {"price": "50000.00", "quantity": "1.5"},
      {"price": "49999.00", "quantity": "2.0"}
    ],
    "asks": [
      {"price": "50001.00", "quantity": "0.8"},
      {"price": "50002.00", "quantity": "1.2"}
    ],
    "timestamp": "2026-09-16T10:00:00Z"
  }
}
```

**Real-time updates** (pushed when order book changes):
Same format as above with updated sequence and price levels.

### Client Example

```javascript
const ws = new WebSocket(
  `ws://localhost:8080/v1/orderbook/ws?venue_id=${venueID}&instrument_id=${instrumentID}&depth=10`
);

ws.onopen = () => {
  console.log("Connected to orderbook stream");
};

ws.onmessage = (event) => {
  const msg = JSON.parse(event.data);
  if (msg.type === "snapshot") {
    updateOrderbookUI(msg.data);
  }
};

ws.onclose = () => {
  console.log("Disconnected, reconnecting...");
  setTimeout(reconnect, 3000);
};
```

## Architecture

```
Exchange WS Feeds → Adapters → Bridge → Engine → Service → WS Handler → Clients
                                    ↓
                              PostgreSQL (replay/audit)
```

- **Adapters**: Exchange-specific WebSocket handlers (Binance, Extended)
- **Bridge**: Converts exchange events to canonical format, feeds engine
- **Engine**: L2 order book state management (snapshot/delta, sequence validation)
- **Service**: Business logic layer with pub/sub
- **WS Handler**: WebSocket endpoint for real-time client streaming

## Web3 Wallet Auth (EIP-4361)

### Flow

```
Frontend                          Backend                         DB
  │                                 │                               │
  ├──POST /wallet/nonce────────────►│──generate nonce──────────────►│
  │  {address, chain_id}            │──store with TTL───────────────►│
  │◄──{nonce, message}─────────────│                               │
  │                                 │                               │
  │  [user signs in wallet]         │                               │
  │                                 │                               │
  ├──POST /wallet/verify───────────►│──parse SIWE message───────────│
  │  {message, signature}           │──verify EIP-191 signature─────│
  │                                 │──validate nonce───────────────│
  │                                 │──find or create user──────────►│
  │                                 │──issue JWT────────────────────│
  │◄──{access_token,refresh,user}───│                               │
```

### Supported Chains

| Chain ID | Network |
|----------|---------|
| 1 | Ethereum |
| 42161 | Arbitrum One |
| 10 | Optimism |
| 137 | Polygon |
| 8453 | Base |

### Environment Variables

```bash
ARBITRAGE_SIWE_DOMAIN=localhost        # SIWE domain validation
ARBITRAGE_SIWE_NONCE_TTL=5m            # Nonce expiry (default 5m)
ARBITRAGE_SIWE_CHAINS=1,42161,10,137,8453  # Supported chain IDs
```

## Strategy Bot (TS → WASM) — Planned

> **Status:** contract v1 (`plans/strategy-bot/contract.md`), chưa implement. Additive; không đụng
> `internal/strategy` (config-driven) hiện có.

User viết strategy bằng TypeScript-subset (AssemblyScript), compiler biên sang WebAssembly, chạy
trên một runtime duy nhất (`wazero` nhúng trong Go). Backtest và live dùng chung strategy code,
indicators, data interface và state management; khác nhau chỉ ở ExecutionAdapter
(`SimulationBroker` vs `ExchangeBroker`). Risk Engine nằm ngoài script — strategy chỉ có đúng một
đường ghi lệnh là `emit_intent`, mọi intent đi qua `risk.Engine.EvaluatePreTrade`.

```
Source (AS) ──asc──▶ .wasm ──▶ wazero Runtime (Go, internal/strategybot)
                                  │  host ABI (imports, deterministic)
                                  ├─ series: OHLCV / order flow / derivatives (funding/OI/mark)
                                  ├─ indicator.* + raw series (built-in + custom)
                                  ├─ account/position (read-only)
                                  └─ emit_intent() ──▶ Risk Engine ──▶ ExecutionAdapter
                                                                       ├─ SimulationBroker (backtest)
                                                                       └─ ExchangeBroker (live)
```

Durable state: Durable Checkpoint + Event Replay + Exchange Reconciliation + transactional outbox
+ idempotency key + client order ID. WASM memory không phải nguồn lưu trữ lâu dài.

### Phases

| Phase | Nội dung |
|-------|----------|
| P1 | Core runtime + paper backtest (single-TF, OHLCV-only, onBar) |
| P2 | Data groups (order flow, derivatives) + onTick + indicators + multi-TF |
| P3 | Live: ExchangeBroker + checkpoint/replay + reconciliation + outbox |
| P4 | FE editor (Monaco + asc) + backtest UI + session monitor |

### Endpoints (planned, `/v1/bot`)

| Method | Path | Auth | Description |
|--------|------|------|-------------|
| POST | `/v1/bot/strategies` | JWT | Tạo strategy (name, symbol, source, params) |
| GET | `/v1/bot/strategies` | JWT | List strategies |
| GET | `/v1/bot/strategies/:id` | JWT | Chi tiết + artifact meta |
| PUT | `/v1/bot/strategies/:id` | JWT | Sửa source/params |
| DELETE | `/v1/bot/strategies/:id` | JWT | Xoá |
| POST | `/v1/bot/strategies/:id/compile` | JWT | Compile source → artifact (SHA-256) |
| POST | `/v1/bot/strategies/:id/backtest` | JWT | Chạy backtest |
| GET | `/v1/bot/backtests/:id` | JWT | Kết quả (metrics + equity + trades) |
| POST | `/v1/bot/strategies/:id/start` | JWT | Start session (paper/live) |
| POST | `/v1/bot/strategies/:id/stop` | JWT | Stop session |
| GET | `/v1/bot/sessions/:id` | JWT | Session status |

## Development

```bash
# Run tests
go test ./...

# Run specific package tests
go test ./internal/orderbook/...

# Perf suite (100k synthetic wallets; PERF_WALLETS=500000 for more)
go test -tags=perf -run TestPerf_ ./internal/trader/

# Nightly upstream contract checks (live Hyperliquid APIs, read-only)
go test -tags=nightly ./internal/hyperliquid/

# Build
go build ./...

# Lint
golangci-lint run
```

## Database Migrations

Migrations live in `migrations/` (embedded, `NNNNNN_name.up.sql` / `.down.sql`) and run via golang-migrate through the server binary:

```bash
make db-migrate-up                 # apply all pending migrations
make db-migrate-down STEPS=1       # roll back last migration (or STEPS=all)
make db-migrate-version            # show current version
make db-migrate-create name=add_x  # new migration pair (requires migrate CLI)
```

Direct usage: `go run ./cmd/server migrate <up|down [N|all]|version|force <V>|goto <V>>`.
The `DB_URL`/config Postgres URL is used as target. Existing databases without a
`schema_migrations` table must be baselined once: `go run ./cmd/server migrate force <latest>`.

Integration tests for migrations: `go test -tags=integration -run TestMigrate ./internal/database/...` (uses a dedicated `arbitrage_migrate_test` database).

## Swagger

Swagger UI available at `http://localhost:8080/swagger/index.html`

Regenerate docs:
```bash
swag init -g cmd/server/main.go -o docs
```
