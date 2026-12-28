package appsettings

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/logger"
)

// PerpDexFetcher is the seam used to validate configured perp dex names.
type PerpDexFetcher interface {
	FetchPerpDexs(ctx context.Context) ([]string, error)
}

type Service struct {
	repo RepositoryInterface
	log  *logger.Logger

	// optional fetcher used to validate configured perp dexes.
	perpDexFetcher PerpDexFetcher

	mu       sync.Mutex
	cacheVal int
	cacheAt  time.Time
	cacheTTL time.Duration

	perpCacheVal []string
	perpCacheAt  time.Time
	perpCacheTTL time.Duration

	overviewCacheVal int
	overviewCacheAt  time.Time
	overviewCacheTTL time.Duration

	copyTradeCacheVal bool
	copyTradeCacheAt  time.Time
	copyTradeCacheTTL time.Duration

	maintenanceModeCacheVal bool
	maintenanceModeCacheAt  time.Time
	maintenanceModeCacheTTL time.Duration

	maintenanceMessageCacheVal string
	maintenanceMessageCacheAt  time.Time
	maintenanceMessageCacheTTL time.Duration

	// dbPoolRestartPending tracks whether DB pool settings changed since
	// startup and require a restart to take effect.
	dbPoolRestartPending bool

	// onUpdate callbacks run after a successful admin settings update so
	// runtime consumers can apply changes without a restart.
	onUpdate []func(AdminSettings)
}

// WithOnUpdate registers a callback invoked after settings updates succeed.
func (s *Service) WithOnUpdate(fn func(AdminSettings)) *Service {
	if fn != nil {
		s.onUpdate = append(s.onUpdate, fn)
	}
	return s
}

func (s *Service) triggerUpdate(ctx context.Context) {
	if len(s.onUpdate) == 0 {
		return
	}
	settings, err := s.GetAdminSettings(ctx)
	if err != nil {
		return
	}
	for _, fn := range s.onUpdate {
		fn(settings)
	}
}

func NewService(repo RepositoryInterface, loggers ...*logger.Logger) *Service {
	s := &Service{
		repo:             repo,
		cacheTTL:         5 * time.Minute,
		cacheVal:         DefaultMaxWallets,
		perpCacheTTL:     5 * time.Minute,
		perpCacheVal:     []string{"xyz"},
		overviewCacheTTL: 5 * time.Minute,
		overviewCacheVal: DefaultOverviewSnapshotInterval,

		copyTradeCacheTTL: 30 * time.Second,
		copyTradeCacheVal: DefaultCopyTradeEnabled,

		maintenanceModeCacheTTL:    5 * time.Second,
		maintenanceModeCacheVal:    DefaultMaintenanceMode,
		maintenanceMessageCacheTTL: 5 * time.Second,
		maintenanceMessageCacheVal: DefaultMaintenanceMessage,
	}
	if len(loggers) > 0 {
		s.log = loggers[0]
	}
	return s
}

// WithPerpDexFetcher attaches a fetcher used to validate configured perp dexes.
func (s *Service) WithPerpDexFetcher(f PerpDexFetcher) *Service {
	s.perpDexFetcher = f
	return s
}

// WithOnDemand is an alias for WithPerpDexFetcher, matching the trader naming.
func (s *Service) WithOnDemand(f PerpDexFetcher) *Service {
	return s.WithPerpDexFetcher(f)
}

func (s *Service) logWarn(msg string, args ...any) {
	if s.log != nil {
		s.log.Warn(msg, args...)
	} else {
		_ = msg
	}
}

