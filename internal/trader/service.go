package trader

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// appSettingsProvider is the seam for admin-configurable perp dex list.
type appSettingsProvider interface {
	GetPerpDexes(ctx context.Context) ([]string, error)
}

// tpslFetcher is the optional seam for frontend-open-orders (contract v2.2).
type tpslFetcher interface {
	FetchFrontendOpenOrders(ctx context.Context, address string, dex ...string) ([]hyperliquid.OpenOrder, error)
}

// errUpstreamUnavailable signals a nil on-demand client (unit contexts
// without a venue client): callers degrade to stale cache or empty payloads
// with data_status=error (never 500).
var errUpstreamUnavailable = errors.New("upstream unavailable")

// GroupOwner resolves a search group_id's owner (*tradergroup.Repository
// implements it; declared here so trader never imports the groups package).
type GroupOwner interface {
	OwnerOf(ctx context.Context, groupID uuid.UUID) (uuid.UUID, error)
}

// Service serves the scanner reads (search/detail, DB) + the LIVE wallet
// detail tabs (positions/activity/balances/fills/orders/transfers/performance,
// LIVE-CONTRACT v1.2 Â§1.1-Â§1.7, no sync dependency). Search/detail are public
// (parity with the legacy scanner); the group filter and trader-groups stay
// auth-gated. WS-E: syncing/stale machinery removed; detail data_status âˆˆ
// {ready,error} ONLY.
// AssetLogoResolver is the seam for resolving asset logo metadata.
type AssetLogoResolver interface {
	ResolveMany(ctx context.Context, assetIDs []uuid.UUID)
	LogoURL(ctx context.Context, assetID uuid.UUID) string
	Enqueue(assetID uuid.UUID) bool
}

type Service struct {
	repo   *Repository
	groups GroupOwner
	secret []byte
	// onDemand serves the LIVE wallet tabs behind the interactive client (own
	// pacer, concurrency gate, ctx timeout) + TTL cache + single-flight. Nil
	// disables HL reads (unit contexts without a venue client); handlers then
	// surface data_status=error via degradation (never 500).
	onDemand          OnDemandClient
	cache             *OnDemandCache
	syncCache         *OnDemandCache
	appSettings       appSettingsProvider
	assetLogoResolver AssetLogoResolver
	eventObserver     func(WalletEvent)

	// HL rate budget / data reuse (contract hl-rate-budget v1.0).
	portfolioCacheTTL   time.Duration
	portfolioMaxStale   time.Duration
	cacheMaxWallets     int
	dbFallbackMaxAge    time.Duration
	portfolioRefreshCh  chan string
	portfolioRefreshMu  sync.Mutex
	portfolioRefreshing map[string]bool
	portfolioWorkerOnce sync.Once

	overviewMu    sync.Mutex
	overviewCache map[string]cachedOverview
	overviewSF    singleflight.Group

	overviewSeriesMu    sync.Mutex
	overviewSeriesCache map[string]cachedOverviewSeries
	overviewSeriesSF    singleflight.Group

	bucketDetailMu     sync.Mutex
	bucketDetailCache  map[string]cachedBucketDetail
	bucketWalletsMu    sync.Mutex
	bucketWalletsCache map[string]cachedBucketWallets
	bucketMarketsMu    sync.Mutex
	bucketMarketsCache map[string]cachedBucketMarkets
	bucketProjector    *BucketProjector

	marketDetailMu     sync.Mutex
	marketDetailCache  map[string]cachedMarketDetail
	marketWalletsMu    sync.Mutex
	marketWalletsCache map[string]cachedMarketWallets
	marketTradesMu     sync.Mutex
	marketTradesCache  map[string]cachedMarketTrades
}

func NewService(repo *Repository, groups GroupOwner, cursorSecret []byte, appSettings ...appSettingsProvider) *Service {
	s := &Service{repo: repo, groups: groups, secret: cursorSecret,
		cache:               NewOnDemandCache(LiveCacheTTL),
		syncCache:           NewOnDemandCache(SyncCacheTTL),
		portfolioCacheTTL:   LiveCacheTTL,
		portfolioMaxStale:   5 * time.Minute,
		cacheMaxWallets:     defaultCacheMaxWallets,
		dbFallbackMaxAge:    defaultDBFallbackMaxAge,
		portfolioRefreshCh:  make(chan string, portfolioRefreshQueueSize),
		portfolioRefreshing: map[string]bool{},
		overviewCache:       map[string]cachedOverview{},
		overviewSeriesCache: map[string]cachedOverviewSeries{},
		bucketDetailCache:   map[string]cachedBucketDetail{},
		bucketWalletsCache:  map[string]cachedBucketWallets{},
		bucketMarketsCache:  map[string]cachedBucketMarkets{},
		marketDetailCache:   map[string]cachedMarketDetail{},
		marketWalletsCache:  map[string]cachedMarketWallets{},
		marketTradesCache:   map[string]cachedMarketTrades{}}
	if len(appSettings) > 0 {
		s.appSettings = appSettings[0]
	}
	return s
}

// WithOnDemand attaches the venue on-demand client + cache (LIVE Â§1.1-Â§1.7).
// Nil client disables HL reads (service returns graceful-degradation payloads).
func (s *Service) WithOnDemand(c OnDemandClient, cache *OnDemandCache) *Service {
	s.onDemand = c
	if cache != nil {
		s.cache = cache
	}
	return s
}

