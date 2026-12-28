//go:build integration

package storage

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/qwerty7415963/go_be_arbitrage/internal/database"
)

const partitionTestDBName = "arbitrage_partition_test"

// setupPartitionTestDB creates a dedicated database at migration 53 (plain
// trader tables) so the partition migration and destructive retention drops
// cannot touch the shared arbitrage_test rows.
func setupPartitionTestDB(t *testing.T) string {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	adminDSN := fmt.Sprintf("postgres://test:test@%s:%s/postgres?sslmode=disable", host, port)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect maintenance db: %v", err)
	}
	defer admin.Close()
	if err := admin.Ping(ctx); err != nil {
		t.Fatalf("ping maintenance db: %v", err)
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", partitionTestDBName)); err != nil {
		t.Fatalf("drop partition test db: %v", err)
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", partitionTestDBName)); err != nil {
		t.Fatalf("create partition test db: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		_, _ = admin.Exec(cctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", partitionTestDBName))
	})

	url := fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, partitionTestDBName)
	if _, err := database.RunMigrate(url, []string{"goto", "53"}); err != nil {
		t.Fatalf("migrate goto 53: %v", err)
	}
	return url
}

// TestRetention_PartitionMaintenance verifies EnsureTraderPartitions creates
// future months and DropTraderPartitionsOlderThan removes whole partitions
// older than the cutoff while keeping in-window rows.
func TestRetention_PartitionMaintenance(t *testing.T) {
	url := setupPartitionTestDB(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ('part-test', 'Partition Test', 'PERP_DEX') RETURNING id`).Scan(&venueID); err != nil {
		t.Fatalf("venue: %v", err)
	}
	const wallet = "0x00000000000000000000000000000000000000c1"
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_registry (venue_id, wallet_address, discovery_source)
		VALUES ($1, $2, 'manual')`, venueID, wallet); err != nil {
		t.Fatalf("registry: %v", err)
	}

	now := time.Now().UTC()
	oldest := now.AddDate(0, -2, 0)
	older := now.AddDate(0, -1, 0)
	recent := now.Add(-time.Hour)
	for i, ts := range []time.Time{oldest, older, recent} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_fill_buffer
				(venue_id, wallet_address, market, exchange_tid, filled_at, side, quantity, price)
			VALUES ($1, $2, 'PART-FB', $3, $4, 'BUY', 1, 1)`,
			venueID, wallet, int64(2000+i), ts); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_wallet_event
				(venue_id, wallet_address, coin, event_type, size_delta, occurred_at, dedup_key)
			VALUES ($1, $2, 'PART-FB', 'position_opened', 1, $3, $4)`,
			venueID, wallet, ts, fmt.Sprintf("part-dedup-%d", i)); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_trades
				(venue_id, wallet_address, market, side, opened_at, closed_at, volume, pnl, fees, fills)
			VALUES ($1, $2, 'PART-FB', 'LONG', $3, $4, 1, 1, 0, 1)`,
			venueID, wallet, ts.Add(-time.Hour), ts); err != nil {
			t.Fatalf("trade %d: %v", i, err)
		}
	}

	if _, err := database.RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	svc := NewRetentionService(pool)

	// Ensure creates months beyond the ones the migration seeded for the
	// monthly tables, and weekly partitions for trader_fill_buffer.
	future := now.AddDate(0, 3, 0)
	if err := svc.EnsureTraderPartitions(ctx, future); err != nil {
		t.Fatalf("ensure partitions: %v", err)
	}
	for _, table := range []string{"trader_wallet_event", "trader_trades"} {
		for _, month := range []time.Time{future, future.AddDate(0, 1, 0)} {
			name := table + "_" + month.Format("200601")
			var exists bool
			if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
				t.Fatalf("check %s: %v", name, err)
			}
			if !exists {
				t.Fatalf("expected partition %s to be created", name)
			}
		}
	}
	for i := 0; i < 2; i++ {
		name := "trader_fill_buffer_" + weekKey(future.AddDate(0, 0, 7*i))
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
			t.Fatalf("check %s: %v", name, err)
		}
		if !exists {
			t.Fatalf("expected weekly partition %s to be created", name)
		}
	}

	// Drop whole partitions whose upper bound is <= first of current month.
	cutoff := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	cases := []struct{ table, col string }{
		{"trader_fill_buffer", "filled_at"},
		{"trader_trades", "closed_at"},
		{"trader_wallet_event", "occurred_at"},
	}
	for _, tc := range cases {
		dropped, err := svc.DropTraderPartitionsOlderThan(ctx, tc.table, tc.col, cutoff)
		if err != nil {
			t.Fatalf("drop %s: %v", tc.table, err)
		}
		if dropped < 2 {
			t.Errorf("%s: dropped %d partitions, want >= 2", tc.table, dropped)
		}
		var oldLeft int
		if err := pool.QueryRow(ctx, fmt.Sprintf(
			`SELECT count(*) FROM %s WHERE venue_id=$1 AND wallet_address=$2 AND %s < $3`,
			tc.table, tc.col), venueID, wallet, cutoff).Scan(&oldLeft); err != nil {
			t.Fatalf("old rows %s: %v", tc.table, err)
		}
		if oldLeft != 0 {
			t.Errorf("%s: %d pre-cutoff rows remain after partition drop", tc.table, oldLeft)
		}
		var recentLeft int
		if err := pool.QueryRow(ctx, fmt.Sprintf(
			`SELECT count(*) FROM %s WHERE venue_id=$1 AND wallet_address=$2 AND %s >= $3`,
			tc.table, tc.col), venueID, wallet, cutoff).Scan(&recentLeft); err != nil {
			t.Fatalf("recent rows %s: %v", tc.table, err)
		}
		if recentLeft != 1 {
			t.Errorf("%s: recent rows = %d, want 1", tc.table, recentLeft)
		}
	}

	if _, err := svc.DropTraderPartitionsOlderThan(ctx, "trader_registry", "created_at", now); err == nil {
		t.Error("unsupported table must be rejected by the allowlist")
	}
}

// TestRetention_PartitionParity compares a representative read query against
// an identically seeded plain table and partitioned table.
func TestRetention_PartitionParity(t *testing.T) {
	ctx := context.Background()
	pool := retentionPool(t)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer conn.Release()

	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	nextMonth := monthStart.AddDate(0, 1, 0)
	afterNext := nextMonth.AddDate(0, 1, 0)
	venueID := uuid.New()
	const wallet = "0x00000000000000000000000000000000000000c2"

	columns := `id BIGINT NOT NULL,
		venue_id UUID NOT NULL,
		wallet_address TEXT NOT NULL,
		coin TEXT NOT NULL,
		occurred_at TIMESTAMPTZ NOT NULL,
		size_delta NUMERIC(30,12) NOT NULL,
		dedup_key TEXT NOT NULL,
		UNIQUE (dedup_key, occurred_at)`
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE parity_plain (`+columns+`)`); err != nil {
		t.Fatalf("create plain: %v", err)
	}
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE parity_part (`+columns+`) PARTITION BY RANGE (occurred_at)`); err != nil {
		t.Fatalf("create partition parent: %v", err)
	}
	bound := func(t time.Time) string { return quotePartitionBound(t) }
	months := [][2]time.Time{{monthStart, nextMonth}, {nextMonth, afterNext}}
	for i, r := range months {
		name := fmt.Sprintf("parity_part_%d", i)
		if _, err := conn.Exec(ctx, fmt.Sprintf(
			`CREATE TEMP TABLE %s PARTITION OF parity_part FOR VALUES FROM (%s) TO (%s)`,
			name, bound(r[0]), bound(r[1]))); err != nil {
			t.Fatalf("create partition %s: %v", name, err)
		}
	}

	type sample struct {
		id    int64
		coin  string
		at    time.Time
		size  float64
		dedup string
	}
	samples := []sample{
		{1, "AAA", monthStart.Add(2 * time.Hour), 1.5, "parity-1"},
		{2, "BBB", monthStart.Add(10 * time.Hour), -2.5, "parity-2"},
		{3, "AAA", nextMonth.Add(3 * time.Hour), 4.5, "parity-3"},
	}
	for _, s := range samples {
		for _, table := range []string{"parity_plain", "parity_part"} {
			if _, err := conn.Exec(ctx, fmt.Sprintf(`
				INSERT INTO %s (id, venue_id, wallet_address, coin, occurred_at, size_delta, dedup_key)
				VALUES ($1,$2,$3,$4,$5,$6,$7)`, table),
				s.id, venueID, wallet, s.coin, s.at, s.size, s.dedup); err != nil {
				t.Fatalf("insert %s: %v", table, err)
			}
		}
	}

	query := `SELECT id, coin, occurred_at, size_delta
		FROM %s
		WHERE venue_id = $1 AND wallet_address = $2
		  AND occurred_at >= $3 AND occurred_at < $4
		ORDER BY occurred_at DESC, id DESC`
	run := func(table string) []string {
		rows, err := conn.Query(ctx, fmt.Sprintf(query, table), venueID, wallet, monthStart, afterNext)
		if err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id int64
			var coin string
			var at time.Time
			var size float64
			if err := rows.Scan(&id, &coin, &at, &size); err != nil {
				t.Fatalf("scan %s: %v", table, err)
			}
			out = append(out, fmt.Sprintf("%d|%s|%s|%s", id, coin, at.UTC().Format(time.RFC3339Nano), strings.TrimRight(fmt.Sprintf("%.12f", size), "0")))
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows %s: %v", table, err)
		}
		return out
	}

	plain, part := run("parity_plain"), run("parity_part")
	if !reflect.DeepEqual(plain, part) {
		t.Fatalf("partitioned result differs from plain:\nplain=%v\npart=%v", plain, part)
	}
}
