package trader

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// The overview page exposes a single fixed view: last 30 days on realized PnL.
const (
	overviewPeriod     = Period30D
	overviewPnlMetric  = "realized_pnl"
	overviewSeriesDays = 30
)

// Overview returns the Trader Overview aggregate (summary + buckets, no series).
func (s *Service) Overview(ctx context.Context, venueCode string) (*TraderOverview, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	period := overviewPeriod
	pnlMetric := overviewPnlMetric
	seriesDays := overviewSeriesDays
	cacheKey := venue

	s.overviewMu.Lock()
	c, ok := s.overviewCache[cacheKey]
	expired := ok && time.Now().After(c.exp)
	s.overviewMu.Unlock()

	if ok && !expired {
		v := cloneOverview(c.val)
		v.Venue = venue
		v.Period = period
		v.PnlMetric = pnlMetric
		return &v, nil
	}

	if ok && expired {
		s.overviewMu.Lock()
		if !s.overviewCache[cacheKey].refreshing {
			updated := s.overviewCache[cacheKey]
			updated.refreshing = true
			s.overviewCache[cacheKey] = updated
			go func() {
				_, _, _ = s.overviewSF.Do(cacheKey, func() (any, error) {
					res, err := s.computeOverview(context.Background(), venue, period, pnlMetric, seriesDays)
					s.overviewMu.Lock()
					if err == nil && res != nil {
						s.overviewCache[cacheKey] = cachedOverview{val: *res, exp: time.Now().Add(15 * time.Minute), refreshing: false}
						vid, verr := s.repo.VenueIDByCode(context.Background(), venue)
						if verr == nil && vid != uuid.Nil {
							if payload, merr := json.Marshal(res); merr == nil {
								_ = s.repo.UpsertOverviewSnapshot(context.Background(), vid, payload, time.Now().UTC())
							}
						}
					} else {
						cur := s.overviewCache[cacheKey]
						cur.refreshing = false
						s.overviewCache[cacheKey] = cur
					}
					s.overviewMu.Unlock()
					return res, err
				})
			}()
		}
		s.overviewMu.Unlock()

		v := cloneOverview(c.val)
		v.Venue = venue
		v.Period = period
		v.PnlMetric = pnlMetric
		return &v, nil
	}

	// L2 snapshot lookup
	venueID, _ := s.repo.VenueIDByCode(ctx, venue)
	if venueID != uuid.Nil {
		snap, serr := s.repo.GetOverviewSnapshot(ctx, venueID)
		if serr == nil && snap != nil {
			threshold := time.Now().Add(-45 * time.Minute)
			if snap.ComputedAt.After(threshold) {
				var ov TraderOverview
				if uerr := json.Unmarshal(snap.Payload, &ov); uerr == nil {
					s.overviewMu.Lock()
					s.overviewCache[cacheKey] = cachedOverview{val: ov, exp: time.Now().Add(15 * time.Minute), refreshing: false}
					s.overviewMu.Unlock()
					out := cloneOverview(ov)
					out.Venue = venue
					out.Period = period
					out.PnlMetric = pnlMetric
					return &out, nil
				}
			}
		}
	}

	// L3 live compute
	v, err, _ := s.overviewSF.Do(cacheKey, func() (any, error) {
		return s.computeOverview(ctx, venue, period, pnlMetric, seriesDays)
	})
	if err != nil {
		return nil, err
	}
	res := v.(*TraderOverview)
	s.overviewMu.Lock()
	s.overviewCache[cacheKey] = cachedOverview{val: *res, exp: time.Now().Add(15 * time.Minute), refreshing: false}
	s.overviewMu.Unlock()

	if venueID == uuid.Nil {
		venueID, _ = s.repo.VenueIDByCode(ctx, venue)
	}
	if venueID != uuid.Nil {
		if payload, merr := json.Marshal(res); merr == nil {
			_ = s.repo.UpsertOverviewSnapshot(ctx, venueID, payload, time.Now().UTC())
		}
	}

	out := cloneOverview(*res)
	out.Venue = venue
	out.Period = period
	out.PnlMetric = pnlMetric
	return &out, nil
}

// cachedOverviewSeries holds the overview series memory cache entry.
type cachedOverviewSeries struct {
	val        OverviewSeries
	exp        time.Time
	refreshing bool
}

