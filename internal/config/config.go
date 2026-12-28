package config

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Server           ServerConfig   `yaml:"server"`
	Database         DatabaseConfig `yaml:"database"`
	Auth             AuthConfig     `yaml:"auth"`
	Log              LogConfig      `yaml:"log"`
	WS               WSConfig       `yaml:"ws"`
	CORS             CORSConfig     `yaml:"cors"`
	Telegram         TelegramConfig `yaml:"telegram"`
	Realtime         RealtimeConfig `yaml:"realtime"`
	LogoDir          string         `yaml:"logo_dir"`
	LogoRefreshDays  int            `yaml:"logo_refresh_days"`
	LogoNegativeDays int            `yaml:"logo_negative_days"`
	LogoWorkers      int            `yaml:"logo_workers"`
	LogoDevSecretKey string         `yaml:"logo_dev_secret_key"`

	// Security hardening
	AdminHost                  string   `yaml:"admin_host"`
	AdminPort                  int      `yaml:"admin_port"`
	TrustedProxies             []string `yaml:"trusted_proxies"`
	PublicOrigin               string   `yaml:"public_origin"`
	CookieSecure               bool     `yaml:"cookie_secure"`
	CookieName                 string   `yaml:"cookie_name"`
	CookieMaxAge               int      `yaml:"cookie_max_age"`
	CaptchaEnabled             bool     `yaml:"captcha_enabled"`
	TurnstileSecretKey         string   `yaml:"turnstile_secret_key"`
	TurnstileExpectedHostnames []string `yaml:"turnstile_expected_hostnames"`
	BucketProjectorEnabled     bool     `yaml:"bucket_projector_enabled"`

	// Copy trade (paper) pending-signal TTL. The feature flag itself is
	// admin-controlled at runtime via app_settings (copy_trade_enabled).
	CopySignalTTL time.Duration `yaml:"copy_signal_ttl"`

	// Copy trade mark store refresh/persist intervals.
	MarkRefreshInterval time.Duration `yaml:"mark_refresh_interval"`
	MarkPersistInterval time.Duration `yaml:"mark_persist_interval"`

	Cookie  CookieConfig  `yaml:"cookie"`
	Captcha CaptchaConfig `yaml:"captcha"`

	// HLBaseURL optionally overrides the Hyperliquid REST base URL (server
	// -hl-base-url flag). Empty keeps the mainnet default.
	HLBaseURL string `yaml:"hl_base_url"`
	// HLLivePacerFloor overrides the interactive HL client pacer floor
	// (server -hl-live-pacer flag). Zero keeps the 200ms contract default.
	HLLivePacerFloor time.Duration `yaml:"hl_live_pacer_floor"`

	// HL rate budget & data reuse (contract hl-rate-budget v1.0 §4).
	HLBudgetEnforce                  bool          `yaml:"hl_budget_enforce"`
	HLBudgetWeightPerMin             int           `yaml:"hl_budget_weight_per_min"`
	HLInteractiveReserveWeightPerMin int           `yaml:"hl_interactive_reserve_weight_per_min"`
	HLBudgetRedisURL                 string        `yaml:"hl_budget_redis_url"`
	HLPortfolioCacheTTL              time.Duration `yaml:"hl_portfolio_cache_ttl"`
	HLPortfolioCacheMaxStale         time.Duration `yaml:"hl_portfolio_cache_max_stale"`
	HLCacheMaxWallets                int           `yaml:"hl_cache_max_wallets"`
	HLBootstrapCacheTTL              time.Duration `yaml:"hl_bootstrap_cache_ttl"`
	HLWSMaxUserSubs                  int           `yaml:"hl_ws_max_user_subs"`
	HLDBFallbackMaxAge               time.Duration `yaml:"hl_db_fallback_max_age"`
	SyncFullLookbackHot              time.Duration `yaml:"arbitrage_sync_full_lookback_hot"`
	SyncFullLookbackDefault          time.Duration `yaml:"arbitrage_sync_full_lookback_default"`
	SyncPortfolioInterval            time.Duration `yaml:"arbitrage_sync_portfolio_interval"`
	SyncPortfolioColdInterval        time.Duration `yaml:"arbitrage_sync_portfolio_cold_interval"`
	RetentionFillBuffer              time.Duration `yaml:"arbitrage_retention_fill_buffer"`
	RetentionTraderTrades            time.Duration `yaml:"arbitrage_retention_trader_trades"`
	RetentionWalletEvent             time.Duration `yaml:"arbitrage_retention_wallet_event"`
	SyncPurgeRetention               time.Duration `yaml:"arbitrage_sync_purge_retention"`
	SyncDrainTimeout                 time.Duration `yaml:"arbitrage_sync_drain_timeout"`

	// DB-015 metrics snapshot worker.
	MetricsInterval time.Duration `yaml:"metrics_interval"`
	MetricsEnabled  bool          `yaml:"metrics_enabled"`
}

