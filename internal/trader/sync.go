package trader

import (
	"context"
	"errors"
	"hash/fnv"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// SyncOptions tunes the sync engine. Zero values are replaced by
// DefaultSyncOptions().
type SyncOptions struct {
	// FullLookback bounds first-time backfills (legacy ALL period = 365d).
	// FullLookbackHot/FullLookbackDefault tier the first pass by registry
	// last_trade_at (contract hl-rate-budget v1.0 W5).
	FullLookback        time.Duration
	FullLookbackHot     time.Duration
	FullLookbackDefault time.Duration
	// PurgeRetention bounds raw fill staging (never retained permanently).
	// 14d covers day-recompute, incremental overlap and crash replay; daily
	// rows are the durable record.
	PurgeRetention time.Duration
	// StaleAfter marks period rows stale past this data age.
	StaleAfter time.Duration
	// LBRefFresh bounds leaderboard ROI passthrough freshness.
	LBRefFresh time.Duration
	// WalletTimeout bounds one wallet pass (fetch + compute).
	WalletTimeout time.Duration
	// Workers sizes the SyncAll pool (1 = sequential).
	Workers int
	// RateLimitAbortAfter stops feeding new wallets into the pool after this
	// many consecutive rate-limit failures (contract sync-batch-priority D6;
	// default 10, <=0 disables the early abort).
	RateLimitAbortAfter int
	// SyncCompleteMinInterval throttles the onSyncComplete hook so a per-minute
	// batch cannot rebuild overview buckets continuously (D7; default 5m).
	SyncCompleteMinInterval time.Duration
	// ColdAfter marks wallets without recent trades cold (slower cycle).
	ColdAfter time.Duration
	// ColdInterval is the minimum gap between cold-wallet passes.
	ColdInterval time.Duration
	// HotInterval is the minimum gap between hot-wallet passes (admin-tunable
	// at runtime via /v1/admin/settings; default 30m).
	HotInterval time.Duration
	// PortfolioInterval is the minimum gap between equity refreshes for hot
	// wallets; PortfolioColdInterval applies to cold wallets (W5).
	PortfolioInterval     time.Duration
	PortfolioColdInterval time.Duration
	// WalletEventsIncremental enables incremental wallet event projection.
	WalletEventsIncremental bool
	// TradeReconstructIncremental enables incremental trade reconstruction.
	TradeReconstructIncremental bool
	// IncrementalCanaryPercent applies incremental path to a deterministic
	// subset of wallets (0-100).
	IncrementalCanaryPercent int
	// IncrementalOverlap is the fetch overlap window for incremental sync.
	IncrementalOverlap time.Duration
	// DrainTimeout bounds how long Start waits for in-flight passes after ctx
	// cancellation before aborting them (DB-005; default 10s).
	DrainTimeout time.Duration
	// LIVE-CONTRACT v1.2 WS-E: positions-30s sync removed. Detail positions
	// are LIVE (Â§1.1 REST, short TTL); the sync engine keeps daily/period for
	// the scanner only. PositionInterval/PositionColdInterval/PositionJitter
	// are retired (zero values ignored).
}

func DefaultSyncOptions() SyncOptions {
	o := SyncOptions{
		FullLookback:             365 * 24 * time.Hour,
		FullLookbackHot:          365 * 24 * time.Hour,
		FullLookbackDefault:      90 * 24 * time.Hour,
		PurgeRetention:           14 * 24 * time.Hour,
		StaleAfter:               24 * time.Hour,
		LBRefFresh:               24 * time.Hour,
		WalletTimeout:            10 * time.Minute,
		Workers:                  1,
		RateLimitAbortAfter:      10,
		SyncCompleteMinInterval:  5 * time.Minute,
		ColdAfter:                7 * 24 * time.Hour,
		ColdInterval:             24 * time.Hour,
		HotInterval:              30 * time.Minute,
		PortfolioInterval:        30 * time.Minute,
		PortfolioColdInterval:    72 * time.Hour,
		IncrementalOverlap:       5 * time.Minute,
		IncrementalCanaryPercent: 100,
		DrainTimeout:             10 * time.Second,
	}
	if v := os.Getenv("ARBITRAGE_SYNC_FULL_LOOKBACK_HOT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			o.FullLookbackHot = d
		}
	}
	if v := os.Getenv("ARBITRAGE_SYNC_FULL_LOOKBACK_DEFAULT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			o.FullLookbackDefault = d
		}
	}
	if v := os.Getenv("ARBITRAGE_SYNC_PORTFOLIO_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			o.PortfolioInterval = d
		}
	}
	if v := os.Getenv("ARBITRAGE_SYNC_PORTFOLIO_COLD_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			o.PortfolioColdInterval = d
		}
	}
	if v := os.Getenv("ARBITRAGE_WALLET_EVENTS_INCREMENTAL"); v != "" {
		o.WalletEventsIncremental = v == "true" || v == "1"
	}
	if v := os.Getenv("ARBITRAGE_TRADE_RECONSTRUCT_INCREMENTAL"); v != "" {
		o.TradeReconstructIncremental = v == "true" || v == "1"
	}
	if v := os.Getenv("ARBITRAGE_INCREMENTAL_CANARY_PERCENT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			o.IncrementalCanaryPercent = n
		}
	}
	if v := os.Getenv("ARBITRAGE_SYNC_OVERLAP"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			o.IncrementalOverlap = d
		}
	}
	return o
}