// OverviewSeries returns the daily series for the overview.
func (s *Service) OverviewSeries(ctx context.Context, venueCode string) (*OverviewSeries, error) {
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	cacheKey := venue

	s.overviewSeriesMu.Lock()
	c, ok := s.overviewSeriesCache[cacheKey]
	expired := ok && time.Now().After(c.exp)
	s.overviewSeriesMu.Unlock()

	if ok && !expired {
		out := cloneOverviewSeries(c.val)
		applyOverviewSeriesMeta(&out, venue)
		return &out, nil
	}

	if ok && expired {
		s.overviewSeriesMu.Lock()
		if !s.overviewSeriesCache[cacheKey].refreshing {
			updated := s.overviewSeriesCache[cacheKey]
			updated.refreshing = true
			s.overviewSeriesCache[cacheKey] = updated
			go func() {
				defer func() {
					if rec := recover(); rec != nil {
						s.overviewSeriesMu.Lock()
						if cur, exists := s.overviewSeriesCache[cacheKey]; exists && cur.refreshing {
							cur.refreshing = false
							s.overviewSeriesCache[cacheKey] = cur
						}
						s.overviewSeriesMu.Unlock()
					}
				}()
				rctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_, _, _ = s.overviewSeriesSF.Do(cacheKey, func() (any, error) {
					venueID, verr := s.repo.VenueIDByCode(rctx, venue)
					if verr != nil {
						s.overviewSeriesMu.Lock()
						cur := s.overviewSeriesCache[cacheKey]
						cur.refreshing = false
						s.overviewSeriesCache[cacheKey] = cur
						s.overviewSeriesMu.Unlock()
						return nil, verr
					}
					res, err := s.computeOverviewSeriesForVenue(rctx, venueID, venue)
					s.overviewSeriesMu.Lock()
					if err == nil && res != nil {
						s.overviewSeriesCache[cacheKey] = cachedOverviewSeries{val: *res, exp: time.Now().Add(15 * time.Minute), refreshing: false}
						s.overviewSeriesMu.Unlock()
						if payload, merr := json.Marshal(res); merr == nil {
							_ = s.repo.UpsertOverviewSeriesSnapshot(rctx, venueID, payload, time.Now().UTC())
						}
					} else {
						cur := s.overviewSeriesCache[cacheKey]
						cur.refreshing = false
						s.overviewSeriesCache[cacheKey] = cur
						s.overviewSeriesMu.Unlock()
					}
					return res, err
				})
			}()
		}
		s.overviewSeriesMu.Unlock()

		out := cloneOverviewSeries(c.val)
		applyOverviewSeriesMeta(&out, venue)
		return &out, nil
	}

	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}

	// L2 snapshot lookup (fresh within 45 minutes)
	if venueID != uuid.Nil {
		snap, serr := s.repo.GetOverviewSeriesSnapshot(ctx, venueID)
		if serr == nil && snap != nil {
			threshold := time.Now().Add(-45 * time.Minute)
			if snap.ComputedAt.After(threshold) {
				var series OverviewSeries
				if uerr := json.Unmarshal(snap.Payload, &series); uerr == nil {
					cached := cloneOverviewSeries(series)
					applyOverviewSeriesMeta(&cached, venue)
					s.overviewSeriesMu.Lock()
					s.overviewSeriesCache[cacheKey] = cachedOverviewSeries{val: cached, exp: time.Now().Add(15 * time.Minute), refreshing: false}
					s.overviewSeriesMu.Unlock()
					out := cloneOverviewSeries(cached)
					applyOverviewSeriesMeta(&out, venue)
					return &out, nil
				}
			}
		}
	}

	// L3 live compute
	v, err, _ := s.overviewSeriesSF.Do(cacheKey, func() (any, error) {
		return s.computeOverviewSeriesForVenue(ctx, venueID, venue)
	})
	if err != nil {
		s.overviewSeriesMu.Lock()
		stale, exists := s.overviewSeriesCache[cacheKey]
		s.overviewSeriesMu.Unlock()
		if exists {
			out := cloneOverviewSeries(stale.val)
			applyOverviewSeriesMeta(&out, venue)
			return &out, nil
		}
		return nil, err
	}
	res := v.(*OverviewSeries)
	s.overviewSeriesMu.Lock()
	s.overviewSeriesCache[cacheKey] = cachedOverviewSeries{val: *res, exp: time.Now().Add(15 * time.Minute), refreshing: false}
	s.overviewSeriesMu.Unlock()

	if payload, merr := json.Marshal(res); merr == nil {
		_ = s.repo.UpsertOverviewSeriesSnapshot(ctx, venueID, payload, time.Now().UTC())
	}

	out := cloneOverviewSeries(*res)
	applyOverviewSeriesMeta(&out, venue)
	return &out, nil
}

