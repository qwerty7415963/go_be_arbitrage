package appsettings

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type mockRepo struct {
	val     string
	err     error
	gets    int
	sets    int
	lastSet string
	vals    map[string]string
}

func (m *mockRepo) Get(ctx context.Context, key string) (string, error) {
	m.gets++
	if m.err != nil {
		return "", m.err
	}
	if m.vals != nil {
		return m.vals[key], nil
	}
	return m.val, nil
}

func (m *mockRepo) Set(ctx context.Context, key, value string, updatedBy *uuid.UUID) error {
	m.sets++
	m.lastSet = value
	if m.vals != nil {
		m.vals[key] = value
	}
	return nil
}

func (m *mockRepo) GetAll(ctx context.Context) ([]Setting, error) {
	return nil, nil
}

func TestSetMaxWalletsPerUser_Validation(t *testing.T) {
	repo := &mockRepo{val: "50"}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()
	if err := svc.SetMaxWalletsPerUser(ctx, 0, uid); err == nil {
		t.Fatal("expected error for 0")
	}
	if err := svc.SetMaxWalletsPerUser(ctx, 1001, uid); err == nil {
		t.Fatal("expected error for 1001")
	}
	if err := svc.SetMaxWalletsPerUser(ctx, 100, uid); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.lastSet != "100" {
		t.Fatalf("expected persisted 100, got %s", repo.lastSet)
	}
}

func TestMaxWalletsPerUser_Cache(t *testing.T) {
	repo := &mockRepo{val: "42"}
	svc := NewService(repo)
	ctx := context.Background()
	v1, err := svc.MaxWalletsPerUser(ctx)
	if err != nil || v1 != 42 {
		t.Fatalf("first: %d %v", v1, err)
	}
	repo.val = "99"
	v2, err := svc.MaxWalletsPerUser(ctx)
	if err != nil || v2 != 42 {
		t.Fatalf("second: %d %v", v2, err)
	}
	if repo.gets != 1 {
		t.Fatalf("expected 1 DB read, got %d", repo.gets)
	}
}

func TestMaxWalletsPerUser_Fallback(t *testing.T) {
	repo := &mockRepo{err: errors.New("db down")}
	svc := NewService(repo)
	ctx := context.Background()
	v, err := svc.MaxWalletsPerUser(ctx)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if v != DefaultMaxWallets {
		t.Fatalf("expected %d, got %d", DefaultMaxWallets, v)
	}
}

