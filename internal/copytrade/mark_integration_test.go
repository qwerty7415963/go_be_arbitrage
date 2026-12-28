//go:build integration

package copytrade

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type markQueryRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (q *markQueryRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.mu.Lock()
	q.queries = append(q.queries, data.SQL)
	q.mu.Unlock()
	return ctx
}

func (q *markQueryRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (q *markQueryRecorder) reset() {
	q.mu.Lock()
	q.queries = nil
	q.mu.Unlock()
}

func (q *markQueryRecorder) count(substr string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, s := range q.queries {
		if strings.Contains(s, substr) {
			n++
		}
	}
	return n
}

func markTestPool(t *testing.T, rec *markQueryRecorder) *pgxpool.Pool {
	t.Helper()
	host, port := "localhost", "5433"
	if v := os.Getenv("ARBITRAGE_DB_HOST"); v != "" {
		host = v
	}
	if v := os.Getenv("ARBITRAGE_DB_PORT"); v != "" {
		port = v
	}
	dsn := fmt.Sprintf("postgres://test:test@%s:%s/arbitrage_test?sslmode=disable", host, port)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Skipf("parse: %v", err)
	}
	if rec != nil {
		cfg.ConnConfig.Tracer = rec
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Skipf("db unavailable: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("db unavailable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestMarkStore_Integration_AllCoinsUpsertAndDebounce(t *testing.T) {
	ctx := context.Background()
	rec := &markQueryRecorder{}
	pool := markTestPool(t, rec)
	code := fmt.Sprintf("mark-test-%d", time.Now().UnixNano())
	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ($1, 'Mark Test', 'PERP_DEX') RETURNING id`, code).Scan(&venueID); err != nil {
		t.Fatalf("venue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM mark_snapshot WHERE venue_id=$1`, venueID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM venues WHERE id=$1`, venueID)
	})

	f := &fakeMids{m: map[string]string{"BTC": "100", "ETH": "200"}}
	store := NewMarkStore(pool, venueID, f)
	base := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	now := base
	store.now = func() time.Time { return now }

	rec.reset()
	if err := store.Refresh(ctx); err != nil {
		t.Fatalf("refresh 1: %v", err)
	}
	if got := rec.count("INSERT INTO mark_snapshot"); got != 1 {
		t.Fatalf("first refresh must use one all-coins INSERT, got %d", got)
	}
	var rows int
	var at time.Time
	if err := pool.QueryRow(ctx, `
		SELECT count(*), min(at) FROM mark_snapshot WHERE venue_id=$1`, venueID).Scan(&rows, &at); err != nil {
		t.Fatalf("count 1: %v", err)
	}
	if rows != 2 || !at.Equal(base) {
		t.Fatalf("rows=%d at=%v", rows, at)
	}

	// Debounced refresh updates cache but issues no DB write.
	now = base.Add(5 * time.Second)
	rec.reset()
	f.m = map[string]string{"BTC": "101", "ETH": "201", "SOL": "50"}
	if err := store.Refresh(ctx); err != nil {
		t.Fatalf("refresh 2: %v", err)
	}
	if got := rec.count("INSERT INTO mark_snapshot"); got != 0 {
		t.Fatalf("debounced refresh must not write, got %d", got)
	}
	if p, ok := store.MarkPrice(ctx, "SOL"); !ok || p != 50 {
		t.Fatalf("cache not updated: %v %v", p, ok)
	}

	// After 30s one UNNEST upsert covers all coins including conflicts/new.
	now = base.Add(31 * time.Second)
	rec.reset()
	if err := store.Refresh(ctx); err != nil {
		t.Fatalf("refresh 3: %v", err)
	}
	if got := rec.count("INSERT INTO mark_snapshot"); got != 1 {
		t.Fatalf("due refresh must use one INSERT, got %d", got)
	}
	var btc float64
	var sol float64
	var solAt time.Time
	if err := pool.QueryRow(ctx, `
		SELECT
			(SELECT mark FROM mark_snapshot WHERE venue_id=$1 AND coin='BTC'),
			(SELECT mark FROM mark_snapshot WHERE venue_id=$1 AND coin='SOL'),
			(SELECT at FROM mark_snapshot WHERE venue_id=$1 AND coin='SOL')`,
		venueID).Scan(&btc, &sol, &solAt); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if btc != 101 || sol != 50 || !solAt.Equal(now) {
		t.Fatalf("conflict/new coin mismatch: btc=%v sol=%v solAt=%v wantAt=%v", btc, sol, solAt, now)
	}
}

func TestMarkStore_Integration_SnapshotPrecedence(t *testing.T) {
	ctx := context.Background()
	pool := markTestPool(t, nil)
	code := fmt.Sprintf("mark-snap-%d", time.Now().UnixNano())
	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ($1, 'Mark Snap', 'PERP_DEX') RETURNING id`, code).Scan(&venueID); err != nil {
		t.Fatalf("venue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM mark_snapshot WHERE venue_id=$1`, venueID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM venues WHERE id=$1`, venueID)
	})

	f := &fakeMids{m: map[string]string{"BTC": "100"}}
	store := NewMarkStore(pool, venueID, f)
	base := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)
	now := base
	store.now = func() time.Time { return now }

	if err := store.Refresh(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}

	// DB row diverges from cache; cache is still fresh -> cache wins.
	if _, err := pool.Exec(ctx, `UPDATE mark_snapshot SET mark=200 WHERE venue_id=$1 AND coin='BTC'`, venueID); err != nil {
		t.Fatalf("update: %v", err)
	}
	p, ok := store.Snapshot(ctx, "BTC")
	if !ok || p.Price != 100 {
		t.Fatalf("fresh cache should win, got %v %v", p, ok)
	}

	// Make cache stale; DB row (200) should win over stale cache.
	now = base.Add(61 * time.Second)
	p, ok = store.Snapshot(ctx, "BTC")
	if !ok || p.Price != 200 {
		t.Fatalf("db row should win when cache stale, got %v %v", p, ok)
	}

	// Remove DB row; stale cache (100) should be returned.
	if _, err := pool.Exec(ctx, `DELETE FROM mark_snapshot WHERE venue_id=$1 AND coin='BTC'`, venueID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	p, ok = store.Snapshot(ctx, "BTC")
	if !ok || p.Price != 100 {
		t.Fatalf("stale cache fallback, got %v %v", p, ok)
	}
}
