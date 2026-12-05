package trader

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestOnDemandCache_FreshSliceHit: cached []FillDTO values are served without
// any interface comparison (H3 regression guard).
func TestOnDemandCache_FreshSliceHit(t *testing.T) {
	c := NewOnDemandCache(LiveCacheTTL)
	key := "fills|hyperliquid|0xslice"
	c.set(key, []FillDTO{{Tid: 1}})
	var fetched atomic.Int64
	v, fresh, _, err := c.GetOrFetch(key, func() (any, error) {
		fetched.Add(1)
		return []FillDTO{{Tid: 2}}, nil
	})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !fresh || fetched.Load() != 0 {
		t.Fatalf("fresh=%v fetch=%d, want fresh slice hit", fresh, fetched.Load())
	}
	if fills, ok := v.([]FillDTO); !ok || len(fills) != 1 || fills[0].Tid != 1 {
		t.Fatalf("value = %+v", v)
	}
}

// TestOnDemandCache_SliceSingleFlightAndStale: concurrent slice fetches
// coalesce without panicking, and stale entries stay readable on error.
func TestOnDemandCache_SliceSingleFlightAndStale(t *testing.T) {
	c := NewOnDemandCache(20 * time.Millisecond)
	key := "fills|hyperliquid|0xburst"
	var calls atomic.Int64
	fetch := func() (any, error) {
		calls.Add(1)
		time.Sleep(40 * time.Millisecond)
		return []FillDTO{{Tid: 7}}, nil
	}
	var wg sync.WaitGroup
	errs := make([]error, 10)
	vals := make([][]FillDTO, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			v, _, _, err := c.GetOrFetch(key, fetch)
			errs[idx] = err
			if fills, ok := v.([]FillDTO); ok {
				vals[idx] = fills
			}
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("caller %d: %v", i, errs[i])
		}
		if len(vals[i]) != 1 || vals[i][0].Tid != 7 {
			t.Fatalf("caller %d value: %+v", i, vals[i])
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("slice burst calls = %d, want 1", got)
	}

	// Expire then fail: the stale slice remains available via get, and the
	// failed fetch surfaces without a panic.
	time.Sleep(30 * time.Millisecond)
	_, _, _, err := c.GetOrFetch(key, func() (any, error) { return nil, errors.New("boom") })
	if err == nil {
		t.Fatal("want fetch error")
	}
	if stale, _, found := c.get(key); !found {
		t.Fatal("stale slice must be retained on error")
	} else if fills, ok := stale.([]FillDTO); !ok || len(fills) != 1 {
		t.Fatalf("stale value = %+v", stale)
	}
}