func (s *Service) MaxWalletsPerUser(ctx context.Context) (int, error) {
	s.mu.Lock()
	if !s.cacheAt.IsZero() && time.Since(s.cacheAt) < s.cacheTTL {
		v := s.cacheVal
		s.mu.Unlock()
		return v, nil
	}
	s.mu.Unlock()

	raw, err := s.repo.Get(ctx, SettingKeyTelegramMaxWallets)
	if err != nil {
		s.logWarn("appsettings: failed to read max wallets, falling back to default", "error", err)
		s.mu.Lock()
		s.cacheVal = DefaultMaxWallets
		s.cacheAt = time.Now()
		s.mu.Unlock()
		return DefaultMaxWallets, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < MinMaxWallets || v > MaxMaxWallets {
		s.logWarn("appsettings: invalid max wallets value, falling back to default", "value", raw)
		s.mu.Lock()
		s.cacheVal = DefaultMaxWallets
		s.cacheAt = time.Now()
		s.mu.Unlock()
		return DefaultMaxWallets, nil
	}
	s.mu.Lock()
	s.cacheVal = v
	s.cacheAt = time.Now()
	s.mu.Unlock()
	return v, nil
}

func (s *Service) TelegramDigestWindow(ctx context.Context) (time.Duration, error) {
	v := s.intSetting(ctx, SettingKeyTelegramDigestWindow, DefaultTelegramDigestWindow, MinTelegramDigestWindow, MaxTelegramDigestWindow)
	return time.Duration(v) * time.Second, nil
}

func (s *Service) SetTelegramDigestWindow(ctx context.Context, seconds int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyTelegramDigestWindow, seconds, MinTelegramDigestWindow, MaxTelegramDigestWindow, userID, "digest_window_seconds")
}

func (s *Service) TelegramHFTOrderThreshold(ctx context.Context) (int, error) {
	return s.intSetting(ctx, SettingKeyTelegramHFTOrderThreshold, DefaultTelegramHFTOrderThreshold, MinTelegramHFTOrderThreshold, MaxTelegramHFTOrderThreshold), nil
}

func (s *Service) SetTelegramHFTOrderThreshold(ctx context.Context, value int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyTelegramHFTOrderThreshold, value, MinTelegramHFTOrderThreshold, MaxTelegramHFTOrderThreshold, userID, "hft_order_threshold")
}

func (s *Service) TelegramHFTHold(ctx context.Context) (time.Duration, error) {
	v := s.intSetting(ctx, SettingKeyTelegramHFTHold, DefaultTelegramHFTHold, MinTelegramHFTHold, MaxTelegramHFTHold)
	return time.Duration(v) * time.Second, nil
}

func (s *Service) SetTelegramHFTHold(ctx context.Context, seconds int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyTelegramHFTHold, seconds, MinTelegramHFTHold, MaxTelegramHFTHold, userID, "hft_hold_seconds")
}

func (s *Service) GetTelegramSettings() (TelegramSettings, error) {
	ctx := context.Background()
	maxWallets, _ := s.MaxWalletsPerUser(ctx)
	window, _ := s.TelegramDigestWindow(ctx)
	threshold, _ := s.TelegramHFTOrderThreshold(ctx)
	hold, _ := s.TelegramHFTHold(ctx)
	return TelegramSettings{
		MaxWalletsPerUser:   maxWallets,
		DigestWindowSeconds: int(window.Seconds()),
		HFTOrderThreshold:   threshold,
		HFTHoldSeconds:      int(hold.Seconds()),
	}, nil
}

// SetTelegramSettings applies partial Telegram settings and notifies runtime
// consumers immediately.
func (s *Service) SetTelegramSettings(ctx context.Context, req updateSettingsRequest, userID uuid.UUID) error {
	if req.MaxWalletsPerUser != nil {
		if err := s.SetMaxWalletsPerUser(ctx, *req.MaxWalletsPerUser, userID); err != nil {
			return err
		}
	}
	if req.DigestWindowSeconds != nil {
		if err := s.SetTelegramDigestWindow(ctx, *req.DigestWindowSeconds, userID); err != nil {
			return err
		}
	}
	if req.HFTOrderThreshold != nil {
		if err := s.SetTelegramHFTOrderThreshold(ctx, *req.HFTOrderThreshold, userID); err != nil {
			return err
		}
	}
	if req.HFTHoldSeconds != nil {
		if err := s.SetTelegramHFTHold(ctx, *req.HFTHoldSeconds, userID); err != nil {
			return err
		}
	}
	s.triggerUpdate(ctx)
	return nil
}

func (s *Service) SetMaxWalletsPerUser(ctx context.Context, value int, userID uuid.UUID) error {
	if value < MinMaxWallets || value > MaxMaxWallets {
		return domain.NewError(domain.ErrCodeValidation, "max_wallets_per_user must be between 1 and 1000")
	}
	if err := s.repo.Set(ctx, SettingKeyTelegramMaxWallets, strconv.Itoa(value), &userID); err != nil {
		return fmt.Errorf("persist setting: %w", err)
	}
	// invalidate cache
	s.mu.Lock()
	s.cacheAt = time.Time{}
	s.mu.Unlock()
	return nil
}