func TestSetMaxWalletsPerUser_CacheInvalidated(t *testing.T) {
	repo := &mockRepo{val: "50"}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()
	if _, err := svc.MaxWalletsPerUser(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetMaxWalletsPerUser(ctx, 100, uid); err != nil {
		t.Fatal(err)
	}
	repo.val = "100"
	v, err := svc.MaxWalletsPerUser(ctx)
	if err != nil || v != 100 {
		t.Fatalf("expected 100 after invalidation, got %d %v", v, err)
	}
}

func TestGetTelegramSettings(t *testing.T) {
	repo := &mockRepo{val: "77"}
	svc := NewService(repo)
	s, err := svc.GetTelegramSettings()
	if err != nil || s.MaxWalletsPerUser != 77 {
		t.Fatalf("got %+v %v", s, err)
	}
}

type mockPerpFetcher struct {
	dexes []string
	err   error
}

func (m *mockPerpFetcher) FetchPerpDexs(ctx context.Context) ([]string, error) {
	return m.dexes, m.err
}

func TestGetPerpDexes_Cache(t *testing.T) {
	repo := &mockRepo{val: "xyz,abc"}
	svc := NewService(repo)
	ctx := context.Background()
	v1, err := svc.GetPerpDexes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(v1) != 2 {
		t.Fatalf("expected 2, got %d", len(v1))
	}
	repo.val = "changed"
	v2, err := svc.GetPerpDexes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v2[0] != "xyz" || v2[1] != "abc" {
		t.Fatalf("cache not used: %v", v2)
	}
}

func TestGetPerpDexes_Fallback(t *testing.T) {
	repo := &mockRepo{err: errors.New("db down")}
	svc := NewService(repo)
	ctx := context.Background()
	v, err := svc.GetPerpDexes(ctx)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(v) != 1 || v[0] != "xyz" {
		t.Fatalf("expected [xyz], got %v", v)
	}
}

func TestSetPerpDexes_Duplicate(t *testing.T) {
	repo := &mockRepo{val: "xyz"}
	fetcher := &mockPerpFetcher{dexes: []string{"xyz"}}
	svc := NewService(repo).WithPerpDexFetcher(fetcher)
	ctx := context.Background()
	if err := svc.SetPerpDexes(ctx, []string{"xyz", "xyz"}, uuid.New()); err == nil {
		t.Fatal("expected duplicate error")
	}
}

func TestSetPerpDexes_Unknown(t *testing.T) {
	repo := &mockRepo{val: "xyz"}
	fetcher := &mockPerpFetcher{dexes: []string{"xyz"}}
	svc := NewService(repo).WithPerpDexFetcher(fetcher)
	ctx := context.Background()
	if err := svc.SetPerpDexes(ctx, []string{"nope"}, uuid.New()); err == nil {
		t.Fatal("expected unknown error")
	}
}

func TestSetPerpDexes_Valid(t *testing.T) {
	repo := &mockRepo{val: "xyz"}
	fetcher := &mockPerpFetcher{dexes: []string{"xyz", "abc"}}
	svc := NewService(repo).WithPerpDexFetcher(fetcher)
	ctx := context.Background()
	if err := svc.SetPerpDexes(ctx, []string{"abc"}, uuid.New()); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if repo.lastSet != "abc" {
		t.Fatalf("expected persisted abc, got %s", repo.lastSet)
	}
}

func TestSetPerpDexes_CacheInvalidated(t *testing.T) {
	repo := &mockRepo{val: "xyz"}
	fetcher := &mockPerpFetcher{dexes: []string{"xyz"}}
	svc := NewService(repo).WithPerpDexFetcher(fetcher)
	ctx := context.Background()
	if _, err := svc.GetPerpDexes(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPerpDexes(ctx, []string{}, uuid.New()); err != nil {
		t.Fatal(err)
	}
	repo.val = ""
	v, err := svc.GetPerpDexes(ctx)
	if err != nil || len(v) != 0 {
		t.Fatalf("expected empty after invalidation, got %v %v", v, err)
	}
}

func TestTraderSyncIntervals_Defaults(t *testing.T) {
	repo := &mockRepo{err: errors.New("db down")}
	svc := NewService(repo)
	ctx := context.Background()

	hot, err := svc.TraderSyncHotInterval(ctx)
	if err != nil || hot != time.Duration(DefaultTraderSyncHotInterval)*time.Second {
		t.Fatalf("hot = %v %v", hot, err)
	}
	portfolio, err := svc.TraderPortfolioInterval(ctx)
	if err != nil || portfolio != time.Duration(DefaultTraderPortfolioInterval)*time.Second {
		t.Fatalf("portfolio = %v %v", portfolio, err)
	}
	cold, err := svc.TraderPortfolioColdInterval(ctx)
	if err != nil || cold != time.Duration(DefaultTraderPortfolioColdInterval)*time.Second {
		t.Fatalf("cold = %v %v", cold, err)
	}
	batch, err := svc.TraderSyncBatchSize(ctx)
	if err != nil || batch != DefaultTraderSyncBatchSize {
		t.Fatalf("batch = %v %v", batch, err)
	}
}

func TestSetAdminSettings_TraderIntervals_PersistsAndNotifies(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()

	var got AdminSettings
	calls := 0
	svc.WithOnUpdate(func(s AdminSettings) {
		got = s
		calls++
	})

	hot, portfolio, cold, batch := 3600, 7200, 43200, 250
	err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{
		TraderSyncHotIntervalSeconds:       &hot,
		TraderPortfolioIntervalSeconds:     &portfolio,
		TraderPortfolioColdIntervalSeconds: &cold,
		TraderSyncBatchSize:                &batch,
	}, uuid.New())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.vals[SettingKeyTraderSyncHotInterval] != "3600" {
		t.Fatalf("hot persisted = %q", repo.vals[SettingKeyTraderSyncHotInterval])
	}
	if repo.vals[SettingKeyTraderPortfolioInterval] != "7200" {
		t.Fatalf("portfolio persisted = %q", repo.vals[SettingKeyTraderPortfolioInterval])
	}
	if repo.vals[SettingKeyTraderPortfolioColdInterval] != "43200" {
		t.Fatalf("cold persisted = %q", repo.vals[SettingKeyTraderPortfolioColdInterval])
	}
	if repo.vals[SettingKeyTraderSyncBatchSize] != "250" {
		t.Fatalf("batch persisted = %q", repo.vals[SettingKeyTraderSyncBatchSize])
	}
	if calls != 1 {
		t.Fatalf("onUpdate calls = %d", calls)
	}
	if got.TraderSyncHotIntervalSeconds != 3600 || got.TraderPortfolioIntervalSeconds != 7200 || got.TraderPortfolioColdIntervalSeconds != 43200 || got.TraderSyncBatchSize != 250 {
		t.Fatalf("onUpdate settings = %+v", got)
	}
}

func TestSetTraderSyncIntervals_Validation(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()

	cases := []struct {
		name string
		call func() error
	}{
		{"hot below min", func() error { return svc.SetTraderSyncHotInterval(ctx, MinTraderSyncHotInterval-1, uid) }},
		{"hot above max", func() error { return svc.SetTraderSyncHotInterval(ctx, MaxTraderSyncHotInterval+1, uid) }},
		{"portfolio below min", func() error { return svc.SetTraderPortfolioInterval(ctx, MinTraderPortfolioInterval-1, uid) }},
		{"cold below min", func() error { return svc.SetTraderPortfolioColdInterval(ctx, MinTraderPortfolioColdInterval-1, uid) }},
		{"cold above max", func() error { return svc.SetTraderPortfolioColdInterval(ctx, MaxTraderPortfolioColdInterval+1, uid) }},
		{"batch below min", func() error { return svc.SetTraderSyncBatchSize(ctx, MinTraderSyncBatchSize-1, uid) }},
		{"batch above max", func() error { return svc.SetTraderSyncBatchSize(ctx, MaxTraderSyncBatchSize+1, uid) }},
	}
	for _, tc := range cases {
		if err := tc.call(); err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
	}
}

func TestTelegramDigestSettings_DefaultsAndSet(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()

	window, _ := svc.TelegramDigestWindow(ctx)
	threshold, _ := svc.TelegramHFTOrderThreshold(ctx)
	hold, _ := svc.TelegramHFTHold(ctx)
	if window != 20*time.Second || threshold != 20 || hold != 300*time.Second {
		t.Fatalf("defaults window=%v threshold=%d hold=%v", window, threshold, hold)
	}

	if err := svc.SetTelegramDigestWindow(ctx, 60, uid); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetTelegramHFTOrderThreshold(ctx, 5, uid); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetTelegramHFTHold(ctx, 600, uid); err != nil {
		t.Fatal(err)
	}
	window, _ = svc.TelegramDigestWindow(ctx)
	threshold, _ = svc.TelegramHFTOrderThreshold(ctx)
	hold, _ = svc.TelegramHFTHold(ctx)
	if window != time.Minute || threshold != 5 || hold != 10*time.Minute {
		t.Fatalf("after set window=%v threshold=%d hold=%v", window, threshold, hold)
	}
}

func TestSetTelegramSettings_TriggersAllCallbacks(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()
	var first, second int
	svc.WithOnUpdate(func(AdminSettings) { first++ })
	svc.WithOnUpdate(func(AdminSettings) { second++ })

	window, threshold, hold := 60, 3, 120
	if err := svc.SetTelegramSettings(ctx, updateSettingsRequest{
		DigestWindowSeconds: &window,
		HFTOrderThreshold:   &threshold,
		HFTHoldSeconds:      &hold,
	}, uid); err != nil {
		t.Fatal(err)
	}
	if first != 1 || second != 1 {
		t.Fatalf("callbacks first=%d second=%d want 1/1", first, second)
	}
	if repo.vals[SettingKeyTelegramDigestWindow] != "60" ||
		repo.vals[SettingKeyTelegramHFTOrderThreshold] != "3" ||
		repo.vals[SettingKeyTelegramHFTHold] != "120" {
		t.Fatalf("persisted: %+v", repo.vals)
	}
}

func TestSetAdminSettings_TelegramFields(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()
	window, threshold, hold := 30, 8, 240
	if err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{
		TelegramDigestWindowSeconds: &window,
		TelegramHFTOrderThreshold:   &threshold,
		TelegramHFTHoldSeconds:      &hold,
	}, uid); err != nil {
		t.Fatal(err)
	}
	if repo.vals[SettingKeyTelegramDigestWindow] != "30" ||
		repo.vals[SettingKeyTelegramHFTOrderThreshold] != "8" ||
		repo.vals[SettingKeyTelegramHFTHold] != "240" {
		t.Fatalf("persisted: %+v", repo.vals)
	}
}

