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

// MarkStore refreshes marks every 5s, caches them and persists the latest
// snapshot for guard/risk/reset/cutover reads (contract v2 N4). DB persistence
// is debounced: at most one all-coins UNNEST upsert per persistInterval.
type MarkStore struct {
	pool            *pgxpool.Pool
	venueID         uuid.UUID
	fetcher         MidsFetcher
	interval        time.Duration
	persistInterval time.Duration
	now             func() time.Time

	mu          sync.RWMutex
	marks       map[string]MarkPoint
	lastPersist time.Time
	persistMu   sync.Mutex

	// persistFn overrides the DB write in unit tests (nil in production).
	persistFn func(ctx context.Context, venueID uuid.UUID, next map[string]MarkPoint, now time.Time) error
}

func NewMarkStore(pool *pgxpool.Pool, venueID uuid.UUID, fetcher MidsFetcher) *MarkStore {
	return &MarkStore{
		pool:            pool,
		venueID:         venueID,
		fetcher:         fetcher,
		interval:        5 * time.Second,
		persistInterval: 30 * time.Second,
		now:             time.Now,
		marks:           map[string]MarkPoint{},
	}
}

// Start refreshes immediately, then on the interval until ctx is done.
func (s *MarkStore) Start(ctx context.Context) {
	if s == nil || s.fetcher == nil {
		return
	}
	_ = s.Refresh(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.Refresh(ctx)
		}
	}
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

	s.mu.RLock()
	due := s.lastPersist.IsZero() || now.Sub(s.lastPersist) >= s.persistInterval
	s.mu.RUnlock()
	if !due {
		return nil
	}

	if s.persistFn != nil {
		if err := s.persistFn(ctx, s.venueID, next, now); err != nil {
			return err
		}
		s.mu.Lock()
		s.lastPersist = now
		s.mu.Unlock()
		return nil
	}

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
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO mark_snapshot (venue_id, coin, mark, at, source)
		SELECT $1, t.coin, t.mark, t.at, t.source
		FROM UNNEST($2::text[], $3::float8[], $4::timestamptz[], $5::text[])
			AS t(coin, mark, at, source)
		ON CONFLICT (venue_id, coin) DO UPDATE
		SET mark = EXCLUDED.mark, at = EXCLUDED.at, source = EXCLUDED.source`,
		s.venueID, coins, marks, ats, sources); err != nil {
		return err
	}
	s.mu.Lock()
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

// Snapshot returns the persisted latest mark (used by reset/cutover), or the
// cached value when no DB row exists.
func (s *MarkStore) Snapshot(ctx context.Context, coin string) (MarkPoint, bool) {
	if s == nil {
		return MarkPoint{}, false
	}
	if s.pool != nil && s.venueID != uuid.Nil {
		var price float64
		var at time.Time
		var source string
		err := s.pool.QueryRow(ctx, `
			SELECT mark, at, source FROM mark_snapshot
			WHERE venue_id=$1 AND coin=$2`, s.venueID, strings.ToUpper(strings.TrimSpace(coin))).
			Scan(&price, &at, &source)
		if err == nil {
			return MarkPoint{Price: price, At: at, Source: source}, true
		}
	}
	return s.Mark(ctx, coin)
}

// Stale reports whether a point is older than the given threshold.
func MarkStale(p MarkPoint, now time.Time, threshold time.Duration) bool {
	return p.At.IsZero() || now.Sub(p.At) > threshold
}
