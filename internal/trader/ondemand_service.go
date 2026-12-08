package trader

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

func parseFloatPtr(s string) *float64 {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return nil
	}
	return &f
}

func parseFloat(s string) (float64, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

// Balances returns perp + spot summaries on-demand (LIVE-CONTRACT v1.2 §1.3).
// Source stays clearinghouseState + spotClearinghouseState behind the
// interactive client (own pacer, concurrency gate, ctx timeout) + TTL 12s
// cache + single-flight. Either side may be null on partial failure;
// data_status ready only when both succeed, error otherwise (stale cache
// returned when available). Keyed by (balances,wallet,venue).
func (s *Service) Balances(ctx context.Context, venueCode, rawAddr string) (*BalancesDTO, error) {
	addr, err := NormalizeAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	if _, err := s.repo.GetRegistry(ctx, venueID, addr); err != nil {
		return nil, err
	}
	key := "balances|" + venue + "|" + addr
	val, _, _, fetchErr := s.cache.GetOrFetch(key, func() (any, error) {
		if s.onDemand == nil {
			return nil, errUpstreamUnavailable
		}
		now := time.Now().UTC()
		var perp *PerpBalancesDTO
		var spot *SpotBalancesDTO
		var perpErr, spotErr error
		// Perp via clearinghouseState (incl. withdrawable + crossMarginSummary),
		// aggregated across the default + named perp dexes (HIP-3).
		func() {
			if s.onDemand == nil {
				perpErr = errUpstreamUnavailable
				return
			}
			var dexes []string
			if s.appSettings != nil {
				if d, err := s.appSettings.GetPerpDexes(ctx); err == nil {
					dexes = d
				}
			} else if s.onDemand != nil {
				if d, err := s.onDemand.FetchPerpDexs(ctx); err == nil {
					dexes = d
				}
			}
			jobs := make([]string, 0, 1+len(dexes))
			jobs = append(jobs, "")
			jobs = append(jobs, dexes...)

			states := make([]*hyperliquid.ClearinghouseState, len(jobs))
			errs := make([]error, len(jobs))
			sem := make(chan struct{}, 4)
			var wg sync.WaitGroup
			for i, d := range jobs {
				wg.Add(1)
				go func(i int, d string) {
					defer wg.Done()
					select {
					case sem <- struct{}{}:
					case <-ctx.Done():
						errs[i] = ctx.Err()
						return
					}
					defer func() { <-sem }()
					if d == "" {
						st, err := s.onDemand.FetchClearinghouseState(ctx, addr)
						states[i] = st
						errs[i] = err
					} else {
						st, err := s.onDemand.FetchClearinghouseState(ctx, addr, d)
						states[i] = st
						errs[i] = err
					}
				}(i, d)
			}
			wg.Wait()

			success := 0
			var avSum, ntlSum, marginSum, wdSum, crossAVSum, crossNtlSum, crossMarginSum, assetPosSum float64
			var avHas, ntlHas, marginHas, wdHas, crossAVHas, crossNtlHas, crossMarginHas, assetPosHas bool
			for i, st := range states {
				if st == nil || errs[i] != nil {
					continue
				}
				success++
				if v := optFloat(st.MarginSummary.AccountValue); v != nil {
					avSum += *v
					avHas = true
				}
				if v := optFloat(st.MarginSummary.TotalNtlPos); v != nil {
					ntlSum += *v
					ntlHas = true
				}
				if v := optFloat(st.MarginSummary.TotalMarginUsed); v != nil {
					marginSum += *v
					marginHas = true
				}
				if v := optFloat(st.Withdrawable); v != nil {
					wdSum += *v
					wdHas = true
				}
				if v := optFloat(st.CrossMarginSummary.AccountValue); v != nil {
					crossAVSum += *v
					crossAVHas = true
				}
				if v := optFloat(st.CrossMarginSummary.TotalNtlPos); v != nil {
					crossNtlSum += *v
					crossNtlHas = true
				}
				if v := optFloat(st.CrossMarginSummary.TotalMarginUsed); v != nil {
					crossMarginSum += *v
					crossMarginHas = true
				}
				var sum float64
				for _, ap := range st.AssetPositions {
					if v, err := ap.Position.PositionValue.Float(); err == nil {
						if v < 0 {
							v = -v
						}
						sum += v
					}
				}
				assetPosSum += sum
				assetPosHas = true
			}
			if success == 0 {
				if errs[0] != nil {
					perpErr = errs[0]
				} else {
					perpErr = fmt.Errorf("all dexes failed")
				}
				return
			}
			p := &PerpBalancesDTO{AsOf: &now}
			if avHas {
				v := avSum
				p.AccountValue = &v
			}
			if ntlHas {
				v := ntlSum
				p.TotalNtlPos = &v
			}
			if marginHas {
				v := marginSum
				p.TotalMarginUsed = &v
			}
			if wdHas {
				v := wdSum
				p.Withdrawable = &v
			}
			if crossAVHas {
				v := crossAVSum
				p.CrossAccountValue = &v
			}
			if crossNtlHas {
				v := crossNtlSum
				p.CrossTotalNtlPos = &v
			}
			if crossMarginHas {
				v := crossMarginSum
				p.CrossTotalMarginUsed = &v
			}
			if assetPosHas {
				v := assetPosSum
				p.AssetPositionsValue = &v
			}
			perp = p
		}()
		func() {
			if s.onDemand == nil {
				spotErr = errUpstreamUnavailable
				return
			}
			st, err := s.onDemand.FetchSpotState(ctx, addr)
			if err != nil {
				spotErr = err
				return
			}
			var mids map[string]string
			if f, ok := s.onDemand.(interface {
				FetchAllMids(ctx context.Context) (map[string]string, error)
			}); ok {
				if m, err := f.FetchAllMids(ctx); err == nil {
					mids = m
				}
			}
			priceOf := func(coin string) *float64 {
				if strings.EqualFold(coin, "USDC") {
					one := 1.0
					return &one
				}
				if mids == nil {
					return nil
				}
				for _, key := range []string{coin + "/USDC", coin} {
					if raw, ok := mids[key]; ok {
						if v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
							return &v
						}
					}
				}
				return nil
			}
			rows := make([]SpotBalanceDTO, 0, len(st.Balances))
			totalUsd := 0.0
			availUsd := 0.0
			hasTotal, hasAvail := false, false
			for _, b := range st.Balances {
				coin := strings.ToUpper(strings.TrimSpace(b.Coin))
				total := parseFloatPtr(b.Total)
				hold := parseFloatPtr(b.Hold)
				price := priceOf(coin)
				var valueUsd *float64
				if price != nil && total != nil {
					v := *total * *price
					valueUsd = &v
					totalUsd += v
					hasTotal = true
					if hold != nil {
						availUsd += (*total - *hold) * *price
						hasAvail = true
					}
				}
				rows = append(rows, SpotBalanceDTO{
					Coin: coin, Token: strconv.FormatInt(b.Token, 10),
					Total: total, Hold: hold, EntryNtl: parseFloatPtr(b.EntryNtl),
					ValueUsd: valueUsd,
				})
			}
			t := now
			dto := &SpotBalancesDTO{Balances: rows, AsOf: &t}
			if hasTotal {
				v := totalUsd
				dto.TotalUsd = &v
			}
			if hasAvail {
				v := availUsd
				dto.AvailableUsd = &v
			}
			spot = dto
		}()
		if perp == nil && spot == nil {
			// Both sides failed: do not cache empty; caller degrades to
			// stale or empty with data_status=error.
			if perpErr != nil {
				return nil, perpErr
			}
			return nil, spotErr
		}
		status := DataReady
		if perpErr != nil || spotErr != nil {
			status = DataError
		}
		var totalAV *float64
		if perp != nil && perp.AccountValue != nil {
			v := *perp.AccountValue
			totalAV = &v
		}
		if spot != nil && spot.AvailableUsd != nil {
			if totalAV == nil {
				v := *spot.AvailableUsd
				totalAV = &v
			} else {
				v := *totalAV + *spot.AvailableUsd
				totalAV = &v
			}
		}
		return &BalancesDTO{Perp: perp, Spot: spot, DataStatus: status, TotalAccountValue: totalAV}, nil
	})
	if fetchErr != nil {
		if stale, _, found := s.cache.get(key); found {
			if dto, ok := stale.(*BalancesDTO); ok {
				cpy := *dto
				cpy.DataStatus = DataError
				return &cpy, nil
			}
		}
		return &BalancesDTO{Perp: nil, Spot: nil, DataStatus: DataError}, nil
	}
	if dto, ok := val.(*BalancesDTO); ok {
		return dto, nil
	}
	return &BalancesDTO{Perp: nil, Spot: nil, DataStatus: DataError}, nil
}