func parsePerpDexes(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{}
	}
	if strings.HasPrefix(raw, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(raw), &arr); err == nil {
			out := make([]string, 0, len(arr))
			for _, d := range arr {
				d = strings.TrimSpace(d)
				if d != "" {
					out = append(out, d)
				}
			}
			if out == nil {
				out = []string{}
			}
			return out
		}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func serializePerpDexes(dexes []string) string {
	return strings.Join(dexes, ",")
}

func (s *Service) GetPerpDexes(ctx context.Context) ([]string, error) {
	s.mu.Lock()
	if !s.perpCacheAt.IsZero() && time.Since(s.perpCacheAt) < s.perpCacheTTL {
		out := append([]string(nil), s.perpCacheVal...)
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()

	raw, err := s.repo.Get(ctx, SettingKeyPerpDexes)
	if err != nil {
		s.logWarn("appsettings: failed to read perp dexes, falling back to default", "error", err)
		s.mu.Lock()
		s.perpCacheVal = []string{"xyz"}
		s.perpCacheAt = time.Now()
		s.mu.Unlock()
		return []string{"xyz"}, nil
	}
	dexes := parsePerpDexes(raw)
	s.mu.Lock()
	s.perpCacheVal = append([]string(nil), dexes...)
	s.perpCacheAt = time.Now()
	s.mu.Unlock()
	return dexes, nil
}

func (s *Service) SetPerpDexes(ctx context.Context, dexes []string, userID uuid.UUID) error {
	ps := PerpDexSettings{Dexes: dexes}
	if err := ps.Validate(); err != nil {
		return err
	}
	// known validation
	if s.perpDexFetcher != nil {
		known, err := s.perpDexFetcher.FetchPerpDexs(ctx)
		if err != nil {
			return fmt.Errorf("fetch perp dexes: %w", err)
		}
		knownSet := make(map[string]struct{}, len(known))
		for _, k := range known {
			knownSet[strings.TrimSpace(k)] = struct{}{}
		}
		for _, d := range dexes {
			if _, ok := knownSet[strings.TrimSpace(d)]; !ok {
				return domain.NewError(domain.ErrCodeValidation, "unknown perp dex: "+d)
			}
		}
	}
	if err := s.repo.Set(ctx, SettingKeyPerpDexes, serializePerpDexes(dexes), &userID); err != nil {
		return fmt.Errorf("persist setting: %w", err)
	}
	s.mu.Lock()
	s.perpCacheAt = time.Time{}
	s.mu.Unlock()
	return nil
}

// CopyTradeEnabled reports whether the copy-trade feature is enabled. The
// value is cached briefly so per-request gating middleware does not hit the DB
// on every call.
func (s *Service) CopyTradeEnabled(ctx context.Context) bool {
	s.mu.Lock()
	if !s.copyTradeCacheAt.IsZero() && time.Since(s.copyTradeCacheAt) < s.copyTradeCacheTTL {
		v := s.copyTradeCacheVal
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()

	raw, err := s.repo.Get(ctx, SettingKeyCopyTradeEnabled)
	if err != nil {
		s.logWarn("appsettings: failed to read copy_trade_enabled, falling back to default", "error", err)
		s.storeCopyTradeEnabled(DefaultCopyTradeEnabled)
		return DefaultCopyTradeEnabled
	}
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		s.logWarn("appsettings: invalid copy_trade_enabled value, falling back to default", "value", raw)
		s.storeCopyTradeEnabled(DefaultCopyTradeEnabled)
		return DefaultCopyTradeEnabled
	}
	s.storeCopyTradeEnabled(v)
	return v
}

func (s *Service) storeCopyTradeEnabled(value bool) {
	s.mu.Lock()
	s.copyTradeCacheVal = value
	s.copyTradeCacheAt = time.Now()
	s.mu.Unlock()
}

// SetCopyTradeEnabled persists the flag and primes the local cache.
func (s *Service) SetCopyTradeEnabled(ctx context.Context, value bool, userID uuid.UUID) error {
	if err := s.repo.Set(ctx, SettingKeyCopyTradeEnabled, strconv.FormatBool(value), &userID); err != nil {
		return fmt.Errorf("persist setting: %w", err)
	}
	s.storeCopyTradeEnabled(value)
	return nil
}

// MaintenanceEnabled reports whether maintenance mode is enabled, falling
// back to the default when the row is missing or unreadable. The value is
// cached briefly to keep the public features endpoint cheap.
func (s *Service) MaintenanceEnabled(ctx context.Context) bool {
	s.mu.Lock()
	if !s.maintenanceModeCacheAt.IsZero() && time.Since(s.maintenanceModeCacheAt) < s.maintenanceModeCacheTTL {
		v := s.maintenanceModeCacheVal
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()

	raw, err := s.repo.Get(ctx, SettingKeyMaintenanceMode)
	if err != nil {
		s.logWarn("appsettings: failed to read maintenance_mode, falling back to default", "error", err)
		s.storeMaintenanceMode(DefaultMaintenanceMode)
		return DefaultMaintenanceMode
	}
	v, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		s.logWarn("appsettings: invalid maintenance_mode value, falling back to default", "value", raw)
		s.storeMaintenanceMode(DefaultMaintenanceMode)
		return DefaultMaintenanceMode
	}
	s.storeMaintenanceMode(v)
	return v
}

func (s *Service) storeMaintenanceMode(value bool) {
	s.mu.Lock()
	s.maintenanceModeCacheVal = value
	s.maintenanceModeCacheAt = time.Now()
	s.mu.Unlock()
}

// SetMaintenanceEnabled persists the flag and primes the local cache so the
// same process observes the new value immediately.
func (s *Service) SetMaintenanceEnabled(ctx context.Context, value bool, userID uuid.UUID) error {
	if err := s.repo.Set(ctx, SettingKeyMaintenanceMode, strconv.FormatBool(value), &userID); err != nil {
		return fmt.Errorf("persist setting: %w", err)
	}
	s.storeMaintenanceMode(value)
	return nil
}

// MaintenanceMessage returns the admin-configured maintenance message,
// falling back to the default when the row is missing or unreadable.
func (s *Service) MaintenanceMessage(ctx context.Context) string {
	s.mu.Lock()
	if !s.maintenanceMessageCacheAt.IsZero() && time.Since(s.maintenanceMessageCacheAt) < s.maintenanceMessageCacheTTL {
		v := s.maintenanceMessageCacheVal
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()

	raw, err := s.repo.Get(ctx, SettingKeyMaintenanceMessage)
	if err != nil {
		s.logWarn("appsettings: failed to read maintenance_message, falling back to default", "error", err)
		s.storeMaintenanceMessage(DefaultMaintenanceMessage)
		return DefaultMaintenanceMessage
	}
	v := strings.TrimSpace(raw)
	s.storeMaintenanceMessage(v)
	return v
}

func (s *Service) storeMaintenanceMessage(value string) {
	s.mu.Lock()
	s.maintenanceMessageCacheVal = value
	s.maintenanceMessageCacheAt = time.Now()
	s.mu.Unlock()
}

// SetMaintenanceMessage persists the trimmed message and primes the local
// cache. Messages longer than 500 Unicode code points are rejected.
func (s *Service) SetMaintenanceMessage(ctx context.Context, message string, userID uuid.UUID) error {
	trimmed := strings.TrimSpace(message)
	if utf8.RuneCountInString(trimmed) > MaxMaintenanceMessageRunes {
		return domain.NewError(domain.ErrCodeValidation, "maintenance_message must be at most 500 characters")
	}
	if err := s.repo.Set(ctx, SettingKeyMaintenanceMessage, trimmed, &userID); err != nil {
		return fmt.Errorf("persist setting: %w", err)
	}
	s.storeMaintenanceMessage(trimmed)
	return nil
}

// GetFeatureFlags returns the public feature-flag view.
func (s *Service) GetFeatureFlags(ctx context.Context) FeatureFlags {
	return FeatureFlags{
		CopyTradeEnabled:   s.CopyTradeEnabled(ctx),
		MaintenanceMode:    s.MaintenanceEnabled(ctx),
		MaintenanceMessage: s.MaintenanceMessage(ctx),
	}
}

// OverviewSnapshotInterval returns the configured interval.
func (s *Service) OverviewSnapshotInterval(ctx context.Context) (time.Duration, error) {
	s.mu.Lock()
	if !s.overviewCacheAt.IsZero() && time.Since(s.overviewCacheAt) < s.overviewCacheTTL {
		v := s.overviewCacheVal
		s.mu.Unlock()
		return time.Duration(v) * time.Second, nil
	}
	s.mu.Unlock()

	raw, err := s.repo.Get(ctx, SettingKeyOverviewSnapshotInterval)
	if err != nil {
		s.logWarn("appsettings: failed to read overview snapshot interval, falling back to default", "error", err)
		s.mu.Lock()
		s.overviewCacheVal = DefaultOverviewSnapshotInterval
		s.overviewCacheAt = time.Now()
		s.mu.Unlock()
		return time.Duration(DefaultOverviewSnapshotInterval) * time.Second, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < MinOverviewSnapshotInterval || v > MaxOverviewSnapshotInterval {
		s.logWarn("appsettings: invalid overview snapshot interval, falling back to default", "value", raw)
		s.mu.Lock()
		s.overviewCacheVal = DefaultOverviewSnapshotInterval
		s.overviewCacheAt = time.Now()
		s.mu.Unlock()
		return time.Duration(DefaultOverviewSnapshotInterval) * time.Second, nil
	}
	s.mu.Lock()
	s.overviewCacheVal = v
	s.overviewCacheAt = time.Now()
	s.mu.Unlock()
	return time.Duration(v) * time.Second, nil
}

// SetOverviewSnapshotInterval persists and invalidates cache.
func (s *Service) SetOverviewSnapshotInterval(ctx context.Context, seconds int, userID uuid.UUID) error {
	if seconds < MinOverviewSnapshotInterval || seconds > MaxOverviewSnapshotInterval {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("overview_snapshot_interval_seconds must be between %d and %d", MinOverviewSnapshotInterval, MaxOverviewSnapshotInterval))
	}
	if err := s.repo.Set(ctx, SettingKeyOverviewSnapshotInterval, strconv.Itoa(seconds), &userID); err != nil {
		return fmt.Errorf("persist setting: %w", err)
	}
	s.mu.Lock()
	s.overviewCacheAt = time.Time{}
	s.mu.Unlock()
	return nil
}

// intSetting reads an integer setting, falling back to def when absent or
// outside [min,max].
func (s *Service) intSetting(ctx context.Context, key string, def, min, max int) int {
	raw, err := s.repo.Get(ctx, key)
	if err != nil {
		return def
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < min || v > max {
		return def
	}
	return v
}

func (s *Service) setIntSetting(ctx context.Context, key string, value, min, max int, userID uuid.UUID, field string) error {
	if value < min || value > max {
		return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("%s must be between %d and %d", field, min, max))
	}
	if err := s.repo.Set(ctx, key, strconv.Itoa(value), &userID); err != nil {
		return fmt.Errorf("persist setting: %w", err)
	}
	return nil
}

func (s *Service) TraderSyncHotInterval(ctx context.Context) (time.Duration, error) {
	v := s.intSetting(ctx, SettingKeyTraderSyncHotInterval, DefaultTraderSyncHotInterval, MinTraderSyncHotInterval, MaxTraderSyncHotInterval)
	return time.Duration(v) * time.Second, nil
}

func (s *Service) SetTraderSyncHotInterval(ctx context.Context, seconds int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyTraderSyncHotInterval, seconds, MinTraderSyncHotInterval, MaxTraderSyncHotInterval, userID, "trader_sync_hot_interval_seconds")
}

func (s *Service) TraderPortfolioInterval(ctx context.Context) (time.Duration, error) {
	v := s.intSetting(ctx, SettingKeyTraderPortfolioInterval, DefaultTraderPortfolioInterval, MinTraderPortfolioInterval, MaxTraderPortfolioInterval)
	return time.Duration(v) * time.Second, nil
}

func (s *Service) SetTraderPortfolioInterval(ctx context.Context, seconds int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyTraderPortfolioInterval, seconds, MinTraderPortfolioInterval, MaxTraderPortfolioInterval, userID, "trader_portfolio_interval_seconds")
}