func TestCopyTradeEnabled_DefaultAndSet(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	if svc.CopyTradeEnabled(ctx) {
		t.Fatal("expected default false")
	}
	uid := uuid.New()
	if err := svc.SetCopyTradeEnabled(ctx, true, uid); err != nil {
		t.Fatal(err)
	}
	if !svc.CopyTradeEnabled(ctx) {
		t.Fatal("expected true after set")
	}
	if repo.vals[SettingKeyCopyTradeEnabled] != "true" {
		t.Fatalf("persisted: %+v", repo.vals)
	}
	if err := svc.SetCopyTradeEnabled(ctx, false, uid); err != nil {
		t.Fatal(err)
	}
	if svc.CopyTradeEnabled(ctx) {
		t.Fatal("expected false after unset")
	}
}

func TestGetAdminSettings_CopyTradeFlag(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{SettingKeyCopyTradeEnabled: "true"}}
	svc := NewService(repo)
	settings, err := svc.GetAdminSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !settings.CopyTradeEnabled {
		t.Fatal("expected admin settings copy_trade_enabled true")
	}
}

func TestMaintenanceSettings_Defaults_MissingRow(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	if svc.MaintenanceEnabled(ctx) {
		t.Fatal("expected default maintenance_mode false for missing row")
	}
	if got := svc.MaintenanceMessage(ctx); got != "" {
		t.Fatalf("expected default maintenance_message empty, got %q", got)
	}
}