func optFloat(d hyperliquid.DecimalString) *float64 {
	t := strings.TrimSpace(string(d))
	if t == "" {
		return nil
	}
	f, err := d.Float()
	if err != nil {
		return nil
	}
	return &f
}

// Fills returns user fills newest-first with tid keyset pagination
// (LIVE-CONTRACT v1.2 §1.4, unchanged shape, interactive client). The fetched
// 2000-row set is cached 12s keyed (fills,wallet,venue) + single-flight; FE
// paginates through it. On HL error the last cached set is paged, else empty
// rows (never null).
func (s *Service) Fills(ctx context.Context, venueCode, rawAddr string, limit int, cursor string) (*FillsPage, error) {
	addr, err := NormalizeAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 200 {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..200")
	}
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	if _, err := s.repo.GetRegistry(ctx, venueID, addr); err != nil {
		return nil, err
	}
	key := "fills|" + venue + "|" + addr
	val, _, _, fetchErr := s.cache.GetOrFetch(key, func() (any, error) {
		if s.onDemand == nil {
			return nil, errUpstreamUnavailable
		}
		raw, err := s.onDemand.FetchUserFills(ctx, addr)
		if err != nil {
			return nil, err
		}
		return mapUserFills(raw), nil
	})
	var all []FillDTO
	if fetchErr != nil {
		if stale, _, found := s.cache.get(key); found {
			if v, ok := stale.([]FillDTO); ok {
				all = v
			}
		}
		if all == nil {
			return &FillsPage{Rows: []FillDTO{}}, nil
		}
	} else {
		if v, ok := val.([]FillDTO); ok {
			all = v
		} else {
			all = []FillDTO{}
		}
	}
	fp := fillsFingerprint(venueID, addr)
	var afterTime *time.Time
	var afterTid int64
	hasCursor := false
	if cursor != "" {
		t, tid, err := decodeFillsCursor(s.secret, fp, cursor)
		if err != nil {
			return nil, err
		}
		afterTime, afterTid, hasCursor = &t, tid, true
	}
	paged := make([]FillDTO, 0, len(all))
	for _, r := range all {
		if hasCursor {
			if r.Time.After(*afterTime) {
				continue
			}
			if r.Time.Equal(*afterTime) && r.Tid >= afterTid {
				continue
			}
		}
		paged = append(paged, r)
	}
	hasMore := len(paged) > limit
	if hasMore {
		paged = paged[:limit]
	}
	page := &FillsPage{Rows: paged, HasMore: hasMore}
	if page.Rows == nil {
		page.Rows = []FillDTO{}
	}
	if hasMore {
		last := paged[len(paged)-1]
		cur, err := encodeFillsCursor(s.secret, fp, last.Time, last.Tid)
		if err != nil {
			return nil, err
		}
		page.NextCursor = cur
	}
	return page, nil
}