func (s *Service) TraderPortfolioColdInterval(ctx context.Context) (time.Duration, error) {
	v := s.intSetting(ctx, SettingKeyTraderPortfolioColdInterval, DefaultTraderPortfolioColdInterval, MinTraderPortfolioColdInterval, MaxTraderPortfolioColdInterval)
	return time.Duration(v) * time.Second, nil
}

func (s *Service) SetTraderPortfolioColdInterval(ctx context.Context, seconds int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyTraderPortfolioColdInterval, seconds, MinTraderPortfolioColdInterval, MaxTraderPortfolioColdInterval, userID, "trader_portfolio_cold_interval_seconds")
}

func (s *Service) TraderSyncBatchSize(ctx context.Context) (int, error) {
	return s.intSetting(ctx, SettingKeyTraderSyncBatchSize, DefaultTraderSyncBatchSize, MinTraderSyncBatchSize, MaxTraderSyncBatchSize), nil
}

func (s *Service) SetTraderSyncBatchSize(ctx context.Context, size int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyTraderSyncBatchSize, size, MinTraderSyncBatchSize, MaxTraderSyncBatchSize, userID, "trader_sync_batch_size")
}

// DB pool/timeout settings getters/setters follow the existing int-setting
// pattern.
func (s *Service) DBMaxOpenConns(ctx context.Context) (int, error) {
	return s.intSetting(ctx, SettingKeyDBMaxOpenConns, DefaultDBMaxOpenConns, MinDBMaxOpenConns, MaxDBMaxOpenConns), nil
}