func TestMaintenanceSettings_Defaults_ReadError(t *testing.T) {
	repo := &mockRepo{err: errors.New("db down")}
	svc := NewService(repo)
	ctx := context.Background()
	if svc.MaintenanceEnabled(ctx) {
		t.Fatal("expected default maintenance_mode false on read error")
	}
	if got := svc.MaintenanceMessage(ctx); got != "" {
		t.Fatalf("expected default maintenance_message empty on read error, got %q", got)
	}
	flags := svc.GetFeatureFlags(ctx)
	if flags.MaintenanceMode || flags.MaintenanceMessage != "" {
		t.Fatalf("expected default feature flags, got %+v", flags)
	}
}

func TestSetMaintenanceEnabled_PersistsAndUpdatesCacheImmediately(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()

	if svc.MaintenanceEnabled(ctx) {
		t.Fatal("expected default false")
	}
	if err := svc.SetMaintenanceEnabled(ctx, true, uid); err != nil {
		t.Fatal(err)
	}
	if repo.vals[SettingKeyMaintenanceMode] != "true" {
		t.Fatalf("persisted = %q", repo.vals[SettingKeyMaintenanceMode])
	}
	if !svc.MaintenanceEnabled(ctx) {
		t.Fatal("expected true immediately after set")
	}
	if err := svc.SetMaintenanceEnabled(ctx, false, uid); err != nil {
		t.Fatal(err)
	}
	if repo.vals[SettingKeyMaintenanceMode] != "false" {
		t.Fatalf("persisted = %q", repo.vals[SettingKeyMaintenanceMode])
	}
	if svc.MaintenanceEnabled(ctx) {
		t.Fatal("expected false immediately after unset")
	}
}

func TestMaintenanceSettings_CacheWithinTTL(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{SettingKeyMaintenanceMode: "false", SettingKeyMaintenanceMessage: "first"}}
	svc := NewService(repo)
	ctx := context.Background()

	if svc.MaintenanceEnabled(ctx) {
		t.Fatal("expected false")
	}
	if got := svc.MaintenanceMessage(ctx); got != "first" {
		t.Fatalf("got %q", got)
	}
	gets := repo.gets
	repo.vals[SettingKeyMaintenanceMode] = "true"
	repo.vals[SettingKeyMaintenanceMessage] = "second"
	if svc.MaintenanceEnabled(ctx) {
		t.Fatal("expected cached false")
	}
	if got := svc.MaintenanceMessage(ctx); got != "first" {
		t.Fatalf("expected cached message, got %q", got)
	}
	if repo.gets != gets {
		t.Fatalf("expected cache hit without DB reads, got %d extra", repo.gets-gets)
	}
}