func (s *Service) computeOverviewSeriesForVenue(ctx context.Context, venueID uuid.UUID, venue string) (*OverviewSeries, error) {
	now := time.Now().UTC()
	since := now.AddDate(0, 0, -overviewSeriesDays+1).Truncate(24 * time.Hour)
	pnlRows, acctRows, seriesWallets, err := s.repo.AggregateOverviewSeries(ctx, venueID, overviewPeriod, overviewPnlMetric, since)
	if err != nil {
		return nil, err
	}

	result := &OverviewSeries{
		Venue:         venue,
		Period:        overviewPeriod,
		PnlMetric:     overviewPnlMetric,
		SeriesDays:    overviewSeriesDays,
		SeriesWallets: seriesWallets,
		PnlSeries:     pnlRows,
		AccountSeries: acctRows,
	}
	if result.PnlSeries == nil {
		result.PnlSeries = []DailyPnLSeriesRow{}
	}
	if result.AccountSeries == nil {
		result.AccountSeries = []DailyPnLSeriesRow{}
	}
	return result, nil
}

func applyOverviewSeriesMeta(in *OverviewSeries, venue string) {
	in.Venue = venue
	in.Period = overviewPeriod
	in.PnlMetric = overviewPnlMetric
	in.SeriesDays = overviewSeriesDays
}

func cloneOverviewSeries(in OverviewSeries) OverviewSeries {
	out := in
	if len(in.PnlSeries) == 0 {
		out.PnlSeries = []DailyPnLSeriesRow{}
	} else {
		out.PnlSeries = append([]DailyPnLSeriesRow(nil), in.PnlSeries...)
	}
	if len(in.AccountSeries) == 0 {
		out.AccountSeries = []DailyPnLSeriesRow{}
	} else {
		out.AccountSeries = append([]DailyPnLSeriesRow(nil), in.AccountSeries...)
	}
	return out
}

func (s *Service) computeOverview(ctx context.Context, venue, period, pnlMetric string, seriesDays int) (*TraderOverview, error) {
	return s.computeOverviewWithAccount(ctx, venue, period, pnlMetric, seriesDays, nil, 0, false)
}

func (s *Service) computeOverviewWithAccount(ctx context.Context, venue, period, pnlMetric string, seriesDays int, accountAggs []AccountBucketAgg, accountWallets int, hasAccount bool) (*TraderOverview, error) {
	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}

	pnlAggs, universeSize, pnlWallets, statusCounts, err := s.repo.AggregateOverviewCore(ctx, venueID, period, pnlMetric)
	if err != nil {
		return nil, err
	}
	if !hasAccount {
		accountAggs, accountWallets, err = s.repo.AggregateAccountBuckets(ctx, venueID, period)
		if err != nil {
			return nil, err
		}
	}

	pnlMap := map[string]PnLBucketAgg{}
	for _, a := range pnlAggs {
		pnlMap[a.Bucket] = a
	}
	pnlBuckets := make([]OverviewBucket, 0, len(PnLBucketOrder))
	for _, id := range PnLBucketOrder {
		agg := pnlMap[id]
		var spec PnLBucketSpec
		for _, sp := range PnLBucketSpecs {
			if sp.ID == id {
				spec = sp
				break
			}
		}
		lr := LongRatio(agg.LongCount, agg.ShortCount)
		ln, sn := ApproxNotional(agg.VolumeSum, agg.LongCount, agg.ShortCount)
		pnlBuckets = append(pnlBuckets, OverviewBucket{
			ID:            id,
			MinPnL:        cloneFloatPtr(spec.Min),
			MaxPnL:        cloneFloatPtr(spec.Max),
			WalletCount:   agg.Count,
			PnlTotal:      agg.PnlSum,
			VolumeTotal:   agg.VolumeSum,
			LongCount:     agg.LongCount,
			ShortCount:    agg.ShortCount,
			LongRatio:     lr,
			LongNotional:  ln,
			ShortNotional: sn,
			Sentiment:     Sentiment(agg.LongCount, agg.ShortCount),
			Series:        []OverviewPoint{},
		})
	}

	accountMap := map[string]AccountBucketAgg{}
	for _, a := range accountAggs {
		accountMap[a.Bucket] = a
	}
	accountBuckets := make([]OverviewAccountBucket, 0, len(AccountBucketOrder))
	for _, id := range AccountBucketOrder {
		agg := accountMap[id]
		var spec AccountBucketSpec
		for _, sp := range AccountBucketSpecs {
			if sp.ID == id {
				spec = sp
				break
			}
		}
		ratio := LongRatio(agg.LongCount, agg.ShortCount)
		longN, shortN := ApproxNotional(agg.VolumeSum, agg.LongCount, agg.ShortCount)
		accountBuckets = append(accountBuckets, OverviewAccountBucket{
			ID:            id,
			MinEquity:     cloneFloatPtr(spec.Min),
			MaxEquity:     cloneFloatPtr(spec.Max),
			WalletCount:   agg.Count,
			EquityTotal:   agg.EquitySum,
			VolumeTotal:   agg.VolumeSum,
			LongCount:     agg.LongCount,
			ShortCount:    agg.ShortCount,
			LongRatio:     ratio,
			LongNotional:  longN,
			ShortNotional: shortN,
			Sentiment:     Sentiment(agg.LongCount, agg.ShortCount),
			Series:        []OverviewPoint{},
		})
	}

	now := time.Now().UTC()
	result := TraderOverview{
		AsOf:           now.Format(time.RFC3339),
		Venue:          venue,
		Period:         period,
		PnlMetric:      pnlMetric,
		UniverseSize:   universeSize,
		PnlBuckets:     pnlBuckets,
		AccountBuckets: accountBuckets,
		Coverage: OverviewCoverage{
			PnlWallets:          pnlWallets,
			AccountValueWallets: accountWallets,
			SeriesWallets:       0,
			DataStatus:          statusCounts,
		},
	}

	return &result, nil
}