func mapUserFills(raw []hyperliquid.Fill) []FillDTO {
	out := make([]FillDTO, 0, len(raw))
	for _, f := range raw {
		side := normalizeSideForOrder(f.Side)
		if side != "BUY" && side != "SELL" {
			continue
		}
		sz, ok := parseFloat(f.Sz)
		if !ok || sz <= 0 {
			continue
		}
		px, ok := parseFloat(f.Px)
		if !ok || px < 0 {
			continue
		}
		if f.Time <= 0 {
			continue
		}
		closed, _ := parseFloat(f.ClosedPnl)
		fee, _ := parseFloat(f.Fee)
		out = append(out, FillDTO{
			Coin: strings.ToUpper(strings.TrimSpace(f.Coin)), Side: side, Dir: f.Dir,
			Size: sz, Price: px, ClosedPnl: closed, Fee: fee, FeeToken: f.FeeToken,
			Time: time.UnixMilli(f.Time).UTC(), Tid: f.Tid, Oid: f.Oid,
			Crossed: f.Crossed, StartPosition: f.StartPosition,
		})
	}
	// Newest-first (time DESC, tid DESC).
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j], out[j-1]
			swap := a.Time.After(b.Time) || (a.Time.Equal(b.Time) && a.Tid > b.Tid)
			// out is built oldest-unknown; insertion keeps newest-first:
			// swap when a is newer than b.
			if !swap {
				break
			}
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	// The loop above sorts ascending-newest? Re-verify: we want newest first.
	// Insertion as written bubbles newer toward front — correct.
	return out
}

// Orders returns open or historical orders (LIVE-CONTRACT v1.2 §1.5,
// unchanged shape, interactive client). Cached 12s keyed
// (orders,wallet,venue,status) + single-flight; limit slices the cached set.
// order_status / status_timestamp present only for historical.
func (s *Service) Orders(ctx context.Context, venueCode, rawAddr, status string, limit int) (*OrdersDTO, error) {
	addr, err := NormalizeAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		status = "open"
	}
	if status != "open" && status != "historical" {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid status: want open|historical")
	}
	if limit == 0 {
		limit = 200
	}
	if limit < 1 || limit > 2000 {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..2000")
	}
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	if _, err := s.repo.GetRegistry(ctx, venueID, addr); err != nil {
		return nil, err
	}
	key := "orders|" + venue + "|" + addr + "|" + status
	val, _, _, fetchErr := s.cache.GetOrFetch(key, func() (any, error) {
		if s.onDemand == nil {
			return nil, errUpstreamUnavailable
		}
		if status == "open" {
			var dexes []string
			if s.appSettings != nil {
				if d, err := s.appSettings.GetPerpDexes(ctx); err == nil {
					dexes = d
				}
			} else if s.onDemand != nil {
				if d, err := s.onDemand.FetchPerpDexs(ctx); err == nil {
					dexes = d
				}
			}
			rows, err := fetchOpenOrdersAllDexes(ctx, s.onDemand, addr, dexes)
			if err != nil {
				return nil, err
			}
			return rows, nil
		}
		raw, err := s.onDemand.FetchHistoricalOrders(ctx, addr)
		if err != nil {
			return nil, err
		}
		return mapHistoricalOrders(raw), nil
	})
	var all []OrderDTO
	if fetchErr != nil {
		if stale, _, found := s.cache.get(key); found {
			if v, ok := stale.([]OrderDTO); ok {
				all = v
			}
		}
		if all == nil {
			all = []OrderDTO{}
		}
	} else {
		if v, ok := val.([]OrderDTO); ok {
			all = v
		} else {
			all = []OrderDTO{}
		}
	}
	if len(all) > limit {
		all = all[:limit]
	}
	if all == nil {
		all = []OrderDTO{}
	}
	return &OrdersDTO{Status: status, Rows: all}, nil
}