func TestSetMaintenanceMessage_TrimsAndValidatesRunes(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()

	if err := svc.SetMaintenanceMessage(ctx, "  Back at 10:00  ", uid); err != nil {
		t.Fatal(err)
	}
	if repo.vals[SettingKeyMaintenanceMessage] != "Back at 10:00" {
		t.Fatalf("persisted = %q", repo.vals[SettingKeyMaintenanceMessage])
	}
	if got := svc.MaintenanceMessage(ctx); got != "Back at 10:00" {
		t.Fatalf("read back = %q", got)
	}

	exact500 := "  " + strings.Repeat("界", 500) + "  "
	if err := svc.SetMaintenanceMessage(ctx, exact500, uid); err != nil {
		t.Fatalf("500 runes must pass: %v", err)
	}
	if got := svc.MaintenanceMessage(ctx); got != strings.Repeat("界", 500) {
		t.Fatalf("expected 500 runes trimmed, got %d runes", len([]rune(got)))
	}

	tooLong := strings.Repeat("界", 501)
	err := svc.SetMaintenanceMessage(ctx, tooLong, uid)
	if err == nil {
		t.Fatal("501 runes must fail")
	}
	appErr, ok := err.(*domain.AppError)
	if !ok || appErr.Code != domain.ErrCodeValidation {
		t.Fatalf("expected validation error, got %v", err)
	}
	if appErr.Message != "maintenance_message must be at most 500 characters" {
		t.Fatalf("message = %q", appErr.Message)
	}
	if got := svc.MaintenanceMessage(ctx); got != strings.Repeat("界", 500) {
		t.Fatal("failed set must not change cached value")
	}

	if err := svc.SetMaintenanceMessage(ctx, "   ", uid); err != nil {
		t.Fatalf("empty allowed: %v", err)
	}
	if got := svc.MaintenanceMessage(ctx); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}

func TestSetAdminSettings_MaintenancePartialUpdate(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()

	mode := true
	if err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{MaintenanceMode: &mode}, uid); err != nil {
		t.Fatal(err)
	}
	if repo.vals[SettingKeyMaintenanceMode] != "true" {
		t.Fatalf("mode persisted = %q", repo.vals[SettingKeyMaintenanceMode])
	}
	if _, exists := repo.vals[SettingKeyMaintenanceMessage]; exists {
		t.Fatalf("message must stay untouched: %+v", repo.vals)
	}
	settings, err := svc.GetAdminSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.MaintenanceMode || settings.MaintenanceMessage != "" {
		t.Fatalf("settings = %+v", settings)
	}

	msg := "  Planned upgrade  "
	if err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{MaintenanceMessage: &msg}, uid); err != nil {
		t.Fatal(err)
	}
	if repo.vals[SettingKeyMaintenanceMessage] != "Planned upgrade" {
		t.Fatalf("message persisted = %q", repo.vals[SettingKeyMaintenanceMessage])
	}
	if repo.vals[SettingKeyMaintenanceMode] != "true" {
		t.Fatalf("mode must stay untouched: %q", repo.vals[SettingKeyMaintenanceMode])
	}
	settings, err = svc.GetAdminSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.MaintenanceMode || settings.MaintenanceMessage != "Planned upgrade" {
		t.Fatalf("settings = %+v", settings)
	}

	flags := svc.GetFeatureFlags(ctx)
	if !flags.MaintenanceMode || flags.MaintenanceMessage != "Planned upgrade" {
		t.Fatalf("flags = %+v", flags)
	}
}

func TestSetAdminSettings_MaintenanceMessageTooLong(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	msg := strings.Repeat("a", 501)
	err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{MaintenanceMessage: &msg}, uuid.New())
	if err == nil {
		t.Fatal("expected validation error")
	}
	appErr, ok := err.(*domain.AppError)
	if !ok || appErr.Code != domain.ErrCodeValidation {
		t.Fatalf("expected validation error, got %v", err)
	}
}

func TestGetFeatureFlagsAndAdminSettings_IncludeMaintenanceFields(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		SettingKeyMaintenanceMode:    "true",
		SettingKeyMaintenanceMessage: "  Back soon  ",
	}}
	svc := NewService(repo)
	ctx := context.Background()

	flags := svc.GetFeatureFlags(ctx)
	if !flags.MaintenanceMode || flags.MaintenanceMessage != "Back soon" {
		t.Fatalf("flags = %+v", flags)
	}
	settings, err := svc.GetAdminSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.MaintenanceMode || settings.MaintenanceMessage != "Back soon" {
		t.Fatalf("settings = %+v", settings)
	}
}