// WithEventObserver registers a callback for wallet events emitted from
// non-watcher ingestion paths (e.g. newly fetched ledger transfers).
func (s *Service) WithEventObserver(fn func(WalletEvent)) *Service {
	s.eventObserver = fn
	return s
}

// WithAppSettings attaches the admin settings service used for the perp dex list.
func (s *Service) WithAppSettings(a appSettingsProvider) *Service {
	s.appSettings = a
	return s
}

// WithAssetLogoResolver attaches the asset logo resolver used to enrich market rows.
func (s *Service) WithAssetLogoResolver(r AssetLogoResolver) *Service {
	s.assetLogoResolver = r
	return s
}

// WithBucketProjector attaches the bucket projector.
func (s *Service) WithBucketProjector(p *BucketProjector) *Service {
	s.bucketProjector = p
	return s
}

// SearchResult is one page: rows + opaque cursor for the next page (keyset
// path) or page/total/totalPages for the numbered path (CONTRACT.md
// 2026-10-06). Both paths always carry Total/TotalPages; the keyset path
// additionally carries NextCursor/HasMore as before, the offset path carries
// Page and derives HasMore from page < totalPages (NextCursor empty:
// the offset path is stateless, no cursor to continue from).
type SearchResult struct {
	Rows       []*PeriodMetrics `json:"rows"`
	NextCursor string           `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more"`
	Page       int              `json:"page,omitempty"`
	Total      int64            `json:"total,omitempty"`
	TotalPages int              `json:"total_pages,omitempty"`
}

// Search validates, resolves venue/group, then serves either the legacy
// keyset path (Page absent, spec Â§14) or the numbered offset path (Page
// present: offset = (page-1)*limit, Cursor ignored). Both read
// period_metrics only (never upstream, spec Â§14).
func (s *Service) Search(ctx context.Context, userID uuid.UUID, req *SearchRequest) (*SearchResult, error) {
	req.Normalize()
	if err := req.Validate(); err != nil {
		return nil, err
	}
	venueID, err := s.repo.VenueIDByCode(ctx, req.Venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue: "+req.Venue)
	}
	var groupID *uuid.UUID
	if req.GroupID != "" {
		gid, _ := uuid.Parse(req.GroupID)
		owner, err := s.groups.OwnerOf(ctx, gid)
		if err != nil {
			return nil, err
		}
		if userID == uuid.Nil {
			return nil, domain.NewError(domain.ErrCodeAuthTokenInvalid,
				"group filter requires authentication")
		}
		if owner != userID {
			return nil, domain.NewError(domain.ErrCodeGroupForbidden, "not your group")
		}
		groupID = &gid
	}
	if req.UseOffset() {
		return s.searchOffset(ctx, req, venueID, groupID)
	}
	return s.searchKeyset(ctx, req, venueID, groupID)
}

// searchOffset serves the numbered-pagination path: COUNT(*) with identical
// filters for the total, then the exact LIMIT/OFFSET window. page >
// totalPages (and total > 0) yields empty data with has_more=false.
func (s *Service) searchOffset(ctx context.Context, req *SearchRequest, venueID uuid.UUID, groupID *uuid.UUID) (*SearchResult, error) {
	total, err := s.countTotal(ctx, req, venueID, groupID)
	if err != nil {
		return nil, err
	}
	page := req.EffectivePage()
	totalPages := TotalPages(total, req.Limit)
	res := &SearchResult{Rows: []*PeriodMetrics{}, Page: page, Total: total, TotalPages: totalPages}
	if total > 0 && page > totalPages {
		return res, nil
	}
	query, args := buildSearchOffsetQuery(req, venueID, groupID, (page-1)*req.Limit)
	rows, err := s.repo.searchRaw(ctx, query, args)
	if err != nil {
		return nil, err
	}
	res.Rows = rows
	res.HasMore = int64((page-1)*req.Limit+len(rows)) < total
	return res, nil
}

// searchKeyset serves the legacy cursor path (spec BE-024/025/026), unchanged
// apart from additionally reporting Total/TotalPages for the shared meta.
func (s *Service) searchKeyset(ctx context.Context, req *SearchRequest, venueID uuid.UUID, groupID *uuid.UUID) (*SearchResult, error) {
	fp := req.Fingerprint()
	var curVal *string
	var curAddr string
	if req.Cursor != "" {
		v, a, err := DecodeCursor(s.secret, fp, req.Cursor)
		if err != nil {
			return nil, err
		}
		curVal, curAddr = v, a
	}
	query, args := buildSearchQuery(req, venueID, groupID, curVal, curAddr)
	rows, err := s.repo.searchRaw(ctx, query, args)
	if err != nil {
		return nil, err
	}
	total, err := s.countTotal(ctx, req, venueID, groupID)
	if err != nil {
		return nil, err
	}
	res := &SearchResult{Rows: []*PeriodMetrics{}, Total: total, TotalPages: TotalPages(total, req.Limit)}
	if len(rows) > req.Limit {
		res.HasMore = true
		rows = rows[:req.Limit]
	}
	res.Rows = rows
	if res.HasMore {
		last := rows[len(rows)-1]
		var val *string
		switch req.SortBy {
		case "last_trade":
			if last.LastTradeAt != nil {
				v := last.LastTradeAt.UTC().Format(time.RFC3339Nano)
				val = &v
			}
		default:
			val = metricString(req.SortBy, last)
		}
		cur, err := EncodeCursor(s.secret, fp, val, last.WalletAddress)
		if err != nil {
			return nil, err
		}
		res.NextCursor = cur
	}
	return res, nil
}

