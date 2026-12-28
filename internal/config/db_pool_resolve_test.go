package config

import (
	"testing"
	"time"
)

func TestResolveDBPoolSettings(t *testing.T) {
	base := DatabaseConfig{
		MaxOpenConns:    20,
		MaxIdleConns:    5,
		ConnMaxIdleTime: 5 * time.Minute,
		StatementTimeout: 30 * time.Second,
		LockTimeout:     10 * time.Second,
	}

	t.Run("nil/empty stored keeps base", func(t *testing.T) {
		got := ResolveDBPoolSettings(base, nil)
		if got != base {
			t.Fatalf("got %+v want %+v", got, base)
		}
		got = ResolveDBPoolSettings(base, map[string]string{})
		if got != base {
			t.Fatalf("got %+v want %+v", got, base)
		}
	})

	t.Run("overrides all fields", func(t *testing.T) {
		stored := map[string]string{
			"db_max_open_conns":             "7",
			"db_max_idle_conns":             "3",
			"db_conn_max_idle_time_seconds": "120",
			"db_statement_timeout_seconds":  "45",
			"db_lock_timeout_seconds":       "20",
		}
		got := ResolveDBPoolSettings(base, stored)
		if got.MaxOpenConns != 7 || got.MaxIdleConns != 3 {
			t.Fatalf("conns = %d/%d", got.MaxOpenConns, got.MaxIdleConns)
		}
		if got.ConnMaxIdleTime != 120*time.Second {
			t.Fatalf("conn idle = %v", got.ConnMaxIdleTime)
		}
		if got.StatementTimeout != 45*time.Second {
			t.Fatalf("stmt = %v", got.StatementTimeout)
		}
		if got.LockTimeout != 20*time.Second {
			t.Fatalf("lock = %v", got.LockTimeout)
		}
	})

	t.Run("missing keys keep base", func(t *testing.T) {
		stored := map[string]string{
			"db_max_open_conns": "7",
		}
		got := ResolveDBPoolSettings(base, stored)
		if got.MaxOpenConns != 7 {
			t.Fatalf("open = %d", got.MaxOpenConns)
		}
		if got.MaxIdleConns != base.MaxIdleConns ||
			got.ConnMaxIdleTime != base.ConnMaxIdleTime ||
			got.StatementTimeout != base.StatementTimeout ||
			got.LockTimeout != base.LockTimeout {
			t.Fatalf("other fields changed: %+v", got)
		}
	})

	t.Run("invalid values ignored", func(t *testing.T) {
		stored := map[string]string{
			"db_max_open_conns":             "bogus",
			"db_max_idle_conns":             "1000",
			"db_conn_max_idle_time_seconds": "-5",
			"db_statement_timeout_seconds":  "999",
			"db_lock_timeout_seconds":       "999",
		}
		got := ResolveDBPoolSettings(base, stored)
		if got != base {
			t.Fatalf("got %+v want %+v", got, base)
		}
	})

	t.Run("out of range ignored", func(t *testing.T) {
		stored := map[string]string{
			"db_max_open_conns":             "0",
			"db_max_idle_conns":             "101",
			"db_conn_max_idle_time_seconds": "3601",
			"db_statement_timeout_seconds":  "301",
			"db_lock_timeout_seconds":       "121",
		}
		got := ResolveDBPoolSettings(base, stored)
		if got != base {
			t.Fatalf("got %+v want %+v", got, base)
		}
	})

	t.Run("zero timeouts allowed (disable)", func(t *testing.T) {
		stored := map[string]string{
			"db_conn_max_idle_time_seconds": "0",
			"db_statement_timeout_seconds":  "0",
			"db_lock_timeout_seconds":       "0",
		}
		got := ResolveDBPoolSettings(base, stored)
		if got.ConnMaxIdleTime != 0 || got.StatementTimeout != 0 || got.LockTimeout != 0 {
			t.Fatalf("got %+v", got)
		}
		if got.MaxOpenConns != base.MaxOpenConns || got.MaxIdleConns != base.MaxIdleConns {
			t.Fatalf("conns changed: %+v", got)
		}
	})

	t.Run("max_idle greater than effective max_open ignored", func(t *testing.T) {
		stored := map[string]string{
			"db_max_open_conns": "5",
			"db_max_idle_conns": "10",
		}
		got := ResolveDBPoolSettings(base, stored)
		if got.MaxOpenConns != 5 {
			t.Fatalf("open = %d", got.MaxOpenConns)
		}
		if got.MaxIdleConns != base.MaxIdleConns {
			t.Fatalf("idle should keep base, got %d", got.MaxIdleConns)
		}
	})

	t.Run("non-stored base fields preserved", func(t *testing.T) {
		base2 := base
		base2.Host = "db.example.com"
		base2.ConnMaxLifetime = 2 * time.Minute
		stored := map[string]string{"db_max_open_conns": "9"}
		got := ResolveDBPoolSettings(base2, stored)
		if got.Host != base2.Host || got.ConnMaxLifetime != base2.ConnMaxLifetime {
			t.Fatalf("base fields lost: %+v", got)
		}
		if got.MaxOpenConns != 9 {
			t.Fatalf("open = %d", got.MaxOpenConns)
		}
	})
}
