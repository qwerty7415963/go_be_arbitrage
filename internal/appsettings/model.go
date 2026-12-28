package appsettings

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// Setting is one row of app_settings (generic key-value).
type Setting struct {
	Key       string     `json:"key" db:"key"`
	Value     string     `json:"value" db:"value"`
	UpdatedBy *uuid.UUID `json:"updated_by" db:"updated_by"`
	UpdatedAt time.Time  `json:"updated_at" db:"updated_at"`
}

// TelegramSettings is the typed view of Telegram-related settings.
type TelegramSettings struct {
	MaxWalletsPerUser   int `json:"max_wallets_per_user"`
	DigestWindowSeconds int `json:"digest_window_seconds"`
	HFTOrderThreshold   int `json:"hft_order_threshold"`
	HFTHoldSeconds      int `json:"hft_hold_seconds"`
}

// PerpDexSettings is the typed view of the admin-configurable perp dex list.
type PerpDexSettings struct {
	Dexes []string `json:"dexes"`
}

// FeatureFlags is the public feature-flag view consumed by clients.
type FeatureFlags struct {
	CopyTradeEnabled   bool   `json:"copy_trade_enabled"`
	MaintenanceMode    bool   `json:"maintenance_mode"`
	MaintenanceMessage string `json:"maintenance_message"`
}

// AdminSettings is the typed view of all admin-configurable settings.
type AdminSettings struct {
	MaxWalletsPerUser                  int      `json:"max_wallets_per_user"`
	PerpDexes                          []string `json:"perp_dexes"`
	CopyTradeEnabled                   bool     `json:"copy_trade_enabled"`
	OverviewSnapshotIntervalSeconds    int      `json:"overview_snapshot_interval_seconds"`
	TraderSyncHotIntervalSeconds       int      `json:"trader_sync_hot_interval_seconds"`
	TraderPortfolioIntervalSeconds     int      `json:"trader_portfolio_interval_seconds"`
	TraderPortfolioColdIntervalSeconds int      `json:"trader_portfolio_cold_interval_seconds"`
	TraderSyncBatchSize                int      `json:"trader_sync_batch_size"`
	TelegramDigestWindowSeconds        int      `json:"telegram_digest_window_seconds"`
	TelegramHFTOrderThreshold          int      `json:"telegram_hft_order_threshold"`
	TelegramHFTHoldSeconds             int      `json:"telegram_hft_hold_seconds"`
	MaintenanceMode                    bool     `json:"maintenance_mode"`
	MaintenanceMessage                 string   `json:"maintenance_message"`
	DBMaxOpenConns                    int      `json:"db_max_open_conns"`
	DBMaxIdleConns                    int      `json:"db_max_idle_conns"`
	DBConnMaxIdleTimeSeconds          int      `json:"db_conn_max_idle_time_seconds"`
	DBStatementTimeoutSeconds         int      `json:"db_statement_timeout_seconds"`
	DBLockTimeoutSeconds              int      `json:"db_lock_timeout_seconds"`
	DBPoolRestartPending              bool     `json:"db_pool_restart_pending"`
}

