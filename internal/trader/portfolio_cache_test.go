package trader

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

func portfolioTestService(fake OnDemandClient, ttl, maxStale time.Duration) *Service {
	s := NewService(nil, nil, []byte("portfolio-cache-test-secret-32b!"))
	s.WithOnDemand(fake, NewOnDemandCache(LiveCacheTTL))
	return s.WithCacheConfig(ttl, maxStale, 8)
}

func testPortfolio(value string) map[string]hyperliquid.PortfolioSeries {
	return map[string]hyperliquid.PortfolioSeries{
		"day": {AccountValue: []hyperliquid.PortfolioPoint{
			{Time: time.Now().Add(-time.Hour).UnixMilli(), Value: value},
		}},
	}
}

// TestPortfolioCache_SharedSingleFetch: repeated portfolio reads (ALL,
// series_only, 1D) share one upstream call and one cache key.
func TestPortfolioCache_SharedSingleFetch(t *testing.T) {
	now := time.Now().UTC()
	fake := &countingUniverseFake{
		raw: []hyperliquid.Fill{
			rawFillForUniverse("BTC", "B", "1", "50000", "0", "1", now.Add(-2*time.Hour), 1),
			rawFillForUniverse("BTC", "A", "1", "51000", "100", "1", now.Add(-time.Hour), 2),
		},
		portfolio: testPortfolio("100"),
	}
	s := portfolioTestService(fake, LiveCacheTTL, 5*time.Minute)

	if _, _, err := s.getPortfolio(context.Background(), DefaultVenue, "0xaaa", now); err != nil {
		t.Fatalf("first: %v", err)
	}
	if _, _, err := s.getPortfolio(context.Background(), DefaultVenue, "0xaaa", now); err != nil {
		t.Fatalf("second: %v", err)
	}
	if got := fake.portfolioCalls.Load(); got != 1 {
		t.Fatalf("same wallet must share one portfolio fetch, got %d", got)
	}
	if _, err := fetchLivePerformance(context.Background(), s, uuid.New(), "0xaaa", DefaultVenue, Period30D, PerformanceModePerps, false, now); err != nil {
		t.Fatalf("perf 30D: %v", err)
	}
	if _, err := fetchLivePerformance(context.Background(), s, uuid.New(), "0xaaa", DefaultVenue, Period30D, PerformanceModePerps, true, now); err != nil {
		t.Fatalf("perf series: %v", err)
	}
	if got := fake.portfolioCalls.Load(); got != 1 {
		t.Fatalf("detail/performance must reuse the portfolio entry, got %d", got)
	}
}

// TestPortfolioCache_SWRRefreshesOnce: an entry past TTL but within max-stale
// is served immediately and refreshed exactly once in the background.
func TestPortfolioCache_SWRRefreshesOnce(t *testing.T) {
	now := time.Now().UTC()
	fake := &countingUniverseFake{
		portfolio: testPortfolio("200"),
		delay:     40 * time.Millisecond,
	}
	s := portfolioTestService(fake, 20*time.Millisecond, 2*time.Second)
	key := portfolioCacheKey(DefaultVenue, "0xbbb")
	s.cache.setWithTTL(key, testPortfolio("100"), 20*time.Millisecond)
	s.cache.mu.Lock()
	it := s.cache.m[key]
	it.fetchedAt = now.Add(-100 * time.Millisecond)
	it.expiresAt = it.fetchedAt.Add(20 * time.Millisecond)
	s.cache.m[key] = it
	s.cache.mu.Unlock()

	for i := 0; i < 3; i++ {
		raw, _, err := s.getPortfolio(context.Background(), DefaultVenue, "0xbbb", now)
		if err != nil {
			t.Fatalf("swr read: %v", err)
		}
		if got := raw["day"].AccountValue[0].Value; got != "100" {
			t.Fatalf("SWR must serve stale value, got %s", got)
		}
	}
	deadline := time.Now().Add(time.Second)
	for fake.portfolioCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := fake.portfolioCalls.Load(); got != 1 {
		t.Fatalf("SWR must enqueue exactly one refresh, got %d", got)
	}
}

// TestPortfolioCache_MaxStaleFetchesSync: past max-stale -> blocking fetch.
func TestPortfolioCache_MaxStaleFetchesSync(t *testing.T) {
	now := time.Now().UTC()
	fake := &countingUniverseFake{portfolio: testPortfolio("300")}
	s := portfolioTestService(fake, 20*time.Millisecond, 50*time.Millisecond)
	key := portfolioCacheKey(DefaultVenue, "0xccc")
	s.cache.setWithTTL(key, testPortfolio("100"), 20*time.Millisecond)
	s.cache.mu.Lock()
	it := s.cache.m[key]
	it.fetchedAt = now.Add(-time.Minute)
	it.expiresAt = it.fetchedAt.Add(20 * time.Millisecond)
	s.cache.m[key] = it
	s.cache.mu.Unlock()

	raw, _, err := s.getPortfolio(context.Background(), DefaultVenue, "0xccc", now)
	if err != nil {
		t.Fatalf("max-stale read: %v", err)
	}
	if got := raw["day"].AccountValue[0].Value; got != "300" {
		t.Fatalf("want fresh value, got %s", got)
	}
	if got := fake.portfolioCalls.Load(); got != 1 {
		t.Fatalf("max-stale must fetch synchronously once, got %d", got)
	}
}

