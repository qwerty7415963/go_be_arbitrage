package copytrade

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MidsFetcher is the source of per-coin marks (Hyperliquid allMids).
type MidsFetcher interface {
	FetchAllMids(ctx context.Context) (map[string]string, error)
}

// MarkPoint is one cached mark.
type MarkPoint struct {
	Price  float64
	At     time.Time
	Source string
}

// MarkStoreOptions configures refresh/persist intervals for a MarkStore.
type MarkStoreOptions struct {
	RefreshInterval time.Duration
	PersistInterval time.Duration
}

// MarkStore refreshes marks every 5s, caches them and persists the latest
// snapshot for guard/risk/reset/cutover reads (contract v2 N4). DB persistence
// is debounced: at most one all-coins UNNEST upsert per persistInterval.
type MarkStore struct {
	pool            *pgxpool.Pool
	venueID         uuid.UUID
	fetcher         MidsFetcher
	interval        time.Duration
	persistInterval time.Duration
	StaleAfter      time.Duration
	now             func() time.Time

	mu          sync.RWMutex
	marks       map[string]MarkPoint
	persisted   map[string]MarkPoint // clone of last persisted snapshot
	lastPersist time.Time
	lastRefresh time.Time
	refreshes   int
	persists    int
	skipped     int
	errors      int
	rows        int
	dirty       bool
	persistMu   sync.Mutex
	done        chan struct{}

	// persistFn overrides the DB write in unit tests (nil in production).
	persistFn func(ctx context.Context, venueID uuid.UUID, next map[string]MarkPoint, now time.Time) error
}

func NewMarkStore(pool *pgxpool.Pool, venueID uuid.UUID, fetcher MidsFetcher, opts ...MarkStoreOptions) *MarkStore {
	interval := 5 * time.Second
	persistInterval := 30 * time.Second
	for _, o := range opts {
		if o.RefreshInterval > 0 {
			interval = o.RefreshInterval
		}
		if o.PersistInterval > 0 {
			persistInterval = o.PersistInterval
		}
	}
	return &MarkStore{
		pool:            pool,
		venueID:         venueID,
		fetcher:         fetcher,
		interval:        interval,
		persistInterval: persistInterval,
		StaleAfter:      60 * time.Second,
		now:             time.Now,
		marks:           map[string]MarkPoint{},
		persisted:       map[string]MarkPoint{},
		done:            make(chan struct{}),
	}
}

// Done is closed when Start returns after its final flush (DB-005).
func (s *MarkStore) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

// Start refreshes immediately, then on the interval until ctx is done. On
// cancellation it flushes dirty marks with a short detached timeout, then
// closes Done (DB-005).
func (s *MarkStore) Start(ctx context.Context) {
	if s == nil {
		return
	}
	if s.done != nil {
		defer close(s.done)
	}
	if s.fetcher == nil {
		return
	}
	_ = s.Refresh(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.Flush(fctx); err != nil {
				// Cache stays fresh; lastPersist is not advanced so next
				// process start persists again.
				_ = err
			}
			cancel()
			return
		case <-ticker.C:
			_ = s.Refresh(ctx)
		}
	}
}

// Flush persists the current snapshot immediately when dirty or never
// persisted, bypassing persistInterval. A clean store is a no-op; on error the
// dirty flag is retained and the error returned (DB-005).
func (s *MarkStore) Flush(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.RLock()
	next := cloneMarkMap(s.marks)
	dirty := s.dirty
	never := s.lastPersist.IsZero()
	s.mu.RUnlock()

	if !dirty && !never {
		return nil
	}
	if len(next) == 0 {
		return nil
	}
	if s.venueID == uuid.Nil || (s.pool == nil && s.persistFn == nil) {
		return nil
	}
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	return s.writeSnapshot(ctx, next, nowFn().UTC())
}

// Refresh fetches all mids, parses valid rows, updates the cache and upserts
// mark_snapshot. Errors leave the previous cache intact (it becomes stale).
func (s *MarkStore) Refresh(ctx context.Context) error {
	if s == nil || s.fetcher == nil {
		return nil
	}
	mids, err := s.fetcher.FetchAllMids(ctx)
	if err != nil {
		return err
	}
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	next := make(map[string]MarkPoint, len(mids))
	for coin, raw := range mids {
		coin = strings.ToUpper(strings.TrimSpace(coin))
		if coin == "" {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || v <= 0 {
			continue
		}
		next[coin] = MarkPoint{Price: v, At: now, Source: "hyperliquid_allmids"}
	}
	if len(next) == 0 {
		return nil
	}
	s.mu.Lock()
	s.marks = next
	s.lastRefresh = now
	s.refreshes++
	s.mu.Unlock()

	if s.venueID != uuid.Nil && (s.pool != nil || s.persistFn != nil) {
		if err := s.persistSnapshot(ctx, next, now); err != nil {
			return err
		}
	}
	return nil
}

// persistSnapshot writes all cached coins in one UNNEST upsert, at most once
// per persistInterval. On error the cache stays fresh and lastPersist is not
// advanced so the next Refresh retries.
func (s *MarkStore) persistSnapshot(ctx context.Context, next map[string]MarkPoint, now time.Time) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	due := s.lastPersist.IsZero() || now.Sub(s.lastPersist) >= s.persistInterval
	dirty := !sameMarkSnapshot(next, s.persisted)
	s.dirty = dirty
	s.mu.Unlock()

	if !due {
		s.mu.Lock()
		s.skipped++
		s.mu.Unlock()
		return nil
	}
	return s.writeSnapshot(ctx, next, now)
}

