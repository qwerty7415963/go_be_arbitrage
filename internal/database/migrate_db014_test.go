package database

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/qwerty7415963/go_be_arbitrage/migrations"
)

func TestMigrate_000075_DropTraderFillBufferOld_Content(t *testing.T) {
	up, err := fs.ReadFile(migrations.FS, "000075_drop_trader_fill_buffer_old.up.sql")
	if err != nil {
		t.Fatalf("missing up migration: %v", err)
	}
	upStr := string(up)
	for _, want := range []string{"trader_fill_buffer_old", "DO $$", "DROP TABLE", "to_regclass", "count(*)", "RAISE EXCEPTION"} {
		if !strings.Contains(upStr, want) {
			t.Errorf("up migration missing %q", want)
		}
	}
	if !strings.Contains(upStr, "0") {
		t.Errorf("up migration must guard on 0 rows")
	}

	down, err := fs.ReadFile(migrations.FS, "000075_drop_trader_fill_buffer_old.down.sql")
	if err != nil {
		t.Fatalf("missing down migration: %v", err)
	}
	downStr := strings.ToLower(string(down))
	if !strings.Contains(downStr, "no-op") && !strings.Contains(downStr, "irreversible") {
		t.Errorf("down migration must be a documented no-op")
	}
	if !strings.Contains(downStr, "select 1") {
		t.Errorf("down migration must be a no-op SELECT 1")
	}
}
