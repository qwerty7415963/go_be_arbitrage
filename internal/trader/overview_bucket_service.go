package trader

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

func (s *Service) BucketDetail(ctx context.Context, venueCode, kind, id, period, rangeCode string) (*BucketDetail, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "pnl" && kind != "account" {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid kind")
	}
	id = strings.TrimSpace(id)
	if !ValidBucketID(kind, id) {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid bucket id")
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
	rangeCode = strings.ToUpper(strings.TrimSpace(rangeCode))
	if rangeCode == "" {
		rangeCode = "30D"
	}
	days, err := rangeDays(rangeCode)
	if err != nil {
		return nil, err
	}
	_ = days

	cacheKey := fmt.Sprintf("detail|%s|%s|%s|%s|%s", venue, kind, id, period, rangeCode)
	s.bucketDetailMu.Lock()
	if c, ok := s.bucketDetailCache[cacheKey]; ok && time.Now().Before(c.exp) {
		v := c.val
		v.Positioning = append([]BucketPositioningPoint(nil), c.val.Positioning...)
		v.MarketsTop = append([]BucketMarketTop(nil), c.val.MarketsTop...)
		s.bucketDetailMu.Unlock()
		return &v, nil
	}
	s.bucketDetailMu.Unlock()

	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}

	// read model
	payload, rerr := s.repo.GetBucketDetailPayload(ctx, venueID, kind, id, period, rangeCode)
	if rerr == nil && payload != nil {
		if !s.isBucketReadModelFresh(payload.RefreshedAt) {
			s.triggerBucketRefresh(ctx, venueID)
		}
		s.bucketDetailMu.Lock()
		cached := *payload
		cached.Positioning = append([]BucketPositioningPoint(nil), payload.Positioning...)
		cached.MarketsTop = append([]BucketMarketTop(nil), payload.MarketsTop...)
		s.bucketDetailCache[cacheKey] = cachedBucketDetail{val: cached, exp: time.Now().Add(5 * time.Minute)}
		s.bucketDetailMu.Unlock()
		return payload, nil
	}

	result, err := s.computeBucketDetail(ctx, venueCode, kind, id, period, rangeCode)
	if err != nil {
		return nil, err
	}
	s.bucketDetailMu.Lock()
	cached := *result
	cached.Positioning = append([]BucketPositioningPoint(nil), result.Positioning...)
	cached.MarketsTop = append([]BucketMarketTop(nil), result.MarketsTop...)
	s.bucketDetailCache[cacheKey] = cachedBucketDetail{val: cached, exp: time.Now().Add(5 * time.Minute)}
	s.bucketDetailMu.Unlock()

	if payload == nil || !s.isBucketReadModelFresh(payload.RefreshedAt) {
		s.triggerBucketRefresh(ctx, venueID)
	}
	return result, nil
}