type ServerConfig struct {
	Host           string   `yaml:"host"`
	Port           int      `yaml:"port"`
	Mode           string   `yaml:"mode"`
	AdminHost      string   `yaml:"admin_host"`
	AdminPort      int      `yaml:"admin_port"`
	TrustedProxies []string `yaml:"trusted_proxies"`
}

type DatabaseConfig struct {
	Host             string        `yaml:"host"`
	Port             int           `yaml:"port"`
	User             string        `yaml:"user"`
	Password         string        `yaml:"password"`
	Name             string        `yaml:"name"`
	SSLMode          string        `yaml:"sslmode"`
	MaxOpenConns     int           `yaml:"max_open_conns"`
	MaxIdleConns     int           `yaml:"max_idle_conns"`
	ConnMaxLifetime  time.Duration `yaml:"conn_max_lifetime"`
	ConnMaxIdleTime  time.Duration `yaml:"conn_max_idle_time"`
	StatementTimeout time.Duration `yaml:"statement_timeout"`
	LockTimeout      time.Duration `yaml:"lock_timeout"`
}

type AuthConfig struct {
	JWTSecret         string        `yaml:"jwt_secret"`
	JWTExpiration     time.Duration `yaml:"jwt_expiration"`
	RefreshExpiration time.Duration `yaml:"refresh_expiration"`
	AdminEmail        string        `yaml:"admin_email"`
	AdminPassword     string        `yaml:"admin_password"`
	SIWEDomain        string        `yaml:"siwe_domain"`
	SIWENonceTTL      time.Duration `yaml:"siwe_nonce_ttl"`
	SupportedChains   []int64       `yaml:"supported_chains"`

	// Security hardening
	PublicOrigin               string   `yaml:"public_origin"`
	CookieSecure               bool     `yaml:"cookie_secure"`
	CookieName                 string   `yaml:"cookie_name"`
	CookieMaxAge               int      `yaml:"cookie_max_age"`
	CaptchaEnabled             bool     `yaml:"captcha_enabled"`
	TurnstileSecretKey         string   `yaml:"turnstile_secret_key"`
	TurnstileExpectedHostnames []string `yaml:"turnstile_expected_hostnames"`
	Mode                       string   `yaml:"mode"`
}

type CookieConfig struct {
	Secure bool   `yaml:"secure"`
	Name   string `yaml:"name"`
	MaxAge int    `yaml:"max_age"`
}

type CaptchaConfig struct {
	Enabled                    bool     `yaml:"enabled"`
	TurnstileSecretKey         string   `yaml:"turnstile_secret_key"`
	TurnstileExpectedHostnames []string `yaml:"turnstile_expected_hostnames"`
}

type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

type WSConfig struct {
	ReadBufferSize  int `yaml:"read_buffer_size"`
	WriteBufferSize int `yaml:"write_buffer_size"`
}

type CORSConfig struct {
	AllowOrigins []string `yaml:"allow_origins"`
}

type TelegramConfig struct {
	BotToken     string `yaml:"bot_token"`
	BotUsername  string `yaml:"bot_username"`
	AppPublicURL string `yaml:"app_public_url"`
}

type RealtimeConfig struct {
	PriorityWallets    int           `yaml:"priority_wallets"`
	CoalesceWindow     time.Duration `yaml:"coalesce_window"`
	CoalesceMaxFills   int           `yaml:"coalesce_max_fills"`
	RestConcurrency    int           `yaml:"rest_concurrency"`
	RestWeightBudget   int           `yaml:"rest_weight_budget"`
	FillRestOverlap    time.Duration `yaml:"fill_rest_overlap"`
	WSSubscriptionWarn int           `yaml:"ws_subscription_warn"`
	WSSubscriptionMax  int           `yaml:"ws_subscription_max"`
	TradesCoinCap      int           `yaml:"trades_coin_cap"`
}

