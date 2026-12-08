//go:build integration

package database

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/qwerty7415963/go_be_arbitrage/migrations"
)

const migrateTestDBName = "arbitrage_migrate_test"

func migrateEnv(t *testing.T) (host, port string) {
	t.Helper()
	host = os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port = os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	return host, port
}

// setupMigrateTestDB creates a clean, dedicated database so migration tests
// never touch the shared arbitrage_test schema. Returns its postgres:// URL.
func setupMigrateTestDB(t *testing.T) string {
	t.Helper()
	host, port := migrateEnv(t)

	adminDSN := fmt.Sprintf("postgres://test:test@%s:%s/postgres?sslmode=disable", host, port)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	admin, err := pgxpool.New(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect to maintenance db: %v", err)
	}
	defer admin.Close()
	if err := admin.Ping(ctx); err != nil {
		t.Fatalf("ping maintenance db (is docker-up running?): %v", err)
	}

	if _, err := admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", migrateTestDBName)); err != nil {
		t.Fatalf("drop test database: %v", err)
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", migrateTestDBName)); err != nil {
		t.Fatalf("create test database: %v", err)
	}

	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ccancel()
		admin.Exec(cctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", migrateTestDBName))
	})

	return fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName)
}

// expectedVersion counts the embedded *.up.sql files so the test stays
// correct when new migrations are added.
func expectedVersion(t *testing.T) uint {
	t.Helper()
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatalf("read embedded migrations: %v", err)
	}
	var maxV uint
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".up.sql") {
			parts := strings.SplitN(e.Name(), "_", 2)
			if v, err := strconv.Atoi(parts[0]); err == nil && uint(v) > maxV {
				maxV = uint(v)
			}
		}
	}
	if maxV == 0 {
		t.Fatal("no embedded migrations found")
	}
	return maxV
}

// MIG-01 + MIG-05: up applies all migrations on a clean database
func TestMigrate_Up(t *testing.T) {
	url := setupMigrateTestDB(t)

	msg, err := RunMigrate(url, []string{"up"})
	if err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	if msg != "migrations applied" {
		t.Errorf("unexpected message: %q", msg)
	}

	// Verify schema actually exists
	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	for _, table := range []string{"users", "venues", "instruments", "fills", "wallet_addresses"} {
		var exists bool
		if err := pool.QueryRow(ctx,
			"SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("table %s missing after up", table)
		}
	}
}

// MIG-04: up on an up-to-date database is a no-op
func TestMigrate_UpIdempotent(t *testing.T) {
	url := setupMigrateTestDB(t)

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("first migrate up: %v", err)
	}
	msg, err := RunMigrate(url, []string{"up"})
	if err != nil {
		t.Fatalf("second migrate up: %v", err)
	}
	if msg != "migrations up to date" {
		t.Errorf("expected no-op message, got %q", msg)
	}
}

// MIG-03: version reports empty DB and the latest version after up
func TestMigrate_Version(t *testing.T) {
	url := setupMigrateTestDB(t)

	msg, err := RunMigrate(url, []string{"version"})
	if err != nil {
		t.Fatalf("version on empty db: %v", err)
	}
	if msg != "no version (empty database)" {
		t.Errorf("expected empty database message, got %q", msg)
	}

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	msg, err = RunMigrate(url, []string{"version"})
	if err != nil {
		t.Fatalf("version after up: %v", err)
	}
	want := fmt.Sprintf("version %d (dirty=false)", expectedVersion(t))
	if msg != want {
		t.Errorf("expected %q, got %q", want, msg)
	}
}

// TestMigrate_000047_NotifyFillCursorUpDown verifies the v1.1 drop migration:
// up removes the legacy cursor table, down recreates it, re-up removes it.
func TestMigrate_000047_NotifyFillCursorUpDown(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	exists := func() bool {
		var ok bool
		if err := pool.QueryRow(ctx, "SELECT to_regclass('notify_fill_cursor') IS NOT NULL").Scan(&ok); err != nil {
			t.Fatalf("check notify_fill_cursor: %v", err)
		}
		return ok
	}

	if exists() {
		t.Fatal("notify_fill_cursor should be dropped after up")
	}
	// Roll back to just before 000047 (newer migrations sit above it), which
	// runs 000047.down and recreates the legacy cursor table.
	if _, err := RunMigrate(url, []string{"goto", "46"}); err != nil {
		t.Fatalf("migrate down to 46: %v", err)
	}
	if !exists() {
		t.Fatal("notify_fill_cursor should be recreated by down")
	}
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up after down: %v", err)
	}
	if exists() {
		t.Fatal("notify_fill_cursor should be dropped again after re-up")
	}
}