const (
	MinMaxWallets                = 1
	MaxMaxWallets                = 1000
	DefaultMaxWallets            = 50
	SettingKeyTelegramMaxWallets = "telegram_max_wallets_per_user"

	SettingKeyPerpDexes = "perp_dexes"
	MaxPerpDexes        = 1000

	// Copy trade feature flag (admin-controlled; no env).
	SettingKeyCopyTradeEnabled = "copy_trade_enabled"
	DefaultCopyTradeEnabled    = false

	// Maintenance mode (admin-controlled; no env).
	SettingKeyMaintenanceMode    = "maintenance_mode"
	DefaultMaintenanceMode       = false
	SettingKeyMaintenanceMessage = "maintenance_message"
	DefaultMaintenanceMessage    = ""
	MaxMaintenanceMessageRunes   = 500

	SettingKeyOverviewSnapshotInterval = "overview_snapshot_interval_seconds"
	DefaultOverviewSnapshotInterval    = 900
	MinOverviewSnapshotInterval        = 300
	MaxOverviewSnapshotInterval        = 3600

	// Trader sync intervals (runtime admin-tunable; no env).
	SettingKeyTraderSyncHotInterval       = "trader_sync_hot_interval_seconds"
	DefaultTraderSyncHotInterval          = 1800
	MinTraderSyncHotInterval              = 60
	MaxTraderSyncHotInterval              = 86400
	SettingKeyTraderPortfolioInterval     = "trader_portfolio_interval_seconds"
	DefaultTraderPortfolioInterval        = 1800
	MinTraderPortfolioInterval            = 60
	MaxTraderPortfolioInterval            = 86400
	SettingKeyTraderPortfolioColdInterval = "trader_portfolio_cold_interval_seconds"
	DefaultTraderPortfolioColdInterval    = 259200
	MinTraderPortfolioColdInterval        = 3600
	MaxTraderPortfolioColdInterval        = 1209600

	SettingKeyTraderSyncBatchSize = "trader_sync_batch_size"
	DefaultTraderSyncBatchSize    = 100
	MinTraderSyncBatchSize        = 10
	MaxTraderSyncBatchSize        = 500

	SettingKeyTelegramDigestWindow      = "telegram_digest_window_seconds"
	DefaultTelegramDigestWindow         = 20
	MinTelegramDigestWindow             = 0
	MaxTelegramDigestWindow             = 3600
	SettingKeyTelegramHFTOrderThreshold = "telegram_hft_order_threshold"
	DefaultTelegramHFTOrderThreshold    = 20
	MinTelegramHFTOrderThreshold        = 1
	MaxTelegramHFTOrderThreshold        = 1000
	SettingKeyTelegramHFTHold           = "telegram_hft_hold_seconds"
	DefaultTelegramHFTHold              = 300
	MinTelegramHFTHold                  = 30
	MaxTelegramHFTHold                  = 86400

	// DB pool/timeout settings (admin-configurable; applied on restart).
	SettingKeyDBMaxOpenConns            = "db_max_open_conns"
	DefaultDBMaxOpenConns              = 20
	MinDBMaxOpenConns                  = 1
	MaxDBMaxOpenConns                  = 100
	SettingKeyDBMaxIdleConns            = "db_max_idle_conns"
	DefaultDBMaxIdleConns              = 5
	MinDBMaxIdleConns                  = 0
	MaxDBMaxIdleConns                  = 100
	SettingKeyDBConnMaxIdleTimeSeconds  = "db_conn_max_idle_time_seconds"
	DefaultDBConnMaxIdleTimeSeconds    = 300
	MinDBConnMaxIdleTimeSeconds        = 0
	MaxDBConnMaxIdleTimeSeconds        = 3600
	SettingKeyDBStatementTimeoutSeconds = "db_statement_timeout_seconds"
	DefaultDBStatementTimeoutSeconds   = 30
	MinDBStatementTimeoutSeconds       = 0
	MaxDBStatementTimeoutSeconds       = 300
	SettingKeyDBLockTimeoutSeconds      = "db_lock_timeout_seconds"
	DefaultDBLockTimeoutSeconds        = 10
	MinDBLockTimeoutSeconds            = 0
	MaxDBLockTimeoutSeconds            = 120
)

// Validate checks Telegram settings ranges.
func (t TelegramSettings) Validate() error {
	if t.MaxWalletsPerUser < MinMaxWallets || t.MaxWalletsPerUser > MaxMaxWallets {
		return domain.NewError(domain.ErrCodeValidation, "max_wallets_per_user must be between 1 and 1000")
	}
	if t.DigestWindowSeconds < MinTelegramDigestWindow || t.DigestWindowSeconds > MaxTelegramDigestWindow {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("digest_window_seconds must be between %d and %d", MinTelegramDigestWindow, MaxTelegramDigestWindow))
	}
	if t.HFTOrderThreshold < MinTelegramHFTOrderThreshold || t.HFTOrderThreshold > MaxTelegramHFTOrderThreshold {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("hft_order_threshold must be between %d and %d", MinTelegramHFTOrderThreshold, MaxTelegramHFTOrderThreshold))
	}
	if t.HFTHoldSeconds < MinTelegramHFTHold || t.HFTHoldSeconds > MaxTelegramHFTHold {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("hft_hold_seconds must be between %d and %d", MinTelegramHFTHold, MaxTelegramHFTHold))
	}
	return nil
}