func (s *Service) SetDBMaxOpenConns(ctx context.Context, value int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyDBMaxOpenConns, value, MinDBMaxOpenConns, MaxDBMaxOpenConns, userID, "db_max_open_conns")
}

func (s *Service) DBMaxIdleConns(ctx context.Context) (int, error) {
	return s.intSetting(ctx, SettingKeyDBMaxIdleConns, DefaultDBMaxIdleConns, MinDBMaxIdleConns, MaxDBMaxIdleConns), nil
}

func (s *Service) SetDBMaxIdleConns(ctx context.Context, value int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyDBMaxIdleConns, value, MinDBMaxIdleConns, MaxDBMaxIdleConns, userID, "db_max_idle_conns")
}

func (s *Service) DBConnMaxIdleTimeSeconds(ctx context.Context) (int, error) {
	return s.intSetting(ctx, SettingKeyDBConnMaxIdleTimeSeconds, DefaultDBConnMaxIdleTimeSeconds, MinDBConnMaxIdleTimeSeconds, MaxDBConnMaxIdleTimeSeconds), nil
}

func (s *Service) SetDBConnMaxIdleTimeSeconds(ctx context.Context, value int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyDBConnMaxIdleTimeSeconds, value, MinDBConnMaxIdleTimeSeconds, MaxDBConnMaxIdleTimeSeconds, userID, "db_conn_max_idle_time_seconds")
}

