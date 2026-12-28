package config

import (
	"strings"
	"testing"
	"time"
)

// TestLoad_DatabasePoolDefaults: DB-004 new defaults and changed conns.
func TestLoad_DatabasePoolDefaults(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	for _, k := range []string{
		"ARBITRAGE_DB_MAX_OPEN_CONNS", "ARBITRAGE_DB_MAX_IDLE_CONNS",
		"ARBITRAGE_DB_CONN_MAX_LIFETIME", "ARBITRAGE_DB_CONN_MAX_IDLE_TIME",
		"ARBITRAGE_DB_STATEMENT_TIMEOUT", "ARBITRAGE_DB_LOCK_TIMEOUT",
	} {
		t.Setenv(k, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Database.MaxOpenConns != 20 {
		t.Errorf("MaxOpenConns default = %d, want 20", cfg.Database.MaxOpenConns)
	}
	if cfg.Database.MaxIdleConns != 5 {
		t.Errorf("MaxIdleConns default = %d, want 5", cfg.Database.MaxIdleConns)
	}
	if cfg.Database.ConnMaxLifetime != 5*time.Minute {
		t.Errorf("ConnMaxLifetime default = %v, want 5m", cfg.Database.ConnMaxLifetime)
	}
	if cfg.Database.ConnMaxIdleTime != 5*time.Minute {
		t.Errorf("ConnMaxIdleTime default = %v, want 5m", cfg.Database.ConnMaxIdleTime)
	}
	if cfg.Database.StatementTimeout != 30*time.Second {
		t.Errorf("StatementTimeout default = %v, want 30s", cfg.Database.StatementTimeout)
	}
	if cfg.Database.LockTimeout != 10*time.Second {
		t.Errorf("LockTimeout default = %v, want 10s", cfg.Database.LockTimeout)
	}
}

func TestLoad_DatabaseConnMaxIdleTimeParsing(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ARBITRAGE_DB_CONN_MAX_IDLE_TIME", "2m")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.ConnMaxIdleTime != 2*time.Minute {
		t.Fatalf("valid override = %v", cfg.Database.ConnMaxIdleTime)
	}

	t.Setenv("ARBITRAGE_DB_CONN_MAX_IDLE_TIME", "0s")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.ConnMaxIdleTime != 0 {
		t.Fatalf("zero should be kept, got %v", cfg.Database.ConnMaxIdleTime)
	}

	t.Setenv("ARBITRAGE_DB_CONN_MAX_IDLE_TIME", "bogus")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.ConnMaxIdleTime != 5*time.Minute {
		t.Fatalf("invalid should default, got %v", cfg.Database.ConnMaxIdleTime)
	}

	t.Setenv("ARBITRAGE_DB_CONN_MAX_IDLE_TIME", "-1s")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.ConnMaxIdleTime != 5*time.Minute {
		t.Fatalf("negative should default, got %v", cfg.Database.ConnMaxIdleTime)
	}
}

func TestLoad_DatabaseStatementTimeoutParsing(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ARBITRAGE_DB_STATEMENT_TIMEOUT", "45s")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.StatementTimeout != 45*time.Second {
		t.Fatalf("valid override = %v", cfg.Database.StatementTimeout)
	}

	t.Setenv("ARBITRAGE_DB_STATEMENT_TIMEOUT", "0s")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.StatementTimeout != 0 {
		t.Fatalf("zero should be kept, got %v", cfg.Database.StatementTimeout)
	}

	t.Setenv("ARBITRAGE_DB_STATEMENT_TIMEOUT", "bogus")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.StatementTimeout != 30*time.Second {
		t.Fatalf("invalid should default, got %v", cfg.Database.StatementTimeout)
	}

	t.Setenv("ARBITRAGE_DB_STATEMENT_TIMEOUT", "-1s")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.StatementTimeout != 30*time.Second {
		t.Fatalf("negative should default, got %v", cfg.Database.StatementTimeout)
	}
}

func TestLoad_DatabaseLockTimeoutParsing(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ARBITRAGE_DB_LOCK_TIMEOUT", "15s")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.LockTimeout != 15*time.Second {
		t.Fatalf("valid override = %v", cfg.Database.LockTimeout)
	}

	t.Setenv("ARBITRAGE_DB_LOCK_TIMEOUT", "0s")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.LockTimeout != 0 {
		t.Fatalf("zero should be kept, got %v", cfg.Database.LockTimeout)
	}

	t.Setenv("ARBITRAGE_DB_LOCK_TIMEOUT", "bogus")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.LockTimeout != 10*time.Second {
		t.Fatalf("invalid should default, got %v", cfg.Database.LockTimeout)
	}

	t.Setenv("ARBITRAGE_DB_LOCK_TIMEOUT", "-1s")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.LockTimeout != 10*time.Second {
		t.Fatalf("negative should default, got %v", cfg.Database.LockTimeout)
	}
}

func TestDSN_NoTimeoutParams(t *testing.T) {
	cfg := &Config{
		Database: DatabaseConfig{
			Host:     "localhost",
			Port:     5432,
			User:     "postgres",
			Password: "secret",
			Name:     "testdb",
			SSLMode:  "disable",
		},
	}
	dsn := cfg.DSN()
	for _, bad := range []string{"statement_timeout", "lock_timeout", "idle_in_transaction"} {
		if strings.Contains(dsn, bad) {
			t.Errorf("DSN contains %q: %s", bad, dsn)
		}
	}
}


