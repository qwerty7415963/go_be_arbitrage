# Copy Trade v2 — Blockers (chi tiết)

> **Trạng thái:** B1/B2/B3/B5 đã được chốt và ghi vào `contract.md` v2. B4 đã chạy read-only: **vượt ngưỡng cutover** (xem B4). Dispatch vẫn đang giữ theo yêu cầu.

> Danh sách các việc còn treo trước khi dispatch BE/FE/test. Mỗi mục: vấn đề, hiện trạng (file:line), các lựa chọn, đề xuất, deliverables + test.

---

## B1 — D6b: close attribution (đóng/giảm gán về config nào)

### Vấn đề
D6 = "net position theo coin/side + contribution theo config". Nhưng **quy tắc đóng/giảm gán phần nào cho config nào** chưa được định nghĩa. D9d ghi "phần đóng bị chặn ở phần đóng góp của config (D6)", nên D6b là tiền đề cho N5 và cho thống kê PnL theo config.

### Hiện trạng (code)
- `paper_positions` unique `(account_id, coin, side)` → nhiều config cùng coin/side **gộp một position**.
- Close chỉ chọn position **đầu tiên** theo side (`repository.go:756-763`), reduce `min(fill_qty, size)` → không phân biệt config.
- `applyOpen` merge theo side (`repository.go:843-868`), không ghi nguồn.
- `paper_fills` có `config_id`, `paper_positions` **không có** source (`migrations/000058_copy_trade.up.sql:65-80`).

### Cần chốt
1. Mô hình position: một net row + bảng `position_contributions`, hay lot riêng mỗi config?
2. Khi đóng/giảm, contribution nào bị trừ: **FIFO**, **pro-rata theo size**, hay **đúng config của trader phát tín hiệu**?
3. Realized PnL của từng config tính theo entry của contribution đó hay blended entry?
4. Nhiều config cùng coin/side (nhiều trader): fill close của trader A chỉ được đóng phần contribution của config A; phần vượt skip hay chuyển sang config khác?
5. Hedge ON ngược chiều: mỗi side riêng; same rule.
6. Migration: position hiện có (epoch 1) không dựng lại contribution (đã chốt), chỉ áp từ epoch 2.
7. `source_config_id` đặt trên position (đơn giản) hay chỉ dùng `position_contributions` (đa config cùng side)?

### Lựa chọn
- **A (net + contributions + close theo config nguồn):** position net theo `(epoch, coin, side)`; `position_contributions(config_id, size, entry, realized)`; fill close của trader A giảm contribution của config A (cap ở contribution đó), dư skip `CONFIG_CONTRIBUTION_EXCEEDED`. Realized gán theo contribution bị giảm.
- **B (lot model):** mỗi config một position riêng (bỏ unique coin/side); close theo đúng lot; không cần bảng contribution nhưng UI/risk phải tổng hợp nhiều position cho cùng coin.
- **C (net only, không đóng theo config):** contribution chỉ để thống kê; close vẫn gộp (như hiện tại) → không đáp ứng D9d/N5.

### Đề xuất
**A** — nhất quán với D6 "net + contribution", D8 "mỗi coin/side = một vị thế" (đếm vị thế), và D9d "cap theo contribution". FIFO theo thời gian mở trong cùng config, pro-rata khi một contribution gộp nhiều lần mở.

### Deliverables + test
- Schema `position_contributions`; service/repo close theo config nguồn + cap.
- Test: 2 config cùng coin/side mở → close trader A chỉ giảm config A; đóng vượt contribution → skip; realized gán đúng config; hedge ON hai side độc lập; FIFO khi mở nhiều lần.

---

## B2 — N4: mark price source / freshness / snapshot

### Vấn đề
Guard (N11), close/reduce (D2), risk (D8), reset/cutover (D1/D10) đều cần mark. Hiện **không có mark provider** → unrealized luôn 0, liquidation không bao giờ chạy (Phase 0 V3).

### Hiện trạng (code)
- `copytrade.Service.WithMarkProvider` có interface nhưng **không chỗ nào gọi** (`service.go:71-76`); `repository.go:20` chỉ có interface, không có implementation `MarkPrice`.
- Có sẵn nguồn mid: `hyperliquid.LiveClient.FetchAllMids` (`live.go:207`), `hyperliquid.Client.FetchAllMids` (`tabs.go:127`); trader package đã dùng mid/`MarkPrice` cho positions (`positions.go`).
- Equity fallback về entry khi không có mark (`engine.go:151-169`).