func Load() (*Config, error) {
	cfg := &Config{
		Server: ServerConfig{
			Host:           getEnv("ARBITRAGE_HOST", "0.0.0.0"),
			Port:           getEnvInt("ARBITRAGE_PORT", 8080),
			Mode:           getEnv("ARBITRAGE_MODE", "debug"),
			AdminHost:      getEnv("ARBITRAGE_ADMIN_HOST", "0.0.0.0"),
			AdminPort:      getEnvInt("ARBITRAGE_ADMIN_PORT", 8081),
			TrustedProxies: getEnvStringSlice("ARBITRAGE_TRUSTED_PROXIES", nil),
		},
		Database: DatabaseConfig{
			Host:             getEnv("ARBITRAGE_DB_HOST", "localhost"),
			Port:             getEnvInt("ARBITRAGE_DB_PORT", 5432),
			User:             getEnv("ARBITRAGE_DB_USER", "arbitrage"),
			Password:         getEnv("ARBITRAGE_DB_PASSWORD", ""),
			Name:             getEnv("ARBITRAGE_DB_NAME", "arbitrage"),
			SSLMode:          getEnv("ARBITRAGE_DB_SSLMODE", "disable"),
			MaxOpenConns:     getEnvInt("ARBITRAGE_DB_MAX_OPEN_CONNS", 20),
			MaxIdleConns:     getEnvInt("ARBITRAGE_DB_MAX_IDLE_CONNS", 5),
			ConnMaxLifetime:  getEnvDuration("ARBITRAGE_DB_CONN_MAX_LIFETIME", 5*time.Minute),
			ConnMaxIdleTime:  getEnvDurationNonNegative("ARBITRAGE_DB_CONN_MAX_IDLE_TIME", 5*time.Minute),
			StatementTimeout: getEnvDurationNonNegative("ARBITRAGE_DB_STATEMENT_TIMEOUT", 30*time.Second),
			LockTimeout:      getEnvDurationNonNegative("ARBITRAGE_DB_LOCK_TIMEOUT", 10*time.Second),
		},
		Auth: AuthConfig{
			JWTSecret:         getEnv("ARBITRAGE_JWT_SECRET", ""),
			JWTExpiration:     getEnvDuration("ARBITRAGE_JWT_EXPIRATION", 15*time.Minute),
			RefreshExpiration: getEnvDuration("ARBITRAGE_REFRESH_EXPIRATION", 7*24*time.Hour),
			AdminEmail:        getEnv("ARBITRAGE_ADMIN_EMAIL", ""),
			AdminPassword:     getEnv("ARBITRAGE_ADMIN_PASSWORD", ""),
			SIWEDomain:        getEnv("ARBITRAGE_SIWE_DOMAIN", "localhost"),
			SIWENonceTTL:      getEnvDuration("ARBITRAGE_SIWE_NONCE_TTL", 5*time.Minute),
			SupportedChains:   getEnvInt64Slice("ARBITRAGE_SIWE_CHAINS", []int64{1, 42161, 10, 137, 8453}),

			PublicOrigin:               getEnv("ARBITRAGE_PUBLIC_ORIGIN", ""),
			CookieSecure:               getEnvBool("ARBITRAGE_COOKIE_SECURE", false),
			CookieName:                 getEnv("ARBITRAGE_COOKIE_NAME", "__Host-refresh"),
			CookieMaxAge:               getEnvInt("ARBITRAGE_COOKIE_MAX_AGE", 604800),
			CaptchaEnabled:             getEnvBool("ARBITRAGE_CAPTCHA_ENABLED", false),
			TurnstileSecretKey:         getEnv("TURNSTILE_SECRET_KEY", ""),
			TurnstileExpectedHostnames: getEnvStringSlice("TURNSTILE_EXPECTED_HOSTNAMES", nil),
			Mode:                       getEnv("ARBITRAGE_MODE", "debug"),
		},
		CORS: CORSConfig{
			AllowOrigins: getEnvStringSlice("ARBITRAGE_CORS_ORIGINS", []string{"*"}),
		},
		Telegram: TelegramConfig{
			BotToken:     getEnv("TELEGRAM_BOT_TOKEN", ""),
			BotUsername:  getEnv("TELEGRAM_BOT_USERNAME", ""),
			AppPublicURL: getEnv("APP_PUBLIC_URL", "http://localhost:3000"),
		},
		Realtime: RealtimeConfig{
			PriorityWallets:    getEnvInt("ARBITRAGE_REALTIME_PRIORITY_WALLETS", 8),
			CoalesceWindow:     getEnvDuration("ARBITRAGE_REALTIME_COALESCE_WINDOW", time.Second),
			CoalesceMaxFills:   getEnvInt("ARBITRAGE_REALTIME_COALESCE_MAX_FILLS", 50),
			RestConcurrency:    getEnvInt("ARBITRAGE_REALTIME_REST_CONCURRENCY", 2),
			RestWeightBudget:   getEnvInt("ARBITRAGE_REALTIME_REST_WEIGHT_BUDGET", 900),
			FillRestOverlap:    getEnvDuration("ARBITRAGE_REALTIME_FILL_REST_OVERLAP", 2*time.Minute),
			WSSubscriptionWarn: getEnvInt("ARBITRAGE_WS_SUBSCRIPTION_WARN", 900),
			WSSubscriptionMax:  getEnvInt("ARBITRAGE_WS_SUBSCRIPTION_MAX", 1000),
			TradesCoinCap:      getEnvInt("ARBITRAGE_TRADES_COIN_CAP", 300),
		},
		LogoDir:          getEnv("ARBITRAGE_LOGO_DIR", "./data/logos"),
		LogoRefreshDays:  getEnvInt("ARBITRAGE_LOGO_REFRESH_DAYS", 30),
		LogoNegativeDays: getEnvInt("ARBITRAGE_LOGO_NEGATIVE_DAYS", 7),
		LogoWorkers:      getEnvInt("ARBITRAGE_LOGO_WORKERS", 2),
		LogoDevSecretKey: getEnv("LOGO_DEV_SECRET_KEY", ""),

		// Security hardening top-level
		AdminHost:                  getEnv("ARBITRAGE_ADMIN_HOST", "0.0.0.0"),
		AdminPort:                  getEnvInt("ARBITRAGE_ADMIN_PORT", 8081),
		TrustedProxies:             getEnvStringSlice("ARBITRAGE_TRUSTED_PROXIES", nil),
		PublicOrigin:               getEnv("ARBITRAGE_PUBLIC_ORIGIN", ""),
		CookieSecure:               getEnvBool("ARBITRAGE_COOKIE_SECURE", false),
		CookieName:                 getEnv("ARBITRAGE_COOKIE_NAME", "__Host-refresh"),
		CookieMaxAge:               getEnvInt("ARBITRAGE_COOKIE_MAX_AGE", 604800),
		CaptchaEnabled:             getEnvBool("ARBITRAGE_CAPTCHA_ENABLED", false),
		TurnstileSecretKey:         getEnv("TURNSTILE_SECRET_KEY", ""),
		TurnstileExpectedHostnames: getEnvStringSlice("TURNSTILE_EXPECTED_HOSTNAMES", nil),

		Cookie: CookieConfig{
			Secure: getEnvBool("ARBITRAGE_COOKIE_SECURE", false),
			Name:   getEnv("ARBITRAGE_COOKIE_NAME", "__Host-refresh"),
			MaxAge: getEnvInt("ARBITRAGE_COOKIE_MAX_AGE", 604800),
		},
		Captcha: CaptchaConfig{
			Enabled:                    getEnvBool("ARBITRAGE_CAPTCHA_ENABLED", false),
			TurnstileSecretKey:         getEnv("TURNSTILE_SECRET_KEY", ""),
			TurnstileExpectedHostnames: getEnvStringSlice("TURNSTILE_EXPECTED_HOSTNAMES", nil),
		},
		BucketProjectorEnabled:   getEnvBool("ARBITRAGE_BUCKET_PROJECTOR_ENABLED", true),
		CopySignalTTL:            getEnvDurationInRange("COPY_SIGNAL_TTL", 60*time.Second, 5*time.Second, 3600*time.Second),
		MarkRefreshInterval:      getEnvDurationPositive("ARBITRAGE_MARK_REFRESH_INTERVAL", 5*time.Second),
		MarkPersistInterval:      getEnvDurationPositive("ARBITRAGE_MARK_PERSIST_INTERVAL", 30*time.Second),
		HLBudgetEnforce:          getEnvBool("HL_BUDGET_ENFORCE", true),
		HLBudgetWeightPerMin:     getEnvIntInRange("HL_BUDGET_WEIGHT_PER_MIN", 900, 60, 1200),
		HLBudgetRedisURL:         getEnv("HL_BUDGET_REDIS_URL", ""),
		HLPortfolioCacheTTL:      getEnvDurationInRange("HL_PORTFOLIO_CACHE_TTL", 60*time.Second, 10*time.Second, 300*time.Second),
		HLPortfolioCacheMaxStale: getEnvDurationInRange("HL_PORTFOLIO_CACHE_MAX_STALE", 5*time.Minute, 10*time.Second, 30*time.Minute),
		HLCacheMaxWallets:        getEnvIntInRange("HL_CACHE_MAX_WALLETS", 1024, 64, 8192),
		HLBootstrapCacheTTL:      getEnvDurationInRange("HL_BOOTSTRAP_CACHE_TTL", 60*time.Second, 10*time.Second, 300*time.Second),
		// HL caps user-specific WS subscriptions at 10 unique users per IP (docs; mainnet observed 15). Default to the documented safe 10.
		HLWSMaxUserSubs:           getEnvIntInRange("HL_WS_MAX_USER_SUBS", 10, 0, 500),
		HLDBFallbackMaxAge:        getEnvDurationInRange("HL_DB_FALLBACK_MAX_AGE", 24*time.Hour, time.Hour, 168*time.Hour),
		SyncFullLookbackHot:       getEnvDurationInRange("ARBITRAGE_SYNC_FULL_LOOKBACK_HOT", 8760*time.Hour, 720*time.Hour, 8760*time.Hour),
		SyncFullLookbackDefault:   getEnvDurationInRange("ARBITRAGE_SYNC_FULL_LOOKBACK_DEFAULT", 2160*time.Hour, 720*time.Hour, 8760*time.Hour),
		SyncPortfolioInterval:     getEnvDurationInRange("ARBITRAGE_SYNC_PORTFOLIO_INTERVAL", 30*time.Minute, time.Minute, 168*time.Hour),
		SyncPortfolioColdInterval: getEnvDurationInRange("ARBITRAGE_SYNC_PORTFOLIO_COLD_INTERVAL", 72*time.Hour, 24*time.Hour, 336*time.Hour),
		RetentionFillBuffer:       getEnvDuration("ARBITRAGE_RETENTION_FILL_BUFFER", 14*24*time.Hour),
		RetentionTraderTrades:     getEnvDuration("ARBITRAGE_RETENTION_TRADER_TRADES", 30*24*time.Hour),
		RetentionWalletEvent:      getEnvDuration("ARBITRAGE_RETENTION_WALLET_EVENT", 30*24*time.Hour),
		SyncPurgeRetention:        getEnvDuration("ARBITRAGE_SYNC_PURGE_RETENTION", 14*24*time.Hour),
		SyncDrainTimeout:          getEnvDurationPositive("ARBITRAGE_SYNC_DRAIN_TIMEOUT", 10*time.Second),
		MetricsInterval:           getEnvDurationInRange("ARBITRAGE_METRICS_INTERVAL", 60*time.Second, 10*time.Second, time.Hour),
		MetricsEnabled:            getEnvBool("ARBITRAGE_METRICS_ENABLED", true),
		Log: LogConfig{
			Level:  getEnv("ARBITRAGE_LOG_LEVEL", "info"),
			Format: getEnv("ARBITRAGE_LOG_FORMAT", "json"),
		},
		WS: WSConfig{
			ReadBufferSize:  getEnvInt("ARBITRAGE_WS_READ_BUFFER", 1024),
			WriteBufferSize: getEnvInt("ARBITRAGE_WS_WRITE_BUFFER", 1024),
		},
	}

	// Reserve must not exceed the total budget; invalid values fall back to
	// the default (clamped to the configured total).
	reserve := 300
	if raw := os.Getenv("HL_INTERACTIVE_RESERVE_WEIGHT_PER_MIN"); raw != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 && n <= cfg.HLBudgetWeightPerMin {
			reserve = n
		} else {
			log.Printf("config: invalid HL_INTERACTIVE_RESERVE_WEIGHT_PER_MIN=%q; using default %d", raw, reserve)
		}
	}
	if reserve > cfg.HLBudgetWeightPerMin {
		reserve = cfg.HLBudgetWeightPerMin
	}
	cfg.HLInteractiveReserveWeightPerMin = reserve
	// SWR max-stale must be >= the fresh TTL; otherwise fall back to the
	// documented 5m default (still clamped to the TTL).
	if cfg.HLPortfolioCacheMaxStale < cfg.HLPortfolioCacheTTL {
		log.Printf("config: HL_PORTFOLIO_CACHE_MAX_STALE %s < HL_PORTFOLIO_CACHE_TTL %s; using default 5m",
			cfg.HLPortfolioCacheMaxStale, cfg.HLPortfolioCacheTTL)
		cfg.HLPortfolioCacheMaxStale = 5 * time.Minute
	}
	if cfg.HLPortfolioCacheMaxStale < cfg.HLPortfolioCacheTTL {
		cfg.HLPortfolioCacheMaxStale = cfg.HLPortfolioCacheTTL
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// NormalizeHLBaseURL validates an explicit Hyperliquid base URL override and
// trims trailing slashes. An empty string is valid and means "use default".
func NormalizeHLBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid hl base url: %q", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func (c *Config) Validate() error {
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf("invalid server port: %d", c.Server.Port)
	}
	if c.Server.AdminPort < 1 || c.Server.AdminPort > 65535 {
		if c.Server.AdminPort == 0 {
			c.Server.AdminPort = 8081
		} else {
			return fmt.Errorf("invalid admin port: %d", c.Server.AdminPort)
		}
	}
	if c.Server.AdminHost == "" {
		c.Server.AdminHost = "0.0.0.0"
	}
	if c.Database.Host == "" {
		return fmt.Errorf("database host is required")
	}
	if c.Database.Name == "" {
		return fmt.Errorf("database name is required")
	}
	if c.Auth.JWTSecret == "" {
		return fmt.Errorf("JWT secret is required")
	}
	if c.HLBaseURL != "" {
		u, err := NormalizeHLBaseURL(c.HLBaseURL)
		if err != nil {
			return err
		}
		c.HLBaseURL = u
	}
	if c.HLLivePacerFloor == 0 {
		c.HLLivePacerFloor = 200 * time.Millisecond
	}
	if c.HLLivePacerFloor < time.Millisecond || c.HLLivePacerFloor > 10*time.Second {
		return fmt.Errorf("invalid hl live pacer floor: %s (want 1ms..10s)", c.HLLivePacerFloor)
	}
	// secret length
	minSecret := 32
	if c.Server.Mode == "release" {
		minSecret = 64
	}
	if len(c.Auth.JWTSecret) < minSecret {
		return fmt.Errorf("JWT secret too short: need at least %d", minSecret)
	}
	// sync top-level defaults
	if c.AdminHost == "" {
		c.AdminHost = c.Server.AdminHost
	}
	if c.AdminPort == 0 {
		c.AdminPort = c.Server.AdminPort
	}
	if c.TrustedProxies == nil {
		c.TrustedProxies = c.Server.TrustedProxies
	}
	if c.PublicOrigin == "" {
		c.PublicOrigin = c.Auth.PublicOrigin
	}
	if c.CookieName == "" {
		c.CookieName = c.Auth.CookieName
		if c.CookieName == "" {
			c.CookieName = "__Host-refresh"
		}
	}
	if c.CookieMaxAge == 0 {
		c.CookieMaxAge = c.Auth.CookieMaxAge
		if c.CookieMaxAge == 0 {
			c.CookieMaxAge = 604800
		}
	}
	// fail-closed in release
	if c.Server.Mode == "release" {
		if !c.Auth.CookieSecure && !c.CookieSecure && !c.Cookie.Secure {
			return fmt.Errorf("cookie secure required in release")
		}
		if !c.Auth.CaptchaEnabled && !c.CaptchaEnabled && !c.Captcha.Enabled {
			return fmt.Errorf("captcha must be enabled in release")
		}
		if c.Auth.SIWEDomain == "localhost" {
			return fmt.Errorf("SIWE domain must not be localhost in release")
		}
		// CORS wildcard check
		for _, o := range c.CORS.AllowOrigins {
			if o == "*" {
				return fmt.Errorf("CORS wildcard not allowed")
			}
		}
	}
	if c.Telegram.AppPublicURL == "" {
		c.Telegram.AppPublicURL = "http://localhost:3000"
	}
	// sync nested security fields
	c.Server.AdminHost = c.AdminHost
	c.Server.AdminPort = c.AdminPort
	if c.Server.TrustedProxies == nil {
		c.Server.TrustedProxies = c.TrustedProxies
	}
	c.Auth.PublicOrigin = c.PublicOrigin
	c.Auth.CookieSecure = c.CookieSecure || c.Cookie.Secure
	c.Auth.CookieName = c.CookieName
	c.Auth.CookieMaxAge = c.CookieMaxAge
	c.Auth.CaptchaEnabled = c.CaptchaEnabled || c.Captcha.Enabled
	c.Auth.Mode = c.Server.Mode
	if c.Auth.Mode == "" {
		c.Auth.Mode = "debug"
	}
	c.Auth.TurnstileSecretKey = c.TurnstileSecretKey
	if c.Auth.TurnstileSecretKey == "" {
		c.Auth.TurnstileSecretKey = c.Captcha.TurnstileSecretKey
	}
	if c.Captcha.TurnstileSecretKey == "" {
		c.Captcha.TurnstileSecretKey = c.Auth.TurnstileSecretKey
	}
	if c.TurnstileSecretKey == "" {
		c.TurnstileSecretKey = c.Auth.TurnstileSecretKey
	}
	c.Auth.TurnstileExpectedHostnames = c.TurnstileExpectedHostnames
	if c.Auth.TurnstileExpectedHostnames == nil {
		c.Auth.TurnstileExpectedHostnames = c.Captcha.TurnstileExpectedHostnames
	}
	if c.Captcha.TurnstileExpectedHostnames == nil {
		c.Captcha.TurnstileExpectedHostnames = c.Auth.TurnstileExpectedHostnames
	}
	if c.TurnstileExpectedHostnames == nil {
		c.TurnstileExpectedHostnames = c.Auth.TurnstileExpectedHostnames
	}
	c.Cookie.Secure = c.Auth.CookieSecure
	c.Cookie.Name = c.Auth.CookieName
	c.Cookie.MaxAge = c.Auth.CookieMaxAge
	c.Captcha.Enabled = c.Auth.CaptchaEnabled
	if c.Captcha.TurnstileSecretKey == "" {
		c.Captcha.TurnstileSecretKey = c.TurnstileSecretKey
	}
	if c.TurnstileSecretKey == "" {
		c.TurnstileSecretKey = c.Captcha.TurnstileSecretKey
	}
	if c.Captcha.TurnstileExpectedHostnames == nil {
		c.Captcha.TurnstileExpectedHostnames = c.TurnstileExpectedHostnames
	}
	if c.TurnstileExpectedHostnames == nil {
		c.TurnstileExpectedHostnames = c.Captcha.TurnstileExpectedHostnames
	}
	// Realtime validation (contract section 11). Realtime fill notify is
	// always on, so validation always runs. Apply defaults for unset values
	// before validating; explicitly invalid values still fail startup.
	if c.Realtime.PriorityWallets < 0 {
		c.Realtime.PriorityWallets = 0
	}
	if c.Realtime.TradesCoinCap <= 0 {
		c.Realtime.TradesCoinCap = 300
	}
	if c.Realtime.WSSubscriptionWarn <= 0 {
		c.Realtime.WSSubscriptionWarn = 900
	}
	if c.Realtime.WSSubscriptionMax <= 0 {
		c.Realtime.WSSubscriptionMax = 1000
	}
	if c.Realtime.RestConcurrency <= 0 {
		c.Realtime.RestConcurrency = 2
	}
	if c.Realtime.RestWeightBudget <= 0 {
		c.Realtime.RestWeightBudget = 900
	}
	if c.Realtime.CoalesceMaxFills <= 0 {
		c.Realtime.CoalesceMaxFills = 50
	}
	if c.Realtime.CoalesceWindow <= 0 {
		c.Realtime.CoalesceWindow = time.Second
	}
	if c.Realtime.FillRestOverlap <= 0 {
		c.Realtime.FillRestOverlap = 2 * time.Minute
	}
	p := c.Realtime.PriorityWallets
	if p < 0 || p >= 10 {
		return fmt.Errorf("invalid realtime priority wallets: %d", p)
	}
	n := c.Realtime.TradesCoinCap
	if n < 0 {
		return fmt.Errorf("invalid realtime trades coin cap: %d", n)
	}
	total := n + 2*p
	if total >= 1000 {
		return fmt.Errorf("realtime subscription total %d >= 1000", total)
	}
	if c.Realtime.WSSubscriptionWarn >= c.Realtime.WSSubscriptionMax {
		return fmt.Errorf("invalid realtime subscription warn/max: %d/%d", c.Realtime.WSSubscriptionWarn, c.Realtime.WSSubscriptionMax)
	}
	if c.Realtime.WSSubscriptionMax > 1000 {
		return fmt.Errorf("realtime subscription max exceeds 1000: %d", c.Realtime.WSSubscriptionMax)
	}
	if c.Realtime.RestConcurrency < 1 {
		return fmt.Errorf("invalid realtime rest concurrency: %d", c.Realtime.RestConcurrency)
	}
	if c.Realtime.RestWeightBudget < 1 || c.Realtime.RestWeightBudget > 1200 {
		return fmt.Errorf("invalid realtime rest weight budget: %d", c.Realtime.RestWeightBudget)
	}
	if c.Realtime.CoalesceMaxFills < 1 {
		return fmt.Errorf("invalid realtime coalesce max fills: %d", c.Realtime.CoalesceMaxFills)
	}
	return nil
}

