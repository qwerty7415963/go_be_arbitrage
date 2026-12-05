package trader

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

var errParseFloat = errors.New("invalid float")

// LiveLBRefFresh bounds leaderboard ROI/PnL passthrough freshness for ALL
// (mirrors sync LBRefFresh 24h; live-read per §1.7).
const LiveLBRefFresh = 24 * time.Hour

// Performance series modes for the PNL/VALUE chart (contract v1.7).
const (
	PerformanceModePerps    = "perps"
	PerformanceModeCombined = "combined"
)

var performanceRangeKeys = []string{"24H", "7D", "30D", "ALL"}

// normalizePerformanceMode maps empty to perps; false means invalid.
func normalizePerformanceMode(mode string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", PerformanceModePerps:
		return PerformanceModePerps, true
	case PerformanceModeCombined:
		return PerformanceModeCombined, true
	}
	return "", false
}

func performanceWindowForRange(mode, rng string) string {
	combined := mode == PerformanceModeCombined
	switch rng {
	case "24H":
		if combined {
			return "day"
		}
		return "perpDay"
	case "7D":
		if combined {
			return "week"
		}
		return "perpWeek"
	case "30D":
		if combined {
			return "month"
		}
		return "perpMonth"
	default:
		if combined {
			return "allTime"
		}
		return "perpAllTime"
	}
}