// countTotal runs the COUNT(*) with filters identical to the data query.
func (s *Service) countTotal(ctx context.Context, req *SearchRequest, venueID uuid.UUID, groupID *uuid.UUID) (int64, error) {
	query, args := buildSearchCountQuery(req, venueID, groupID)
	return s.repo.countSearch(ctx, query, args)
}

func metricString(sortBy string, m *PeriodMetrics) *string {
	var f *float64
	var i *int64
	switch sortBy {
	case "pnl":
		f = m.PnL
	case "roi":
		f = m.ROI
	case "win_rate":
		f = m.WinRate
	case "volume":
		f = m.Volume
	case "trade_count":
		if m.TradeCount != nil {
			v := *m.TradeCount
			i = &v
		}
	}
	if f != nil {
		v := fmt.Sprintf("%v", *f)
		return &v
	}
	if i != nil {
		v := fmt.Sprintf("%d", *i)
		return &v
	}
	return nil
}

// Detail returns the LIVE trader overview (LIVE-CONTRACT v1.2 Â§1.7, was DB).
// Registry header is a light DB read (404 unknown wallet/venue). Metrics are
// computed live from the same fills universe as activity/performance
// (1D/7D/30D from fills via ReconstructTrades + computeLiveMetrics; ALL from
// portfolio allTime + leaderboard refs passthrough, live-read â€” same as
// Performance via fetchLivePerformance reuse). No reads of
// trader_period_metrics / trader_positions / trader_trades (conformance Â§7);
// scanner search still reads period_metrics (unchanged). data_status âˆˆ
// {ready,error} ONLY (never syncing/stale); as_of = fetch time (null on
// error without cache). TTL 12s + single-flight per (wallet,venue,period);
// HL error â‡’ stale with error else metrics null (never 500).
func (s *Service) Detail(ctx context.Context, venueCode, rawAddr, period string, sync bool) (*Detail, error) {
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
	venue := strings.ToLower(strings.TrimSpace(venueCode))
	if venue == "" {
		venue = DefaultVenue
	}
	venueID, err := s.repo.VenueIDByCode(ctx, venue)
	if err != nil {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "unknown venue")
	}
	reg, err := s.repo.GetRegistry(ctx, venueID, addr)
	if err != nil {
		return nil, err
	}
	if !sync {
		// LIVE: no EnsureSyncState, no GetPeriodMetrics (WS-E teardown).
		key := "detail-live|" + venue + "|" + addr + "|" + period
		now := time.Now().UTC()
		val, _, _, fetchErr := s.cache.GetOrFetchCacheable(key, func() (any, error) {
			return fetchLivePerformance(ctx, s, venueID, addr, venue, period, PerformanceModePerps, false, now)
		}, liveSnapshotCacheable)
		if fetchErr != nil {
			if stale, _, found := s.cache.get(key); found {
				if snap, ok := stale.(*LivePerformanceSnapshot); ok && snap != nil {
					asOf := snap.AsOf.UTC()
					m := liveSnapshotToPeriodMetrics(snap, venueID, venue, addr, period, reg.DisplayName, DataError)
					return &Detail{Registry: reg, Metrics: m, Period: period, DataStatus: DataError, AsOf: &asOf, MetricsSource: "live"}, nil
				}
			}
			// DB fallback only when upstream configured and fetch failed for a
			// reason other than an unavailable/nil client. Nil client degrades
			// to nil metrics (live), never DB read model.
			if !errors.Is(fetchErr, errUpstreamUnavailable) && s.onDemand != nil {
				if dbm := s.dbFallbackMetrics(ctx, venueID, addr, period); dbm != nil {
					asOf := dbFallbackAsOf(dbm)
					slog.Warn("live detail db fallback", "wallet", addr, "venue", venue,
						"period", period, "as_of", asOf)
					return &Detail{Registry: reg, Metrics: dbm, Period: period, DataStatus: DataError, AsOf: &asOf, MetricsSource: "synced"}, nil
				}
			}
			return &Detail{Registry: reg, Metrics: nil, Period: period, DataStatus: DataError, AsOf: nil, MetricsSource: "live"}, nil
		}
		snap, ok := val.(*LivePerformanceSnapshot)
		if !ok {
			snap = nil
		}
		// DB fallback requires a configured upstream (onDemand != nil).
		var dbFallback func() *PeriodMetrics
		if s.onDemand != nil {
			dbFallback = func() *PeriodMetrics {
				return s.dbFallbackMetrics(ctx, venueID, addr, period)
			}
		}
		return buildLiveDetail(reg, venueID, venue, addr, period, snap, dbFallback), nil
	}
	// SYNCED read model.
	key := "detail-sync|" + venue + "|" + addr + "|" + period
	val, _, _, fetchErr := s.syncCache.GetOrFetch(key, func() (any, error) {
		m, err := s.repo.GetPeriodMetrics(ctx, venueID, addr, period)
		if err != nil {
			return nil, err
		}
		var dataStatus DataStatus = DataReady
		var asOf time.Time = time.Now().UTC()
		if m != nil {
			dataStatus = m.DataStatus
			if dataStatus == "" {
				dataStatus = DataReady
			}
			asOf = m.AsOf.UTC()
		} else {
			dataStatus = DataError
		}
		syncedAt := reg.UpdatedAt
		if m != nil && m.UpdatedAt.After(syncedAt) {
			syncedAt = m.UpdatedAt
		}
		if syncedAt.IsZero() {
			syncedAt = time.Now().UTC()
		}
		sa := syncedAt.UTC()
		aa := asOf.UTC()
		return &Detail{Registry: reg, Metrics: m, Period: period, DataStatus: dataStatus, AsOf: &aa, MetricsSource: "synced", SyncedAt: &sa}, nil
	})
	if fetchErr != nil {
		if stale, _, found := s.syncCache.get(key); found {
			if d, ok := stale.(*Detail); ok && d != nil {
				cpy := *d
				cpy.DataStatus = DataError
				cpy.MetricsSource = "synced"
				return &cpy, nil
			}
		}
		return &Detail{Registry: reg, Metrics: nil, Period: period, DataStatus: DataError, AsOf: nil, MetricsSource: "synced"}, nil
	}
	d, ok := val.(*Detail)
	if !ok || d == nil {
		return &Detail{Registry: reg, Metrics: nil, Period: period, DataStatus: DataError, AsOf: nil, MetricsSource: "synced"}, nil
	}
	d.MetricsSource = "synced"
	return d, nil
}