// TestMigrate_000051_MarketDailyStatsUpDown verifies the market-day rollup
// migration: up creates the table + indexes, down drops them, re-up restores.
func TestMigrate_000051_MarketDailyStatsUpDown(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	exists := func(name string) bool {
		var ok bool
		if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&ok); err != nil {
			t.Fatalf("check %s: %v", name, err)
		}
		return ok
	}

	for _, obj := range []string{
		"trader_market_daily_stats",
		"idx_market_daily_market_date",
		"idx_market_daily_date",
		"idx_trader_positions_venue_coin",
	} {
		if !exists(obj) {
			t.Fatalf("%s missing after up", obj)
		}
	}

	// Roll back every migration above 000051 to exercise its down (robust to
	// newer migrations being added).
	steps := fmt.Sprintf("%d", int(expectedVersion(t))-51+1)
	if _, err := RunMigrate(url, []string{"down", steps}); err != nil {
		t.Fatalf("migrate down 000051: %v", err)
	}
	for _, obj := range []string{
		"trader_market_daily_stats",
		"idx_market_daily_market_date",
		"idx_market_daily_date",
		"idx_trader_positions_venue_coin",
	} {
		if exists(obj) {
			t.Fatalf("%s must be dropped by down", obj)
		}
	}

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up after down: %v", err)
	}
	if !exists("trader_market_daily_stats") {
		t.Fatal("trader_market_daily_stats must exist after re-up")
	}
}

// TestMigrate_000052_NotificationPreferencesUpDown verifies the notification
// preferences migration: up creates the table, down drops it, re-up restores.
func TestMigrate_000052_NotificationPreferencesUpDown(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	exists := func(name string) bool {
		var ok bool
		if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&ok); err != nil {
			t.Fatalf("check %s: %v", name, err)
		}
		return ok
	}
	if !exists("user_notification_preferences") {
		t.Fatal("user_notification_preferences missing after up")
	}

	// Roll back every migration above 000052 to exercise its down (robust to
	// newer migrations being added).
	steps := fmt.Sprintf("%d", int(expectedVersion(t))-52+1)
	if _, err := RunMigrate(url, []string{"down", steps}); err != nil {
		t.Fatalf("migrate down 000052: %v", err)
	}
	if exists("user_notification_preferences") {
		t.Fatal("user_notification_preferences must be dropped by down")
	}
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up after down: %v", err)
	}
	if !exists("user_notification_preferences") {
		t.Fatal("user_notification_preferences must exist after re-up")
	}
}

// TestMigrate_000053_BackfillFollowGroups verifies that pre-existing orphan
// follows (followed but in no group) are attached to a default "Main" group on
// upgrade, and a user with follows but no group gains one.
func TestMigrate_000053_BackfillFollowGroups(t *testing.T) {
	url := setupMigrateTestDB(t)

	// Stop just before the backfill, then seed legacy (group-less) data.
	if _, err := RunMigrate(url, []string{"goto", "52"}); err != nil {
		t.Fatalf("migrate goto 52: %v", err)
	}

	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	const wallet = "0x00000000000000000000000000000000000000a1"
	if _, err := pool.Exec(ctx, `
		WITH t AS (INSERT INTO tenants (name) VALUES ('backfill-test') RETURNING id),
		     u AS (INSERT INTO users (tenant_id, email, password_hash)
		           SELECT id, 'backfill@example.com', 'x' FROM t RETURNING id),
		     v AS (INSERT INTO venues (code, name, venue_type)
		           VALUES ('bfvenue', 'Backfill Venue', 'PERP_DEX') RETURNING id)
		INSERT INTO trader_follows (user_id, venue_id, wallet_address)
		SELECT u.id, v.id, $1 FROM u, v`, wallet); err != nil {
		t.Fatalf("seed legacy follow: %v", err)
	}

	// Apply the backfill migration.
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up 000053: %v", err)
	}

	var userID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='backfill@example.com'`).Scan(&userID); err != nil {
		t.Fatalf("read seeded user: %v", err)
	}

	var groupName string
	if err := pool.QueryRow(ctx,
		`SELECT name FROM trader_groups WHERE user_id=$1 AND name='Main'`, userID).Scan(&groupName); err != nil {
		t.Fatalf("user should gain a Main group after backfill: %v", err)
	}

	var memberships int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int
		FROM trader_group_members m
		JOIN trader_groups g ON g.id = m.group_id
		WHERE g.user_id = $1 AND m.wallet_address = $2`, userID, wallet).Scan(&memberships); err != nil {
		t.Fatalf("count backfilled memberships: %v", err)
	}
	if memberships != 1 {
		t.Fatalf("orphan follow must be attached to exactly one group, got %d", memberships)
	}

	// Idempotent: re-running the backfill statements changes nothing.
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_group_members (group_id, venue_id, wallet_address, added_at, updated_at)
		SELECT dg.id, f.venue_id, f.wallet_address, NOW(), NOW()
		FROM trader_follows f
		JOIN LATERAL (
			SELECT g.id FROM trader_groups g WHERE g.user_id = f.user_id
			ORDER BY g.created_at ASC, g.id ASC LIMIT 1
		) AS dg ON TRUE
		WHERE NOT EXISTS (
			SELECT 1 FROM trader_group_members m
			JOIN trader_groups g2 ON g2.id = m.group_id
			WHERE g2.user_id = f.user_id AND m.venue_id = f.venue_id AND m.wallet_address = f.wallet_address
		)
		ON CONFLICT (group_id, venue_id, wallet_address) DO NOTHING`); err != nil {
		t.Fatalf("re-run backfill: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int
		FROM trader_group_members m
		JOIN trader_groups g ON g.id = m.group_id
		WHERE g.user_id = $1 AND m.wallet_address = $2`, userID, wallet).Scan(&memberships); err != nil {
		t.Fatalf("count after idempotent re-run: %v", err)
	}
	if memberships != 1 {
		t.Fatalf("backfill must be idempotent, got %d memberships", memberships)
	}
}