### Cần chốt
1. **Nguồn**: Hyperliquid `allMids` (có sẵn, khớp sàn nguồn) vs giá fill trader vs oracle ngoài.
2. **Tần suất**: refresh định kỳ bao nhiêu giây (1s/5s/10s), hay fetch khi cần + cache TTL.
3. **Snapshot schema** `mark_snapshot`: `(venue_id, coin, mark, at, source)`; retention bao lâu; có ghi cả timestamp/stale.
4. **Staleness**: ngưỡng 60s (D8) tính thế nào; stale cho coin đang mở hay "bất kỳ vị thế mở nào".
5. **Fallback chain**:
   - Guard open: mark stale → skip `RISK_MARK_STALE`.
   - Close/reduce: mark stale → dùng mark cuối + `mark_stale` (không chặn, theo D8 "không chặn close").
   - Reset/cutover: chưa từng có mark → dùng entry (`price_source='entry_fallback'`, PnL 0).
6. **Liquidation**: với mark có sẵn, đánh giá lazy lúc read/next-event (như contract cũ nói); tần suất + có partial không.
7. Mark nào dùng cho coin nào; funding vẫn skip.

### Lựa chọn
- **A (Hyperliquid allMids):** dùng `hlLive.FetchAllMids` (đã có), cache TTL ~5s, snapshot định kỳ; sát sàn nguồn, ít phụ thuộc mới.
- **B (trader fill price):** đơn giản, không cần provider, nhưng unrealized vẫn 0 giữa các lệnh → không đáp ứng risk/guard thật.
- **C (oracle ngoài):** phụ thuộc mới, không cần thiết cho paper.

### Đề xuất
**A**: mark = Hyperliquid allMids, refresh 5s + cache, snapshot để cutover/reset; stale 60s; fallback như trên. Liên kết với `hlLive` hiện có trong `app.go`.

### Deliverables + test
- `MarkPriceProvider` (allMids) + snapshot table + refresh loop + wiring `WithMarkProvider`.
- Test: unrealized đúng với mark; stale → skip open; close dùng mark cuối + `mark_stale`; reset không có mark → entry_fallback; cutover đọc snapshot không cần provider đang chạy.

---

## B3 — N5: proportional close (công thức đóng theo tỷ lệ)

### Vấn đề
Hiện close = `min(trader_fill_qty, copy_position_size)` (bug V5): trader đóng 18.4% nhưng copy đóng 100%. Cần đóng **cùng tỷ lệ vị thế**.

### Hiện trạng (code)
- `DecideHedge` reduce = `min(fillQty, p.Size)` (`engine.go:186-222`).
- Partial close tính notional/margin sai: `remainingNotional = pos.Notional − qty×exit` (`repository.go:778-780`).
- Notify fill data có `start_position` (`mapper.go:362`); `FillDTO` có `Oid`, `StartPosition` (`ondemand.go:257-271`).

### Cần chốt
1. **Baseline**: dùng `start_position` của fill đầu nhóm (D9d) hay lưu snapshot vị thế trader lúc mở.
2. **Công thức**: `copy_close_qty = copy_position_size × (group_close_size / |start_position|)`, cap ở contribution config (B1) và ≤ position size.
3. **Nhiều fill đóng trong một order**: mỗi group dùng `start_position` riêng; group_seq; phần dư (dust) xử lý sao.
4. **Thiếu/zero `start_position`**: skip mã có cấu trúc nào (`NO_POSITION_BASELINE`?); không suy diễn.
5. **Làm tròn** theo `quantity_step` (N6): floor để không vượt; nếu phần dư < step thì đóng hết (chỉ khi trader đóng hết) hay bỏ?
6. **Sizing không áp cho close** (chỉ ratio); budget theo lệnh không áp cho close (đã chốt).
7. **Trader đóng hết** (`|start_position| == group_close_size`): đóng toàn bộ copy position.
8. Tương tác D3 `new_only` (đóng mà không có position → `no_matching_position` giữ nguyên).

### Lựa chọn
- **A (ratio theo start_position, như D9d):** `ratio = group_close_size / |start_position(first fill)|`; `qty = size × ratio`; floor step; full-close → close all.
- **B (ratio lưu lúc mở):** mỗi config giữ `copy/trader qty` ratio; close qty = `trader_close_qty × ratio`.
- **C (cùng USD notional):** close = notional trader × ratio sizing.

### Đề xuất
**A** — khớp D9d, tận dụng `start_position` đã có. Làm tròn floor theo step; nếu trader đóng hết thì close toàn bộ; thiếu baseline → `NO_POSITION_BASELINE` (skip, không suy diễn). Đồng thời sửa luôn công thức notional/margin partial close.