func mapOpenOrders(raw []hyperliquid.OpenOrder, _ bool) []OrderDTO {
	out := make([]OrderDTO, 0, len(raw))
	for _, o := range raw {
		side := normalizeSideForOrder(o.Side)
		if side != "BUY" && side != "SELL" {
			continue
		}
		coin := strings.ToUpper(strings.TrimSpace(o.Coin))
		if coin == "" {
			continue
		}
		limitPx, ok := parseFloat(o.LimitPx)
		if !ok {
			continue
		}
		sz, ok := parseFloat(o.Sz)
		if !ok || sz <= 0 {
			continue
		}
		origSz, ok := parseFloat(o.OrigSz)
		if !ok || origSz <= 0 {
			origSz = sz
		}
		if o.Timestamp <= 0 {
			continue
		}
		dto := OrderDTO{
			Coin: coin, Side: side, LimitPx: limitPx, Size: sz, OrigSize: origSz,
			Oid: o.Oid, Timestamp: time.UnixMilli(o.Timestamp).UTC(),
			ReduceOnly: o.ReduceOnly, OrderType: o.OrderType,
			TriggerCondition: o.TriggerCondition,
			TriggerPx:        parseFloatPtr(o.TriggerPx),
		}
		if o.IsPositionTpsl != nil {
			dto.IsPositionTpsl = *o.IsPositionTpsl
		}
		out = append(out, dto)
	}
	return out
}

func mapHistoricalOrders(raw []hyperliquid.HistoricalOrder) []OrderDTO {
	out := make([]OrderDTO, 0, len(raw))
	for _, h := range raw {
		o := h.Order
		side := normalizeSideForOrder(o.Side)
		if side != "BUY" && side != "SELL" {
			continue
		}
		coin := strings.ToUpper(strings.TrimSpace(o.Coin))
		if coin == "" {
			continue
		}
		limitPx, ok := parseFloat(o.LimitPx)
		if !ok {
			continue
		}
		sz, ok := parseFloat(o.Sz)
		if !ok || sz <= 0 {
			continue
		}
		origSz, ok := parseFloat(o.OrigSz)
		if !ok || origSz <= 0 {
			origSz = sz
		}
		if o.Timestamp <= 0 {
			continue
		}
		dto := OrderDTO{
			Coin: coin, Side: side, LimitPx: limitPx, Size: sz, OrigSize: origSz,
			Oid: o.Oid, Timestamp: time.UnixMilli(o.Timestamp).UTC(),
			ReduceOnly: o.ReduceOnly, OrderType: o.OrderType,
			TriggerCondition: o.TriggerCondition,
			TriggerPx:        parseFloatPtr(o.TriggerPx),
		}
		if o.IsPositionTpsl != nil {
			dto.IsPositionTpsl = *o.IsPositionTpsl
		}
		st := h.Status
		dto.OrderStatus = &st
		if h.StatusTimestamp > 0 {
			t := time.UnixMilli(h.StatusTimestamp).UTC()
			dto.StatusTimestamp = &t
		}
		out = append(out, dto)
	}
	return out
}

var transferTypeEnum = map[string]bool{
	"deposit": true, "withdraw": true, "internalTransfer": true,
	"subAccountTransfer": true, "accountClassTransfer": true,
	"spotTransfer": true, "send": true, "vaultDeposit": true,
	"vaultWithdraw": true, "vaultCreate": true, "vaultDistribution": true,
	"cStakingTransfer": true, "other": true,
}