func (s *Service) computeBucketDetail(ctx context.Context, venueCode, kind, id, period, rangeCode string) (*BucketDetail, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "pnl" && kind != "account" {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid kind")
	}
	id = strings.TrimSpace(id)
	if !ValidBucketID(kind, id) {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid bucket id")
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
	rangeCode = strings.ToUpper(strings.TrimSpace(rangeCode))
	if rangeCode == "" {
		rangeCode = "30D"
	}
	days, err := rangeDays(rangeCode)
	if err != nil {
		return nil, err
	}

	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	wallets, err := s.repo.BucketWalletAddresses(ctx, venueID, kind, id, period)
	if err != nil {
		return nil, err
	}
	if len(wallets) == 0 {
		return nil, domain.NewError(domain.ErrCodeNotFound, "bucket not found")
	}

	lc, sc, usdProfit, usdLoss, volumeTotal, err := s.repo.BucketPeriodAgg(ctx, venueID, period, wallets)
	if err != nil {
		return nil, err
	}
	sentiment := Sentiment(lc, sc)
	longRatio := LongRatio(lc, sc)

	pctDenom := usdProfit + math.Abs(usdLoss)
	pctProfit, pctLoss := 0.0, 0.0
	if pctDenom > 0 {
		pctProfit = usdProfit / pctDenom
		pctLoss = math.Abs(usdLoss) / pctDenom
	}

	posLong, posShort, posWallets, err := s.repo.BucketPositionNotional(ctx, venueID, wallets)
	if err != nil {
		return nil, err
	}
	longUsd, shortUsd := posLong, posShort
	if posWallets == 0 {
		l, sh := ApproxNotional(volumeTotal, lc, sc)
		longUsd, shortUsd = l, sh
	}

	now := time.Now().UTC()
	start := now.AddDate(0, 0, -days+1).Truncate(24 * time.Hour)

	snapDays, err := s.repo.BucketPositioningSnapshots(ctx, venueID, wallets, start)
	if err != nil {
		return nil, err
	}
	useSnap := len(snapDays) > 0

	snapMap := map[time.Time][2]float64{}
	tradeMap := map[time.Time][2]float64{}
	statMap := map[time.Time][2]int64{}
	if useSnap {
		for _, d := range snapDays {
			snapMap[d.Date.UTC().Truncate(24*time.Hour)] = [2]float64{d.TradeLong, d.TradeShort}
		}
	} else {
		positioningDays, err := s.repo.BucketPositioning(ctx, venueID, wallets, start)
		if err != nil {
			return nil, err
		}
		for _, d := range positioningDays {
			tradeMap[d.Date.UTC().Truncate(24*time.Hour)] = [2]float64{d.TradeLong, d.TradeShort}
			statMap[d.Date.UTC().Truncate(24*time.Hour)] = [2]int64{d.StatLong, d.StatShort}
		}
	}

	positioning := make([]BucketPositioningPoint, 0, days)
	lastPct := -1.0
	for d := start; !d.After(now.Truncate(24 * time.Hour)); d = d.AddDate(0, 0, 1) {
		day := d.UTC().Truncate(24 * time.Hour)
		hasReal := false
		var pct float64
		if useSnap {
			if v, ok := snapMap[day]; ok {
				tl, ts := v[0], v[1]
				total := tl + ts
				if total > 0 {
					pct = tl / total
					hasReal = true
				}
			}
		} else {
			tl, ts := tradeMap[day][0], tradeMap[day][1]
			total := tl + ts
			if total > 0 {
				pct = tl / total
				hasReal = true
			} else {
				lc2, sc2 := statMap[day][0], statMap[day][1]
				tot := lc2 + sc2
				if tot > 0 {
					pct = float64(lc2) / float64(tot)
					hasReal = true
				}
			}
		}
		if hasReal {
			lastPct = pct
			positioning = append(positioning, BucketPositioningPoint{T: day.Format("2006-01-02"), LongPct: pct})
		} else if lastPct >= 0 {
			positioning = append(positioning, BucketPositioningPoint{T: day.Format("2006-01-02"), LongPct: lastPct})
		}
	}
	if len(positioning) == 0 {
		positioning = []BucketPositioningPoint{}
	}

	markets, _, marketsSource, err := s.repo.BucketMarkets(ctx, venueID, wallets, start, "", "notional", "desc", 1, 12)
	if err != nil {
		return nil, err
	}
	s.enrichBucketMarkets(ctx, venueID, markets)
	marketsTop := make([]BucketMarketTop, 0, len(markets))
	for _, m := range markets {
		marketsTop = append(marketsTop, BucketMarketTop{
			Market:        m.Market,
			Notional:      m.NotionalLong + m.NotionalShort,
			Upnl:          m.PnlProfit + m.PnlLoss,
			Sentiment:     m.Sentiment,
			Traders:       m.TradersLong + m.TradersShort,
			AssetID:       m.AssetID,
			AssetCategory: m.AssetCategory,
			LogoURL:       m.LogoURL,
		})
	}

	posCount, tradeCount, err := s.repo.BucketCoverage(ctx, venueID, wallets)
	if err != nil {
		return nil, err
	}

	result := BucketDetail{
		AsOf:           now.Format(time.RFC3339),
		Kind:           kind,
		BucketID:       id,
		MarketsSource:  marketsSource,
		NotionalSource: "period_volume",
		WalletCount:    len(wallets),
		Sentiment:      sentiment,
		LongRatio:      longRatio,
		PnlSplit: BucketPnlSplit{
			PctProfit: pctProfit,
			PctLoss:   pctLoss,
			UsdProfit: usdProfit,
			UsdLoss:   usdLoss,
		},
		NotionalSplit: BucketNotionalSplit{
			LongUsd:  longUsd,
			ShortUsd: shortUsd,
		},
		Positioning: positioning,
		MarketsTop:  marketsTop,
		Coverage: BucketDetailCoverage{
			WalletsWithPositions: posCount,
			WalletsWithTrades:    tradeCount,
		},
	}
	return &result, nil
}

func (s *Service) BucketWallets(ctx context.Context, userID uuid.UUID, venueCode, kind, id, period, sort, dir string, page, limit int) ([]BucketWalletRow, int, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "pnl" && kind != "account" {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid kind")
	}
	id = strings.TrimSpace(id)
	if !ValidBucketID(kind, id) {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid bucket id")
	}
	period = strings.ToUpper(strings.TrimSpace(period))
	if period == "" {
		period = Period30D
	}
	switch period {
	case Period1D, Period7D, Period30D, PeriodALL:
	default:
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid period")
	}
	sort = strings.ToLower(strings.TrimSpace(sort))
	if sort == "" {
		sort = "equity"
	}
	switch sort {
	case "equity", "win_rate", "volume", "pnl", "bias":
	default:
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid sort")
	}
	dir = strings.ToLower(strings.TrimSpace(dir))
	if dir == "" {
		dir = "desc"
	}
	if dir != "asc" && dir != "desc" {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid dir")
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..100")
	}

	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}

	cacheKey := fmt.Sprintf("wallets|%s|%s|%s|%s|%s|%s|%d|%d", venue, kind, id, period, sort, dir, page, limit)
	s.bucketWalletsMu.Lock()
	if c, ok := s.bucketWalletsCache[cacheKey]; ok && time.Now().Before(c.exp) {
		out := make([]BucketWalletRow, len(c.val))
		for i := range c.val {
			out[i] = c.val[i]
			out[i].DisplayName = cloneStringPtr(c.val[i].DisplayName)
			out[i].DataStatus = cloneStringPtr(c.val[i].DataStatus)
		}
		s.bucketWalletsMu.Unlock()
		s.enrichWalletAliases(ctx, userID, venueID, out)
		return out, c.total, nil
	}
	s.bucketWalletsMu.Unlock()

	// read model
	rows, rtotal, rerr := s.repo.GetBucketMembers(ctx, venueID, kind, id, period, sort, dir, page, limit)
	if rerr == nil && rtotal > 0 {
		out := make([]BucketWalletRow, 0, len(rows))
		for _, r := range rows {
			bias := Sentiment(r.LongCount, r.ShortCount)
			cohort := AccountBucketFor(r.PerpEquity)
			out = append(out, BucketWalletRow{
				Address:       r.Address,
				DisplayName:   r.DisplayName,
				DataStatus:    r.DataStatus,
				PerpEquity:    r.PerpEquity,
				PositionValue: r.PositionValue,
				SumUpnl:       r.SumUpnl,
				Leverage:      r.Leverage,
				WinRate:       r.WinRate,
				VolumeRange:   r.VolumeRange,
				RealizedPnl:   r.RealizedPnl,
				Bias:          bias,
				Cohort:        cohort,
				LongCount:     r.LongCount,
				ShortCount:    r.ShortCount,
			})
		}
		s.bucketWalletsMu.Lock()
		cached := make([]BucketWalletRow, len(out))
		for i := range out {
			cached[i] = out[i]
			cached[i].DisplayName = cloneStringPtr(out[i].DisplayName)
			cached[i].DataStatus = cloneStringPtr(out[i].DataStatus)
			cached[i].Alias = nil
		}
		s.bucketWalletsCache[cacheKey] = cachedBucketWallets{val: cached, total: rtotal, exp: time.Now().UTC().Add(5 * time.Minute)}
		s.bucketWalletsMu.Unlock()
		s.enrichWalletAliases(ctx, userID, venueID, out)
		return out, rtotal, nil
	}

	// fallback live compute
	out, total, err := s.computeBucketWallets(ctx, venueCode, kind, id, period, sort, dir, page, limit)
	if err != nil {
		return nil, 0, err
	}
	s.bucketWalletsMu.Lock()
	cached := make([]BucketWalletRow, len(out))
	for i := range out {
		cached[i] = out[i]
		cached[i].DisplayName = cloneStringPtr(out[i].DisplayName)
		cached[i].DataStatus = cloneStringPtr(out[i].DataStatus)
		cached[i].Alias = nil
	}
	s.bucketWalletsCache[cacheKey] = cachedBucketWallets{val: cached, total: total, exp: time.Now().UTC().Add(5 * time.Minute)}
	s.bucketWalletsMu.Unlock()

	s.enrichWalletAliases(ctx, userID, venueID, out)
	if rerr != nil || rtotal == 0 {
		s.triggerBucketRefresh(ctx, venueID)
	}
	return out, total, nil
}