// dbFallbackMetrics returns the synced period metrics when their vintage is
// within HL_DB_FALLBACK_MAX_AGE (contract hl-rate-budget v1.0 W3). It never
// writes the live cache, so a fresher live value is never overwritten.
func (s *Service) dbFallbackMetrics(ctx context.Context, venueID uuid.UUID, addr, period string) *PeriodMetrics {
	if s == nil || s.repo == nil {
		return nil
	}
	m, err := s.repo.GetPeriodMetrics(ctx, venueID, addr, period)
	if err != nil || m == nil {
		return nil
	}
	vintage := m.UpdatedAt
	if vintage.IsZero() {
		vintage = m.AsOf
	}
	if vintage.IsZero() || time.Since(vintage.UTC()) > s.dbFallbackMaxAge {
		return nil
	}
	return m
}

// buildLiveDetail maps one successful live snapshot into the Detail payload.
// W3 fallback rules (contract hl-rate-budget v1.0): DB fallback is consulted
// only when upstream is configured (dbFallback non-nil):
//   - empty snapshot: DataError (no payload to serve, no DB fallback);
//   - non-nil metrics with DataStatus=DataError: try DB fallback; when absent
//     keep the live payload but report DataStatus=DataError (never ready);
//   - nil metrics (ALL equity-only success): DataReady, no DB fallback.
func buildLiveDetail(reg *RegistryEntry, venueID uuid.UUID, venue, addr, period string,
	snap *LivePerformanceSnapshot, dbFallback func() *PeriodMetrics) *Detail {
	displayName := (*string)(nil)
	if reg != nil {
		displayName = reg.DisplayName
	}
	if snap == nil {
		return &Detail{Registry: reg, Metrics: nil, Period: period,
			DataStatus: DataError, AsOf: nil, MetricsSource: "live"}
	}
	degraded := snap.Metrics != nil && snap.Metrics.DataStatus == DataError
	// R6: nil metrics is only the ALL equity-only success path when usable
	// equity/series exist; otherwise it is degraded like Performance.
	nilUnusable := snap.Metrics == nil && !hasUsableLiveSeries(snap)
	if degraded || nilUnusable {
		if dbFallback != nil {
			if dbm := dbFallback(); dbm != nil {
				asOf := dbFallbackAsOf(dbm)
				slog.Warn("live detail db fallback (degraded live metrics)", "wallet", addr,
					"venue", venue, "period", period, "as_of", asOf)
				return &Detail{Registry: reg, Metrics: dbm, Period: period,
					DataStatus: DataError, AsOf: &asOf, MetricsSource: "synced"}
			}
		}
		asOf := snap.AsOf.UTC()
		m := liveSnapshotToPeriodMetrics(snap, venueID, venue, addr, period, displayName, DataError)
		return &Detail{Registry: reg, Metrics: m, Period: period,
			DataStatus: DataError, AsOf: &asOf, MetricsSource: "live"}
	}
	asOf := snap.AsOf.UTC()
	m := liveSnapshotToPeriodMetrics(snap, venueID, venue, addr, period, displayName, DataReady)
	// ALL equity-only (LB missing, portfolio ok): metrics null, still ready.
	return &Detail{Registry: reg, Metrics: m, Period: period,
		DataStatus: DataReady, AsOf: &asOf, MetricsSource: "live"}
}

// dbFallbackAsOf resolves the DB fallback vintage (as_of, else updated_at).
func dbFallbackAsOf(m *PeriodMetrics) time.Time {
	if m == nil {
		return time.Time{}
	}
	asOf := m.AsOf
	if asOf.IsZero() {
		asOf = m.UpdatedAt
	}
	return asOf.UTC()
}

// dbFallbackPerformance maps the synced fallback into the live performance
// shape with metrics_source=synced and data_status=error (W3). Equity/series
// stay empty because the DB read model is only consulted for degradation.
func (s *Service) dbFallbackPerformance(ctx context.Context, venueID uuid.UUID, addr, period, mode string, seriesOnly bool) *PerformanceDTO {
	m := s.dbFallbackMetrics(ctx, venueID, addr, period)
	if m == nil {
		return nil
	}
	if seriesOnly {
		return &PerformanceDTO{
			Period: period, Mode: mode, Metrics: nil,
			Equity: []EquityPointDTO{}, Series: ensureSeries(nil),
			MetricsSource: "synced",
		}
	}
	return &PerformanceDTO{
		Period: period, Mode: mode,
		Metrics: performanceMetricsFromPeriod(m, DataError),
		Equity:  []EquityPointDTO{}, Series: ensureSeries(nil),
		MetricsSource: "synced",
	}
}

