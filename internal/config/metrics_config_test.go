package config

import (
	"testing"
	"time"
)

func TestLoad_MetricsDefaults(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ARBITRAGE_METRICS_INTERVAL", "")
	t.Setenv("ARBITRAGE_METRICS_ENABLED", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.MetricsInterval != 60*time.Second {
		t.Errorf("MetricsInterval default = %v want 60s", cfg.MetricsInterval)
	}
	if !cfg.MetricsEnabled {
		t.Errorf("MetricsEnabled default = false want true")
	}
}

func TestLoad_MetricsOverrides(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")

	cases := []struct {
		raw  string
		want time.Duration
	}{
		{"5m", 5 * time.Minute},
		{"10s", 10 * time.Second}, // lower bound inclusive
		{"1h", time.Hour},         // upper bound inclusive
	}
	for _, tc := range cases {
		t.Setenv("ARBITRAGE_METRICS_INTERVAL", tc.raw)
		t.Setenv("ARBITRAGE_METRICS_ENABLED", "false")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load(%q): %v", tc.raw, err)
		}
		if cfg.MetricsInterval != tc.want {
			t.Errorf("MetricsInterval(%q) = %v want %v", tc.raw, cfg.MetricsInterval, tc.want)
		}
		if cfg.MetricsEnabled {
			t.Errorf("MetricsEnabled(\"false\") = true want false")
		}
	}

	// Explicit truthy values enable metrics.
	for _, raw := range []string{"1", "true", "yes", "on"} {
		t.Setenv("ARBITRAGE_METRICS_ENABLED", raw)
		t.Setenv("ARBITRAGE_METRICS_INTERVAL", "2m")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load(%q): %v", raw, err)
		}
		if !cfg.MetricsEnabled {
			t.Errorf("MetricsEnabled(%q) = false want true", raw)
		}
		if cfg.MetricsInterval != 2*time.Minute {
			t.Errorf("MetricsInterval = %v want 2m", cfg.MetricsInterval)
		}
	}
}

func TestLoad_MetricsInvalidFallsBack(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")

	invalidDurations := []string{"bogus", "0s", "5s", "-30s", "61m", "2h", "90m"}
	for _, raw := range invalidDurations {
		t.Setenv("ARBITRAGE_METRICS_INTERVAL", raw)
		t.Setenv("ARBITRAGE_METRICS_ENABLED", "")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load(%q): %v", raw, err)
		}
		if cfg.MetricsInterval != 60*time.Second {
			t.Errorf("MetricsInterval(%q) = %v want fallback 60s", raw, cfg.MetricsInterval)
		}
	}

	// Unparseable boolean falls back to default true; "0"/"false"/"off" disable.
	for _, raw := range []string{"notabool", "maybe"} {
		t.Setenv("ARBITRAGE_METRICS_ENABLED", raw)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load(%q): %v", raw, err)
		}
		if !cfg.MetricsEnabled {
			t.Errorf("MetricsEnabled(%q) = false want fallback true", raw)
		}
	}
	for _, raw := range []string{"0", "false", "no", "off"} {
		t.Setenv("ARBITRAGE_METRICS_ENABLED", raw)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load(%q): %v", raw, err)
		}
		if cfg.MetricsEnabled {
			t.Errorf("MetricsEnabled(%q) = true want false", raw)
		}
	}
}