// Transfers returns ledger transfers newest-first with time+hash keyset
// pagination (LIVE-CONTRACT v1.2 §1.6, unchanged shape, interactive client).
// Cached 12s keyed (transfers,wallet,venue,days) + single-flight. Unknown
// delta types map to "other"; funding never appears (non-funding source by
// decision).
func (s *Service) Transfers(ctx context.Context, venueCode, rawAddr string, days, limit int, cursor string) (*TransfersPage, error) {
	addr, err := NormalizeAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	if days == 0 {
		days = 30
	}
	if days < 1 || days > 180 {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "days must be 1..180")
	}
	if limit == 0 {
		limit = 200
	}
	if limit < 1 || limit > 500 {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..500")
	}
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	if _, err := s.repo.GetRegistry(ctx, venueID, addr); err != nil {
		return nil, err
	}
	key := "transfers|" + venue + "|" + addr + "|" + strconv.Itoa(days)
	val, freshHit, _, fetchErr := s.cache.GetOrFetch(key, func() (any, error) {
		if s.onDemand == nil {
			return nil, errUpstreamUnavailable
		}
		startMs := time.Now().AddDate(0, 0, -days).UnixMilli()
		raw, err := s.onDemand.FetchLedgerUpdates(ctx, addr, startMs)
		if err != nil {
			return nil, err
		}
		return mapLedgerUpdates(raw), nil
	})
	var all []TransferDTO
	if fetchErr != nil {
		if stale, _, found := s.cache.get(key); found {
			if v, ok := stale.([]TransferDTO); ok {
				all = v
			}
		}
		if all == nil {
			all = []TransferDTO{}
		}
	} else {
		if v, ok := val.([]TransferDTO); ok {
			all = v
		} else {
			all = []TransferDTO{}
		}
		if !freshHit {
			// Newly ingested transfers: emit deposit/withdrawal wallet events
			// for the notify pipeline (dedup handles repeats).
			for _, t := range all {
				if t.IsDeposit == nil || s.eventObserver == nil {
					continue
				}
				s.eventObserver(WalletEvent{
					Type:   EvtTransferCreated,
					Wallet: addr,
					Data:   t,
					At:     time.Now().UTC(),
				})
			}
		}
	}
	fp := transfersFingerprint(venueID, addr, days)
	var afterTime *time.Time
	var afterHash string
	hasCursor := false
	if cursor != "" {
		t, h, err := decodeTransfersCursor(s.secret, fp, cursor)
		if err != nil {
			return nil, err
		}
		afterTime, afterHash, hasCursor = &t, h, true
	}
	paged := make([]TransferDTO, 0, len(all))
	for _, r := range all {
		if hasCursor {
			if r.Time.After(*afterTime) {
				continue
			}
			if r.Time.Equal(*afterTime) && r.Hash <= afterHash {
				continue
			}
		}
		paged = append(paged, r)
	}
	hasMore := len(paged) > limit
	if hasMore {
		paged = paged[:limit]
	}
	page := &TransfersPage{Rows: paged, HasMore: hasMore}
	if page.Rows == nil {
		page.Rows = []TransferDTO{}
	}
	if hasMore {
		last := paged[len(paged)-1]
		cur, err := encodeTransfersCursor(s.secret, fp, last.Time, last.Hash)
		if err != nil {
			return nil, err
		}
		page.NextCursor = cur
	}
	return page, nil
}

func mapLedgerUpdates(raw []hyperliquid.LedgerUpdate) []TransferDTO {
	out := make([]TransferDTO, 0, len(raw))
	for _, u := range raw {
		if u.Time <= 0 || strings.TrimSpace(u.Hash) == "" {
			continue
		}
		var delta map[string]json.RawMessage
		_ = json.Unmarshal(u.Delta, &delta)
		typeStr := ""
		if rawType, ok := delta["type"]; ok {
			_ = json.Unmarshal(rawType, &typeStr)
		}
		if !transferTypeEnum[typeStr] {
			typeStr = "other"
		}
		dto := TransferDTO{
			Time: time.UnixMilli(u.Time).UTC(), Hash: u.Hash, Type: typeStr,
		}
		dto.Token = strField(delta, "token")
		dto.Amount = floatField(delta, "amount", "sz", "size")
		dto.UsdcValue = floatField(delta, "usdcValue", "usdc_value", "value")
		dto.Usdc = floatField(delta, "usdc")
		dto.SourceDex = strField(delta, "sourceDex", "source_dex")
		dto.DestinationDex = strField(delta, "destinationDex", "destination_dex")
		dto.Counterparty = strField(delta, "counterparty", "user", "destination", "to", "from", "address")
		switch typeStr {
		case "deposit":
			t := true
			dto.IsDeposit = &t
		case "withdraw":
			f := false
			dto.IsDeposit = &f
		default:
			if b, ok := boolField(delta, "isDeposit", "is_deposit"); ok {
				dto.IsDeposit = b
			}
		}
		out = append(out, dto)
	}
	// Newest-first (time DESC, hash ASC).
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j], out[j-1]
			swap := a.Time.After(b.Time) || (a.Time.Equal(b.Time) && a.Hash < b.Hash)
			if !swap {
				break
			}
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func strField(delta map[string]json.RawMessage, keys ...string) *string {
	for _, k := range keys {
		raw, ok := delta[k]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
			v := strings.TrimSpace(s)
			return &v
		}
	}
	return nil
}

func floatField(delta map[string]json.RawMessage, keys ...string) *float64 {
	for _, k := range keys {
		raw, ok := delta[k]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if v := parseFloatPtr(s); v != nil {
				return v
			}
			continue
		}
		var f float64
		if json.Unmarshal(raw, &f) == nil {
			v := f
			return &v
		}
	}
	return nil
}

func boolField(delta map[string]json.RawMessage, keys ...string) (*bool, bool) {
	for _, k := range keys {
		raw, ok := delta[k]
		if !ok {
			continue
		}
		var b bool
		if json.Unmarshal(raw, &b) == nil {
			return &b, true
		}
	}
	return nil, false
}

