//go:build integration

package database

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigrate_000076_LegacyDedupDropUpDown(t *testing.T) {
	url := setupMigrateTestDB(t)
	if _, err := RunMigrate(url, []string{"goto", "75"}); err != nil {
		t.Fatalf("migrate goto 75: %v", err)
	}

	host, port := migrateEnv(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, migrateTestDBName))
	if err != nil {
		t.Fatalf("connect to migrated db: %v", err)
	}
	defer pool.Close()

	// Seed a legacy unique constraint under a drifted name.
	if _, err := pool.Exec(ctx, `ALTER TABLE trader_wallet_event DROP CONSTRAINT IF EXISTS dedup_key_occurred_at_key`); err != nil {
		t.Fatalf("drop existing legacy constraint: %v", err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE trader_wallet_event ADD CONSTRAINT dedup_key_occurred_at_key UNIQUE (dedup_key, occurred_at)`); err != nil {
		t.Fatalf("seed legacy constraint: %v", err)
	}

	hasNamedConstraint := func(name string) bool {
		var ok bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'trader_wallet_event'::regclass AND conname = $1)`,
			name).Scan(&ok); err != nil {
			t.Fatalf("named constraint check %s: %v", name, err)
		}
		return ok
	}

	hasEquivalentConstraint := func() bool {
		var ok bool
		q := `SELECT EXISTS (
			SELECT 1 FROM pg_constraint c
			WHERE c.conrelid = 'trader_wallet_event'::regclass
			  AND c.contype = 'u'
			  AND (
				SELECT array_agg(a.attname ORDER BY a.attname)
				FROM unnest(c.conkey) AS u(attnum)
				JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = u.attnum
			  ) = ARRAY['dedup_key','occurred_at']::name[]
		)`
		if err := pool.QueryRow(ctx, q).Scan(&ok); err != nil {
			t.Fatalf("equivalent constraint check: %v", err)
		}
		return ok
	}

	hashIndexExists := func() bool {
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('trader_wallet_event_dedup_hash_uidx') IS NOT NULL`).Scan(&ok); err != nil {
			t.Fatalf("hash index check: %v", err)
		}
		return ok
	}

	if !hasNamedConstraint("dedup_key_occurred_at_key") {
		t.Fatal("seeded legacy constraint missing")
	}

	// Apply 000076.
	if _, err := RunMigrate(url, []string{"goto", "76"}); err != nil {
		t.Fatalf("migrate goto 76: %v", err)
	}
	if hasEquivalentConstraint() {
		t.Fatal("legacy dedup constraint must be dropped by 000076")
	}
	if !hashIndexExists() {
		t.Fatal("hash index must remain intact after 000076")
	}

	// Down restores the named constraint.
	if _, err := RunMigrate(url, []string{"goto", "75"}); err != nil {
		t.Fatalf("migrate down to 75: %v", err)
	}
	if !hasNamedConstraint("dedup_key_occurred_at_key") {
		t.Fatal("down must recreate dedup_key_occurred_at_key")
	}
	if !hashIndexExists() {
		t.Fatal("hash index must remain intact after down")
	}

	// Re-up is idempotent.
	if _, err := RunMigrate(url, []string{"goto", "76"}); err != nil {
		t.Fatalf("re-up 000076: %v", err)
	}
	if hasNamedConstraint("dedup_key_occurred_at_key") {
		t.Fatal("re-up must drop dedup_key_occurred_at_key")
	}
	if !hashIndexExists() {
		t.Fatal("hash index must remain intact after re-up")
	}
}