func (s *Service) DBStatementTimeoutSeconds(ctx context.Context) (int, error) {
	return s.intSetting(ctx, SettingKeyDBStatementTimeoutSeconds, DefaultDBStatementTimeoutSeconds, MinDBStatementTimeoutSeconds, MaxDBStatementTimeoutSeconds), nil
}

func (s *Service) SetDBStatementTimeoutSeconds(ctx context.Context, value int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyDBStatementTimeoutSeconds, value, MinDBStatementTimeoutSeconds, MaxDBStatementTimeoutSeconds, userID, "db_statement_timeout_seconds")
}

func (s *Service) DBLockTimeoutSeconds(ctx context.Context) (int, error) {
	return s.intSetting(ctx, SettingKeyDBLockTimeoutSeconds, DefaultDBLockTimeoutSeconds, MinDBLockTimeoutSeconds, MaxDBLockTimeoutSeconds), nil
}

func (s *Service) SetDBLockTimeoutSeconds(ctx context.Context, value int, userID uuid.UUID) error {
	return s.setIntSetting(ctx, SettingKeyDBLockTimeoutSeconds, value, MinDBLockTimeoutSeconds, MaxDBLockTimeoutSeconds, userID, "db_lock_timeout_seconds")
}

// GetAdminSettings returns all admin settings.
func (s *Service) GetAdminSettings(ctx context.Context) (AdminSettings, error) {
	maxWallets, _ := s.MaxWalletsPerUser(ctx)
	dexes, _ := s.GetPerpDexes(ctx)
	copyTrade := s.CopyTradeEnabled(ctx)
	interval, _ := s.OverviewSnapshotInterval(ctx)
	hot, _ := s.TraderSyncHotInterval(ctx)
	portfolio, _ := s.TraderPortfolioInterval(ctx)
	cold, _ := s.TraderPortfolioColdInterval(ctx)
	batch, _ := s.TraderSyncBatchSize(ctx)
	telegramWindow, _ := s.TelegramDigestWindow(ctx)
	telegramThreshold, _ := s.TelegramHFTOrderThreshold(ctx)
	telegramHold, _ := s.TelegramHFTHold(ctx)
	maintenanceMode := s.MaintenanceEnabled(ctx)
	maintenanceMessage := s.MaintenanceMessage(ctx)
	dbMaxOpen, _ := s.DBMaxOpenConns(ctx)
	dbMaxIdle, _ := s.DBMaxIdleConns(ctx)
	dbConnIdle, _ := s.DBConnMaxIdleTimeSeconds(ctx)
	dbStmt, _ := s.DBStatementTimeoutSeconds(ctx)
	dbLock, _ := s.DBLockTimeoutSeconds(ctx)
	s.mu.Lock()
	dbPoolRestartPending := s.dbPoolRestartPending
	s.mu.Unlock()
	return AdminSettings{
		MaxWalletsPerUser:                  maxWallets,
		PerpDexes:                          dexes,
		CopyTradeEnabled:                   copyTrade,
		OverviewSnapshotIntervalSeconds:    int(interval.Seconds()),
		TraderSyncHotIntervalSeconds:       int(hot.Seconds()),
		TraderPortfolioIntervalSeconds:     int(portfolio.Seconds()),
		TraderPortfolioColdIntervalSeconds: int(cold.Seconds()),
		TraderSyncBatchSize:                batch,
		TelegramDigestWindowSeconds:        int(telegramWindow.Seconds()),
		TelegramHFTOrderThreshold:          telegramThreshold,
		TelegramHFTHoldSeconds:             int(telegramHold.Seconds()),
		MaintenanceMode:                    maintenanceMode,
		MaintenanceMessage:                 maintenanceMessage,
		DBMaxOpenConns:                    dbMaxOpen,
		DBMaxIdleConns:                    dbMaxIdle,
		DBConnMaxIdleTimeSeconds:          dbConnIdle,
		DBStatementTimeoutSeconds:         dbStmt,
		DBLockTimeoutSeconds:              dbLock,
		DBPoolRestartPending:              dbPoolRestartPending,
	}, nil
}

