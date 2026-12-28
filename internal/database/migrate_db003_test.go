package database

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/qwerty7415963/go_be_arbitrage/migrations"
)

func TestMigrate_000076_WalletEventDropLegacyDedupConstraint_Content(t *testing.T) {
	up, err := fs.ReadFile(migrations.FS, "000076_wallet_event_drop_legacy_dedup_constraint.up.sql")
	if err != nil {
		t.Fatalf("missing up migration: %v", err)
	}
	upStr := string(up)
	for _, want := range []string{
		"DO $$",
		"pg_constraint",
		"contype",
		"conkey",
		"pg_attribute",
		"attname",
		"lock_timeout",
		"statement_timeout",
		"pg_sleep",
		"ALTER TABLE trader_wallet_event DROP CONSTRAINT",
		"dedup_key",
		"occurred_at",
		"10",
	} {
		if !strings.Contains(upStr, want) {
			t.Errorf("up migration missing %q", want)
		}
	}

	down, err := fs.ReadFile(migrations.FS, "000076_wallet_event_drop_legacy_dedup_constraint.down.sql")
	if err != nil {
		t.Fatalf("missing down migration: %v", err)
	}
	downStr := string(down)
	for _, want := range []string{
		"DO $$",
		"ADD CONSTRAINT",
		"dedup_key_occurred_at_key",
		"UNIQUE (dedup_key, occurred_at)",
	} {
		if !strings.Contains(downStr, want) {
			t.Errorf("down migration missing %q", want)
		}
	}
}