// Performance returns LIVE overview metrics (LIVE-CONTRACT v1.2 §1.7, was DB),
// extended by contract v1.7 with a PNL/VALUE portfolio series. Metrics computed
// live from the same fills universe as §1.2 (1D/7D/30D from fills; ALL from
// portfolio/LB): roi (pnl/volume fallback), pnl (realized sum), win_rate,
// volume, trade_count, profit_factor, long/short wins+counts, max_drawdown
// (from live equity when available else null). Kỳ ALL: portfolio allTime +
// leaderboard refs passthrough (existing resolve semantics, live-read).
// Equity: live portfolio endpoint (reuse FetchPortfolio +
// AggregateEquityDaily). Series: same portfolio result, window mapping by mode
// (perps: perpDay/perpWeek/perpMonth/perpAllTime; combined: day/week/month/
// allTime), four range keys (24H/7D/30D/ALL) always present, never null.
// period ∈ {1D,7D,30D,ALL} default 30D; mode ∈ {perps,combined} default perps.
// No reads of trader_period_metrics / trader_equity_daily (conformance §7); LB
// refs are read live. TTL 12s + single-flight per (wallet,venue,period,mode);
// HL error ⇒ stale with error else metrics stub + equity/series empty.
func (s *Service) Performance(ctx context.Context, venueCode, rawAddr, period,
	mode string, seriesOnly, sync bool) (*PerformanceDTO, error) {
	addr, err := NormalizeAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	period = strings.ToUpper(strings.TrimSpace(period))
	if period == "" {
		period = Period30D
	}
	switch period {
	case Period1D, Period7D, Period30D, PeriodALL:
	default:
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid period")
	}
	mode, ok := normalizePerformanceMode(mode)
	if !ok {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid mode: want perps|combined")
	}
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	if _, err := s.repo.GetRegistry(ctx, venueID, addr); err != nil {
		return nil, err
	}
	if sync {
		return s.performanceSynced(ctx, venueID, addr, venue, period, mode, seriesOnly)
	}
	key := performanceCacheKey(venue, addr, period, mode)
	if seriesOnly {
		key = "performance-live|" + venue + "|" + addr + "|series|" + mode
	}
	now := time.Now().UTC()
	val, _, _, fetchErr := s.cache.GetOrFetchCacheable(key, func() (any, error) {
		return fetchLivePerformance(ctx, s, venueID, addr, venue, period, mode, seriesOnly, now)
	}, liveSnapshotCacheable)
	if fetchErr != nil {
		if stale, _, found := s.cache.get(key); found {
			if snap, ok := stale.(*LivePerformanceSnapshot); ok && snap != nil {
				cpy := *snap
				if seriesOnly {
					return &PerformanceDTO{Period: period, Mode: mode, Metrics: nil, Equity: []EquityPointDTO{}, Series: ensureSeries(cpy.Series)}, nil
				}
				if cpy.Metrics != nil {
					mcpy := *cpy.Metrics
					mcpy.DataStatus = DataError
					cpy.Metrics = &mcpy
				} else {
					cpy.Metrics = &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true}
				}
				if cpy.Equity == nil {
					cpy.Equity = []EquityPointDTO{}
				}
				return &PerformanceDTO{Period: period, Mode: mode, Metrics: cpy.Metrics, Equity: cpy.Equity, Series: ensureSeries(cpy.Series)}, nil
			}
		}
		// W3: no live cache → synced read model within the fallback age.
		if dto := s.dbFallbackPerformance(ctx, venueID, addr, period, mode, seriesOnly); dto != nil {
			slog.Warn("live performance db fallback", "wallet", addr, "venue", venue,
				"period", period, "mode", mode, "series_only", seriesOnly)
			return dto, nil
		}
		if seriesOnly {
			return &PerformanceDTO{
				Period:  period,
				Mode:    mode,
				Metrics: nil,
				Equity:  []EquityPointDTO{},
				Series:  ensureSeries(nil),
			}, nil
		}
		return &PerformanceDTO{
			Period:  period,
			Mode:    mode,
			Metrics: &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true},
			Equity:  []EquityPointDTO{},
			Series:  ensureSeries(nil),
		}, nil
	}
	snap, ok := val.(*LivePerformanceSnapshot)
	if !ok || snap == nil {
		// W3: nothing live is usable -> synced read model.
		if dto := s.dbFallbackPerformance(ctx, venueID, addr, period, mode, seriesOnly); dto != nil {
			slog.Warn("live performance db fallback (empty live snapshot)", "wallet", addr,
				"venue", venue, "period", period, "mode", mode, "series_only", seriesOnly)
			return dto, nil
		}
		if seriesOnly {
			return &PerformanceDTO{
				Period:  period,
				Mode:    mode,
				Metrics: nil,
				Equity:  []EquityPointDTO{},
				Series:  ensureSeries(nil),
			}, nil
		}
		return &PerformanceDTO{
			Period:  period,
			Mode:    mode,
			Metrics: &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true},
			Equity:  []EquityPointDTO{},
			Series:  ensureSeries(nil),
		}, nil
	}
	if seriesOnly {
		if !hasUsableLiveSeries(snap) {
			if dto := s.dbFallbackPerformance(ctx, venueID, addr, period, mode, true); dto != nil {
				slog.Warn("live performance db fallback (no live series)", "wallet", addr,
					"venue", venue, "period", period, "mode", mode, "series_only", true)
				return dto, nil
			}
		}
		return &PerformanceDTO{Period: period, Mode: mode, Metrics: nil, Equity: []EquityPointDTO{}, Series: ensureSeries(snap.Series)}, nil
	}
	usableSeries := hasUsableLiveSeries(snap)
	// Degraded non-nil metrics: prefer fresh DB metrics while keeping any
	// usable live equity/series (M3); without DB fallback mark metrics error
	// (W3). Nil metrics is the ALL equity-only success path and stays ready
	// when the snapshot carries usable series (H1).
	if !liveMetricsUsable(snap) {
		if usableSeries {
			if dbm := s.dbFallbackMetrics(ctx, venueID, addr, period); dbm != nil {
				slog.Warn("live performance metrics fallback (live series kept)", "wallet", addr,
					"venue", venue, "period", period, "mode", mode)
				equity := snap.Equity
				if equity == nil {
					equity = []EquityPointDTO{}
				}
				status := dbm.DataStatus
				if status == "" {
					status = DataReady
				}
				return &PerformanceDTO{
					Period: period, Mode: mode,
					Metrics: performanceMetricsFromPeriod(dbm, status),
					Equity:  equity, Series: ensureSeries(snap.Series),
					MetricsSource: "synced",
				}, nil
			}
		} else if dto := s.dbFallbackPerformance(ctx, venueID, addr, period, mode, false); dto != nil {
			slog.Warn("live performance db fallback (degraded live metrics)", "wallet", addr,
				"venue", venue, "period", period, "mode", mode, "series_only", false)
			return dto, nil
		}
		metrics := snap.Metrics
		if metrics == nil {
			metrics = &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true}
		} else if metrics.DataStatus != DataError {
			cpy := *metrics
			cpy.DataStatus = DataError
			metrics = &cpy
		}
		equity := snap.Equity
		if equity == nil {
			equity = []EquityPointDTO{}
		}
		return &PerformanceDTO{Period: period, Mode: mode, Metrics: metrics, Equity: equity, Series: ensureSeries(snap.Series)}, nil
	}
	equity := snap.Equity
	if equity == nil {
		equity = []EquityPointDTO{}
	}
	return &PerformanceDTO{Period: period, Mode: mode, Metrics: snap.Metrics, Equity: equity, Series: ensureSeries(snap.Series)}, nil
}

