package config

import (
	"testing"
	"time"
)

const db005JWTSecret = "0123456789abcdef0123456789abcdef"

// DB-005 AC4: SyncDrainTimeout default is 10s.
func TestLoad_SyncDrainTimeoutDefaults(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", db005JWTSecret)
	t.Setenv("ARBITRAGE_SYNC_DRAIN_TIMEOUT", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.SyncDrainTimeout != 10*time.Second {
		t.Errorf("SyncDrainTimeout default = %v, want 10s", cfg.SyncDrainTimeout)
	}
}

// DB-005 AC4: ARBITRAGE_SYNC_DRAIN_TIMEOUT overrides the default.
func TestLoad_SyncDrainTimeoutOverride(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", db005JWTSecret)
	t.Setenv("ARBITRAGE_SYNC_DRAIN_TIMEOUT", "3s")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.SyncDrainTimeout != 3*time.Second {
		t.Errorf("SyncDrainTimeout override = %v, want 3s", cfg.SyncDrainTimeout)
	}
}

// DB-005 AC4: invalid or non-positive values fall back to the 10s default.
func TestLoad_SyncDrainTimeoutInvalidFallsBack(t *testing.T) {
	for _, raw := range []string{"0s", "-1s", "bogus", "0", "10"} {
		t.Setenv("ARBITRAGE_JWT_SECRET", db005JWTSecret)
		t.Setenv("ARBITRAGE_SYNC_DRAIN_TIMEOUT", raw)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("env %q: load: %v", raw, err)
		}
		if cfg.SyncDrainTimeout != 10*time.Second {
			t.Errorf("env %q: SyncDrainTimeout = %v, want 10s default", raw, cfg.SyncDrainTimeout)
		}
	}
}
