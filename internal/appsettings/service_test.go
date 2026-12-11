package appsettings

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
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