// Validate checks the overview snapshot interval range.
func (a AdminSettings) Validate() error {
	if a.OverviewSnapshotIntervalSeconds < MinOverviewSnapshotInterval || a.OverviewSnapshotIntervalSeconds > MaxOverviewSnapshotInterval {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("overview_snapshot_interval_seconds must be between %d and %d", MinOverviewSnapshotInterval, MaxOverviewSnapshotInterval))
	}
	if a.MaxWalletsPerUser < MinMaxWallets || a.MaxWalletsPerUser > MaxMaxWallets {
		return domain.NewError(domain.ErrCodeValidation, "max_wallets_per_user must be between 1 and 1000")
	}
	if a.TraderSyncHotIntervalSeconds < MinTraderSyncHotInterval || a.TraderSyncHotIntervalSeconds > MaxTraderSyncHotInterval {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("trader_sync_hot_interval_seconds must be between %d and %d", MinTraderSyncHotInterval, MaxTraderSyncHotInterval))
	}
	if a.TraderPortfolioIntervalSeconds < MinTraderPortfolioInterval || a.TraderPortfolioIntervalSeconds > MaxTraderPortfolioInterval {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("trader_portfolio_interval_seconds must be between %d and %d", MinTraderPortfolioInterval, MaxTraderPortfolioInterval))
	}
	if a.TraderPortfolioColdIntervalSeconds < MinTraderPortfolioColdInterval || a.TraderPortfolioColdIntervalSeconds > MaxTraderPortfolioColdInterval {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("trader_portfolio_cold_interval_seconds must be between %d and %d", MinTraderPortfolioColdInterval, MaxTraderPortfolioColdInterval))
	}
	if a.TraderSyncBatchSize < MinTraderSyncBatchSize || a.TraderSyncBatchSize > MaxTraderSyncBatchSize {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("trader_sync_batch_size must be between %d and %d", MinTraderSyncBatchSize, MaxTraderSyncBatchSize))
	}
	if a.TelegramDigestWindowSeconds < MinTelegramDigestWindow || a.TelegramDigestWindowSeconds > MaxTelegramDigestWindow {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("telegram_digest_window_seconds must be between %d and %d", MinTelegramDigestWindow, MaxTelegramDigestWindow))
	}
	if a.TelegramHFTOrderThreshold < MinTelegramHFTOrderThreshold || a.TelegramHFTOrderThreshold > MaxTelegramHFTOrderThreshold {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("telegram_hft_order_threshold must be between %d and %d", MinTelegramHFTOrderThreshold, MaxTelegramHFTOrderThreshold))
	}
	if a.TelegramHFTHoldSeconds < MinTelegramHFTHold || a.TelegramHFTHoldSeconds > MaxTelegramHFTHold {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("telegram_hft_hold_seconds must be between %d and %d", MinTelegramHFTHold, MaxTelegramHFTHold))
	}
	if utf8.RuneCountInString(strings.TrimSpace(a.MaintenanceMessage)) > MaxMaintenanceMessageRunes {
		return domain.NewError(domain.ErrCodeValidation, "maintenance_message must be at most 500 characters")
	}
	return nil
}

// Validate checks the perp dex list: no duplicates, within cap.
// An empty list is valid and means "default dex only".
func (p PerpDexSettings) Validate() error {
	if len(p.Dexes) > MaxPerpDexes {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("perp_dexes must contain at most %d entries", MaxPerpDexes))
	}
	seen := make(map[string]struct{}, len(p.Dexes))
	for _, d := range p.Dexes {
		d = strings.TrimSpace(d)
		if d == "" {
			return domain.NewError(domain.ErrCodeValidation, "perp dex name must not be empty")
		}
		if _, ok := seen[d]; ok {
			return domain.NewError(domain.ErrCodeValidation, "duplicate perp dex: "+d)
		}
		seen[d] = struct{}{}
	}
	return nil
}