// enrichWalletAliases attaches the caller's follow aliases to the page rows.
// The shared wallet cache never stores user-specific aliases.
func (s *Service) enrichWalletAliases(ctx context.Context, userID, venueID uuid.UUID, rows []BucketWalletRow) {
	if userID == uuid.Nil || len(rows) == 0 {
		return
	}
	addrs := make([]string, 0, len(rows))
	for i := range rows {
		addrs = append(addrs, rows[i].Address)
	}
	aliases, err := s.repo.FollowAliases(ctx, userID, venueID, addrs)
	if err != nil {
		return
	}
	for i := range rows {
		if a, ok := aliases[strings.ToLower(strings.TrimSpace(rows[i].Address))]; ok {
			v := a
			rows[i].Alias = &v
		}
	}
}

func (s *Service) computeBucketWallets(ctx context.Context, venueCode, kind, id, period, sort, dir string, page, limit int) ([]BucketWalletRow, int, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "pnl" && kind != "account" {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid kind")
	}
	id = strings.TrimSpace(id)
	if !ValidBucketID(kind, id) {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid bucket id")
	}
	period = strings.ToUpper(strings.TrimSpace(period))
	if period == "" {
		period = Period30D
	}
	switch period {
	case Period1D, Period7D, Period30D, PeriodALL:
	default:
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid period")
	}
	sort = strings.ToLower(strings.TrimSpace(sort))
	if sort == "" {
		sort = "equity"
	}
	switch sort {
	case "equity", "win_rate", "volume", "pnl", "bias":
	default:
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid sort")
	}
	dir = strings.ToLower(strings.TrimSpace(dir))
	if dir == "" {
		dir = "desc"
	}
	if dir != "asc" && dir != "desc" {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid dir")
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..100")
	}

	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, 0, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	wallets, err := s.repo.BucketWalletAddresses(ctx, venueID, kind, id, period)
	if err != nil {
		return nil, 0, err
	}
	if len(wallets) == 0 {
		return nil, 0, domain.NewError(domain.ErrCodeNotFound, "bucket not found")
	}

	rangeStart := periodRangeStart(period, time.Now().UTC())
	rows, total, err := s.repo.BucketWallets(ctx, venueID, kind, id, period, rangeStart, sort, dir, page, limit)
	if err != nil {
		return nil, 0, err
	}
	out := make([]BucketWalletRow, 0, len(rows))
	for _, r := range rows {
		bias := Sentiment(r.LongCount, r.ShortCount)
		cohort := AccountBucketFor(r.PerpEquity)
		out = append(out, BucketWalletRow{
			Address:       r.Address,
			DisplayName:   r.DisplayName,
			DataStatus:    r.DataStatus,
			PerpEquity:    r.PerpEquity,
			PositionValue: nil,
			SumUpnl:       nil,
			Leverage:      r.Leverage,
			WinRate:       r.WinRate,
			VolumeRange:   r.VolumeRange,
			RealizedPnl:   r.RealizedPnl,
			Bias:          bias,
			Cohort:        cohort,
			LongCount:     r.LongCount,
			ShortCount:    r.ShortCount,
		})
	}

	// Enrich with live positions (concurrency 4, 10s total timeout).
	liveCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	type liveRes struct {
		pv   *float64
		upnl *float64
	}
	res := make([]liveRes, len(out))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			snap, err := s.Positions(liveCtx, venue, out[i].Address, "", "")
			if err != nil || snap == nil || snap.DataStatus != DataReady {
				return
			}
			if snap.Summary != nil && snap.Summary.TotalNtlPos != nil {
				v := *snap.Summary.TotalNtlPos
				res[i].pv = &v
			}
			sum := 0.0
			for _, p := range snap.Positions {
				if p.UnrealizedPnl != nil {
					sum += *p.UnrealizedPnl
				}
			}
			v := sum
			res[i].upnl = &v
		}(i)
	}
	wg.Wait()
	for i := range out {
		out[i].PositionValue = res[i].pv
		out[i].SumUpnl = res[i].upnl
	}
	return out, total, nil
}