func (c *Config) DSN() string {
	return fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		c.Database.Host,
		c.Database.Port,
		c.Database.User,
		c.Database.Password,
		c.Database.Name,
		c.Database.SSLMode,
	)
}

// PostgresURL returns the database connection string as a postgres:// URL
// (required by the golang-migrate postgres driver).
func (c *Config) PostgresURL() string {
	return fmt.Sprintf(
		"postgres://%s:%s@%s:%d/%s?sslmode=%s",
		url.PathEscape(c.Database.User),
		url.QueryEscape(c.Database.Password),
		c.Database.Host,
		c.Database.Port,
		c.Database.Name,
		c.Database.SSLMode,
	)
}

func (c *Config) ServerAddr() string {
	return fmt.Sprintf("%s:%d", c.Server.Host, c.Server.Port)
}

func (c *Config) AdminServerAddr() string {
	host := c.Server.AdminHost
	if host == "" {
		host = c.AdminHost
	}
	if host == "" {
		host = "0.0.0.0"
	}
	port := c.Server.AdminPort
	if port == 0 {
		port = c.AdminPort
	}
	if port == 0 {
		port = 8081
	}
	return fmt.Sprintf("%s:%d", host, port)
}

func getEnvBool(key string, defaultVal bool) bool {
	if val := os.Getenv(key); val != "" {
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return defaultVal
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getEnvInt(key string, defaultVal int) int {
	if val := os.Getenv(key); val != "" {
		if intVal, err := strconv.Atoi(val); err == nil {
			return intVal
		}
	}
	return defaultVal
}

func getEnvDuration(key string, defaultVal time.Duration) time.Duration {
	if val := os.Getenv(key); val != "" {
		if dur, err := time.ParseDuration(val); err == nil {
			return dur
		}
	}
	return defaultVal
}

func getEnvDurationPositive(key string, defaultVal time.Duration) time.Duration {
	if val := os.Getenv(key); val != "" {
		if dur, err := time.ParseDuration(strings.TrimSpace(val)); err == nil && dur > 0 {
			return dur
		}
	}
	return defaultVal
}

// getEnvDurationNonNegative parses a duration env var like getEnvDuration but
// treats negative or unparseable values as invalid, falling back to default.
// A zero duration ("0s") is valid and returned as-is (means disabled).
func getEnvDurationNonNegative(key string, defaultVal time.Duration) time.Duration {
	if val := os.Getenv(key); val != "" {
		if dur, err := time.ParseDuration(strings.TrimSpace(val)); err == nil && dur >= 0 {
			return dur
		}
	}
	return defaultVal
}

// getEnvIntInRange reads an int env var; invalid/out-of-range values fall
// back to the default with a warning (contract §4: never crash).
func getEnvIntInRange(key string, defaultVal, min, max int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return defaultVal
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < min || v > max {
		log.Printf("config: invalid %s=%q (want %d..%d); using default %d", key, raw, min, max, defaultVal)
		return defaultVal
	}
	return v
}

// getEnvDurationInRange reads a duration env var; invalid/out-of-range values
// fall back to the default with a warning.
func getEnvDurationInRange(key string, defaultVal, min, max time.Duration) time.Duration {
	raw := os.Getenv(key)
	if raw == "" {
		return defaultVal
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d < min || d > max {
		log.Printf("config: invalid %s=%q (want %s..%s); using default %s", key, raw, min, max, defaultVal)
		return defaultVal
	}
	return d
}

func getEnvInt64Slice(key string, defaultVal []int64) []int64 {
	if val := os.Getenv(key); val != "" {
		parts := strings.Split(val, ",")
		result := make([]int64, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if id, err := strconv.ParseInt(p, 10, 64); err == nil {
				result = append(result, id)
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return defaultVal
}

func getEnvStringSlice(key string, defaultVal []string) []string {
	if val := os.Getenv(key); val != "" {
		parts := strings.Split(val, ",")
		result := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				result = append(result, p)
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return defaultVal
}