func (o SyncOptions) withDefaults() SyncOptions {
	d := DefaultSyncOptions()
	if o.FullLookback > 0 {
		d.FullLookback = o.FullLookback
	}
	if o.FullLookbackHot > 0 {
		d.FullLookbackHot = o.FullLookbackHot
	}
	if o.FullLookbackDefault > 0 {
		d.FullLookbackDefault = o.FullLookbackDefault
	}
	if o.PurgeRetention > 0 {
		d.PurgeRetention = o.PurgeRetention
	}
	if o.StaleAfter > 0 {
		d.StaleAfter = o.StaleAfter
	}
	if o.LBRefFresh > 0 {
		d.LBRefFresh = o.LBRefFresh
	}
	if o.WalletTimeout > 0 {
		d.WalletTimeout = o.WalletTimeout
	}
	if o.Workers > 0 {
		d.Workers = o.Workers
	}
	if o.RateLimitAbortAfter > 0 {
		d.RateLimitAbortAfter = o.RateLimitAbortAfter
	}
	if o.SyncCompleteMinInterval > 0 {
		d.SyncCompleteMinInterval = o.SyncCompleteMinInterval
	}
	if o.ColdAfter > 0 {
		d.ColdAfter = o.ColdAfter
	}
	if o.ColdInterval > 0 {
		d.ColdInterval = o.ColdInterval
	}
	if o.HotInterval > 0 {
		d.HotInterval = o.HotInterval
	}
	if o.PortfolioInterval > 0 {
		d.PortfolioInterval = o.PortfolioInterval
	}
	if o.PortfolioColdInterval > 0 {
		d.PortfolioColdInterval = o.PortfolioColdInterval
	}
	if o.IncrementalCanaryPercent > 0 {
		d.IncrementalCanaryPercent = o.IncrementalCanaryPercent
	}
	if d.IncrementalCanaryPercent == 0 {
		d.IncrementalCanaryPercent = 100
	}
	if o.IncrementalOverlap > 0 {
		d.IncrementalOverlap = o.IncrementalOverlap
	}
	if d.IncrementalOverlap == 0 {
		d.IncrementalOverlap = 5 * time.Minute
	}
	if o.DrainTimeout > 0 {
		d.DrainTimeout = o.DrainTimeout
	}
	if d.DrainTimeout <= 0 {
		d.DrainTimeout = 10 * time.Second
	}
	d.WalletEventsIncremental = o.WalletEventsIncremental
	d.TradeReconstructIncremental = o.TradeReconstructIncremental
	return d
}

// periodLookbacks maps search periods to aggregation windows.
var periodLookbacks = map[string]time.Duration{
	Period1D:  24 * time.Hour,
	Period7D:  7 * 24 * time.Hour,
	Period30D: 30 * 24 * time.Hour,
	PeriodALL: 365 * 24 * time.Hour,
}

// isDeadlockError reports whether err is a PostgreSQL deadlock (SQLSTATE
// 40P01). Concurrent sync workers write shared tables/partitions and can hit
// these transiently.
func isDeadlockError(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "40p01") || strings.Contains(s, "deadlock detected")
}

