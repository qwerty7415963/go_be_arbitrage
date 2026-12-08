package appsettings

import (
	"fmt"
	"strings"
	"time"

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
	MaxWalletsPerUser int `json:"max_wallets_per_user"`
}

// PerpDexSettings is the typed view of the admin-configurable perp dex list.
type PerpDexSettings struct {
	Dexes []string `json:"dexes"`
}

// AdminSettings is the typed view of all admin-configurable settings.
type AdminSettings struct {
	MaxWalletsPerUser                  int      `json:"max_wallets_per_user"`
	PerpDexes                          []string `json:"perp_dexes"`
	OverviewSnapshotIntervalSeconds    int      `json:"overview_snapshot_interval_seconds"`
	TraderSyncHotIntervalSeconds       int      `json:"trader_sync_hot_interval_seconds"`
	TraderPortfolioIntervalSeconds     int      `json:"trader_portfolio_interval_seconds"`
	TraderPortfolioColdIntervalSeconds int      `json:"trader_portfolio_cold_interval_seconds"`
	TraderSyncBatchSize                int      `json:"trader_sync_batch_size"`
}

const (
	MinMaxWallets                = 1
	MaxMaxWallets                = 1000
	DefaultMaxWallets            = 50
	SettingKeyTelegramMaxWallets = "telegram_max_wallets_per_user"

	SettingKeyPerpDexes = "perp_dexes"
	MaxPerpDexes        = 1000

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
)

// Validate checks range 1..1000.
func (t TelegramSettings) Validate() error {
	if t.MaxWalletsPerUser < MinMaxWallets || t.MaxWalletsPerUser > MaxMaxWallets {
		return domain.NewError(domain.ErrCodeValidation, "max_wallets_per_user must be between 1 and 1000")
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