// performanceMetricsFromPeriod maps the DB read model to the live
// performance metrics shape (M3 shared metrics source; status is caller
// controlled).
func performanceMetricsFromPeriod(m *PeriodMetrics, status DataStatus) *PerformanceMetricsDTO {
	if m == nil {
		return nil
	}
	asOf := dbFallbackAsOf(m)
	return &PerformanceMetricsDTO{
		ROI: m.ROI, PnL: m.PnL, WinRate: m.WinRate, Volume: m.Volume,
		TradeCount: m.TradeCount, ProfitFactor: m.ProfitFactor,
		MaxDrawdownPct: m.MaxDrawdownPct,
		LongWins:       m.LongWins, LongCount: m.LongCount,
		ShortWins: m.ShortWins, ShortCount: m.ShortCount,
		DataStatus: status, IsPartial: m.IsPartial, MetricsAsOf: &asOf,
	}
}

// liveSnapshotToPeriodMetrics converts a live performance snapshot into the
// Detail overview metrics shape (PeriodMetrics). Overlapping fields map 1:1
// (pnl/realized_pnl, roi, win_rate, trade_count, volume, profit_factor,
// long/short wins+counts, max_drawdown); non-live columns stay nil. Nil
// snapshot metrics (ALL equity-only) maps to nil metrics (still ready at the
// Detail level). data_status mirrors the caller status (ready/error only);
// as_of = snapshot fetch time; calculation_version stamps the live formula.
func liveSnapshotToPeriodMetrics(snap *LivePerformanceSnapshot, venueID uuid.UUID, venue, addr, period string, displayName *string, status DataStatus) *PeriodMetrics {
	if snap == nil || snap.Metrics == nil {
		return nil
	}
	pm := snap.Metrics
	asOf := snap.AsOf.UTC()
	return &PeriodMetrics{
		VenueID: venueID, Venue: venue, WalletAddress: addr, DisplayName: displayName,
		Period: period, AsOf: asOf,
		PnL: pm.PnL, RealizedPnL: pm.PnL, ROI: pm.ROI, WinRate: pm.WinRate,
		TradeCount: pm.TradeCount, Volume: pm.Volume, ProfitFactor: pm.ProfitFactor,
		LongCount: pm.LongCount, LongWins: pm.LongWins,
		ShortCount: pm.ShortCount, ShortWins: pm.ShortWins,
		MaxDrawdownPct:     pm.MaxDrawdownPct,
		DataStatus:         status,
		IsPartial:          snap.Partial,
		CalculationVersion: CurrentCalculationVersion,
	}
}

// Detail is the GET /v1/traders/{wallet} payload (LIVE-CONTRACT v1.2
// Â§1.7). Registry + Period shape kept; DataStatus âˆˆ {ready,error} ONLY with
// AsOf = live fetch time (null on error without cache). Metrics is the live
// overview (nil only on error without cache or ALL equity-only).
type Detail struct {
	Registry      *RegistryEntry `json:"registry"`
	Metrics       *PeriodMetrics `json:"metrics"`
	Period        string         `json:"period"`
	DataStatus    DataStatus     `json:"data_status"`
	AsOf          *time.Time     `json:"as_of"`
	MetricsSource string         `json:"metrics_source"`
	SyncedAt      *time.Time     `json:"synced_at"`
}

// PositionDTO is one open position row (snake_case per DETAIL-PLAN Â§4.1).
type PositionDTO struct {
	Coin             string     `json:"coin"`
	Side             string     `json:"side"`
	Size             float64    `json:"size"`
	EntryPrice       *float64   `json:"entry_price"`
	MarkPrice        *float64   `json:"mark_price"`
	PositionValue    *float64   `json:"position_value"`
	UnrealizedPnl    *float64   `json:"unrealized_pnl"`
	ReturnOnEquity   *float64   `json:"return_on_equity"`
	LiquidationPrice *float64   `json:"liquidation_price"`
	Leverage         *float64   `json:"leverage"`
	MaxLeverage      *float64   `json:"max_leverage"`
	MarginUsed       *float64   `json:"margin_used"`
	TpPxs            []float64  `json:"tp_pxs"`
	SlPxs            []float64  `json:"sl_pxs"`
	AsOf             *time.Time `json:"as_of"`
}

// PositionSummaryDTO is the account-level margin summary (null when never synced).
type PositionSummaryDTO struct {
	AccountValue    *float64   `json:"account_value"`
	TotalNtlPos     *float64   `json:"total_ntl_pos"`
	TotalMarginUsed *float64   `json:"total_margin_used"`
	AsOf            *time.Time `json:"as_of"`
}

// PositionSnapshotDTO is the GET /traders/{wallet}/positions payload (Â§4.1).
type PositionSnapshotDTO struct {
	Summary    *PositionSummaryDTO `json:"summary"`
	Positions  []PositionDTO       `json:"positions"`
	DataStatus DataStatus          `json:"data_status"`
	AsOf       *time.Time          `json:"as_of"`
}