func mapSeriesPoints(points []hyperliquid.PortfolioPoint) []SeriesPointDTO {
	out := make([]SeriesPointDTO, 0, len(points))
	for _, p := range points {
		if p.Time <= 0 {
			continue
		}
		v, err := parseFloatStrict(p.Value)
		if err != nil {
			continue
		}
		out = append(out, SeriesPointDTO{Time: time.UnixMilli(p.Time).UTC(), Value: v})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out
}

// mapPortfolioSeries selects the mode's four windows and maps both histories
// to ascending, value-validated series with non-nil arrays.
func mapPortfolioSeries(raw map[string]hyperliquid.PortfolioSeries, mode string) map[string]RangeSeriesDTO {
	out := make(map[string]RangeSeriesDTO, len(performanceRangeKeys))
	for _, rng := range performanceRangeKeys {
		s := raw[performanceWindowForRange(mode, rng)]
		out[rng] = RangeSeriesDTO{
			AccountValue: mapSeriesPoints(s.AccountValue),
			PnL:          mapSeriesPoints(s.PnL),
		}
	}
	return out
}

func ensureSeries(series map[string]RangeSeriesDTO) map[string]RangeSeriesDTO {
	out := make(map[string]RangeSeriesDTO, len(performanceRangeKeys))
	for _, rng := range performanceRangeKeys {
		rs := series[rng]
		if rs.AccountValue == nil {
			rs.AccountValue = []SeriesPointDTO{}
		}
		if rs.PnL == nil {
			rs.PnL = []SeriesPointDTO{}
		}
		out[rng] = rs
	}
	return out
}

// LivePerformanceSnapshot is the cached live performance for one
// (wallet,venue,period,mode): metrics + equity + series + fetch metadata.
// Cached 12s + single-flight.
type LivePerformanceSnapshot struct {
	Metrics *PerformanceMetricsDTO
	Equity  []EquityPointDTO
	Series  map[string]RangeSeriesDTO
	AsOf    time.Time
	Partial bool
}

// liveMetricsUsable reports whether a live snapshot's metrics can be served
// as-is: healthy metrics, or nil metrics for the ALL equity-only success path
// when usable equity/series exists (R6 alignment with Detail).
func liveMetricsUsable(snap *LivePerformanceSnapshot) bool {
	if snap == nil {
		return false
	}
	if snap.Metrics == nil {
		return hasUsableLiveSeries(snap)
	}
	return snap.Metrics.DataStatus != DataError
}

// liveSnapshotCacheable keeps degraded snapshots (DataError metrics) out of
// the TTL cache; nil metrics (ALL equity-only success) is cacheable (M4).
func liveSnapshotCacheable(v any) bool {
	snap, ok := v.(*LivePerformanceSnapshot)
	if !ok || snap == nil {
		return false
	}
	return snap.Metrics == nil || snap.Metrics.DataStatus != DataError
}

// hasUsableLiveSeries reports whether a live snapshot carries equity or
// portfolio series that must not be discarded by a DB fallback (W3).
func hasUsableLiveSeries(snap *LivePerformanceSnapshot) bool {
	if snap == nil {
		return false
	}
	if len(snap.Equity) > 0 {
		return true
	}
	for _, rs := range snap.Series {
		if len(rs.AccountValue) > 0 || len(rs.PnL) > 0 {
			return true
		}
	}
	return false
}

// periodFillsLookback maps 1D/7D/30D to fills windows. ALL has no fills window
// (portfolio/LB only).
func periodFillsLookback(period string) (time.Duration, bool) {
	switch period {
	case Period1D:
		return 24 * time.Hour, true
	case Period7D:
		return 7 * 24 * time.Hour, true
	case Period30D:
		return 30 * 24 * time.Hour, true
	}
	return 0, false
}

// computeLiveMetrics folds reconstructed trades into performance metrics.
// pnl = realized net sum (Σ(PnL−Fees)); roi = pnl/volume fallback;
// win_rate excludes breakeven; profit_factor never Infinity/NaN;
// maxDD from live equity when available else nil. asOf = fetch time.
// status is ready on success; callers override to error on degradation.
func computeLiveMetrics(trades []CompletedTrade, equityCurve []float64, asOf time.Time, partial bool, status DataStatus) *PerformanceMetricsDTO {
	var pnl, volume, gp, gl float64
	var wins, losses int64
	var lw, sw, lc, sc int64
	for _, t := range trades {
		net := t.Net()
		pnl += net
		volume += t.Volume
		if net > 0 {
			gp += net
		} else if net < 0 {
			gl += net
		}
		switch {
		case t.Breakeven():
			// excluded from win rate
		case t.Win():
			wins++
		default:
			losses++
		}
		if t.Long {
			lc++
			if t.Win() {
				lw++
			}
		} else {
			sc++
			if t.Win() {
				sw++
			}
		}
	}
	tc := int64(len(trades))
	m := &PerformanceMetricsDTO{
		PnL: &pnl, Volume: &volume, TradeCount: &tc,
		WinRate:      WinRatePct(wins, losses),
		ProfitFactor: ProfitFactor(&gp, &gl, losses, tc),
		LongWins:     &lw, LongCount: &lc, ShortWins: &sw, ShortCount: &sc,
		DataStatus: status, IsPartial: partial,
	}
	m.ROI = FallbackROIPct(&pnl, &volume)
	if len(equityCurve) > 0 {
		m.MaxDrawdownPct = MaxDrawdownPct(equityCurve)
	}
	asOfUTC := asOf.UTC()
	m.MetricsAsOf = &asOfUTC
	return m
}

// aggregateLiveEquity folds portfolio histories into dated daily points for
// [from, now] oldest-first (reuse AggregateEquityDaily). Returns DTOs +
// end-equity curve for drawdown.
func aggregateLiveEquity(raw map[string]hyperliquid.PortfolioSeries, from, now time.Time) ([]EquityPointDTO, []float64) {
	var points []EquityPoint
	for _, w := range []string{"day", "week", "month", "allTime"} {
		for _, p := range raw[w].AccountValue {
			v, err := parsePortfolioValue(p.Value)
			if err != nil || p.Time <= 0 {
				continue
			}
			t := time.UnixMilli(p.Time).UTC()
			if t.Before(from) || t.After(now.Add(time.Second)) {
				continue
			}
			points = append(points, EquityPoint{Time: t, Value: v})
		}
	}
	byDay := AggregateEquityDaily(points)
	keys := make([]string, 0, len(byDay))
	for k := range byDay {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	equity := make([]EquityPointDTO, 0, len(keys))
	curve := make([]float64, 0, len(keys))
	for _, k := range keys {
		d := byDay[k]
		equity = append(equity, EquityPointDTO{
			Date:      d.Date.UTC().Format("2006-01-02"),
			EndEquity: d.EndEquity, DailyReturn: d.DailyReturn,
		})
		if d.EndEquity != nil {
			curve = append(curve, *d.EndEquity)
		}
	}
	if equity == nil {
		equity = []EquityPointDTO{}
	}
	return equity, curve
}

func parsePortfolioValue(s string) (float64, error) {
	return parseFloatStrict(s)
}

func parseFloatStrict(s string) (float64, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, errParseFloat
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return 0, err
	}
	return f, nil
}

// fetchLivePerformance computes one period's live performance:
// 1D/7D/30D from the shared 30d fills universe (slice + reconstruct reuse) +
// live equity; ALL from portfolio allTime + LB refs passthrough (live-read).
// The fills leg never fetches directly: 1D/7D/30D slice the 30d universe
// (getFillsUniverse, single fetch per wallet per TTL); portfolio/LB stay
// separate direct fetches. as_of is the universe fetch time. Truncated
// universes slice + emit partial:true without any refill fetch.
// No reads of trader_period_metrics / trader_equity_daily (conformance §7);
// LB refs are read live (existing resolve semantics).
func fetchLivePerformance(ctx context.Context, s *Service, venueID uuid.UUID, addr, venue, period, mode string, seriesOnly bool, now time.Time) (*LivePerformanceSnapshot, error) {
	if s.onDemand == nil {
		return nil, errUpstreamUnavailable
	}
	if seriesOnly {
		rawPort, portFetchedAt, portErr := s.getPortfolio(ctx, venue, addr, now)
		if portErr != nil && rawPort == nil {
			return nil, portErr
		}
		series := mapPortfolioSeries(rawPort, mode)
		return &LivePerformanceSnapshot{Metrics: nil, Equity: []EquityPointDTO{}, Series: series, AsOf: portFetchedAt.UTC(), Partial: false}, nil
	}
	from := now.Add(-periodLookback(period))
	series := mapPortfolioSeries(nil, mode)

	if period == PeriodALL {
		// ALL: portfolio (equity + series) + LB passthrough. No fills fetch.
		rawPort, portFetchedAt, portErr := s.getPortfolio(ctx, venue, addr, now)
		var equity []EquityPointDTO
		var curve []float64
		if rawPort != nil {
			equity, curve = aggregateLiveEquity(rawPort, from, now)
			series = mapPortfolioSeries(rawPort, mode)
		} else {
			equity = []EquityPointDTO{}
		}
		window := LBWindowForPeriod[PeriodALL]
		var roi, pnl, vol *float64
		if ref, err := s.repo.GetLeaderboardRef(ctx, venueID, addr, window); err == nil && ref != nil &&
			now.Sub(ref.FetchedAt) <= LiveLBRefFresh {
			if ref.ROI != nil {
				v := *ref.ROI * 100
				roi = &v
			}
			pnl = ref.PnL
			vol = ref.Volume
		}
		asOf := now.UTC()
		if !portFetchedAt.IsZero() {
			asOf = portFetchedAt.UTC()
		}
		var m *PerformanceMetricsDTO
		if roi != nil || pnl != nil || vol != nil {
			m = &PerformanceMetricsDTO{
				ROI: roi, PnL: pnl, Volume: vol,
				DataStatus: DataReady, IsPartial: false, MetricsAsOf: &asOf,
			}
			if len(curve) > 0 {
				m.MaxDrawdownPct = MaxDrawdownPct(curve)
			}
		} else if portErr != nil {
			return nil, portErr
		}
		if m == nil {
			return &LivePerformanceSnapshot{Metrics: nil, Equity: equity, Series: series, AsOf: asOf, Partial: false}, nil
		}
		if portErr != nil {
			// Stale portfolio was served (stale-on-error): never report ready
			// even when LB refs supply metrics; as_of stays the portfolio
			// vintage (M2).
			m.DataStatus = DataError
		}
		return &LivePerformanceSnapshot{Metrics: m, Equity: equity, Series: series, AsOf: asOf, Partial: false}, nil
	}

	// 1D/7D/30D: parallelize portfolio fetch and fills-universe fetch.
	var rawPort map[string]hyperliquid.PortfolioSeries
	var portFetchedAt time.Time
	var portErr error
	var universe *FillsUniverse
	var fillsErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		raw, fetchedAt, err := s.getPortfolio(ctx, venue, addr, now)
		rawPort = raw
		portFetchedAt = fetchedAt
		portErr = err
	}()
	go func() {
		defer wg.Done()
		u, err := getFillsUniverse(ctx, s, venue, addr, now)
		universe = u
		fillsErr = err
	}()
	wg.Wait()

	var equity []EquityPointDTO
	var curve []float64
	if rawPort != nil {
		equity, curve = aggregateLiveEquity(rawPort, from, now)
		series = mapPortfolioSeries(rawPort, mode)
	} else {
		equity = []EquityPointDTO{}
	}
	if fillsErr != nil {
		if portErr != nil {
			return nil, portErr
		}
		asOf := now.UTC()
		metrics := &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true}
		return &LivePerformanceSnapshot{Metrics: metrics, Equity: equity, Series: series, AsOf: asOf, Partial: true}, nil
	}
	if portErr != nil {
		asOf := now.UTC()
		if !portFetchedAt.IsZero() {
			asOf = portFetchedAt.UTC()
		}
		metrics := &PerformanceMetricsDTO{DataStatus: DataError, IsPartial: true}
		return &LivePerformanceSnapshot{Metrics: metrics, Equity: equity, Series: series, AsOf: asOf, Partial: true}, nil
	}

	lookback, ok := periodFillsLookback(period)
	if !ok {
		lookback = 30 * 24 * time.Hour
	}
	sliced := sliceUniverse(universe.Fills, universe.FetchedAt, lookback)
	trades := ReconstructTrades(sliced)
	metrics := computeLiveMetrics(trades, curve, universe.FetchedAt, universe.Truncated, DataReady)
	return &LivePerformanceSnapshot{Metrics: metrics, Equity: equity, Series: series, AsOf: universe.FetchedAt.UTC(), Partial: universe.Truncated}, nil
}