// RefreshOverviewSnapshots recomputes and upserts the single overview snapshot for a venue.
func (s *Service) RefreshOverviewSnapshots(ctx context.Context, venueID uuid.UUID) {
	venueCode, err := s.repo.VenueCodeByID(ctx, venueID)
	if err != nil || venueCode == "" {
		venueCode = DefaultVenue
	}
	accountAggs, accountWallets, err := s.repo.AggregateAccountBuckets(ctx, venueID, overviewPeriod)
	if err != nil {
		return
	}
	res, err := s.computeOverviewWithAccount(ctx, venueCode, overviewPeriod, overviewPnlMetric, overviewSeriesDays, accountAggs, accountWallets, true)
	if err != nil || res == nil {
		return
	}
	payload, merr := json.Marshal(res)
	if merr != nil {
		return
	}
	_ = s.repo.UpsertOverviewSnapshot(ctx, venueID, payload, time.Now().UTC())
	s.overviewMu.Lock()
	s.overviewCache[venueCode] = cachedOverview{val: *res, exp: time.Now().Add(15 * time.Minute), refreshing: false}
	s.overviewMu.Unlock()

	// Best-effort series refresh: failures keep the overview result untouched.
	seriesVenue := strings.ToLower(strings.TrimSpace(venueCode))
	if seriesVenue == "" {
		seriesVenue = DefaultVenue
	}
	series, serr := s.computeOverviewSeriesForVenue(ctx, venueID, seriesVenue)
	if serr != nil || series == nil {
		return
	}
	if spayload, merr := json.Marshal(series); merr == nil {
		_ = s.repo.UpsertOverviewSeriesSnapshot(ctx, venueID, spayload, time.Now().UTC())
	}
	s.overviewSeriesMu.Lock()
	s.overviewSeriesCache[seriesVenue] = cachedOverviewSeries{val: *series, exp: time.Now().Add(15 * time.Minute), refreshing: false}
	s.overviewSeriesMu.Unlock()
}

// WarmOverviewCache computes the overview key in the background.
func (s *Service) WarmOverviewCache(ctx context.Context) {
	venueID, err := s.repo.VenueIDByCode(ctx, DefaultVenue)
	if err != nil {
		return
	}
	s.RefreshOverviewSnapshots(ctx, venueID)
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneOverview(o TraderOverview) TraderOverview {
	o.PnlBuckets = clonePnLBuckets(o.PnlBuckets)
	o.AccountBuckets = cloneAccountBuckets(o.AccountBuckets)
	if o.Coverage.DataStatus != nil {
		m := make(map[string]int, len(o.Coverage.DataStatus))
		for k, v := range o.Coverage.DataStatus {
			m[k] = v
		}
		o.Coverage.DataStatus = m
	}
	return o
}

func clonePnLBuckets(in []OverviewBucket) []OverviewBucket {
	out := make([]OverviewBucket, len(in))
	copy(out, in)
	for i := range out {
		out[i].MinPnL = cloneFloatPtr(in[i].MinPnL)
		out[i].MaxPnL = cloneFloatPtr(in[i].MaxPnL)
		out[i].Series = append([]OverviewPoint(nil), in[i].Series...)
	}
	return out
}

func cloneAccountBuckets(in []OverviewAccountBucket) []OverviewAccountBucket {
	out := make([]OverviewAccountBucket, len(in))
	copy(out, in)
	for i := range out {
		out[i].MinEquity = cloneFloatPtr(in[i].MinEquity)
		out[i].MaxEquity = cloneFloatPtr(in[i].MaxEquity)
		out[i].Series = append([]OverviewPoint(nil), in[i].Series...)
	}
	return out
}