// ActivityTradeDTO is one live closed trade with server-computed net_pnl
// (LIVE-CONTRACT v1.2 Â§1.2). DurationSec = closed-open seconds;
// entry_price/exit_price are avg open/close legs (never NULL for live rows;
// pre-000030 DB rows kept NULL for backward compat). funding is signed
// (negative = paid), informational only: net_pnl = pnl âˆ’ fees (UNCHANGED),
// win/loss/counts still on net_pnl.
type ActivityTradeDTO struct {
	Market      string    `json:"market"`
	Side        string    `json:"side"`
	OpenedAt    time.Time `json:"opened_at"`
	ClosedAt    time.Time `json:"closed_at"`
	DurationSec float64   `json:"duration_sec"`
	Volume      float64   `json:"volume"`
	EntryPrice  *float64  `json:"entry_price"`
	ExitPrice   *float64  `json:"exit_price"`
	PnL         float64   `json:"pnl"`
	Fees        float64   `json:"fees"`
	Funding     float64   `json:"funding"`
	NetPnl      float64   `json:"net_pnl"`
	Fills       int       `json:"fills"`
}

// ActivityCounts are totals across the whole retained window (independent of
// pagination, result and side filters) so the chips are stable (Â§1.2).
// Win = net>0, loss = net<0 (breakeven in total only); long/short by side.
type ActivityCounts struct {
	Win   int `json:"win"`
	Loss  int `json:"loss"`
	Long  int `json:"long"`
	Short int `json:"short"`
	Total int `json:"total"`
}

// ActivityPage is the GET /traders/{wallet}/activity payload
// (LIVE-CONTRACT v1.2 Â§1.2: LIVE, was DB). Rows from the trailing 30d fills
// window (in-memory ReconstructTrades + funding attribution). counts over the
// fetched 30d universe (stable across pagination/filters). data_status âˆˆ
// {ready,error} ONLY (never syncing/stale); as_of = fetch time; partial=true
// when the venue truncated the window (10k-fill cap, timeouts). Rows never
// null.
type ActivityPage struct {
	Rows       []ActivityTradeDTO `json:"rows"`
	NextCursor string             `json:"next_cursor,omitempty"`
	HasMore    bool               `json:"has_more"`
	Counts     ActivityCounts     `json:"counts"`
	DataStatus DataStatus         `json:"data_status"`
	AsOf       *time.Time         `json:"as_of"`
	Partial    bool               `json:"partial"`
}

// ActivityQuery carries the Â§1.2 query params (defaults applied by the handler
// or Normalize: sort=closed_at, dir=desc, result=all, side=all).
type ActivityQuery struct {
	Limit  int
	Cursor string
	Sort   string
	Dir    string
	Result string
	Side   string
}

// activityCursor is the HMAC-sealed keyset triple
// (closed_at DESC, market ASC, opened_at ASC).
type activityCursor struct {
	FP string `json:"fp"`
	C  string `json:"c"` // closed_at RFC3339Nano
	M  string `json:"m"` // market tiebreak
	O  string `json:"o"` // opened_at RFC3339Nano
}

func activityFingerprint(venueID uuid.UUID, addr string) string {
	sum := sha256.Sum256([]byte(venueID.String() + "|" + addr))
	return fmt.Sprintf("%x", sum[:])
}