### Deliverables + test
- Signal lưu `start_position`/baseline; engine/repo close ratio; fix notional/margin.
- Test: trader đóng 18.4% → copy đóng 18.4%; nhiều group đóng liên tiếp; full close; dust/step; thiếu baseline; close không bị sizing/budget; property-based trên chuỗi giá ngẫu nhiên.

---

## B4 — DB verification (cổng trước cutover)

### Ngưỡng (đã chốt)
Dừng và hỏi nếu **bất kỳ** điều nào đúng:
- > 1 user,
- > 3 account,
- > 10 config,
- > 1000 dòng `paper_fills`,
- dữ liệu cũ hơn 90 ngày.

### Kết quả sau cleanup (2026-12-10, `arbitrage_test`)
Đã xoá 3 account test của user `bc8d…` (Test Account, Validation Test, Third Account); còn account `5c85… / test`.

| Metric | Value | Threshold | Kết quả |
|---|---|---|---|
| users | 1 | >1 | OK |
| accounts | 1 | >3 | OK |
| configs | 2 | >10 | OK |
| paper_fills | 3 | >1000 | OK |
| positions | 1 OPEN + 1 CLOSED | — | OK |
| data age | ~12h (first account 04:50) | >90 ngày | OK |
| `paper_account_resets` | chưa tồn tại | — | cần tạo ở expand |

**Kết luận: cutover gate PASS → cutover đã chạy** (owner duyệt qua lệnh "chạy đi"): account `0e3c03dd-…` → epoch 2, cash = starting_balance = 10000, realized = 0; 1 vị thế BTC đóng `reset_close` (entry_fallback, no fee/slippage); epoch-1 realized từ `paper_fills` = 0.230100707961, delta 0; configs `strict`. Flag `copy_trade_enabled=false` (kill switch) đến khi engine v2 xong.
- Docker đã bật; container `arbitrage-postgres-test` healthy; cleanup/cutover chỉ trên test DB.

### Query read-only sẽ chạy (đã liệt kê trước)
```sql
SELECT count(*) accounts, count(DISTINCT user_id) users, min(created_at), max(created_at) FROM paper_accounts;
SELECT count(*) configs, count(*) FILTER (WHERE enabled) enabled, count(DISTINCT user_id) users,
       count(DISTINCT paper_account_id) accounts, count(DISTINCT venue_id::text||':'||wallet_address) wallets
FROM copy_configs;
SELECT status, count(*), min(created_at), max(created_at) FROM copy_signals GROUP BY status;
SELECT count(*) fills, count(DISTINCT account_id) accounts, count(DISTINCT config_id) configs,
       min(created_at), max(created_at), sum(realized_pnl) FROM paper_fills;
SELECT status, count(*), count(DISTINCT account_id), sum(realized_pnl) FROM paper_positions GROUP BY status;
SELECT to_regclass('public.paper_account_resets');
```

### Quyết định sau khi có số
- Dưới tất cả ngưỡng → tiến hành cutover.
- Vượt ngưỡng → DỪNG, báo số, chờ bạn chọn phương án replay (đã chốt trước).

---

## B5 — Các xác nhận nhỏ (contract §16.5)

1. **Default `taker_bps`**: 5 bps (code hiện tại) hay 4.5 bps (Hyperliquid base tier 0)? Đề xuất giữ 5 bps cho an toàn, ghi chú 4.5 bps.
2. **Reason codes cấp config**: `MAX_NOTIONAL_PER_SIGNAL` / `MAX_NOTIONAL_PER_POSITION` (D4); xác nhận tên + vị trí trong thứ tự D8.
3. **Liquidation**: khớp tại mark, phí taker, không slippage (đã ghi trong contract §5.3) — xác nhận.
4. **Manual re-eval**: lúc duyệt giá đã tệ hơn → skip hay cho override? Nếu override, fill dùng giá nào + ghi `guard_overridden`?
5. **Quy ước side adverse**: buy = `mark×(1+5bps)`, sell = `mark×(1−5bps)` — xác nhận.
6. **`price_vs_trader_bps` khi guard off**: có thể âm; lưu signed và thống kê gồm cả âm? strict luôn 0 → metric "price improvement" chủ yếu phản ánh guard off.
7. **Cửa sổ cảnh báo D8**: "một lần mỗi cửa sổ" là ngày UTC / 24h / chu kỳ drawdown? Re-arm <70% áp từng metric riêng?
8. **`D6b` + thứ tự**: xác nhận thứ tự thực thi `N2 → N3(D6) → D6b → N4 → N5 → N1` có đúng ý bạn (N1 ở cuối, sau N5).