func (s *Service) BucketMarkets(ctx context.Context, venueCode, kind, id, period, rangeCode, search, sort, dir string, page, limit int) ([]BucketMarketRow, int, string, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "pnl" && kind != "account" {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid kind")
	}
	id = strings.TrimSpace(id)
	if !ValidBucketID(kind, id) {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid bucket id")
	}
	period = strings.ToUpper(strings.TrimSpace(period))
	if period == "" {
		period = Period30D
	}
	switch period {
	case Period1D, Period7D, Period30D, PeriodALL:
	default:
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid period")
	}
	rangeCode = strings.ToUpper(strings.TrimSpace(rangeCode))
	if rangeCode == "" {
		rangeCode = "30D"
	}
	days, err := rangeDays(rangeCode)
	if err != nil {
		return nil, 0, "", err
	}
	_ = days
	sort = strings.ToLower(strings.TrimSpace(sort))
	if sort == "" {
		sort = "notional"
	}
	switch sort {
	case "notional", "upnl", "traders":
	default:
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid sort")
	}
	dir = strings.ToLower(strings.TrimSpace(dir))
	if dir == "" {
		dir = "desc"
	}
	if dir != "asc" && dir != "desc" {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid dir")
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..100")
	}

	cacheKey := fmt.Sprintf("markets|%s|%s|%s|%s|%s|%s|%s|%s|%d|%d", venue, kind, id, period, rangeCode, search, sort, dir, page, limit)
	s.bucketMarketsMu.Lock()
	if c, ok := s.bucketMarketsCache[cacheKey]; ok && time.Now().Before(c.exp) {
		out := make([]BucketMarketRow, len(c.val))
		copy(out, c.val)
		s.bucketMarketsMu.Unlock()
		return out, c.total, c.source, nil
	}
	s.bucketMarketsMu.Unlock()

	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}

	// read model
	rows, rtotal, rerr := s.repo.GetBucketMarkets(ctx, venueID, kind, id, period, rangeCode, search, sort, dir, page, limit)
	if rerr == nil && rtotal > 0 {
		out := make([]BucketMarketRow, len(rows))
		copy(out, rows)
		s.enrichBucketMarkets(ctx, venueID, out)
		// source
		source := "positions"
		wallets, _ := s.repo.GetBucketMembershipWallets(ctx, venueID, kind, id, period)
		_, _, posWallets, _ := s.repo.BucketPositionNotional(ctx, venueID, wallets)
		if posWallets == 0 {
			source = "trades"
		}
		s.bucketMarketsMu.Lock()
		s.bucketMarketsCache[cacheKey] = cachedBucketMarkets{val: out, total: rtotal, source: source, exp: time.Now().UTC().Add(5 * time.Minute)}
		s.bucketMarketsMu.Unlock()
		return out, rtotal, source, nil
	}

	out, total, source, err := s.computeBucketMarkets(ctx, venueCode, kind, id, period, rangeCode, search, sort, dir, page, limit)
	if err != nil {
		return nil, 0, "", err
	}
	s.bucketMarketsMu.Lock()
	cached := make([]BucketMarketRow, len(out))
	copy(cached, out)
	s.bucketMarketsCache[cacheKey] = cachedBucketMarkets{val: cached, total: total, source: source, exp: time.Now().UTC().Add(5 * time.Minute)}
	s.bucketMarketsMu.Unlock()

	if rerr != nil || rtotal == 0 {
		s.triggerBucketRefresh(ctx, venueID)
	}
	return out, total, source, nil
}

