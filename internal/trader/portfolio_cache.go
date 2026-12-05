package trader

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// Shared portfolio cache (contract hl-rate-budget v1.0 §6, W2).
//
// Detail and Performance (metrics, equity, series, ALL, series_only) all read
// the same "portfolio|venue|wallet" entry. Age <= TTL is a fresh hit; the SWR
// window (TTL, maxStale] serves immediately and enqueues one bounded
// background refresh; miss/too-old fetches synchronously (single-flight);
// errors fall back to any retained stale entry (caller decides data_status).
const (
	defaultCacheMaxWallets    = 1024
	defaultDBFallbackMaxAge   = 24 * time.Hour
	portfolioRefreshQueueSize = 256
	portfolioRefreshTimeout   = 30 * time.Second
	portfolioCachePrefix      = "portfolio|"
)

// WithCacheConfig tunes the shared portfolio cache (contract §4):
// fresh TTL, SWR max-stale and the per-cache wallet bound.
func (s *Service) WithCacheConfig(ttl, maxStale time.Duration, maxWallets int) *Service {
	if s == nil {
		return s
	}
	if ttl > 0 {
		s.portfolioCacheTTL = ttl
	}
	if maxStale > 0 {
		s.portfolioMaxStale = maxStale
	}
	if maxWallets > 0 {
		s.cacheMaxWallets = maxWallets
	}
	return s
}

// WithDBFallbackMaxAge bounds the synced vintage used as a live fallback
// (contract §4 HL_DB_FALLBACK_MAX_AGE, W3).
func (s *Service) WithDBFallbackMaxAge(d time.Duration) *Service {
	if s == nil {
		return s
	}
	if d > 0 {
		s.dbFallbackMaxAge = d
	}
	return s
}

// portfolioCacheKey is the single portfolio source per (venue, wallet).
func portfolioCacheKey(venue, addr string) string {
	return portfolioCachePrefix + strings.ToLower(strings.TrimSpace(venue)) + "|" + addr
}

// getPortfolio returns the cached portfolio map + its fetch time.
// Contract §6 rule 1: fresh hit, SWR stale hit (async refresh, nil error),
// synchronous fetch on miss/too-old, stale-on-error (error returned with
// data when a retained entry exists).
func (s *Service) getPortfolio(ctx context.Context, venue, addr string, now time.Time) (map[string]hyperliquid.PortfolioSeries, time.Time, error) {
	if s == nil || s.onDemand == nil {
		return nil, time.Time{}, errUpstreamUnavailable
	}
	now = now.UTC()
	if s.cache == nil {
		raw, err := s.onDemand.FetchPortfolio(ctx, addr)
		if raw == nil {
			raw = map[string]hyperliquid.PortfolioSeries{}
		}
		return raw, now, err
	}
	key := portfolioCacheKey(venue, addr)
	if it, ok := s.cache.getEntry(key); ok {
		if raw, ok := it.data.(map[string]hyperliquid.PortfolioSeries); ok && raw != nil {
			age := now.Sub(it.fetchedAt)
			if now.Before(it.expiresAt) {
				return raw, it.fetchedAt, nil
			}
			if age <= s.portfolioMaxStale {
				s.enqueuePortfolioRefresh(key, addr)
				slog.Debug("portfolio cache stale served",
					"wallet", addr, "venue", venue, "age_ms", age.Milliseconds())
				return raw, it.fetchedAt, nil
			}
		}
	}

	v, err, _ := s.cache.sf.Do(key, func() (any, error) {
		if it, ok := s.cache.getEntry(key); ok && time.Now().Before(it.expiresAt) {
			return it.data, nil
		}
		raw, ferr := s.onDemand.FetchPortfolio(ctx, addr)
		if ferr != nil {
			return nil, ferr
		}
		if raw == nil {
			raw = map[string]hyperliquid.PortfolioSeries{}
		}
		s.cache.setWithTTL(key, raw, s.portfolioCacheTTL)
		evictWalletCachesIfNeeded(s.cache, s.cacheMaxWallets)
		return raw, nil
	})
	if err != nil {
		if it, ok := s.cache.getEntry(key); ok {
			if raw, ok := it.data.(map[string]hyperliquid.PortfolioSeries); ok && raw != nil {
				slog.Warn("portfolio cache stale-on-error",
					"wallet", addr, "venue", venue, "err", err)
				return raw, it.fetchedAt, err
			}
		}
		return nil, time.Time{}, err
	}
	raw, ok := v.(map[string]hyperliquid.PortfolioSeries)
	if !ok || raw == nil {
		return nil, time.Time{}, errUpstreamUnavailable
	}
	fetchedAt := now
	if it, ok := s.cache.getEntry(key); ok {
		fetchedAt = it.fetchedAt.UTC()
	}
	return raw, fetchedAt, nil
}