// writeSnapshot performs the actual upsert; caller must hold persistMu.
func (s *MarkStore) writeSnapshot(ctx context.Context, next map[string]MarkPoint, now time.Time) error {
	var err error
	if s.persistFn != nil {
		err = retryDeadlock(ctx, func() error {
			return s.persistFn(ctx, s.venueID, next, now)
		})
	} else if s.pool != nil {
		coins := make([]string, 0, len(next))
		for coin := range next {
			coins = append(coins, coin)
		}
		sort.Strings(coins)
		marks := make([]float64, len(coins))
		ats := make([]time.Time, len(coins))
		sources := make([]string, len(coins))
		for i, coin := range coins {
			p := next[coin]
			marks[i] = p.Price
			ats[i] = p.At
			sources[i] = p.Source
		}
		err = retryDeadlock(ctx, func() error {
			_, e := s.pool.Exec(ctx, `
				INSERT INTO mark_snapshot (venue_id, coin, mark, at, source)
				SELECT $1, t.coin, t.mark, t.at, t.source
				FROM UNNEST($2::text[], $3::float8[], $4::timestamptz[], $5::text[])
					AS t(coin, mark, at, source)
				ON CONFLICT (venue_id, coin) DO UPDATE
				SET mark = EXCLUDED.mark, at = EXCLUDED.at, source = EXCLUDED.source`,
				s.venueID, coins, marks, ats, sources)
			return e
		})
	}

	if err != nil {
		s.mu.Lock()
		s.errors++
		s.mu.Unlock()
		return err
	}

	s.mu.Lock()
	s.persisted = cloneMarkMap(next)
	s.dirty = false
	s.persists++
	s.rows = len(next)
	s.lastPersist = now
	s.mu.Unlock()
	return nil
}

// MarkPrice implements MarkPriceProvider (latest cached price, may be stale).
func (s *MarkStore) MarkPrice(ctx context.Context, coin string) (float64, bool) {
	p, ok := s.Mark(ctx, coin)
	return p.Price, ok
}

// Mark returns the cached point with its timestamp/source.
func (s *MarkStore) Mark(ctx context.Context, coin string) (MarkPoint, bool) {
	if s == nil {
		return MarkPoint{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.marks[strings.ToUpper(strings.TrimSpace(coin))]
	return p, ok
}

// MarkStoreStats is a snapshot of MarkStore counters/state.
type MarkStoreStats struct {
	Refreshes   int
	Persists    int
	Skipped     int
	Errors      int
	Rows        int
	Dirty       bool
	CacheCoins  int
	Stale       bool
	StaleCoins  int
	StaleAfter  time.Duration
	LastPersist time.Time
	LastRefresh time.Time
}

// Stats returns MarkStore counters/state. All reads under mutex.
func (s *MarkStore) Stats() MarkStoreStats {
	if s == nil {
		return MarkStoreStats{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	staleCoins := 0
	for _, p := range s.marks {
		if MarkStale(p, now, s.StaleAfter) {
			staleCoins++
		}
	}
	stale := len(s.marks) > 0 && staleCoins > 0

	return MarkStoreStats{
		Refreshes:   s.refreshes,
		Persists:    s.persists,
		Skipped:     s.skipped,
		Errors:      s.errors,
		Rows:        s.rows,
		Dirty:       s.dirty,
		CacheCoins:  len(s.marks),
		Stale:       stale,
		StaleCoins:  staleCoins,
		StaleAfter:  s.StaleAfter,
		LastPersist: s.lastPersist,
		LastRefresh: s.lastRefresh,
	}
}

// Snapshot returns the latest mark for a coin, preferring a fresh in-memory
// cache over a (possibly stale) DB row.
func (s *MarkStore) Snapshot(ctx context.Context, coin string) (MarkPoint, bool) {
	if s == nil {
		return MarkPoint{}, false
	}
	coin = strings.ToUpper(strings.TrimSpace(coin))

	s.mu.RLock()
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	mp, ok := s.marks[coin]
	fresh := ok && !MarkStale(mp, now, s.StaleAfter)
	persisted := s.persisted
	s.mu.RUnlock()

	if fresh {
		return mp, true
	}
	if s.pool != nil && s.venueID != uuid.Nil {
		var price float64
		var at time.Time
		var source string
		err := s.pool.QueryRow(ctx, `
			SELECT mark, at, source FROM mark_snapshot
			WHERE venue_id=$1 AND coin=$2`, s.venueID, coin).
			Scan(&price, &at, &source)
		if err == nil {
			return MarkPoint{Price: price, At: at, Source: source}, true
		}
	}
	if ok {
		return mp, true
	}
	if p, ok := persisted[coin]; ok {
		return p, true
	}
	return s.Mark(ctx, coin)
}

func cloneMarkMap(m map[string]MarkPoint) map[string]MarkPoint {
	if m == nil {
		return nil
	}
	out := make(map[string]MarkPoint, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func sameMarkSnapshot(a, b map[string]MarkPoint) bool {
	if len(a) != len(b) {
		return false
	}
	for k, pa := range a {
		pb, ok := b[k]
		if !ok {
			return false
		}
		if pa.Price != pb.Price || pa.Source != pb.Source {
			return false
		}
	}
	return true
}

// Stale reports whether a point is older than the given threshold.
func MarkStale(p MarkPoint, now time.Time, threshold time.Duration) bool {
	return p.At.IsZero() || now.Sub(p.At) > threshold
}