// TestPortfolioCache_StaleOnError: a retained entry is returned with the
// upstream error (caller marks data_status=error).
func TestPortfolioCache_StaleOnError(t *testing.T) {
	now := time.Now().UTC()
	fake := &countingUniverseFake{portfolioErr: errors.New("boom")}
	s := portfolioTestService(fake, 20*time.Millisecond, time.Minute)
	key := portfolioCacheKey(DefaultVenue, "0xddd")
	s.cache.setWithTTL(key, testPortfolio("100"), 20*time.Millisecond)
	s.cache.mu.Lock()
	it := s.cache.m[key]
	it.fetchedAt = now.Add(-2 * time.Minute)
	it.expiresAt = it.fetchedAt.Add(20 * time.Millisecond)
	s.cache.m[key] = it
	s.cache.mu.Unlock()

	raw, fetchedAt, err := s.getPortfolio(context.Background(), DefaultVenue, "0xddd", now)
	if err == nil {
		t.Fatal("want upstream error surfaced")
	}
	if raw == nil || raw["day"].AccountValue[0].Value != "100" {
		t.Fatalf("must return stale data on error, got %+v", raw)
	}
	if !fetchedAt.Equal(now.Add(-2 * time.Minute)) {
		t.Fatalf("stale as_of must keep the original fetch time, got %v", fetchedAt)
	}
}

// TestPortfolioCache_PublishSkipsFresherLive: sync warming never overwrites a
// fresher live entry.
func TestPortfolioCache_PublishSkipsFresherLive(t *testing.T) {
	now := time.Now().UTC()
	s := portfolioTestService(&countingUniverseFake{}, LiveCacheTTL, time.Minute)
	key := portfolioCacheKey(DefaultVenue, "0xeee")
	s.cache.setWithTTL(key, testPortfolio("live"), LiveCacheTTL)
	s.cache.mu.Lock()
	it := s.cache.m[key]
	it.fetchedAt = now.Add(time.Second)
	it.expiresAt = it.fetchedAt.Add(LiveCacheTTL)
	s.cache.m[key] = it
	s.cache.mu.Unlock()

	s.publishPortfolio("0xeee", testPortfolio("sync"), now)
	s.cache.mu.Lock()
	got := s.cache.m[key].data.(map[string]hyperliquid.PortfolioSeries)["day"].AccountValue[0].Value
	s.cache.mu.Unlock()
	if got != "live" {
		t.Fatalf("fresher live entry must win, got %s", got)
	}

	s.publishPortfolio("0xfff", testPortfolio("sync"), now)
	raw, _, err := s.getPortfolio(context.Background(), DefaultVenue, "0xfff", now)
	if err != nil {
		t.Fatalf("published entry read: %v", err)
	}
	if got := raw["day"].AccountValue[0].Value; got != "sync" {
		t.Fatalf("published entry must be readable, got %s", got)
	}
}

// TestPortfolioCache_SingleFlightBurst: concurrent misses coalesce.
func TestPortfolioCache_SingleFlightBurst(t *testing.T) {
	now := time.Now().UTC()
	fake := &countingUniverseFake{portfolio: testPortfolio("400"), delay: 60 * time.Millisecond}
	s := portfolioTestService(fake, LiveCacheTTL, time.Minute)
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _, errs[idx] = s.getPortfolio(context.Background(), DefaultVenue, "0xggg", now)
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("burst: %v", err)
		}
	}
	if got := fake.portfolioCalls.Load(); got != 1 {
		t.Fatalf("single-flight must coalesce, got %d calls", got)
	}
}

// TestEvictWalletCachesIfNeeded: bound applies to portfolio/bootstrap keys
// and leaves other key families untouched.
func TestEvictWalletCachesIfNeeded(t *testing.T) {
	c := NewOnDemandCache(LiveCacheTTL)
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 6; i++ {
		k := portfolioCacheKey(DefaultVenue, "0xw"+string(rune('a'+i)))
		c.setWithTTL(k, testPortfolio("1"), LiveCacheTTL)
		c.mu.Lock()
		it := c.m[k]
		it.fetchedAt = base.Add(time.Duration(i) * time.Second)
		it.expiresAt = it.fetchedAt.Add(LiveCacheTTL)
		c.m[k] = it
		c.mu.Unlock()
	}
	c.set("activity-live|hyperliquid|pinned", struct{}{})
	evictWalletCachesIfNeeded(c, 3)
	c.mu.Lock()
	n := countWalletCacheKeysLocked(c)
	_, old := c.m[portfolioCacheKey(DefaultVenue, "0xwa")]
	_, pinned := c.m["activity-live|hyperliquid|pinned"]
	c.mu.Unlock()
	if n > 3 {
		t.Fatalf("wallet keys must be bounded, got %d", n)
	}
	if old {
		t.Fatal("oldest wallet key must be evicted first")
	}
	if !pinned {
		t.Fatal("non-wallet keys must survive")
	}
}
