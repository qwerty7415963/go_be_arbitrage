package config

import (
	"os"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	os.Setenv("ARBITRAGE_PORT", "9090")
	os.Setenv("ARBITRAGE_DB_HOST", "db.example.com")
	os.Setenv("ARBITRAGE_DB_NAME", "testdb")
	os.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	defer os.Unsetenv("ARBITRAGE_PORT")
	defer os.Unsetenv("ARBITRAGE_DB_HOST")
	defer os.Unsetenv("ARBITRAGE_DB_NAME")
	defer os.Unsetenv("ARBITRAGE_JWT_SECRET")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Server.Port != 9090 {
		t.Errorf("expected port 9090, got %d", cfg.Server.Port)
	}
	if cfg.Database.Host != "db.example.com" {
		t.Errorf("expected host db.example.com, got %s", cfg.Database.Host)
	}
	if cfg.Database.Name != "testdb" {
		t.Errorf("expected name testdb, got %s", cfg.Database.Name)
	}
	if cfg.Auth.JWTSecret != "0123456789abcdef0123456789abcdef" {
		t.Errorf("expected JWT secret, got empty")
	}
}

func TestLoadDefaults(t *testing.T) {
	os.Unsetenv("ARBITRAGE_PORT")
	os.Unsetenv("ARBITRAGE_DB_HOST")
	os.Unsetenv("ARBITRAGE_DB_NAME")
	os.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	defer os.Unsetenv("ARBITRAGE_JWT_SECRET")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Server.Port != 8080 {
		t.Errorf("expected default port 8080, got %d", cfg.Server.Port)
	}
	if cfg.Server.Host != "0.0.0.0" {
		t.Errorf("expected default host 0.0.0.0, got %s", cfg.Server.Host)
	}
	if cfg.Database.Host != "localhost" {
		t.Errorf("expected default host localhost, got %s", cfg.Database.Host)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     *Config
		wantErr bool
	}{
		{
			name: "valid config",
			cfg: &Config{
				Server: ServerConfig{Port: 8080},
				Database: DatabaseConfig{
					Host: "localhost",
					Name: "testdb",
				},
				Auth: AuthConfig{
					JWTSecret: "0123456789abcdef0123456789abcdef",
				},
			},
			wantErr: false,
		},
		{
			name: "invalid port",
			cfg: &Config{
				Server: ServerConfig{Port: 0},
				Database: DatabaseConfig{
					Host: "localhost",
					Name: "testdb",
				},
				Auth: AuthConfig{
					JWTSecret: "secret",
				},
			},
			wantErr: true,
		},
		{
			name: "missing database host",
			cfg: &Config{
				Server: ServerConfig{Port: 8080},
				Database: DatabaseConfig{
					Host: "",
					Name: "testdb",
				},
				Auth: AuthConfig{
					JWTSecret: "secret",
				},
			},
			wantErr: true,
		},
		{
			name: "missing database name",
			cfg: &Config{
				Server: ServerConfig{Port: 8080},
				Database: DatabaseConfig{
					Host: "localhost",
					Name: "",
				},
				Auth: AuthConfig{
					JWTSecret: "secret",
				},
			},
			wantErr: true,
		},
		{
			name: "missing JWT secret",
			cfg: &Config{
				Server: ServerConfig{Port: 8080},
				Database: DatabaseConfig{
					Host: "localhost",
					Name: "testdb",
				},
				Auth: AuthConfig{
					JWTSecret: "",
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidate_RealtimeAlwaysOn(t *testing.T) {
	base := func() *Config {
		return &Config{
			Server:   ServerConfig{Port: 8080},
			Database: DatabaseConfig{Host: "localhost", Name: "testdb"},
			Auth:     AuthConfig{JWTSecret: "0123456789abcdef0123456789abcdef"},
			Realtime: RealtimeConfig{PriorityWallets: 8, TradesCoinCap: 300},
		}
	}

	good := base()
	if err := good.Validate(); err != nil {
		t.Fatalf("valid realtime config (no flag) rejected: %v", err)
	}
	if good.Realtime.RestConcurrency == 0 || good.Realtime.CoalesceMaxFills == 0 {
		t.Fatal("expected realtime defaults to be applied")
	}

	tooManyPriority := base()
	tooManyPriority.Realtime.PriorityWallets = 10
	if err := tooManyPriority.Validate(); err == nil {
		t.Fatal("expected priority>=10 to fail without a feature flag")
	}

	tooManySubs := base()
	tooManySubs.Realtime.TradesCoinCap = 996
	tooManySubs.Realtime.PriorityWallets = 8
	if err := tooManySubs.Validate(); err == nil {
		t.Fatal("expected N+2P>=1000 to fail without a feature flag")
	}
}

// TestLoad_HLRateBudgetDefaults: contract §4 defaults are applied and safe.
func TestLoad_HLRateBudgetDefaults(t *testing.T) {
	os.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	defer os.Unsetenv("ARBITRAGE_JWT_SECRET")
	for _, k := range []string{
		"HL_BUDGET_ENFORCE", "HL_BUDGET_WEIGHT_PER_MIN", "HL_INTERACTIVE_RESERVE_WEIGHT_PER_MIN",
		"HL_PORTFOLIO_CACHE_TTL", "HL_PORTFOLIO_CACHE_MAX_STALE", "HL_CACHE_MAX_WALLETS",
		"HL_BOOTSTRAP_CACHE_TTL", "HL_WS_MAX_USER_SUBS", "HL_DB_FALLBACK_MAX_AGE",
		"ARBITRAGE_SYNC_FULL_LOOKBACK_HOT", "ARBITRAGE_SYNC_FULL_LOOKBACK_DEFAULT",
		"ARBITRAGE_SYNC_PORTFOLIO_INTERVAL", "ARBITRAGE_SYNC_PORTFOLIO_COLD_INTERVAL",
	} {
		os.Unsetenv(k)
		defer os.Unsetenv(k)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.HLBudgetEnforce || cfg.HLBudgetWeightPerMin != 900 || cfg.HLInteractiveReserveWeightPerMin != 300 {
		t.Fatalf("budget defaults: %+v", cfg)
	}
	if cfg.HLPortfolioCacheTTL != time.Minute || cfg.HLPortfolioCacheMaxStale != 5*time.Minute {
		t.Fatalf("cache defaults: %v/%v", cfg.HLPortfolioCacheTTL, cfg.HLPortfolioCacheMaxStale)
	}
	if cfg.HLCacheMaxWallets != 1024 || cfg.HLBootstrapCacheTTL != time.Minute || cfg.HLWSMaxUserSubs != 10 {
		t.Fatalf("bounds defaults: %+v", cfg)
	}
	if cfg.HLDBFallbackMaxAge != 24*time.Hour {
		t.Fatalf("db fallback default: %v", cfg.HLDBFallbackMaxAge)
	}
	if cfg.SyncFullLookbackHot != 8760*time.Hour || cfg.SyncFullLookbackDefault != 2160*time.Hour {
		t.Fatalf("lookback defaults: %v/%v", cfg.SyncFullLookbackHot, cfg.SyncFullLookbackDefault)
	}
	if cfg.SyncPortfolioInterval != 30*time.Minute || cfg.SyncPortfolioColdInterval != 72*time.Hour {
		t.Fatalf("portfolio cadence defaults: %v/%v", cfg.SyncPortfolioInterval, cfg.SyncPortfolioColdInterval)
	}
}

// TestLoad_HLRateBudgetInvalidFallsBack: out-of-range/invalid values use
// defaults (never crash), and the reserve cannot exceed the total budget.
func TestLoad_HLRateBudgetInvalidFallsBack(t *testing.T) {
	os.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	os.Setenv("HL_BUDGET_WEIGHT_PER_MIN", "100")
	os.Setenv("HL_INTERACTIVE_RESERVE_WEIGHT_PER_MIN", "900")
	os.Setenv("HL_PORTFOLIO_CACHE_TTL", "300s")
	os.Setenv("HL_PORTFOLIO_CACHE_MAX_STALE", "10s")
	os.Setenv("HL_CACHE_MAX_WALLETS", "5")
	os.Setenv("HL_DB_FALLBACK_MAX_AGE", "bogus")
	defer func() {
		for _, k := range []string{
			"ARBITRAGE_JWT_SECRET", "HL_BUDGET_WEIGHT_PER_MIN",
			"HL_INTERACTIVE_RESERVE_WEIGHT_PER_MIN", "HL_PORTFOLIO_CACHE_TTL",
			"HL_PORTFOLIO_CACHE_MAX_STALE", "HL_CACHE_MAX_WALLETS", "HL_DB_FALLBACK_MAX_AGE",
		} {
			os.Unsetenv(k)
		}
	}()
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.HLBudgetWeightPerMin != 100 {
		t.Fatalf("valid total must be kept: %d", cfg.HLBudgetWeightPerMin)
	}
	if cfg.HLInteractiveReserveWeightPerMin != 100 {
		t.Fatalf("reserve must clamp to total: %d", cfg.HLInteractiveReserveWeightPerMin)
	}
	if cfg.HLPortfolioCacheMaxStale < cfg.HLPortfolioCacheTTL {
		t.Fatalf("max stale must be >= ttl: %v < %v", cfg.HLPortfolioCacheMaxStale, cfg.HLPortfolioCacheTTL)
	}
	if cfg.HLCacheMaxWallets != 1024 {
		t.Fatalf("invalid wallets must default: %d", cfg.HLCacheMaxWallets)
	}
	if cfg.HLDBFallbackMaxAge != 24*time.Hour {
		t.Fatalf("invalid max age must default: %v", cfg.HLDBFallbackMaxAge)
	}
}

func TestDSN(t *testing.T) {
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

	expected := "host=localhost port=5432 user=postgres password=secret dbname=testdb sslmode=disable"
	if cfg.DSN() != expected {
		t.Errorf("DSN() = %s, want %s", cfg.DSN(), expected)
	}
}

func TestServerAddr(t *testing.T) {
	cfg := &Config{
		Server: ServerConfig{
			Host: "0.0.0.0",
			Port: 8080,
		},
	}

	expected := "0.0.0.0:8080"
	if cfg.ServerAddr() != expected {
		t.Errorf("ServerAddr() = %s, want %s", cfg.ServerAddr(), expected)
	}
}

func TestGetEnvDuration(t *testing.T) {
	os.Setenv("TEST_DURATION", "5s")
	defer os.Unsetenv("TEST_DURATION")

	dur := getEnvDuration("TEST_DURATION", time.Second)
	if dur != 5*time.Second {
		t.Errorf("expected 5s, got %v", dur)
	}

	dur = getEnvDuration("NONEXISTENT", 10*time.Second)
	if dur != 10*time.Second {
		t.Errorf("expected default 10s, got %v", dur)
	}
}

// TestLoad_RetentionDefaults: D2 retention windows come from config defaults.
func TestLoad_RetentionDefaults(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	for _, k := range []string{
		"ARBITRAGE_RETENTION_FILL_BUFFER", "ARBITRAGE_RETENTION_TRADER_TRADES",
		"ARBITRAGE_RETENTION_WALLET_EVENT", "ARBITRAGE_SYNC_PURGE_RETENTION",
	} {
		t.Setenv(k, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RetentionFillBuffer != 14*24*time.Hour {
		t.Fatalf("fill buffer default = %v", cfg.RetentionFillBuffer)
	}
	if cfg.RetentionTraderTrades != 30*24*time.Hour {
		t.Fatalf("trader trades default = %v", cfg.RetentionTraderTrades)
	}
	if cfg.RetentionWalletEvent != 30*24*time.Hour {
		t.Fatalf("wallet event default = %v", cfg.RetentionWalletEvent)
	}
	if cfg.SyncPurgeRetention != 14*24*time.Hour {
		t.Fatalf("sync purge default = %v", cfg.SyncPurgeRetention)
	}
}

// TestLoad_RetentionOverrides: env values override the retention defaults.
func TestLoad_RetentionOverrides(t *testing.T) {
	t.Setenv("ARBITRAGE_JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ARBITRAGE_RETENTION_FILL_BUFFER", "168h")
	t.Setenv("ARBITRAGE_RETENTION_TRADER_TRADES", "720h")
	t.Setenv("ARBITRAGE_RETENTION_WALLET_EVENT", "480h")
	t.Setenv("ARBITRAGE_SYNC_PURGE_RETENTION", "336h")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RetentionFillBuffer != 7*24*time.Hour {
		t.Fatalf("fill buffer override = %v", cfg.RetentionFillBuffer)
	}
	if cfg.RetentionTraderTrades != 30*24*time.Hour {
		t.Fatalf("trader trades override = %v", cfg.RetentionTraderTrades)
	}
	if cfg.RetentionWalletEvent != 20*24*time.Hour {
		t.Fatalf("wallet event override = %v", cfg.RetentionWalletEvent)
	}
	if cfg.SyncPurgeRetention != 14*24*time.Hour {
		t.Fatalf("sync purge override = %v", cfg.SyncPurgeRetention)
	}
}