// TestOnDemandCache_CacheableSkipsDegraded (M4): degraded snapshots are
// served to the burst but not retained; healthy values are cached normally.
func TestOnDemandCache_CacheableSkipsDegraded(t *testing.T) {
	c := NewOnDemandCache(LiveCacheTTL)
	key := "detail-live|hyperliquid|0xdegraded|30D"
	var calls atomic.Int64
	fetch := func() (any, error) {
		calls.Add(1)
		return &LivePerformanceSnapshot{Metrics: &PerformanceMetricsDTO{DataStatus: DataError}}, nil
	}
	cacheable := func(v any) bool {
		snap, ok := v.(*LivePerformanceSnapshot)
		return ok && snap != nil && (snap.Metrics == nil || snap.Metrics.DataStatus != DataError)
	}
	for i := 0; i < 2; i++ {
		if _, _, _, err := c.GetOrFetchCacheable(key, fetch, cacheable); err != nil {
			t.Fatalf("degraded call %d: %v", i, err)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("degraded snapshots must not be cached, calls=%d", got)
	}

	hep := "performance-live|hyperliquid|0xhealthy|30D|perps"
	healthy := func() (any, error) {
		calls.Add(1)
		return &LivePerformanceSnapshot{Metrics: &PerformanceMetricsDTO{DataStatus: DataReady}}, nil
	}
	for i := 0; i < 2; i++ {
		if _, _, _, err := c.GetOrFetchCacheable(hep, healthy, cacheable); err != nil {
			t.Fatalf("healthy call %d: %v", i, err)
		}
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("healthy snapshot must be cached (one extra call), calls=%d", got)
	}
}

// TestSingleflightEnvelopeInterop (R1): the fills tab (GetOrFetch) and the
// watcher bootstrap (raw sf.Do) can race on the shared fills key; both must
// receive []FillDTO and the bootstrap snapshot must keep the fills.
func TestSingleflightEnvelopeInterop(t *testing.T) {
	key := "fills|hyperliquid|0xinterop"
	ctx := context.Background()

	t.Run("get-or-fetch wins", func(t *testing.T) {
		cache := NewOnDemandCache(LiveCacheTTL)
		mgr := NewWatcherManager(NewActivityHub(), nil, nil, 4).
			WithBootstrapCache(cache, time.Minute, 1024)
		started := make(chan struct{})
		release := make(chan struct{})
		tabCh := make(chan []FillDTO, 1)
		errCh := make(chan error, 2)
		go func() {
			v, _, _, err := cache.GetOrFetch(key, func() (any, error) {
				close(started)
				<-release
				return []FillDTO{{Tid: 1}}, nil
			})
			if err != nil {
				errCh <- err
				return
			}
			tabCh <- v.([]FillDTO)
		}()
		<-started
		bootCh := make(chan []FillDTO, 1)
		go func() {
			v, err := mgr.bootstrapValue(ctx, key, 0, func() (any, error) {
				return []FillDTO{{Tid: 99}}, nil
			})
			if err != nil {
				errCh <- err
				return
			}
			fills, ok := v.([]FillDTO)
			if !ok {
				errCh <- errors.New("bootstrap got non-[]FillDTO")
				return
			}
			bootCh <- fills
		}()
		time.Sleep(20 * time.Millisecond)
		close(release)
		select {
		case err := <-errCh:
			t.Fatalf("error: %v", err)
		case fills := <-tabCh:
			if len(fills) != 1 || fills[0].Tid != 1 {
				t.Fatalf("tab fills = %+v", fills)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("fills tab timed out")
		}
		select {
		case err := <-errCh:
			t.Fatalf("error: %v", err)
		case fills := <-bootCh:
			if len(fills) != 1 || fills[0].Tid != 1 {
				t.Fatalf("bootstrap fills = %+v, want winner payload", fills)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("bootstrap timed out")
		}
		if it, ok := cache.getEntry(key); !ok {
			t.Fatal("winner value not cached")
		} else if _, bad := it.data.(fetchOutcome); bad {
			t.Fatalf("cache poisoned with fetchOutcome envelope: %#v", it.data)
		}
	})

	t.Run("bootstrap wins", func(t *testing.T) {
		cache := NewOnDemandCache(LiveCacheTTL)
		mgr := NewWatcherManager(NewActivityHub(), nil, nil, 4).
			WithBootstrapCache(cache, time.Minute, 1024)
		started := make(chan struct{})
		release := make(chan struct{})
		bootCh := make(chan []FillDTO, 1)
		errCh := make(chan error, 2)
		go func() {
			v, err := mgr.bootstrapValue(ctx, key, 0, func() (any, error) {
				close(started)
				<-release
				return []FillDTO{{Tid: 2}}, nil
			})
			if err != nil {
				errCh <- err
				return
			}
			bootCh <- v.([]FillDTO)
		}()
		<-started
		tabCh := make(chan []FillDTO, 1)
		go func() {
			v, _, _, err := cache.GetOrFetch(key, func() (any, error) {
				return []FillDTO{{Tid: 88}}, nil
			})
			if err != nil {
				errCh <- err
				return
			}
			fills, ok := v.([]FillDTO)
			if !ok {
				errCh <- errors.New("fills tab got non-[]FillDTO")
				return
			}
			tabCh <- fills
		}()
		time.Sleep(20 * time.Millisecond)
		close(release)
		select {
		case err := <-errCh:
			t.Fatalf("error: %v", err)
		case fills := <-bootCh:
			if len(fills) != 1 || fills[0].Tid != 2 {
				t.Fatalf("bootstrap fills = %+v", fills)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("bootstrap timed out")
		}
		select {
		case err := <-errCh:
			t.Fatalf("error: %v", err)
		case fills := <-tabCh:
			if len(fills) != 1 || fills[0].Tid != 2 {
				t.Fatalf("tab fills = %+v, want winner payload", fills)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("fills tab timed out")
		}
	})
}
