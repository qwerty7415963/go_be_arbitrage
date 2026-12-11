package copytrade

import (
	"context"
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
// snapshot for guard/risk/reset/cutover reads (contract v2 N4).
type MarkStore struct {
	pool     *pgxpool.Pool
	venueID  uuid.UUID
	fetcher  MidsFetcher
	interval time.Duration

	mu    sync.RWMutex
	marks map[string]MarkPoint
}

func NewMarkStore(pool *pgxpool.Pool, venueID uuid.UUID, fetcher MidsFetcher) *MarkStore {
	return &MarkStore{
		pool:     pool,
		venueID:  venueID,
		fetcher:  fetcher,
		interval: 5 * time.Second,
		marks:    map[string]MarkPoint{},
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
	now := time.Now().UTC()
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

	if s.pool != nil && s.venueID != uuid.Nil {
		for coin, p := range next {
			_, _ = s.pool.Exec(ctx, `
				INSERT INTO mark_snapshot (venue_id, coin, mark, at, source)
				VALUES ($1,$2,$3,$4,$5)
				ON CONFLICT (venue_id, coin) DO UPDATE
				SET mark=EXCLUDED.mark, at=EXCLUDED.at, source=EXCLUDED.source`,
				s.venueID, coin, p.Price, p.At, p.Source)
		}
	}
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