// performanceCacheKey isolates modes in the live performance cache.
func performanceCacheKey(venue, addr, period, mode string) string {
	return "performance-live|" + venue + "|" + addr + "|" + period + "|" + mode
}

func periodLookback(period string) time.Duration {
	switch period {
	case Period1D:
		return 24 * time.Hour
	case Period7D:
		return 7 * 24 * time.Hour
	case PeriodALL:
		return 365 * 24 * time.Hour
	default:
		return 30 * 24 * time.Hour
	}
}

// performanceSynced builds the wallet performance read model from synced tables.
func (s *Service) performanceSynced(ctx context.Context, venueID uuid.UUID, addr, venue, period, mode string, seriesOnly bool) (*PerformanceDTO, error) {
	key := "performance-sync|" + venue + "|" + addr + "|" + period + "|" + mode
	if seriesOnly {
		key += "|series"
	}
	now := time.Now().UTC()
	val, _, _, fetchErr := s.syncCache.GetOrFetch(key, func() (any, error) {
		reg, err := s.repo.GetRegistry(ctx, venueID, addr)
		if err != nil {
			return nil, err
		}
		pm, _ := s.repo.GetPeriodMetrics(ctx, venueID, addr, period)

		// Equity rows (all available). Perps mode reads the perp-only series;
		// combined reads the base (spot+perp) series. Missing perp data falls
		// back to combined and marks metrics partial (D7).
		perpMode := mode == PerformanceModePerps
		pickEnd := func(r EquityDailyRow) *float64 {
			if perpMode && r.EndEquityPerp != nil {
				return r.EndEquityPerp
			}
			return r.EndEquity
		}
		pickReturn := func(r EquityDailyRow) *float64 {
			if perpMode && r.DailyReturnPerp != nil {
				return r.DailyReturnPerp
			}
			return r.DailyReturn
		}
		from := now.AddDate(-1, 0, 0)
		eqRows, _ := s.repo.ListEquityDailyRows(ctx, venueID, addr, from, now)
		perpFallback := false
		if perpMode && len(eqRows) > 0 {
			hasPerp := false
			for _, r := range eqRows {
				if r.EndEquityPerp != nil {
					hasPerp = true
					break
				}
			}
			perpFallback = !hasPerp
		}
		equity := make([]EquityPointDTO, 0, len(eqRows))
		for _, r := range eqRows {
			equity = append(equity, EquityPointDTO{
				Date:        r.Date.UTC().Format("2006-01-02"),
				EndEquity:   pickEnd(r),
				DailyReturn: pickReturn(r),
			})
		}
		if equity == nil {
			equity = []EquityPointDTO{}
		}

		// Series per range.
		series := make(map[string]RangeSeriesDTO, len(performanceRangeKeys))
		for _, rng := range performanceRangeKeys {
			dur := 365 * 24 * time.Hour
			switch rng {
			case "24H":
				dur = 24 * time.Hour
			case "7D":
				dur = 7 * 24 * time.Hour
			case "30D":
				dur = 30 * 24 * time.Hour
			}
			cutoff := now.Add(-dur)
			av := make([]SeriesPointDTO, 0)
			if rng == "24H" {
				// 24H uses stored intraday samples (perp/combined).
				if pts, err := s.repo.ListEquityIntraday(ctx, venueID, []string{addr}, cutoff, now); err == nil {
					for _, p := range pts {
						var v *float64
						if perpMode {
							if p.AccountValuePerp != nil {
								v = p.AccountValuePerp
							} else {
								v = p.AccountValue
							}
						} else {
							v = p.AccountValue
						}
						if v != nil {
							av = append(av, SeriesPointDTO{Time: p.SampledAt.UTC(), Value: *v})
						}
					}
				}
			} else {
				for _, r := range eqRows {
					if r.Date.UTC().Before(cutoff) {
						continue
					}
					if v := pickEnd(r); v != nil {
						av = append(av, SeriesPointDTO{Time: r.Date.UTC(), Value: *v})
					}
				}
			}
			// PnL from daily stats realized_pnl.
			pnlPts := make([]SeriesPointDTO, 0)
			statsFrom := cutoff
			if rows, err := s.repo.ListDailyStats(ctx, venueID, addr, statsFrom, now); err == nil {
				for _, st := range rows {
					if st.RealizedPnL != nil {
						pnlPts = append(pnlPts, SeriesPointDTO{Time: st.StatDate.UTC(), Value: *st.RealizedPnL})
					}
				}
			}
			series[rng] = RangeSeriesDTO{AccountValue: av, PnL: pnlPts}
		}
		series = ensureSeries(series)

		if seriesOnly {
			return &PerformanceDTO{
				Period:        period,
				Mode:          mode,
				Metrics:       nil,
				Equity:        []EquityPointDTO{},
				Series:        series,
				MetricsSource: "synced",
			}, nil
		}

		var dataStatus DataStatus = DataReady
		var asOf time.Time = now
		var perfMetrics *PerformanceMetricsDTO
		if pm != nil {
			dataStatus = pm.DataStatus
			if dataStatus == "" {
				dataStatus = DataReady
			}
			asOf = pm.AsOf.UTC()
			perfMetrics = &PerformanceMetricsDTO{
				ROI:            pm.ROI,
				PnL:            pm.PnL,
				WinRate:        pm.WinRate,
				Volume:         pm.Volume,
				TradeCount:     pm.TradeCount,
				ProfitFactor:   pm.ProfitFactor,
				MaxDrawdownPct: pm.MaxDrawdownPct,
				LongWins:       pm.LongWins,
				LongCount:      pm.LongCount,
				ShortWins:      pm.ShortWins,
				ShortCount:     pm.ShortCount,
				DataStatus:     dataStatus,
				IsPartial:      pm.IsPartial,
				MetricsAsOf:    &asOf,
			}
		} else {
			dataStatus = DataError
			perfMetrics = &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true, MetricsAsOf: &asOf}
		}
		if perpFallback && perfMetrics != nil {
			cpy := *perfMetrics
			cpy.IsPartial = true
			perfMetrics = &cpy
		}

		syncedAt := reg.UpdatedAt
		if pm != nil && pm.UpdatedAt.After(syncedAt) {
			syncedAt = pm.UpdatedAt
		}
		_ = syncedAt

		return &PerformanceDTO{
			Period:        period,
			Mode:          mode,
			Metrics:       perfMetrics,
			Equity:        equity,
			Series:        series,
			MetricsSource: "synced",
		}, nil
	})
	if fetchErr != nil {
		if stale, _, found := s.syncCache.get(key); found {
			if dto, ok := stale.(*PerformanceDTO); ok && dto != nil {
				cpy := *dto
				cpy.MetricsSource = "synced"
				return &cpy, nil
			}
		}
		if seriesOnly {
			return &PerformanceDTO{Period: period, Mode: mode, Metrics: nil, Equity: []EquityPointDTO{}, Series: ensureSeries(nil), MetricsSource: "synced"}, nil
		}
		return &PerformanceDTO{Period: period, Mode: mode, Metrics: &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true}, Equity: []EquityPointDTO{}, Series: ensureSeries(nil), MetricsSource: "synced"}, nil
	}
	dto, ok := val.(*PerformanceDTO)
	if !ok || dto == nil {
		if seriesOnly {
			return &PerformanceDTO{Period: period, Mode: mode, Metrics: nil, Equity: []EquityPointDTO{}, Series: ensureSeries(nil), MetricsSource: "synced"}, nil
		}
		return &PerformanceDTO{Period: period, Mode: mode, Metrics: &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true}, Equity: []EquityPointDTO{}, Series: ensureSeries(nil), MetricsSource: "synced"}, nil
	}
	dto.MetricsSource = "synced"
	return dto, nil
}
