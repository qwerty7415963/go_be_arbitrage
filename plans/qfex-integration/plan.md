# QFEX Integration Plan (draft — chưa chốt scope)

Status: Draft — pending scope decisions (§4, §10)

## 1. Mục tiêu

Thêm sàn **QFEX** (https://api.qfex.com) vào hệ thống arbitrage hiện tại.
Hệ thống hiện có 2 mặt tích hợp sàn, mức độ khả thi của QFEX khác nhau giữa 2 mặt:

| Mặt tích hợp | Dữ liệu QFEX public | Khả thi |
|---|---|---|
| **Funding collection** (arbitrage) | `/md/contracts`, `/funding/{symbol}` | ✅ Đầy đủ |
| **Trader tracking** (leaderboard → registry/positions/trades/equity) | `/public/leaderboard` (top 100, snapshot) | ⚠️ Chỉ snapshot, không có fills/positions public |

## 2. QFEX API surface (phần liên quan)

- **Base**: `https://api.qfex.com`, REST contract theo `api_version` (ví dụ `2026-10-29`).
- **Auth**: chỉ private endpoints cần auth (API key hoặc SIWE wallet). Các endpoint ta cần đều **public, không cần key**.
- **Market data**:
  - `GET /md/contracts` → mọi symbol + `base_currency`/`target_currency`, `funding_rate`, `next_funding_rate`, `next_funding_rate_timestamp`, `funding_interval_minutes`, `open_interest(_usd)`, `index_price`, `product_type`, `ticker_id`.
  - `GET /funding/{symbol}?intervalMinutes&fromISO&toISO` → funding lịch sử (forward-filled).
- **Leaderboard**:
  - `GET /public/leaderboard?duration=1w&sort=absolute` → top 100 theo PnL/TWR. Mỗi entry: `rank`, `account` (`account_id`, `user_id`, `username`, `is_public`), `pnl`, `return_percent`, `start_equity`, `end_equity`.
- **Không có** public fills/positions/historic-trades của **tài khoản khác** (chỉ có của chính mình qua endpoints authenticated).

## 2b. WebSocket gateways

QFEX có 3 gateway WebSocket:

- **`mds.qfex.com`** — market data, **public, không cần auth**:
  - `level2` (orderbook snapshot mỗi 500ms), `trade` (public trades), `candle` (1MIN/5MINS/15MINS/30MINS/1HOUR/4HOURS/1DAY), `bbo`, `underlier` (index), `mark_price`.
  - **`funding`** (funding_rate + annualised_funding_rate + time_remaining), `open_interest`, `minmax_price`.
  - **`market_stats`** — gộp bbo/mark/OI/funding/daily volume(notional); subscribe `*` = mọi symbol (10s/lần), symbol cụ thể 1s/lần.
  - Lưu ý: depth/trade public chỉ chứa displayed quantity; execution private bị bỏ khỏi trade public, nhưng funding/mark/candle/volume aggregate **vẫn tính cả hoạt động private**.
- **`trade.qfex.com`** — private, **bắt buộc auth** (HMAC API key hoặc JWT từ verify.qfex.com):
  - `positions` (snapshot 60s + event-driven), `balances`, `orders`, `fills`, `user_trades`.
  - leverage get/set/available, `add_order`/`cancel_order`/`modify_order`/`cancel_all_orders`, TWAP, stop orders, `close_position`, `cancel_on_disconnect`.
- **`ws.qfex.com/v4/ws`** — multiplexed (cũ, gộp public BBO/orderbook/trades/candles + private balances/positions/orders + order entry).

**Ý nghĩa với hệ thống hiện tại:**
- Public WS **không** expose positions/fills của trader khác → **không mở khoá trader tracking** (vẫn chỉ leaderboard REST top-100).
- Public WS **có funding/OI/mark/index realtime** → có thể nâng cấp funding collector từ poll REST 30s sang push (hoặc `market_stats` wildcard). Đây là infra **mới** vì WS funding chưa được wire (adapter WS binance/extended hiện dormant).
- Private WS chỉ dùng được nếu tự trade tài khoản QFEX (auth) — ngoài scope hiện tại.

## 3. Điểm tích hợp trong code hiện tại (đã audit)

### Funding collector — hardcoded per-venue
- Interface thực tế: không có interface chung; mỗi sàn 1 adapter (`internal/exchange/adapter_*.go`) + 1 hàm `collectXxx` trong `internal/collector/collector.go`.
- `NewCollector` (`collector.go:36`) → `collectAll` (`:88`) gọi cứng 4 goroutine: binance/extended/variational/hyperliquid (`:95-119`).
- Mỗi `collectXxx`: `venueRepo.GetByCode` → `adapter.FetchAll…` → loop `storeFundingWithDiscovery(...)` (`:350`, auto-discover instrument + insert `funding_rates`) → `invalidator.Invalidate(v.ID)`.
- Adapter mẫu đơn giản nhất: `adapter_variational.go` (`NewVariationalAdapter`, `FetchAllListings`, `GetFundingInterval`; `IntervalS` theo từng listing).
- `normalize.go`: switch theo `venueCode` (chỉ cần thêm case nếu symbol cần parse; QFEX trả sẵn `base_currency`/`target_currency` nên gần như không cần).

### Venue model & seeding
- `venues` table: `migrations/000001_init.up.sql:26-36` + cột bổ sung ở `000005` (`exchange_name`, `rest_base_url`, `ws_url`, `rate_limit_rpm`, `timeout_ms`).
- Seed venues qua migration: `000007` (binance/extended/variational), `000015` (hyperliquid), `000020` (endpoint URLs).
- `internal/venue/model.go`: `VenueType = CEX | PERP_DEX`, `Status = ACTIVE | DISABLED`.

### Trader tracking — có seam sạch cho backfill, nhưng live path cứng HL
- Interfaces venue-agnostic: `DiscoveryFetcher` (`discovery.go:32`), `FillFetcher` (`fills.go:30`), `PortfolioFetcher` (`equity.go:21`), `PositionFetcher` (`positions.go:56`) — đều có impl HL trong `hl_adapter.go` / `positions.go`.
- `DiscoveryService`/`SyncService`/`Repository` đều key theo `venueID` (đã multi-venue ở tầng DB).
- **Live/on-demand path cứng Hyperliquid**: `OnDemandClient` (`ondemand.go:23`) trả `hyperliquid.*` concrete types; `DefaultVenue = "hyperliquid"` (`model.go:28`); app.go wiring (`app.go:265-330`) hardcode HL adapter + user-stream/trade-stream.

### Config
- Base URL là hằng số trong từng adapter, không đọc config/DB. Không có plumbing cho API key (các adapter hiện tại đều dùng public data).

### FE
- Funding-arbitrage venue list **dynamic** (`GET /v1/public/venues`), xuất hiện tự động sau khi seed venue.
- Trader scanner venue **hardcoded**: `DEFAULT_VENUE='hyperliquid'`, `TRADER_VENUES=['hyperliquid']`, `ScannerToolbar venues=['hyperliquid','binance']`, ~20 chỗ literal `'hyperliquid'`.

## 4. Quyết định scope (cần user chốt)

- **Q1 — Mặt nào?** (a) chỉ Funding collection; (b) Funding + leaderboard snapshot; (c) cả trader tracking sâu.
- **Q2 — Model tài khoản leaderboard:** `trader_registry` PK là `(venue_id, wallet_address)`, còn QFEX leaderboard trả `account_id` (UUID) + `username`, **không có địa chỉ ví**. Chọn cách biểu diễn (xem §6).
- **Q3 — `venue_type`:** QFEX là perps account-based (custodial, wallet-auth) — xếp `PERP_DEX` hay `CEX`? (ảnh hưởng `GetPerpVenues` và FE hiển thị).

## 5. Phase 1 — Funding collection (khả thi ngay, rủi ro thấp)

**Tier: L2** (có behavior/contract thay đổi → TESTPLAN + unit/handler/integration cần thiết; không đụng money/auth/concurrency).

1. **Migration mới** `000052_seed_qfex_venue.up.sql`:
   - INSERT `venues (code, name, venue_type, exchange_name, rest_base_url, ws_url, status)` = `('qfex', 'QFEX', <Q3>, 'qfex', 'https://api.qfex.com', NULL, 'ACTIVE') ON CONFLICT (code) DO NOTHING`.
   - Tuỳ chọn seed `venue_instruments` mapping BTC/ETH (hoặc để auto-discover). `.down.sql` xoá venue.
2. **Adapter** `internal/exchange/adapter_qfex.go`:
   - `const qfexBaseURL = "https://api.qfex.com"`; `GET /md/contracts?api_version=2026-10-29`.
   - `type QfexFundingData { Symbol, BaseAsset, QuoteAsset, FundingRate, MarkPrice, IndexPrice, OI, IntervalS, ObservedAt }`.
   - Parse: `BaseAsset = base_currency`, `QuoteAsset = target_currency`, `OI = open_interest_usd`, `MarkPrice = last_price`, `IndexPrice = index_price`, `IntervalS = funding_interval_minutes * 60`, `FundingRate = funding_rate`.
   - `NewQfexAdapter()`, `GetVenueCode()`, `GetFundingInterval()`, `FetchAllContracts(ctx) ([]QfexFundingData, error)`.
   - **Cần verify đơn vị funding_rate** (fraction vs % — so sánh với sample response thật; nếu % thì `/100` như variational).
3. **Collector** `internal/collector/collector.go`:
   - Thêm `collectQfex(ctx)` (mẫu theo `collectVariational`), thêm goroutine trong `collectAll`.
4. **Normalize** `normalize.go`: QFEX trả sẵn base/quote → không cần case mới (dùng default), chỉ cần xác nhận không parse sai.
5. **Tests** (L2): unit cho adapter (mock HTTP), unit cho normalize, integration cho `ensureInstrument`/`storeFundingWithDiscovery` với venue qfex; cập nhật `docs/TESTPLAN.md`.
6. **FE**: không cần thay đổi (venue list dynamic).

## 6. Phase 2 — Trader leaderboard snapshot (cần chốt Q2)

**Giới hạn thực tế:** QFEX chỉ public top-100 + PnL/equity/return. **Không** có fills/positions/history của trader khác → không thể mirror sâu như Hyperliquid. Chỉ làm được: registry + leaderboard snapshot + equity point (PnL/return).

1. **Model Q2** (chọn 1):
   - **(A) `wallet_address = account_id`** — tái dùng toàn bộ bảng hiện tại, ít thay đổi nhất, nhưng cột mang tên `wallet_address` chứa UUID (sai nghĩa, ảnh hưởng FE hiển thị/địa chỉ).
   - **(B) Bảng mới** `qfex_leaderboard_snapshots (account_id, user_id, username, rank, pnl, return_percent, start_equity, end_equity, duration, captured_at)` — sạch, độc lập, không ép vào model wallet; đổi lại cần endpoint/UI mới riêng.
   - **(C) Chỉ import `username` vào `trader_registry` qua `wallet_address=username`** — không chính xác (username trùng/đổi được).
2. Nếu chọn (B): thêm migration bảng snapshot + repo/service/handler (`GET /v1/traders/qfex/leaderboard`) + FE tab tối thiểu; không đụng `SyncService`/live path.
3. Nếu chọn (A): implement `DiscoveryFetcher` cho QFEX (gọi `/public/leaderboard`, map `account_id` → `DiscoveredWallet`), wire thêm cặp `DiscoveryService` cho `venueID=qfex` ở `app.go`; nhưng `SyncService` sẽ không có fills/positions nên các trang trader chi tiết trống — cần disable/guard.

**Khuyến nghị:** Phase 2 dùng (B) — leaderboard snapshot riêng, tránh làm sai lệch model `wallet_address`.

## 7. Phase 3 — Không khả thi (public API)

- Mirror fills/positions/equity-curve của trader khác, live tabs (`OnDemandClient`), WS user-stream: **không có dữ liệu public** từ QFEX. Chỉ khả thi nếu dùng chính API key của từng tài khoản (không thuộc mô hình leaderboard/copy-trade hiện tại). → Đưa ra khỏi scope mặc định.

## 8. Config & secrets

- Public endpoints → không cần API key. Giữ pattern hằng số base URL (khớp code hiện tại). Nếu sau này cần endpoint private (chính tài khoản), phải thêm plumbing config cho API key (chưa có) — ngoài scope.

## 9. Test plan & risks (tier)

- Phase 1: **L2** — unit (adapter mock, normalize), integration (`storeFundingWithDiscovery` venue qfex), TESTPLAN.
- Phase 2: **L2** — nếu (A)/(B) có endpoint/UI mới; migration có test up/down.
- Risks:
  - Đơn vị funding_rate (fraction vs %) → verify sample thật.
  - `funding_interval_minutes` khác nhau theo symbol → dùng interval per-listing (như variational).
  - `product_type` → lọc chỉ PERP nếu QFEX trả cả spot/futures.
  - Rate limit public → giữ tần suất thu thập hiện tại (30s), thêm timeout/retry như adapter khác.

## 10. Open questions (cần user trả lời trước khi chốt contract)

1. Scope: funding-only (P1) hay funding + leaderboard (P1+P2)?
2. Q2: biểu diễn leaderboard theo (A) hay (B)?
3. Q3: `venue_type` cho QFEX = `PERP_DEX` hay `CEX`?
4. Có cần import cặp `venue_instruments` BTC/ETH seeding sẵn, hay để auto-discover từ `/md/contracts`?