// MIG-02: down rolls back the last migration (and older ones), up re-applies
func TestMigrate_Down(t *testing.T) {
	url := setupMigrateTestDB(t)

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	target := expectedVersion(t)

	// Roll back the newest migration (also exercises 000011_reconciliation.down)
	if _, err := RunMigrate(url, []string{"down"}); err != nil {
		t.Fatalf("migrate down 1: %v", err)
	}
	msg, err := RunMigrate(url, []string{"version"})
	if err != nil {
		t.Fatalf("version after down: %v", err)
	}
	want := fmt.Sprintf("version %d (dirty=false)", target-1)
	if msg != want {
		t.Errorf("expected %q after down, got %q", want, msg)
	}

	// Roll back a second step (000011.down.sql must exist for this)
	if _, err := RunMigrate(url, []string{"down", "1"}); err != nil {
		t.Fatalf("migrate down second step: %v", err)
	}
	msg, _ = RunMigrate(url, []string{"version"})
	if want := fmt.Sprintf("version %d (dirty=false)", target-2); msg != want {
		t.Errorf("expected %q after second down, got %q", want, msg)
	}

	// Re-apply to latest
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up after down: %v", err)
	}
	msg, _ = RunMigrate(url, []string{"version"})
	if want := fmt.Sprintf("version %d (dirty=false)", target); msg != want {
		t.Errorf("expected %q after re-up, got %q", want, msg)
	}
}