// EncodeActivityCursor seals the page triple (closed_at, market, opened_at).
func EncodeActivityCursor(secret []byte, fp string, closedAt time.Time, market string, openedAt time.Time) (string, error) {
	raw, err := json.Marshal(activityCursor{
		FP: fp, C: closedAt.UTC().Format(time.RFC3339Nano),
		M: market, O: openedAt.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	sig := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(raw) + "." +
		base64.RawURLEncoding.EncodeToString(sig), nil
}

// DecodeActivityCursor verifies and opens an activity cursor bound to fp.
func DecodeActivityCursor(secret []byte, fp, raw string) (closedAt time.Time, market string, openedAt time.Time, err error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return time.Time{}, "", time.Time{}, invalidFilter("malformed cursor")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return time.Time{}, "", time.Time{}, invalidFilter("malformed cursor")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, "", time.Time{}, invalidFilter("malformed cursor")
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	if !hmac.Equal(mac.Sum(nil), sig) {
		return time.Time{}, "", time.Time{}, invalidFilter("invalid cursor signature")
	}
	var c activityCursor
	if err := json.Unmarshal(payload, &c); err != nil {
		return time.Time{}, "", time.Time{}, invalidFilter("malformed cursor")
	}
	if c.FP != fp {
		return time.Time{}, "", time.Time{}, invalidFilter("cursor does not match this query")
	}
	if c.M == "" {
		return time.Time{}, "", time.Time{}, invalidFilter("malformed cursor")
	}
	ct, err := time.Parse(time.RFC3339Nano, c.C)
	if err != nil {
		return time.Time{}, "", time.Time{}, invalidFilter("malformed cursor")
	}
	ot, err := time.Parse(time.RFC3339Nano, c.O)
	if err != nil {
		return time.Time{}, "", time.Time{}, invalidFilter("malformed cursor")
	}
	return ct.UTC(), c.M, ot.UTC(), nil
}

// Positions returns the LIVE open-position snapshot (LIVE-CONTRACT v1.2 Â§1.1).
// Source: live clearinghouseState per request behind the interactive client
// (own pacer floor ~200ms, concurrency ~4, ctx timeout) + TTL 12s cache +
// single-flight. No DB reads (zero queries to trader_positions;
// conformance Â§7). Unknown wallet â†’ 404.
// sort âˆˆ {coin,size,entry_price,mark_price,position_value,unrealized_pnl,
// return_on_equity,leverage} default coin; dir âˆˆ {asc,desc} default asc.
// Null numerics sort last regardless of dir; tiebreak coin ASC.
// data_status âˆˆ {ready,error} ONLY (never syncing/stale); as_of = fetch time
// (never null on success). HL error â‡’ last cached with error, else empty
// rows (never null).
func (s *Service) Positions(ctx context.Context, venueCode, rawAddr, sort, dir string) (*PositionSnapshotDTO, error) {
	addr, err := NormalizeAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	sort = strings.ToLower(strings.TrimSpace(sort))
	if sort == "" {
		sort = "coin"
	}
	dir = strings.ToLower(strings.TrimSpace(dir))
	if dir == "" {
		dir = "asc"
	}
	if !validPositionSort(sort) {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid sort")
	}
	if dir != "asc" && dir != "desc" {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid dir: want asc|desc")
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
	key := "positions-live|" + venue + "|" + addr
	cached, freshHit, _, fetchErr := s.cache.GetOrFetch(key, func() (any, error) {
		if s.onDemand == nil {
			return nil, errUpstreamUnavailable
		}
		now := time.Now().UTC()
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
		snap, err := BuildLivePositionsSnapshot(ctx, s.onDemand, addr, dexes)
		if err != nil {
			return nil, err
		}
		if snap.AsOf.IsZero() {
			snap.AsOf = now
		}
		return snap, nil
	})
	_ = freshHit
	if fetchErr != nil {
		if cached != nil {
			if snap, ok := cached.(*PositionSnapshot); ok {
				return snapshotToDTO(snap, sort, dir, DataError), nil
			}
		}
		if stale, _, found := s.cache.get(key); found {
			if snap, ok := stale.(*PositionSnapshot); ok {
				return snapshotToDTO(snap, sort, dir, DataError), nil
			}
		}
		return &PositionSnapshotDTO{
			Summary: nil, Positions: []PositionDTO{}, DataStatus: DataError, AsOf: nil,
		}, nil
	}
	snap, ok := cached.(*PositionSnapshot)
	if !ok || snap == nil {
		return &PositionSnapshotDTO{
			Summary: nil, Positions: []PositionDTO{}, DataStatus: DataError, AsOf: nil,
		}, nil
	}
	return snapshotToDTO(snap, sort, dir, DataReady), nil
}

func snapshotToDTO(snap *PositionSnapshot, sort, dir string, status DataStatus) *PositionSnapshotDTO {
	asOf := snap.AsOf.UTC()
	positions := append([]Position(nil), snap.Positions...)
	sortPositions(positions, sort, dir)
	rows := make([]PositionDTO, 0, len(positions))
	for _, p := range positions {
		tp := p.TpPxs
		if tp == nil {
			tp = []float64{}
		}
		sl := p.SlPxs
		if sl == nil {
			sl = []float64{}
		}
		rows = append(rows, PositionDTO{
			Coin: p.Coin, Side: p.Side, Size: p.Size,
			EntryPrice: p.EntryPrice, MarkPrice: p.MarkPrice,
			PositionValue: p.PositionValue, UnrealizedPnl: p.UnrealizedPnl,
			ReturnOnEquity: p.ReturnOnEquity, LiquidationPrice: p.LiquidationPrice,
			Leverage: p.Leverage, MaxLeverage: p.MaxLeverage,
			MarginUsed: p.MarginUsed, AsOf: &asOf,
			TpPxs: tp, SlPxs: sl,
		})
	}
	summary := &PositionSummaryDTO{
		AccountValue: snap.AccountValue, TotalNtlPos: snap.TotalNtlPos,
		TotalMarginUsed: snap.TotalMarginUsed, AsOf: &asOf,
	}
	return &PositionSnapshotDTO{
		Summary: summary, Positions: rows, DataStatus: status, AsOf: &asOf,
	}
}

func validPositionSort(sort string) bool {
	switch sort {
	case "coin", "size", "entry_price", "mark_price", "position_value",
		"unrealized_pnl", "return_on_equity", "leverage":
		return true
	}
	return false
}

// WS-E: deriveActivityStatus (syncing/stale machinery) removed. Detail
// data_status âˆˆ {ready,error} ONLY (LIVE-CONTRACT v1.2 Â§1.1/Â§1.2/Â§1.7).

// Activity returns LIVE closed trades (LIVE-CONTRACT v1.2 Â§1.2, was DB).
// Source: live userFillsByTime over the trailing 30d â†’ in-memory
// ReconstructTrades (reuse) â†’ rows with entry_price/exit_price (avg),
// duration_sec, volume, pnl, fees, funding (signed, negative = paid),
// net_pnl = pnl âˆ’ fees (UNCHANGED), fills. Funding attribution: sum
// userFunding payments with openTime â‰¤ time â‰¤ closeTime per coin,
// informational only; win/loss/counts still on net_pnl.
// counts over the fetched 30d window (stable across pagination/filters).
// Cursor: same HMAC keyset scheme, computed in-memory (reuse helpers).
// data_status âˆˆ {ready,error} ONLY; plus as_of + partial (true when the venue
// truncated the window, e.g. 10k-fill cap, or on timeout fallback). Rows never
// null. No DB reads (zero queries to trader_trades; conformance Â§7).
// limit 1..100 default 20; sort âˆˆ {closed_at,opened_at,market,volume,pnl,
// net_pnl,duration,entry_price,exit_price} default closed_at; dir âˆˆ {asc,desc}
// default desc; result âˆˆ {all,win,loss} default all; side âˆˆ {all,long,short}
// default all. Unknown wallet â†’ 404.
func (s *Service) Activity(ctx context.Context, venueCode, rawAddr string, q ActivityQuery) (*ActivityPage, error) {
	addr, err := NormalizeAddress(rawAddr)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "limit must be 1..100")
	}
	sort := strings.ToLower(strings.TrimSpace(q.Sort))
	if sort == "" {
		sort = "closed_at"
	}
	dir := strings.ToLower(strings.TrimSpace(q.Dir))
	if dir == "" {
		dir = "desc"
	}
	result := strings.ToLower(strings.TrimSpace(q.Result))
	if result == "" {
		result = "all"
	}
	side := strings.ToLower(strings.TrimSpace(q.Side))
	if side == "" {
		side = "all"
	}
	if !validActivitySort(sort) {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid sort")
	}
	if dir != "asc" && dir != "desc" {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid dir: want asc|desc")
	}
	if result != "all" && result != "win" && result != "loss" {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid result: want all|win|loss")
	}
	if side != "all" && side != "long" && side != "short" {
		return nil, domain.NewError(domain.ErrCodeInvalidFilter, "invalid side: want all|long|short")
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

	fp := activityQueryFingerprint(venueID, addr, sort, dir, result, side)
	var after *activityAfter
	if q.Cursor != "" {
		a, err := decodeActivityCursorV2(s.secret, fp, q.Cursor)
		if err != nil {
			return nil, err
		}
		after = a
	}

	key := "activity-live|" + venue + "|" + addr
	now := time.Now().UTC()
	val, _, _, fetchErr := s.cache.GetOrFetch(key, func() (any, error) {
		return fetchLiveActivity(ctx, s, venue, addr, now)
	})
	var snap *LiveActivitySnapshot
	if fetchErr != nil {
		if stale, _, found := s.cache.get(key); found {
			if st, ok := stale.(*LiveActivitySnapshot); ok {
				snap = st
			}
		}
		if snap == nil {
			// No data: empty universe with error + partial (truncated/timeout
			// fallback), never null rows.
			return &ActivityPage{
				Rows: []ActivityTradeDTO{}, HasMore: false,
				Counts: ActivityCounts{}, DataStatus: DataError,
				AsOf: nil, Partial: true,
			}, nil
		}
		return activityPageFromSnapshot(s, fp, snap, after, sort, dir, result, side, limit, DataError), nil
	}
	st, ok := val.(*LiveActivitySnapshot)
	if !ok || st == nil {
		return &ActivityPage{
			Rows: []ActivityTradeDTO{}, HasMore: false,
			Counts: ActivityCounts{}, DataStatus: DataError,
			AsOf: nil, Partial: true,
		}, nil
	}
	return activityPageFromSnapshot(s, fp, st, after, sort, dir, result, side, limit, DataReady), nil
}

func activityPageFromSnapshot(s *Service, fp string, snap *LiveActivitySnapshot, after *activityAfter, sort, dir, result, side string, limit int, status DataStatus) *ActivityPage {
	counts := activityCounts(snap.Rows)
	filtered := filterActivityRows(snap.Rows, result, side)
	// filterActivityRows returns a fresh slice; sort in place is safe.
	sortActivityRows(filtered, sort, dir)
	paged := applyActivityCursor(filtered, sort, dir, after)
	hasMore := len(paged) > limit
	if hasMore {
		paged = paged[:limit]
	}
	rows := make([]ActivityTradeDTO, 0, len(paged))
	for _, r := range paged {
		rows = append(rows, ActivityTradeDTO{
			Market: r.Market, Side: r.Side,
			OpenedAt: r.OpenedAt.UTC(), ClosedAt: r.ClosedAt.UTC(),
			DurationSec: r.ClosedAt.Sub(r.OpenedAt).Seconds(),
			Volume:      r.Volume, EntryPrice: r.EntryPrice, ExitPrice: r.ExitPrice,
			PnL: r.PnL, Fees: r.Fees, Funding: r.Funding,
			NetPnl: r.PnL - r.Fees, Fills: r.Fills,
		})
	}
	asOf := snap.AsOf.UTC()
	page := &ActivityPage{Rows: rows, HasMore: hasMore, Counts: counts,
		DataStatus: status, AsOf: &asOf, Partial: snap.Partial}
	if hasMore {
		last := paged[len(paged)-1]
		if cur, err := encodeActivityCursorV2(s.secret, fp, sort, last); err == nil {
			page.NextCursor = cur
		}
	}
	return page
}

type cachedOverview struct {
	val        TraderOverview
	exp        time.Time
	refreshing bool
}

type cachedBucketDetail struct {
	val BucketDetail
	exp time.Time
}

type cachedBucketWallets struct {
	val   []BucketWalletRow
	total int
	exp   time.Time
}

type cachedBucketMarkets struct {
	val    []BucketMarketRow
	total  int
	source string
	exp    time.Time
}

type cachedMarketDetail struct {
	val MarketDetailResponse
	exp time.Time
}

type cachedMarketWallets struct {
	val   []MarketWalletRow
	total int
	exp   time.Time
}

type cachedMarketTrades struct {
	val   []MarketTradeRow
	total int
	exp   time.Time
}