// retryDeadlock runs fn up to attempts times, retrying only deadlock errors
// with exponential backoff (100ms, 200ms, 400ms, ...). Non-deadlock errors
// return immediately; ctx cancellation aborts the backoff. attempts < 1 is
// treated as 1.
func retryDeadlock(ctx context.Context, attempts int, fn func() error) error {
	if attempts < 1 {
		attempts = 1
	}
	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		err = fn()
		if err == nil {
			return nil
		}
		if !isDeadlockError(err) {
			return err
		}
		if attempt == attempts-1 {
			syncWriteRetriesExhausted.Add(1)
			break
		}
		syncWriteRetries.Add(1)
		backoff := time.Duration(100*(1<<uint(attempt))) * time.Millisecond
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

// SyncService ingests venue fills per registry wallet and maintains daily
// aggregates + the period metric cache the scanner reads (LIVE-CONTRACT v1.2
// WS-E: scanner only; detail is LIVE and never reads sync tables). Work is
// recompute-based (never blind increments): reruns are identical (BE-020) and
// crash recovery only replays (BE-033).
type SyncService struct {
	repo              *Repository
	fetch             FillFetcher
	portfolio         PortfolioFetcher // optional; nil skips equity (V1.1 wiring sets it)
	positions         PositionFetcher  // optional; nil skips position persistence
	liveCache         *OnDemandCache   // optional; publishes portfolio for live reuse (W3)
	portfolioCacheTTL time.Duration    // published entry TTL (HL_PORTFOLIO_CACHE_TTL)
	cacheMaxWallets   int              // wallet-key bound (HL_CACHE_MAX_WALLETS)
	venueID           uuid.UUID
	opts              SyncOptions
	onSyncComplete    func(ctx context.Context)
	logf              func(format string, args ...any)
	counters          syncCounters

	intervalMu        sync.RWMutex
	hotGate           time.Duration
	portfolioHotGate  time.Duration
	portfolioColdGate time.Duration

	batchMu sync.RWMutex
	batch   int

	completeMu       sync.Mutex
	lastSyncComplete time.Time

	// done is closed when Start returns (after draining on ctx cancel).
	done chan struct{}
	// syncAllFn overrides SyncAll in unit tests (nil in production).
	syncAllFn func(ctx context.Context, now time.Time) (int, int)
}

const (
	defaultSyncBatchSize = 100
	minSyncBatchSize     = 10
	maxSyncBatchSize     = 500
)

// SetIntervals updates the runtime sync cadence (admin settings); zero values
// keep the current value.
func (s *SyncService) SetIntervals(hot, portfolioHot, portfolioCold time.Duration) {
	s.intervalMu.Lock()
	defer s.intervalMu.Unlock()
	if hot > 0 {
		s.hotGate = hot
	}
	if portfolioHot > 0 {
		s.portfolioHotGate = portfolioHot
	}
	if portfolioCold > 0 {
		s.portfolioColdGate = portfolioCold
	}
}

func (s *SyncService) walletHotInterval() time.Duration {
	s.intervalMu.RLock()
	defer s.intervalMu.RUnlock()
	return s.hotGate
}

func (s *SyncService) portfolioHotInterval() time.Duration {
	s.intervalMu.RLock()
	defer s.intervalMu.RUnlock()
	return s.portfolioHotGate
}

// SetBatchSize updates the per-tick wallet cap (admin settings); values are
// clamped to [10, 500].
func (s *SyncService) SetBatchSize(n int) {
	if n < minSyncBatchSize {
		n = minSyncBatchSize
	}
	if n > maxSyncBatchSize {
		n = maxSyncBatchSize
	}
	s.batchMu.Lock()
	s.batch = n
	s.batchMu.Unlock()
}

func (s *SyncService) batchSize() int {
	s.batchMu.RLock()
	defer s.batchMu.RUnlock()
	if s.batch <= 0 {
		return defaultSyncBatchSize
	}
	return s.batch
}

func (s *SyncService) portfolioColdInterval() time.Duration {
	s.intervalMu.RLock()
	defer s.intervalMu.RUnlock()
	return s.portfolioColdGate
}

// rawPortfolioFetcher is implemented by venue adapters that can expose the
// raw portfolio windows so a sync pass can warm the live portfolio cache
// without a second upstream call (contract hl-rate-budget v1.0 W3).
type rawPortfolioFetcher interface {
	FetchPortfolioSnapshot(ctx context.Context, address string) (map[string]hyperliquid.PortfolioSeries, error)
}

func NewSyncService(repo *Repository, fetch FillFetcher, venueID uuid.UUID, opts SyncOptions) *SyncService {
	resolved := opts.withDefaults()
	return &SyncService{repo: repo, fetch: fetch, venueID: venueID,
		opts: resolved, logf: log.Printf,
		hotGate:           resolved.HotInterval,
		portfolioHotGate:  resolved.PortfolioInterval,
		portfolioColdGate: resolved.PortfolioColdInterval,
		batch:             defaultSyncBatchSize,
		cacheMaxWallets:   defaultCacheMaxWallets,
		done:              make(chan struct{})}
}

// Done is closed when Start returns after draining (DB-005).
func (s *SyncService) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

// WithPortfolio enables the equity-curve job (V1.1); nil disables it.
func (s *SyncService) WithPortfolio(p PortfolioFetcher) *SyncService {
	s.portfolio = p
	return s
}

// WithPositions enables durable position persistence for hot wallets.
func (s *SyncService) WithPositions(p PositionFetcher) *SyncService {
	s.positions = p
	return s
}

// WithLiveCache attaches the shared on-demand cache; a successful syncEquity
// publishes "portfolio|venue|wallet" best-effort so live detail/performance
// reuse the sync fetch (contract hl-rate-budget v1.0 W3).
func (s *SyncService) WithLiveCache(c *OnDemandCache) *SyncService {
	s.liveCache = c
	return s
}

// WithPortfolioCacheTTL sets the TTL used when a sync pass warms the live
// portfolio cache (M6; defaults to the cache TTL when unset).
func (s *SyncService) WithPortfolioCacheTTL(d time.Duration) *SyncService {
	if d > 0 {
		s.portfolioCacheTTL = d
	}
	return s
}

// WithCacheMaxWallets bounds wallet-key eviction after a sync publish using
// the configured HL_CACHE_MAX_WALLETS (R4).
func (s *SyncService) WithCacheMaxWallets(n int) *SyncService {
	if n > 0 {
		s.cacheMaxWallets = n
	}
	return s
}

// WithOnSyncComplete registers a hook called after SyncAll when done > 0.
func (s *SyncService) WithOnSyncComplete(f func(ctx context.Context)) *SyncService {
	s.onSyncComplete = f
	return s
}

// SyncPositions fetches and persists positions for a single wallet without
// any hot-tier gating. Used by the manual admin trigger.
func (s *SyncService) SyncPositions(ctx context.Context, addr string) error {
	if s.positions == nil {
		return errors.New("positions not configured")
	}
	snap, err := s.positions.FetchPositions(ctx, addr)
	if err != nil {
		return err
	}
	if snap != nil {
		if err := retryDeadlock(ctx, 3, func() error {
			return s.repo.ReplacePositions(ctx, s.venueID, addr, snap)
		}); err != nil {
			return err
		}
	}
	s.dailyPositionSnapshot(ctx, addr, time.Now().UTC())
	return nil
}

// SyncWallet runs one full pass for an address: fetch â†’ stage â†’ recompute
// affected days â†’ recalc periods â†’ advance cursor â†’ purge. Fetch failures
// record error state (BE-010/BE-032) without touching last-good metrics
// beyond a status flip.
func (s *SyncService) SyncWallet(ctx context.Context, addr string, now time.Time) (err error) {
	ctx, cancel := context.WithTimeout(ctx, s.opts.WalletTimeout)
	defer cancel()

	// Every pass (success or failure) feeds the health counters.
	var fetchLatency time.Duration
	defer func() { s.recordWallet(fetchLatency, err) }()

	var state *SyncState
	if err := retryDeadlock(ctx, 3, func() error {
		var e error
		state, e = s.repo.EnsureSyncState(ctx, s.venueID, addr)
		return e
	}); err != nil {
		return err
	}

	lastTrade := s.registryLastTrade(ctx, addr)
	full := state.BackfillCompletedAt == nil
	start := now.Add(-s.opts.FullLookback)
	if full {
		// W5: tier the first pass by recent activity; missing last_trade_at
		// falls back to the default (non-hot) lookback.
		start = now.Add(-lookbackForTier(lastTrade, now, s.opts))
	}
	if !full && state.FillsLastTime != nil {
		overlap := s.opts.IncrementalOverlap
		if overlap <= 0 {
			overlap = 5 * time.Minute
		}
		st := state.FillsLastTime.Add(-overlap)
		if st.After(start) {
			start = st
		}
	}
	if full {
		if err := retryDeadlock(ctx, 3, func() error {
			return s.repo.UpdateSyncProgress(ctx, s.venueID, addr,
				nil, nil, "syncing", nil, 0)
		}); err != nil {
			return err
		}
	}

	fetchStart := time.Now()
	fills, truncated, fetchErr := s.fetch.FetchTraderFills(ctx, addr,
		start.UnixMilli(), now.UnixMilli())
	fetchLatency = time.Since(fetchStart)
	if fetchErr != nil {
		// ctx may be expired (timeout): use a fresh one for state writes.
		bg, cancelBg := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancelBg()
		msg := fetchErr.Error()
		_ = retryDeadlock(bg, 3, func() error {
			return s.repo.UpdateSyncProgress(bg, s.venueID, addr,
				nil, nil, "error", &msg, 1)
		})
		s.logf("sync %s: fetch failed: %v", addr, fetchErr)
		// Flip period rows to error status, metrics vintage untouched.
		_ = s.recalcAll(bg, addr, now, truncated, state.LastFillsSyncAt, true)
		return fetchErr
	}

	inserted, err := s.repo.UpsertBufferFills(ctx, s.venueID, addr, fills)
	if err != nil {
		return err
	}

	if len(inserted) > 0 {
		_ = state.NeedsReprocess
	}

	canary := inCanaryPercent(addr, s.opts.IncrementalCanaryPercent)

	// If no new fills and no pending reprocess, skip recompute/projection.
	if !(len(inserted) == 0 && !state.NeedsReprocess) {
		// needs reprocess path
		_ = retryDeadlock(ctx, 3, func() error {
			return s.repo.SetNeedsReprocess(ctx, s.venueID, addr, true)
		})

		late := hasLateOrOutOfOrder(state, fills)
		incrementalEvents := s.opts.WalletEventsIncremental && canary && !late
		incrementalTrades := s.opts.TradeReconstructIncremental && canary && !late

		if incrementalEvents {
			if err := retryDeadlock(ctx, 3, func() error {
				return ProjectWalletEventsIncremental(ctx, s.repo, s.venueID, addr, inserted)
			}); err != nil {
				s.logf("sync %s: incremental wallet events failed: %v", addr, err)
				// fallback
				if err2 := retryDeadlock(ctx, 3, func() error {
					return ProjectWalletEvents(ctx, s.repo, s.venueID, addr)
				}); err2 != nil {
					s.logf("sync %s: wallet events projection failed: %v", addr, err2)
				}
			}
		} else {
			if err := retryDeadlock(ctx, 3, func() error {
				return ProjectWalletEvents(ctx, s.repo, s.venueID, addr)
			}); err != nil {
				s.logf("sync %s: wallet events projection failed: %v", addr, err)
			}
		}

		if incrementalTrades {
			if err := retryDeadlock(ctx, 3, func() error {
				return s.recomputeAffectedIncremental(ctx, addr, inserted, fills, now)
			}); err != nil {
				s.logf("sync %s: incremental recompute failed: %v", addr, err)
				if err2 := retryDeadlock(ctx, 3, func() error {
					return s.recomputeAffected(ctx, addr, fills, start, now)
				}); err2 != nil {
					return err2
				}
			}
		} else {
			if err := retryDeadlock(ctx, 3, func() error {
				return s.recomputeAffected(ctx, addr, fills, start, now)
			}); err != nil {
				return err
			}
		}
		// needs_reprocess is cleared by the final state write below; a recalc
		// failure therefore leaves the wallet pending reprocess.
	}

	hot := tierFor(lastTrade, true, now, s.opts.ColdAfter) == tierHot
	portfolioInterval := s.portfolioHotInterval()
	if !hot {
		portfolioInterval = s.portfolioColdInterval()
	}
	if s.portfolio != nil && (state.LastPortfolioSyncAt == nil ||
		now.Sub(*state.LastPortfolioSyncAt) >= portfolioInterval) {
		s.syncEquity(ctx, addr, now)
	}

	if positionsSyncEligible(state, hot) && s.positions != nil {
		snap, err := s.positions.FetchPositions(ctx, addr)
		if err != nil {
			s.logf("sync %s: positions fetch failed: %v", addr, err)
		} else if snap != nil {
			if rerr := retryDeadlock(ctx, 3, func() error {
				return s.repo.ReplacePositions(ctx, s.venueID, addr, snap)
			}); rerr != nil {
				s.logf("sync %s: positions replace failed: %v", addr, rerr)
			} else {
				if _, err := s.repo.pool.Exec(ctx, `
					UPDATE trader_sync_state
					SET last_positions_sync_at = $3
					WHERE venue_id = $1 AND wallet_address = $2`,
					s.venueID, addr, now.UTC()); err != nil {
					s.logf("sync %s: last_positions_sync_at update failed: %v", addr, err)
				}
			}
		}
	}

	s.dailyPositionSnapshot(ctx, addr, now)

	// Recalc before the final state write: a recalc error fails the pass
	// without finalizing the cursor/status.
	if err := s.recalcAll(ctx, addr, now, truncated, &now, false); err != nil {
		return err
	}

	// Single final sync-state write: cursor/status + last_fills_sync_at +
	// backfill timestamps + needs_reprocess=false.
	maxTime, maxTID := maxFillCursor(fills)
	cursorTime := now
	if !maxTime.IsZero() {
		cursorTime = maxTime
	}
	if state.FillsLastTime != nil && !maxTime.IsZero() && maxTime.Before(*state.FillsLastTime) {
		// keep old cursor if fetched older? but overlap; use max
		if state.FillsLastTime.After(cursorTime) {
			cursorTime = *state.FillsLastTime
		}
	}
	clearMsg := ""
	status := "ready"
	if err := retryDeadlock(ctx, 3, func() error {
		return s.repo.FinalizeSyncProgress(ctx, s.venueID, addr,
			&cursorTime, maxTID, status, &clearMsg, -state.RetryCount-10, now.UTC(), full)
	}); err != nil {
		return err
	}
	// PurgeBuffer is no longer called from the sync hot path (Phase 2 D4);
	// global retention (storage.RetentionService.CleanupTraderFillBuffer) keeps
	// the 14d window until Phase 3 partition drops.
	return nil
}

// syncEquity refreshes the daily equity curve from the portfolio endpoint.
// Failures are auxiliary: logged, counted in sync state, never failing the
// wallet pass (fills metrics are authoritative for readiness).
func (s *SyncService) syncEquity(ctx context.Context, addr string, now time.Time) {
	var windows map[string][]EquityPoint
	var raw map[string]hyperliquid.PortfolioSeries
	if rp, ok := s.portfolio.(rawPortfolioFetcher); ok {
		r, err := rp.FetchPortfolioSnapshot(ctx, addr)
		if err != nil {
			s.logf("sync %s: portfolio failed: %v", addr, err)
			return
		}
		raw = r
		windows = equityWindowsFromPortfolio(r)
	} else {
		w, err := s.portfolio.FetchPortfolio(ctx, addr)
		if err != nil {
			s.logf("sync %s: portfolio failed: %v", addr, err)
			return
		}
		windows = w
	}
	if s.liveCache != nil && raw != nil {
		s.publishPortfolioCache(addr, raw, time.Now().UTC())
	}
	var points, perpPoints []EquityPoint
	for _, w := range []string{"day", "week", "month", "allTime"} {
		points = append(points, windows[w]...)
	}
	for _, w := range []string{"perpDay", "perpWeek", "perpMonth", "perpAllTime"} {
		perpPoints = append(perpPoints, windows[w]...)
	}
	// Persist intraday samples from the "day" + "perpDay" windows (contract
	// 000040); the perp sample at the same timestamp is stored alongside.
	perpByTime := map[int64]float64{}
	for _, p := range windows["perpDay"] {
		perpByTime[p.Time.UnixMilli()] = p.Value
	}
	intraday := make([]EquityIntradayPoint, 0, len(windows["day"]))
	for _, p := range windows["day"] {
		v := p.Value
		var pv *float64
		if x, ok := perpByTime[p.Time.UnixMilli()]; ok {
			val := x
			pv = &val
		}
		intraday = append(intraday, EquityIntradayPoint{
			VenueID: s.venueID, WalletAddress: addr,
			SampledAt: p.Time.UTC(), AccountValue: &v, AccountValuePerp: pv,
		})
	}
	if len(intraday) > 0 {
		if err := retryDeadlock(ctx, 3, func() error {
			return s.repo.UpsertEquityIntradayBatch(ctx, s.venueID, addr, intraday)
		}); err != nil {
			s.logf("sync %s: intraday upsert failed: %v", addr, err)
		}
	}
	cutoff := now.Add(-s.opts.PurgeRetention)
	combinedDays := AggregateEquityDaily(points)
	perpDays := AggregateEquityDaily(perpPoints)
	daily := make([]EquityDay, 0, len(combinedDays)+len(perpDays))
	for key, day := range combinedDays {
		if day.Date.Before(cutoff.Truncate(24*time.Hour)) || day.Date.After(now) {
			continue
		}
		if pd, ok := perpDays[key]; ok {
			day.StartEquityPerp = pd.StartEquity
			day.EndEquityPerp = pd.EndEquity
			day.PeakEquityPerp = pd.PeakEquity
			day.DailyReturnPerp = pd.DailyReturn
		}
		daily = append(daily, day)
	}
	// Perp-only days not present in the combined series.
	for key, pd := range perpDays {
		if _, ok := combinedDays[key]; ok {
			continue
		}
		if pd.Date.Before(cutoff.Truncate(24*time.Hour)) || pd.Date.After(now) {
			continue
		}
		daily = append(daily, EquityDay{
			Date:            pd.Date,
			StartEquityPerp: pd.StartEquity,
			EndEquityPerp:   pd.EndEquity,
			PeakEquityPerp:  pd.PeakEquity,
			DailyReturnPerp: pd.DailyReturn,
		})
	}
	if len(daily) > 0 {
		if err := retryDeadlock(ctx, 3, func() error {
			return s.repo.UpsertEquityDailyBatch(ctx, s.venueID, addr, daily)
		}); err != nil {
			s.logf("sync %s: equity upsert failed: %v", addr, err)
			return
		}
	}
	_, _ = s.repo.pool.Exec(ctx, `
		UPDATE trader_sync_state SET last_portfolio_sync_at = $3, updated_at = NOW()
		WHERE venue_id = $1 AND wallet_address = $2`,
		s.venueID, addr, now.UTC())
}

// equityWindowsFromPortfolio derives the durable equity windows from the raw
// portfolio payload: combined (base) and perp-only (perp*) windows.
func equityWindowsFromPortfolio(raw map[string]hyperliquid.PortfolioSeries) map[string][]EquityPoint {
	out := map[string][]EquityPoint{}
	for _, window := range []string{
		"day", "week", "month", "allTime",
		"perpDay", "perpWeek", "perpMonth", "perpAllTime",
	} {
		for _, p := range raw[window].AccountValue {
			v, err := strconv.ParseFloat(strings.TrimSpace(p.Value), 64)
			if err != nil || p.Time <= 0 {
				continue
			}
			out[window] = append(out[window], EquityPoint{
				Time: time.UnixMilli(p.Time).UTC(), Value: v,
			})
		}
	}
	return out
}

// publishPortfolioCache warms the shared live portfolio entry, skipping when
// a fresher live entry already exists (W3 best-effort publisher).
func (s *SyncService) publishPortfolioCache(addr string, raw map[string]hyperliquid.PortfolioSeries, fetchedAt time.Time) {
	if s.liveCache == nil || raw == nil {
		return
	}
	key := portfolioCacheKey(DefaultVenue, strings.ToLower(strings.TrimSpace(addr)))
	if s.liveCache.setIfFresher(key, raw, s.portfolioCacheTTL, fetchedAt.UTC()) {
		maxWallets := s.cacheMaxWallets
		if maxWallets <= 0 {
			maxWallets = defaultCacheMaxWallets
		}
		evictWalletCachesIfNeeded(s.liveCache, maxWallets)
	}
}

// recomputeAffected rebuilds every day touched by this run from full buffer
// content (old + new fills), so cycles spanning days stay whole and reruns are
// identical. Days older than the purge cutoff are left untouched.
func (s *SyncService) recomputeAffected(ctx context.Context, addr string, fetched []Fill, start, now time.Time) error {
	cutoff := now.Add(-s.opts.PurgeRetention)
	daySet := map[string]bool{}
	for _, f := range fetched {
		if f.FilledAt.Before(cutoff) {
			continue
		}
		daySet[f.FilledAt.UTC().Truncate(24*time.Hour).Format("2006-01-02")] = true
	}
	// Reconstruction needs whole cycles: load the full buffered range once.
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
	return nil
}

// recalcAll rebuilds the four period rows from daily aggregates. On fetch
// failure the metrics vintage is preserved and only the status flips to error.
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
	metrics := make([]*PeriodMetrics, 0, 4)
	for _, period := range []string{Period1D, Period7D, Period30D, PeriodALL} {
		m, err := s.computePeriodMetrics(ctx, addr, period, now, partial, status, asOf)
		if err != nil {
			log.Printf("recalcPeriod %s failed for %s: %v", period, addr, err)
			errs = append(errs, err)
			continue
		}
		metrics = append(metrics, m)
	}
	if len(metrics) > 0 {
		if err := retryDeadlock(ctx, 3, func() error {
			return s.repo.UpsertPeriodMetricsBatch(ctx, metrics)
		}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *SyncService) recalcPeriod(ctx context.Context, addr, period string, now time.Time, partial bool, status DataStatus, asOf time.Time) error {
	m, err := s.computePeriodMetrics(ctx, addr, period, now, partial, status, asOf)
	if err != nil {
		return err
	}
	return s.repo.UpsertPeriodMetrics(ctx, m)
}

func (s *SyncService) computePeriodMetrics(ctx context.Context, addr, period string, now time.Time, partial bool, status DataStatus, asOf time.Time) (*PeriodMetrics, error) {
	from := now.Add(-periodLookbacks[period])
	days, err := s.repo.ListDailyStats(ctx, s.venueID, addr, from, now)
	if err != nil {
		return nil, err
	}
	m := &PeriodMetrics{
		VenueID: s.venueID, WalletAddress: addr, Period: period,
		AsOf: asOf.UTC(), DataStatus: status, IsPartial: partial,
		PnLSource: "computed", ROISource: "fallback",
		CalculationVersion: CurrentCalculationVersion,
	}
	if len(days) == 0 {
		return m, nil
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
	// Display PnL: leaderboard passthrough when fresh, else the computed
	// realized sum (spec Â§9). RealizedPnL always carries the computed sum
	// for reconciliation.
	m.RealizedPnL = &pnl
	m.PnL, m.PnLSource = s.resolvePnL(ctx, addr, period, &pnl, now)
	m.Volume = &volume
	m.GrossProfit = &gp
	m.GrossLoss = &gl
	m.WinRate = WinRatePct(wins, losses)
	m.ProfitFactor = ProfitFactor(&gp, &gl, losses, trades)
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
	m.ROI, m.ROISource = s.resolveROI(ctx, addr, period, &pnl, &volume, now)
	if curve, err := s.repo.ListEquityDaily(ctx, s.venueID, addr, from, now); err == nil {
		m.MaxDrawdownPct = MaxDrawdownPct(curve)
	}
	return m, nil
}

// resolveROI applies the passthrough rule (spec v1.1 D4): fresh leaderboard
// window ROI wins; otherwise the documented v1 fallback estimate.
func (s *SyncService) resolveROI(ctx context.Context, addr, period string, pnl, volume *float64, now time.Time) (*float64, string) {
	window, ok := LBWindowForPeriod[period]
	if ok {
		if ref, err := s.repo.GetLeaderboardRef(ctx, s.venueID, addr, window); err == nil &&
			ref != nil && ref.ROI != nil && now.Sub(ref.FetchedAt) <= s.opts.LBRefFresh {
			v := *ref.ROI * 100
			return &v, "leaderboard"
		}
	}
	return FallbackROIPct(pnl, volume), "fallback"
}

// resolvePnL mirrors resolveROI for display PnL (spec Â§9: period PnL shown by
// the configured source). Fresh leaderboard window PnL wins; otherwise the
// computed realized sum.
func (s *SyncService) resolvePnL(ctx context.Context, addr, period string, realized *float64, now time.Time) (*float64, string) {
	window, ok := LBWindowForPeriod[period]
	if ok {
		if ref, err := s.repo.GetLeaderboardRef(ctx, s.venueID, addr, window); err == nil &&
			ref != nil && ref.PnL != nil && now.Sub(ref.FetchedAt) <= s.opts.LBRefFresh {
			v := *ref.PnL
			return &v, "leaderboard"
		}
	}
	return realized, "computed"
}

// dailyPositionSnapshot upserts today's position snapshot (idempotent).
func (s *SyncService) dailyPositionSnapshot(ctx context.Context, addr string, now time.Time) {
	positions, _ := s.repo.GetPositions(ctx, s.venueID, addr)
	summary, _ := s.repo.GetPositionSummary(ctx, s.venueID, addr)
	var longN, shortN float64
	var upnlSum float64
	hasUpnl := false
	for _, p := range positions {
		v := 0.0
		if p.PositionValue != nil {
			v = mathAbs(*p.PositionValue)
		}
		if p.Side == "LONG" {
			longN += v
		} else {
			shortN += v
		}
		if p.UnrealizedPnl != nil {
			upnlSum += *p.UnrealizedPnl
			hasUpnl = true
		}
	}
	var accountValue *float64
	var asOf time.Time = now.UTC()
	if summary != nil {
		if summary.AccountValue != nil {
			v := *summary.AccountValue
			accountValue = &v
		}
		if !summary.AsOf.IsZero() {
			asOf = summary.AsOf.UTC()
		}
	}
	var upnl *float64
	if hasUpnl {
		v := upnlSum
		upnl = &v
	}
	_ = retryDeadlock(ctx, 3, func() error {
		return s.repo.UpsertPositionSnapshotDaily(ctx, s.venueID, addr, now.UTC().Truncate(24*time.Hour), longN, shortN, accountValue, upnl, asOf)
	})
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func maxFillCursor(fills []Fill) (time.Time, *int64) {
	var mt time.Time
	var tid *int64
	for _, f := range fills {
		if f.FilledAt.After(mt) || (f.FilledAt.Equal(mt) && (tid == nil || f.Tid > *tid)) {
			mt = f.FilledAt
			t := f.Tid
			tid = &t
		}
	}
	return mt, tid
}

// Sync tiers: pending wallets (never attempted) go first, hot wallets follow
// the scheduler tick, cold wallets wait out ColdInterval.
type syncTier int

const (
	tierPending syncTier = iota
	tierHot
	tierCold
)

// tierFor classifies a wallet: pending without a completed backfill, cold
// when its last trade is older than coldAfter (or unknown with a completed
// backfill), hot otherwise.
func tierFor(lastTrade *time.Time, backfillCompleted bool, now time.Time, coldAfter time.Duration) syncTier {
	if !backfillCompleted {
		return tierPending
	}
	if lastTrade == nil || now.Sub(*lastTrade) > coldAfter {
		return tierCold
	}
	return tierHot
}

// registryLastTrade reads the registry last_trade_at used for tiering
// (nil for missing/never-traded wallets).
func (s *SyncService) registryLastTrade(ctx context.Context, addr string) *time.Time {
	var lastTrade *time.Time
	_ = s.repo.pool.QueryRow(ctx, `
		SELECT last_trade_at FROM trader_registry
		WHERE venue_id = $1 AND wallet_address = $2`,
		s.venueID, addr).Scan(&lastTrade)
	return lastTrade
}

// positionsSyncEligible preserves the pre-W5 positions gate: positions are
// fetched only after the first backfill completed and only for hot wallets.
// The W5 hot computation is used for portfolio cadence, not to widen this.
func positionsSyncEligible(state *SyncState, hot bool) bool {
	return state != nil && state.BackfillCompletedAt != nil && hot
}

// lookbackForTier resolves the first-backfill window (W5): hot wallets keep
// the full hot lookback; cold/missing keep the shorter default.
func lookbackForTier(lastTrade *time.Time, now time.Time, opts SyncOptions) time.Duration {
	if tierFor(lastTrade, true, now, opts.ColdAfter) == tierHot {
		return opts.FullLookbackHot
	}
	return opts.FullLookbackDefault
}

// fanOut runs fn over items with at most workers goroutines, counting
// outcomes. Each item is processed exactly once (SYNC-U-01).
func fanOut(ctx context.Context, items []string, workers int, fn func(string) error) (done, failed int) {
	if workers < 1 {
		workers = 1
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	ch := make(chan string)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range ch {
				time.Sleep(50 * time.Millisecond)
				if err := fn(addr); err != nil {
					mu.Lock()
					failed++
					mu.Unlock()
					continue
				}
				mu.Lock()
				done++
				mu.Unlock()
			}
		}()
	}
	for _, addr := range items {
		select {
		case <-ctx.Done():
			break
		case ch <- addr:
		}
	}
	close(ch)
	wg.Wait()
	return done, failed
}

// retryJitter returns a deterministic 0..30% addition to an error backoff so
// wallets that failed together do not retry in a synchronized wave.
func retryJitter(addr string, retry int, base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	max := base * 3 / 10
	if max <= 0 {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(addr))))
	_, _ = h.Write([]byte(":"))
	_, _ = h.Write([]byte(strconv.Itoa(retry)))
	return time.Duration(h.Sum64() % uint64(max+1))
}

// walletDue reports whether a registry wallet should run this scheduler tick.
// Pending/never-synced wallets always run; hot wallets are gated by the
// admin-tunable HotInterval, cold by ColdInterval; errored wallets cool down
// inside backoff + jitter (retried by a later cycle).
func (s *SyncService) walletDue(it SyncItem, now time.Time) bool {
	if it.Status == "error" {
		delay := backoffDelay(it.RetryCount)
		delay += retryJitter(it.Address, it.RetryCount, delay)
		if now.Before(it.UpdatedAt.Add(delay)) {
			return false
		}
	}
	if it.LastSuccess == nil {
		return true
	}
	if tierFor(it.LastTradeAt, true, now, s.opts.ColdAfter) == tierCold {
		return now.Sub(*it.LastSuccess) >= s.opts.ColdInterval
	}
	return now.Sub(*it.LastSuccess) >= s.walletHotInterval()
}

// selectDueBatch walks the repository-ordered candidates and keeps at most
// limit wallets that are due now.
func (s *SyncService) selectDueBatch(items []SyncItem, now time.Time, limit int) []string {
	if limit <= 0 {
		return nil
	}
	due := make([]string, 0, limit)
	for _, it := range items {
		if len(due) >= limit {
			break
		}
		if s.walletDue(it, now) {
			due = append(due, it.Address)
		}
	}
	return due
}

// shouldFireSyncComplete throttles the completion hook (default 5m) so a
// per-minute batch cannot continuously rebuild overview buckets.
func (s *SyncService) shouldFireSyncComplete(now time.Time) bool {
	interval := s.opts.SyncCompleteMinInterval
	if interval <= 0 {
		return true
	}
	s.completeMu.Lock()
	defer s.completeMu.Unlock()
	if !s.lastSyncComplete.IsZero() && now.Sub(s.lastSyncComplete) < interval {
		return false
	}
	s.lastSyncComplete = now
	return true
}

// fanOutAbort is fanOut with a rate-limit circuit breaker: after abortAfter
// consecutive rate-limit failures it stops feeding new wallets; in-flight
// wallets finish normally. abortAfter <= 0 disables the breaker.
func fanOutAbort(ctx context.Context, items []string, workers, abortAfter int, fn func(string) error) (done, failed int, aborted bool) {
	if workers < 1 {
		workers = 1
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var consecutiveRateLimit int
	stop := make(chan struct{})
	var stopOnce sync.Once
	ch := make(chan string)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range ch {
				// Fixed pacing floor; the shared HL budget is the real limiter.
				// Prevents a tight retry loop when wallets fail fast upstream.
				time.Sleep(50 * time.Millisecond)
				err := fn(addr)
				mu.Lock()
				if err != nil {
					failed++
					if abortAfter > 0 && isRateLimit(err) {
						consecutiveRateLimit++
						if consecutiveRateLimit >= abortAfter {
							aborted = true
							stopOnce.Do(func() { close(stop) })
						}
					} else {
						consecutiveRateLimit = 0
					}
				} else {
					done++
					consecutiveRateLimit = 0
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, addr := range items {
		select {
		case <-ctx.Done():
			break feed
		case <-stop:
			break feed
		case ch <- addr:
		}
	}
	close(ch)
	wg.Wait()
	return done, failed, aborted
}

// SyncAll processes one bounded, prioritized batch: pending/oldest data
// vintage first, follows/groups ahead when due, hot past HotInterval, cold
// past ColdInterval, errored inside backoff skipped. Continues past per-wallet
// failures; returns (done, failed).
func (s *SyncService) SyncAll(ctx context.Context, now time.Time) (done, failed int) {
	start := time.Now().UTC()
	defer s.recordRun(start)
	batch := s.batchSize()
	candidateLimit := batch * 4
	if candidateLimit < 400 {
		candidateLimit = 400
	}
	items, err := s.repo.ListSyncBatch(ctx, s.venueID, now, s.walletHotInterval(), candidateLimit)
	if err != nil {
		s.logf("sync list: %v", err)
		return 0, 0
	}
	due := s.selectDueBatch(items, now, batch)
	var aborted bool
	done, failed, aborted = fanOutAbort(ctx, due, s.opts.Workers, s.opts.RateLimitAbortAfter, func(addr string) error {
		return s.SyncWallet(ctx, addr, now)
	})
	s.logf("sync finished venue=%s candidates=%d selected=%d done=%d failed=%d aborted=%t duration_ms=%d",
		s.venueID, len(items), len(due), done, failed, aborted, time.Since(start).Milliseconds())
	if s.onSyncComplete != nil && done > 0 && s.shouldFireSyncComplete(now) {
		s.onSyncComplete(ctx)
	}
	return done, failed
}

// Start runs SyncAll immediately and on every interval until ctx ends. On
// cancellation it stops launching new passes and lets the in-flight pass
// finish under a decoupled worker ctx bounded by opts.DrainTimeout (then
// cancels it), logs drained/remaining and closes Done (DB-005).
func (s *SyncService) Start(ctx context.Context, interval time.Duration) {
	if s == nil {
		return
	}
	if s.done != nil {
		defer close(s.done)
	}
	runPass := s.syncAllFn
	if runPass == nil {
		runPass = s.SyncAll
	}
	workerCtx, workerCancel := context.WithCancel(context.Background())
	defer workerCancel()

	var passCh chan struct{}
	launch := func() {
		ch := make(chan struct{})
		passCh = ch
		go func() {
			defer close(ch)
			runPass(workerCtx, time.Now().UTC())
		}()
	}
	launch()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			drained := true
			if passCh != nil {
				timeout := s.opts.DrainTimeout
				if timeout <= 0 {
					timeout = 10 * time.Second
				}
				timer := time.NewTimer(timeout)
				select {
				case <-passCh:
					timer.Stop()
				case <-timer.C:
					drained = false
					workerCancel()
					select {
					case <-passCh:
					case <-time.After(100 * time.Millisecond):
					}
				}
			}
			// remaining counts in-flight passes still unfinished after the drain
			// bound: 0 when the pass drained cleanly, 1 when it was aborted.
			remaining := 0
			if !drained {
				remaining = 1
			}
			s.logf("sync drain complete venue=%s drained=%t remaining=%d", s.venueID, drained, remaining)
			return
		case <-passCh:
			passCh = nil
		case <-ticker.C:
			if passCh == nil && ctx.Err() == nil {
				launch()
			}
		}
	}
}
func inCanaryPercent(addr string, percent int) bool {
	if percent >= 100 {
		return true
	}
	if percent <= 0 {
		return false
	}
	h := 0
	for _, c := range addr {
		h = h*31 + int(c)
	}
	if h < 0 {
		h = -h
	}
	return (h % 100) < percent
}

func hasLateOrOutOfOrder(state *SyncState, fills []Fill) bool {
	if state == nil || state.FillsLastTime == nil {
		return false
	}
	for _, f := range fills {
		if !f.FilledAt.After(*state.FillsLastTime) {
			return true
		}
	}
	return false
}

// recomputeAffectedIncremental performs incremental trade-cycle recompute and
// affected-day rollups without a full buffer scan.
func (s *SyncService) recomputeAffectedIncremental(ctx context.Context, addr string, inserted []Fill, allFills []Fill, now time.Time) error {
	cutoff := now.Add(-s.opts.PurgeRetention)
	// load persisted cycle state per market, apply new fills
	markets := map[string]bool{}
	for _, f := range inserted {
		markets[f.Market] = true
	}
	// if no inserted, nothing
	if len(inserted) == 0 {
		return nil
	}
	// group inserted by market
	byMarket := map[string][]Fill{}
	for _, f := range inserted {
		byMarket[f.Market] = append(byMarket[f.Market], f)
	}

	var newClosed []CompletedTrade
	for market := range markets {
		marketFills := byMarket[market]
		st, err := s.repo.GetWalletCycleState(ctx, s.venueID, addr, market)
		if err != nil {
			return err
		}
		// Missing state or a fill at/before the persisted cursor: rebuild the
		// whole market from its buffered fills (parity with the full path).
		needRebuild := st == nil
		if !needRebuild && st.LastFilledAt != nil {
			for _, f := range marketFills {
				if !f.FilledAt.After(*st.LastFilledAt) {
					needRebuild = true
					break
				}
			}
		}
		if needRebuild {
			fills, err := s.repo.LoadBufferFillsByMarket(ctx, s.venueID, addr, market, time.Time{}, time.Time{})
			if err != nil {
				return err
			}
			if len(fills) == 0 {
				// Direct call without staged buffer data: nothing to rebuild.
				continue
			}
			if st != nil {
				if err := s.repo.DeleteTradesForMarket(ctx, s.venueID, addr, market); err != nil {
					return err
				}
			}
			closed, next := ApplyTradeFills(nil, fills)
			newClosed = append(newClosed, closed...)
			if cs, ok := next[market]; ok {
				if err := s.persistCycleState(ctx, s.venueID, addr, market, cs, fills); err != nil {
					return err
				}
			} else if st != nil {
				if err := s.repo.DeleteWalletCycleState(ctx, s.venueID, addr, market); err != nil {
					// ignore if state already absent
				}
			}
			continue
		}
		// Incremental apply from persisted state.
		oc := &OpenCycle{}
		if st.HasOpen {
			oc = &OpenCycle{
				Market: market, Long: st.OpenLong, Open: st.OpenTime,
				Volume: st.Volume, PnL: st.PnL, Fees: st.Fees, Fills: st.Fills,
				OpenQty: st.OpenQty, OpenNotional: st.OpenNotional,
				CloseQty: st.CloseQty, CloseNotional: st.CloseNotional,
			}
		}
		stateMap := map[string]*CycleState{
			market: {Market: market, Pos: st.NetPosition, Open: oc},
		}
		if !st.HasOpen {
			stateMap[market].Open = nil
		}
		closed2, next := ApplyTradeFills(stateMap, marketFills)
		newClosed = append(newClosed, closed2...)
		if cs, ok := next[market]; ok {
			if err := s.persistCycleState(ctx, s.venueID, addr, market, cs, marketFills); err != nil {
				return err
			}
		} else if err := s.repo.DeleteWalletCycleState(ctx, s.venueID, addr, market); err != nil {
			return err
		}
	}

	// affected days
	daySet := map[string]bool{}
	for _, f := range inserted {
		if f.FilledAt.Before(cutoff) {
			continue
		}
		daySet[f.FilledAt.UTC().Truncate(24*time.Hour).Format("2006-01-02")] = true
	}
	for _, t := range newClosed {
		if t.CloseTime.Before(cutoff) {
			continue
		}
		daySet[t.CloseTime.UTC().Truncate(24*time.Hour).Format("2006-01-02")] = true
	}
	for key := range daySet {
		day, _ := time.Parse("2006-01-02", key)
		day = day.UTC()
		dayFills, err := s.repo.LoadBufferFills(ctx, s.venueID, addr, day, day.Add(24*time.Hour))
		if err != nil {
			return err
		}
		dayTrades, err := s.repo.LoadTradesForDay(ctx, s.venueID, addr, day)
		if err != nil {
			return err
		}
		// merge newly closed trades for this day (dedup)
		for _, t := range newClosed {
			if t.CloseTime.UTC().Truncate(24 * time.Hour).Equal(day) {
				dup := false
				for _, e := range dayTrades {
					if e.Market == t.Market && e.OpenTime.Equal(t.OpenTime) && e.CloseTime.Equal(t.CloseTime) && e.Fills == t.Fills {
						dup = true
						break
					}
				}
				if !dup {
					dayTrades = append(dayTrades, t)
				}
			}
		}
		row := RollupDay("", addr, day, dayFills, dayTrades)
		row.VenueID = s.venueID
		row.WalletAddress = addr
		if err := s.repo.UpsertDailyStats(ctx, row); err != nil {
			return err
		}
		if err := s.repo.ReplaceTradesForDay(ctx, s.venueID, addr, day, dayTrades); err != nil {
			return err
		}
	}
	return nil
}

func (s *SyncService) persistCycleState(ctx context.Context, venueID uuid.UUID, addr, market string, cs *CycleState, fills []Fill) error {
	if cs == nil {
		return nil
	}
	st := &WalletCycleState{
		VenueID: venueID, WalletAddress: addr, Market: market,
		NetPosition: cs.Pos,
	}
	if cs.Open != nil {
		st.HasOpen = true
		st.OpenLong = cs.Open.Long
		st.OpenTime = cs.Open.Open
		st.Volume = cs.Open.Volume
		st.PnL = cs.Open.PnL
		st.Fees = cs.Open.Fees
		st.Fills = cs.Open.Fills
		st.OpenQty = cs.Open.OpenQty
		st.OpenNotional = cs.Open.OpenNotional
		st.CloseQty = cs.Open.CloseQty
		st.CloseNotional = cs.Open.CloseNotional
	}
	if fills == nil {
		fills, _ = s.repo.LoadBufferFillsByMarket(ctx, venueID, addr, market, time.Time{}, time.Time{})
	}
	mt, tid := maxFillCursor(fills)
	if !mt.IsZero() {
		t := mt.UTC()
		st.LastFilledAt = &t
		st.LastFilledTID = tid
	}
	return s.repo.UpdateWalletCycleState(ctx, st)
}