// TestMigrate_000054_TraderPartitionedRetentionUpDown verifies the partition
// migration: the three trader time-series tables become monthly RANGE parents
// with copied rows, and the down migration restores the original plain shape
// without losing data.
func TestMigrate_000054_TraderPartitionedRetentionUpDown(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"goto", "53"}); err != nil {
		t.Fatalf("migrate goto 53: %v", err)
	}

	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx,
		fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ('mig-054', 'Mig 054', 'PERP_DEX') RETURNING id`).Scan(&venueID); err != nil {
		t.Fatalf("venue: %v", err)
	}
	const wallet = "0x00000000000000000000000000000000000000b1"
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_registry (venue_id, wallet_address, discovery_source)
		VALUES ($1, $2, 'manual')`, venueID, wallet); err != nil {
		t.Fatalf("registry: %v", err)
	}

	now := time.Now().UTC()
	rows := []time.Time{now.AddDate(0, -2, 0), now.AddDate(0, -1, 0), now.Add(-time.Hour)}
	for i, ts := range rows {
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_fill_buffer
				(venue_id, wallet_address, market, exchange_tid, filled_at, side, quantity, price)
			VALUES ($1, $2, 'MIG-054', $3, $4, 'BUY', 1, 2)`,
			venueID, wallet, int64(1000+i), ts); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_wallet_event
				(venue_id, wallet_address, coin, event_type, size_delta, occurred_at, dedup_key)
			VALUES ($1, $2, 'MIG-054', 'position_opened', 1, $3, $4)`,
			venueID, wallet, ts, fmt.Sprintf("mig-dedup-%d", i)); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_trades
				(venue_id, wallet_address, market, side, opened_at, closed_at, volume, pnl, fees, fills)
			VALUES ($1, $2, 'MIG-054', 'LONG', $3, $4, 10, 1, 0.1, 1)`,
			venueID, wallet, ts.Add(-time.Hour), ts); err != nil {
			t.Fatalf("trade %d: %v", i, err)
		}
	}

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up 000054: %v", err)
	}

	tables := []string{"trader_fill_buffer", "trader_wallet_event", "trader_trades"}
	relkind := func(table string) string {
		var kind string
		if err := pool.QueryRow(ctx,
			`SELECT relkind FROM pg_class WHERE oid = to_regclass($1)`, table).Scan(&kind); err != nil {
			t.Fatalf("relkind %s: %v", table, err)
		}
		return kind
	}
	rowCount := func(table string) int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	for _, table := range tables {
		if kind := relkind(table); kind != "p" {
			t.Fatalf("%s must be partitioned after up, got relkind=%s", table, kind)
		}
		var children int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass($1)`, table).Scan(&children); err != nil {
			t.Fatalf("children %s: %v", table, err)
		}
		if children < 3 {
			t.Fatalf("%s needs partitions from 2 months ago through next month, got %d", table, children)
		}
		if n := rowCount(table); n != len(rows) {
			t.Fatalf("%s rows after up = %d, want %d", table, n, len(rows))
		}
	}

	// Down restores plain tables and keeps every row. Roll back everything above
	// 000054 so newer migrations do not shield it.
	steps := fmt.Sprintf("%d", int(expectedVersion(t))-54+1)
	if _, err := RunMigrate(url, []string{"down", steps}); err != nil {
		t.Fatalf("migrate down 000054: %v", err)
	}
	for _, table := range tables {
		if kind := relkind(table); kind != "r" {
			t.Fatalf("%s must be plain after down, got relkind=%s", table, kind)
		}
		var children int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass($1)`, table).Scan(&children); err != nil {
			t.Fatalf("children after down %s: %v", table, err)
		}
		if children != 0 {
			t.Fatalf("%s must have no partitions after down, got %d", table, children)
		}
		if n := rowCount(table); n != len(rows) {
			t.Fatalf("%s rows after down = %d, want %d", table, n, len(rows))
		}
	}

	// Re-up partitions again and preserves the rows.
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up after down: %v", err)
	}
	for _, table := range tables {
		if kind := relkind(table); kind != "p" {
			t.Fatalf("%s must be partitioned after re-up, got relkind=%s", table, kind)
		}
		if n := rowCount(table); n != len(rows) {
			t.Fatalf("%s rows after re-up = %d, want %d", table, n, len(rows))
		}
	}
}

// TestMigrate_000055_FollowGroupMembers verifies that existing memberships
// without a follow are backfilled by migration 000055 (idempotent).
func TestMigrate_000055_FollowGroupMembers(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"goto", "54"}); err != nil {
		t.Fatalf("migrate goto 54: %v", err)
	}

	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx,
		fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	const wallet = "0x00000000000000000000000000000000000000c1"
	if _, err := pool.Exec(ctx, `
		WITH t AS (INSERT INTO tenants (name) VALUES ('mig-055') RETURNING id),
		     u AS (INSERT INTO users (tenant_id, email, password_hash)
		           SELECT id, 'mig055@example.com', 'x' FROM t RETURNING id),
		     v AS (INSERT INTO venues (code, name, venue_type)
		           VALUES ('mig-055', 'Mig 055', 'PERP_DEX') RETURNING id),
		     g AS (INSERT INTO trader_groups (user_id, name)
		           SELECT u.id, 'Main' FROM u RETURNING id)
		INSERT INTO trader_group_members (group_id, venue_id, wallet_address)
		SELECT g.id, v.id, $1 FROM g, v`, wallet); err != nil {
		t.Fatalf("seed membership without follow: %v", err)
	}

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up 000055: %v", err)
	}

	var follows int
	var notify bool
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int, COALESCE(BOOL_OR(f.notify_enabled), FALSE)
		FROM trader_follows f
		JOIN users u ON u.id = f.user_id
		WHERE u.email = 'mig055@example.com' AND f.wallet_address = $1`, wallet).Scan(&follows, &notify); err != nil {
		t.Fatalf("read backfilled follow: %v", err)
	}
	if follows != 1 || !notify {
		t.Fatalf("backfill follow: count=%d notify=%v", follows, notify)
	}

	// Idempotent: re-running the backfill statement keeps a single follow.
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_follows (user_id, venue_id, wallet_address, notify_enabled, created_at, updated_at)
		SELECT g.user_id, m.venue_id, m.wallet_address, TRUE, MIN(m.added_at), NOW()
		FROM trader_group_members m
		JOIN trader_groups g ON g.id = m.group_id
		GROUP BY g.user_id, m.venue_id, m.wallet_address
		ON CONFLICT (user_id, venue_id, wallet_address) DO NOTHING`); err != nil {
		t.Fatalf("re-run backfill: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM trader_follows f
		JOIN users u ON u.id = f.user_id
		WHERE u.email = 'mig055@example.com' AND f.wallet_address = $1`, wallet).Scan(&follows); err != nil {
		t.Fatalf("count after idempotent re-run: %v", err)
	}
	if follows != 1 {
		t.Fatalf("backfill must be idempotent, got %d follows", follows)
	}
}