// publishPortfolio warms the shared portfolio entry from a sync pass
// (contract §6/W3). Best-effort: never replaces a fresher live entry.
func (s *Service) publishPortfolio(addr string, raw map[string]hyperliquid.PortfolioSeries, fetchedAt time.Time) {
	if s == nil || s.cache == nil || raw == nil {
		return
	}
	key := portfolioCacheKey(DefaultVenue, strings.ToLower(strings.TrimSpace(addr)))
	if s.cache.setIfFresher(key, raw, s.portfolioCacheTTL, fetchedAt.UTC()) {
		evictWalletCachesIfNeeded(s.cache, s.cacheMaxWallets)
	}
}

// enqueuePortfolioRefresh schedules one bounded background refresh per key.
// Drops when the queue is full (counted in logs); single-flight coalesces with
// any synchronous fetch already running.
func (s *Service) enqueuePortfolioRefresh(key, addr string) {
	if s == nil || s.onDemand == nil {
		return
	}
	s.portfolioRefreshMu.Lock()
	if s.portfolioRefreshing[key] {
		s.portfolioRefreshMu.Unlock()
		return
	}
	s.portfolioRefreshing[key] = true
	s.portfolioRefreshMu.Unlock()
	select {
	case s.portfolioRefreshCh <- key:
		s.portfolioWorkerOnce.Do(func() { go s.runPortfolioRefreshWorker() })
	default:
		s.portfolioRefreshMu.Lock()
		delete(s.portfolioRefreshing, key)
		s.portfolioRefreshMu.Unlock()
		slog.Warn("portfolio swr queue full; refresh dropped", "key", key)
	}
}

func (s *Service) runPortfolioRefreshWorker() {
	for key := range s.portfolioRefreshCh {
		addr := key[strings.LastIndex(key, "|")+1:]
		s.refreshPortfolio(key, addr)
		s.portfolioRefreshMu.Lock()
		delete(s.portfolioRefreshing, key)
		s.portfolioRefreshMu.Unlock()
	}
}

func (s *Service) refreshPortfolio(key, addr string) {
	if s.onDemand == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), portfolioRefreshTimeout)
	defer cancel()
	_, err, _ := s.cache.sf.Do(key, func() (any, error) {
		raw, ferr := s.onDemand.FetchPortfolio(ctx, addr)
		if ferr != nil {
			return nil, ferr
		}
		if raw == nil {
			raw = map[string]hyperliquid.PortfolioSeries{}
		}
		s.cache.setWithTTL(key, raw, s.portfolioCacheTTL)
		evictWalletCachesIfNeeded(s.cache, s.cacheMaxWallets)
		return raw, nil
	})
	if err != nil {
		slog.Warn("portfolio swr refresh failed", "wallet", addr, "err", err)
		return
	}
	slog.Debug("portfolio swr refreshed", "wallet", addr)
}

// walletCachePrefixes are the per-wallet key families bounded by
// HL_CACHE_MAX_WALLETS (contract §6 rule 3).
var walletCachePrefixes = []string{
	fillsUniversePersistPrefix,
	portfolioCachePrefix,
	"bootstrap|",
	"bootstrap-orders|",
}

const fillsUniversePersistPrefix = "fills-universe|"

type walletCacheEntry struct {
	key       string
	fetchedAt time.Time
}

// evictWalletCachesIfNeeded bounds universe/portfolio/bootstrap entries: when
// over the cap, entries older than 2x TTL drop first (oldest-first), then the
// oldest remaining regardless. Other key families are never touched.
func evictWalletCachesIfNeeded(c *OnDemandCache, maxEntries int) {
	if c == nil || maxEntries <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var matched []walletCacheEntry
	for k, v := range c.m {
		for _, p := range walletCachePrefixes {
			if strings.HasPrefix(k, p) {
				matched = append(matched, walletCacheEntry{key: k, fetchedAt: v.fetchedAt})
				break
			}
		}
	}
	if len(matched) <= maxEntries {
		return
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].fetchedAt.Before(matched[j].fetchedAt)
	})
	ttl := c.ttl
	if ttl <= 0 {
		ttl = LiveCacheTTL
	}
	now := time.Now()
	for _, e := range matched {
		if it, ok := c.m[e.key]; ok && now.Sub(it.fetchedAt) > 2*ttl {
			delete(c.m, e.key)
		}
	}
	for _, e := range matched {
		if countWalletCacheKeysLocked(c) <= maxEntries {
			break
		}
		if _, ok := c.m[e.key]; ok {
			delete(c.m, e.key)
		}
	}
}

func countWalletCacheKeysLocked(c *OnDemandCache) int {
	n := 0
	for k := range c.m {
		for _, p := range walletCachePrefixes {
			if strings.HasPrefix(k, p) {
				n++
				break
			}
		}
	}
	return n
}