func (s *Service) computeBucketMarkets(ctx context.Context, venueCode, kind, id, period, rangeCode, search, sort, dir string, page, limit int) ([]BucketMarketRow, int, string, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "pnl" && kind != "account" {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid kind")
	}
	id = strings.TrimSpace(id)
	if !ValidBucketID(kind, id) {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid bucket id")
	}
	period = strings.ToUpper(strings.TrimSpace(period))
	if period == "" {
		period = Period30D
	}
	switch period {
	case Period1D, Period7D, Period30D, PeriodALL:
	default:
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid period")
	}
	rangeCode = strings.ToUpper(strings.TrimSpace(rangeCode))
	if rangeCode == "" {
		rangeCode = "30D"
	}
	days, err := rangeDays(rangeCode)
	if err != nil {
		return nil, 0, "", err
	}
	sort = strings.ToLower(strings.TrimSpace(sort))
	if sort == "" {
		sort = "notional"
	}
	switch sort {
	case "notional", "upnl", "traders":
	default:
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid sort")
	}
	dir = strings.ToLower(strings.TrimSpace(dir))
	if dir == "" {
		dir = "desc"
	}
	if dir != "asc" && dir != "desc" {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "invalid dir")
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..100")
	}

	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, 0, "", domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	wallets, err := s.repo.BucketWalletAddresses(ctx, venueID, kind, id, period)
	if err != nil {
		return nil, 0, "", err
	}
	if len(wallets) == 0 {
		return nil, 0, "", domain.NewError(domain.ErrCodeNotFound, "bucket not found")
	}
	rangeStart := time.Now().UTC().AddDate(0, 0, -days+1).Truncate(24 * time.Hour)
	rows, total, source, err := s.repo.BucketMarkets(ctx, venueID, wallets, rangeStart, search, sort, dir, page, limit)
	if err != nil {
		return nil, 0, "", err
	}
	out := make([]BucketMarketRow, len(rows))
	copy(out, rows)
	s.enrichBucketMarkets(ctx, venueID, out)
	return out, total, source, nil
}

