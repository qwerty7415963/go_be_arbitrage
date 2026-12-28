package config

import (
	"testing"
	"time"
)

func TestLoad_MarkIntervalsDefaults(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	for _, k := range []string{"ARBITRAGE_MARK_REFRESH_INTERVAL", "ARBITRAGE_MARK_PERSIST_INTERVAL"} {
		t.Setenv(k, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.MarkRefreshInterval != 5*time.Second {
		t.Fatalf("refresh default = %v", cfg.MarkRefreshInterval)
	}
	if cfg.MarkPersistInterval != 30*time.Second {
		t.Fatalf("persist default = %v", cfg.MarkPersistInterval)
	}
}

func TestLoad_MarkIntervalsParsing(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ARBITRAGE_MARK_REFRESH_INTERVAL", "10s")
	t.Setenv("ARBITRAGE_MARK_PERSIST_INTERVAL", "2m")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MarkRefreshInterval != 10*time.Second {
		t.Fatalf("refresh override = %v", cfg.MarkRefreshInterval)
	}
	if cfg.MarkPersistInterval != 2*time.Minute {
		t.Fatalf("persist override = %v", cfg.MarkPersistInterval)
	}

	for _, tc := range []struct {
		key string
	}{
		{"ARBITRAGE_MARK_REFRESH_INTERVAL"},
		{"ARBITRAGE_MARK_PERSIST_INTERVAL"},
	} {
		t.Setenv(tc.key, "bogus")
	}
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MarkRefreshInterval != 5*time.Second {
		t.Fatalf("invalid refresh should default, got %v", cfg.MarkRefreshInterval)
	}
	if cfg.MarkPersistInterval != 30*time.Second {
		t.Fatalf("invalid persist should default, got %v", cfg.MarkPersistInterval)
	}

	t.Setenv("ARBITRAGE_MARK_REFRESH_INTERVAL", "0s")
	t.Setenv("ARBITRAGE_MARK_PERSIST_INTERVAL", "-1s")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MarkRefreshInterval != 5*time.Second {
		t.Fatalf("zero refresh should default, got %v", cfg.MarkRefreshInterval)
	}
	if cfg.MarkPersistInterval != 30*time.Second {
		t.Fatalf("negative persist should default, got %v", cfg.MarkPersistInterval)
	}
}