// TestMigrate_000057_SyncBatchIndexes verifies the scheduler scan/error indexes
// exist after up and are removed by down.
func TestMigrate_000057_SyncBatchIndexes(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx,
		fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	exists := func(name string) bool {
		var ok bool
		if err := pool.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&ok); err != nil {
			t.Fatalf("check %s: %v", name, err)
		}
		return ok
	}
	indexes := []string{
		"idx_trader_sync_state_scan",
		"idx_trader_sync_state_error_due",
	}
	for _, idx := range indexes {
		if !exists(idx) {
			t.Fatalf("%s missing after up", idx)
		}
	}
	var partialPredicate string
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(pg_get_expr(i.indpred, i.indrelid), '')
		FROM pg_index i
		WHERE i.indexrelid = to_regclass('idx_trader_sync_state_error_due')`).Scan(&partialPredicate); err != nil {
		t.Fatalf("read partial predicate: %v", err)
	}
	if !strings.Contains(partialPredicate, "sync_status") || !strings.Contains(partialPredicate, "error") {
		t.Fatalf("error index must be partial on sync_status='error', got %q", partialPredicate)
	}

	steps := fmt.Sprintf("%d", int(expectedVersion(t))-57+1)
	if _, err := RunMigrate(url, []string{"down", steps}); err != nil {
		t.Fatalf("migrate down 000057: %v", err)
	}
	for _, idx := range indexes {
		if exists(idx) {
			t.Fatalf("%s must be dropped by down", idx)
		}
	}

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up after down: %v", err)
	}
	for _, idx := range indexes {
		if !exists(idx) {
			t.Fatalf("%s must exist after re-up", idx)
		}
	}
}

// TestMigrate_000056_EquityPerpSplit verifies the perp equity columns exist
// after up and are removed by down.
func TestMigrate_000056_EquityPerpSplit(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx,
		fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	hasColumn := func(table, column string) bool {
		var ok bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema='public' AND table_name=$1 AND column_name=$2
			)`, table, column).Scan(&ok); err != nil {
			t.Fatalf("column check %s.%s: %v", table, column, err)
		}
		return ok
	}
	for _, c := range []struct{ table, column string }{
		{"trader_equity_daily", "start_equity_perp"},
		{"trader_equity_daily", "end_equity_perp"},
		{"trader_equity_daily", "peak_equity_perp"},
		{"trader_equity_daily", "daily_return_perp"},
		{"trader_equity_intraday", "account_value_perp"},
	} {
		if !hasColumn(c.table, c.column) {
			t.Fatalf("%s.%s missing after up", c.table, c.column)
		}
	}

	steps := fmt.Sprintf("%d", int(expectedVersion(t))-56+1)
	if _, err := RunMigrate(url, []string{"down", steps}); err != nil {
		t.Fatalf("migrate down 000056: %v", err)
	}
	if hasColumn("trader_equity_daily", "end_equity_perp") {
		t.Fatal("end_equity_perp must be dropped by down")
	}
	if hasColumn("trader_equity_intraday", "account_value_perp") {
		t.Fatal("account_value_perp must be dropped by down")
	}

	if _, err := RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up after down: %v", err)
	}
	if !hasColumn("trader_equity_daily", "end_equity_perp") {
		t.Fatal("end_equity_perp must exist after re-up")
	}
}