// SetAdminSettings applies partial updates.
func (s *Service) SetAdminSettings(ctx context.Context, req updateAdminSettingsRequest, userID uuid.UUID) error {
	if req.MaxWalletsPerUser != nil {
		if err := s.SetMaxWalletsPerUser(ctx, *req.MaxWalletsPerUser, userID); err != nil {
			return err
		}
	}
	if req.PerpDexes != nil {
		if err := s.SetPerpDexes(ctx, *req.PerpDexes, userID); err != nil {
			return err
		}
	}
	if req.CopyTradeEnabled != nil {
		if err := s.SetCopyTradeEnabled(ctx, *req.CopyTradeEnabled, userID); err != nil {
			return err
		}
	}
	if req.OverviewSnapshotIntervalSeconds != nil {
		if err := s.SetOverviewSnapshotInterval(ctx, *req.OverviewSnapshotIntervalSeconds, userID); err != nil {
			return err
		}
	}
	if req.TraderSyncHotIntervalSeconds != nil {
		if err := s.SetTraderSyncHotInterval(ctx, *req.TraderSyncHotIntervalSeconds, userID); err != nil {
			return err
		}
	}
	if req.TraderPortfolioIntervalSeconds != nil {
		if err := s.SetTraderPortfolioInterval(ctx, *req.TraderPortfolioIntervalSeconds, userID); err != nil {
			return err
		}
	}
	if req.TraderPortfolioColdIntervalSeconds != nil {
		if err := s.SetTraderPortfolioColdInterval(ctx, *req.TraderPortfolioColdIntervalSeconds, userID); err != nil {
			return err
		}
	}
	if req.TraderSyncBatchSize != nil {
		if err := s.SetTraderSyncBatchSize(ctx, *req.TraderSyncBatchSize, userID); err != nil {
			return err
		}
	}
	if req.TelegramDigestWindowSeconds != nil {
		if err := s.SetTelegramDigestWindow(ctx, *req.TelegramDigestWindowSeconds, userID); err != nil {
			return err
		}
	}
	if req.TelegramHFTOrderThreshold != nil {
		if err := s.SetTelegramHFTOrderThreshold(ctx, *req.TelegramHFTOrderThreshold, userID); err != nil {
			return err
		}
	}
	if req.TelegramHFTHoldSeconds != nil {
		if err := s.SetTelegramHFTHold(ctx, *req.TelegramHFTHoldSeconds, userID); err != nil {
			return err
		}
	}
	if req.MaintenanceMode != nil {
		if err := s.SetMaintenanceEnabled(ctx, *req.MaintenanceMode, userID); err != nil {
			return err
		}
	}
	if req.MaintenanceMessage != nil {
		if err := s.SetMaintenanceMessage(ctx, *req.MaintenanceMessage, userID); err != nil {
			return err
		}
	}

	// DB pool/timeout settings: validate all provided fields first.
	dbProvided := req.DBMaxOpenConns != nil || req.DBMaxIdleConns != nil ||
		req.DBConnMaxIdleTimeSeconds != nil || req.DBStatementTimeoutSeconds != nil ||
		req.DBLockTimeoutSeconds != nil
	if dbProvided {
		curOpen := s.intSetting(ctx, SettingKeyDBMaxOpenConns, DefaultDBMaxOpenConns, MinDBMaxOpenConns, MaxDBMaxOpenConns)
		curIdle := s.intSetting(ctx, SettingKeyDBMaxIdleConns, DefaultDBMaxIdleConns, MinDBMaxIdleConns, MaxDBMaxIdleConns)
		open := curOpen
		if req.DBMaxOpenConns != nil {
			v := *req.DBMaxOpenConns
			if v < MinDBMaxOpenConns || v > MaxDBMaxOpenConns {
				return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("db_max_open_conns must be between %d and %d", MinDBMaxOpenConns, MaxDBMaxOpenConns))
			}
			open = v
		}
		idle := curIdle
		if req.DBMaxIdleConns != nil {
			v := *req.DBMaxIdleConns
			if v < MinDBMaxIdleConns || v > MaxDBMaxIdleConns {
				return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("db_max_idle_conns must be between %d and %d", MinDBMaxIdleConns, MaxDBMaxIdleConns))
			}
			idle = v
		}
		if idle > open {
			return domain.NewError(domain.ErrCodeValidation, "db_max_idle_conns must be less than or equal to db_max_open_conns")
		}
		if req.DBConnMaxIdleTimeSeconds != nil {
			v := *req.DBConnMaxIdleTimeSeconds
			if v < MinDBConnMaxIdleTimeSeconds || v > MaxDBConnMaxIdleTimeSeconds {
				return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("db_conn_max_idle_time_seconds must be between %d and %d", MinDBConnMaxIdleTimeSeconds, MaxDBConnMaxIdleTimeSeconds))
			}
		}
		if req.DBStatementTimeoutSeconds != nil {
			v := *req.DBStatementTimeoutSeconds
			if v < MinDBStatementTimeoutSeconds || v > MaxDBStatementTimeoutSeconds {
				return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("db_statement_timeout_seconds must be between %d and %d", MinDBStatementTimeoutSeconds, MaxDBStatementTimeoutSeconds))
			}
		}
		if req.DBLockTimeoutSeconds != nil {
			v := *req.DBLockTimeoutSeconds
			if v < MinDBLockTimeoutSeconds || v > MaxDBLockTimeoutSeconds {
				return domain.NewError(domain.ErrCodeValidation, fmt.Sprintf("db_lock_timeout_seconds must be between %d and %d", MinDBLockTimeoutSeconds, MaxDBLockTimeoutSeconds))
			}
		}
	}

	if req.DBMaxOpenConns != nil {
		if err := s.SetDBMaxOpenConns(ctx, *req.DBMaxOpenConns, userID); err != nil {
			return err
		}
	}
	if req.DBMaxIdleConns != nil {
		if err := s.SetDBMaxIdleConns(ctx, *req.DBMaxIdleConns, userID); err != nil {
			return err
		}
	}
	if req.DBConnMaxIdleTimeSeconds != nil {
		if err := s.SetDBConnMaxIdleTimeSeconds(ctx, *req.DBConnMaxIdleTimeSeconds, userID); err != nil {
			return err
		}
	}
	if req.DBStatementTimeoutSeconds != nil {
		if err := s.SetDBStatementTimeoutSeconds(ctx, *req.DBStatementTimeoutSeconds, userID); err != nil {
			return err
		}
	}
	if req.DBLockTimeoutSeconds != nil {
		if err := s.SetDBLockTimeoutSeconds(ctx, *req.DBLockTimeoutSeconds, userID); err != nil {
			return err
		}
	}
	if dbProvided {
		s.mu.Lock()
		s.dbPoolRestartPending = true
		s.mu.Unlock()
	}

	s.triggerUpdate(ctx)
	return nil
}