func (s *Service) triggerBucketRefresh(ctx context.Context, venueID uuid.UUID) {
	if s.bucketProjector == nil {
		return
	}
	go s.bucketProjector.Refresh(context.Background(), venueID)
}

func rangeDays(rangeCode string) (int, error) {
	switch rangeCode {
	case "24H":
		return 1, nil
	case "7D":
		return 7, nil
	case "30D":
		return 30, nil
	}
	return 0, domain.NewError(domain.ErrCodeInvalidFilter, "invalid range")
}

func (s *Service) enrichBucketMarkets(ctx context.Context, venueID uuid.UUID, rows []BucketMarketRow) {
	if len(rows) == 0 {
		return
	}
	symbols := make([]string, 0, len(rows))
	for _, m := range rows {
		symbols = append(symbols, m.Market)
	}
	aliases := map[string]AssetAliasInfo{}
	if s.repo != nil {
		if a, err := s.repo.GetAssetAliasesByVenueSymbols(ctx, venueID, symbols); err == nil && a != nil {
			aliases = a
		}
	}
	missing := make([]uuid.UUID, 0)
	for i := range rows {
		info, ok := aliases[rows[i].Market]
		if !ok {
			rows[i].AssetID = uuid.Nil
			rows[i].AssetCategory = ""
			rows[i].LogoURL = ""
			continue
		}
		rows[i].AssetID = info.AssetID
		rows[i].AssetCategory = info.Category
		logoURL := ""
		if s.assetLogoResolver != nil {
			logoURL = s.assetLogoResolver.LogoURL(ctx, info.AssetID)
		}
		if logoURL == "" {
			logoURL = info.LogoURL
		}
		rows[i].LogoURL = logoURL
		if logoURL == "" {
			missing = append(missing, info.AssetID)
		}
	}
	if s.assetLogoResolver != nil && len(missing) > 0 {
		s.assetLogoResolver.ResolveMany(ctx, missing)
	}
}

func periodRangeStart(period string, now time.Time) time.Time {
	switch period {
	case Period1D:
		return now.Add(-24 * time.Hour)
	case Period7D:
		return now.Add(-7 * 24 * time.Hour)
	case Period30D:
		return now.Add(-30 * 24 * time.Hour)
	case PeriodALL:
		return now.Add(-365 * 24 * time.Hour)
	}
	return now.Add(-30 * 24 * time.Hour)
}

// isBucketReadModelFresh reports whether a read-model row is fresh.
func isBucketReadModelFresh(refreshedAt time.Time) bool {
	return time.Since(refreshedAt) < 240*time.Second
}

// method alias
func (s *Service) isBucketReadModelFresh(refreshedAt time.Time) bool {
	return isBucketReadModelFresh(refreshedAt)
}
