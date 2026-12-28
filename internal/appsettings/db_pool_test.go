package appsettings

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

func TestGetAdminSettings_DBPoolDefaults(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	settings, err := svc.GetAdminSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if settings.DBMaxOpenConns != 20 {
		t.Fatalf("max_open = %d", settings.DBMaxOpenConns)
	}
	if settings.DBMaxIdleConns != 5 {
		t.Fatalf("max_idle = %d", settings.DBMaxIdleConns)
	}
	if settings.DBConnMaxIdleTimeSeconds != 300 {
		t.Fatalf("conn_idle = %d", settings.DBConnMaxIdleTimeSeconds)
	}
	if settings.DBStatementTimeoutSeconds != 30 {
		t.Fatalf("stmt = %d", settings.DBStatementTimeoutSeconds)
	}
	if settings.DBLockTimeoutSeconds != 10 {
		t.Fatalf("lock = %d", settings.DBLockTimeoutSeconds)
	}
	if settings.DBPoolRestartPending {
		t.Fatal("expected pending false on fresh service")
	}
}

func TestGetAdminSettings_DBPoolFromStored(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		"db_max_open_conns":              "7",
		"db_max_idle_conns":              "3",
		"db_conn_max_idle_time_seconds":  "120",
		"db_statement_timeout_seconds":   "45",
		"db_lock_timeout_seconds":        "20",
	}}
	svc := NewService(repo)
	settings, err := svc.GetAdminSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if settings.DBMaxOpenConns != 7 || settings.DBMaxIdleConns != 3 ||
		settings.DBConnMaxIdleTimeSeconds != 120 ||
		settings.DBStatementTimeoutSeconds != 45 ||
		settings.DBLockTimeoutSeconds != 20 {
		t.Fatalf("settings = %+v", settings)
	}
	if settings.DBPoolRestartPending {
		t.Fatal("expected pending false before any set")
	}
}

func TestGetAdminSettings_DBPoolInvalidStored_FallsBackToDefault(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		"db_max_open_conns":             "bogus",
		"db_max_idle_conns":             "1000",
		"db_conn_max_idle_time_seconds": "-5",
		"db_statement_timeout_seconds":  "999",
		"db_lock_timeout_seconds":       "999",
	}}
	svc := NewService(repo)
	settings, err := svc.GetAdminSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if settings.DBMaxOpenConns != 20 || settings.DBMaxIdleConns != 5 ||
		settings.DBConnMaxIdleTimeSeconds != 300 ||
		settings.DBStatementTimeoutSeconds != 30 ||
		settings.DBLockTimeoutSeconds != 10 {
		t.Fatalf("settings = %+v", settings)
	}
}

func TestSetAdminSettings_DBPool_PersistsAndSetsPending(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()

	open, idle, idleTime, stmt, lock := 50, 10, 600, 60, 30
	var got AdminSettings
	calls := 0
	svc.WithOnUpdate(func(s AdminSettings) {
		got = s
		calls++
	})

	err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{
		DBMaxOpenConns:            &open,
		DBMaxIdleConns:            &idle,
		DBConnMaxIdleTimeSeconds:  &idleTime,
		DBStatementTimeoutSeconds: &stmt,
		DBLockTimeoutSeconds:      &lock,
	}, uid)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if repo.vals["db_max_open_conns"] != "50" ||
		repo.vals["db_max_idle_conns"] != "10" ||
		repo.vals["db_conn_max_idle_time_seconds"] != "600" ||
		repo.vals["db_statement_timeout_seconds"] != "60" ||
		repo.vals["db_lock_timeout_seconds"] != "30" {
		t.Fatalf("persisted: %+v", repo.vals)
	}
	if calls != 1 {
		t.Fatalf("onUpdate calls = %d", calls)
	}
	if !got.DBPoolRestartPending {
		t.Fatal("expected pending true in onUpdate settings")
	}
	if got.DBMaxOpenConns != 50 || got.DBMaxIdleConns != 10 ||
		got.DBConnMaxIdleTimeSeconds != 600 ||
		got.DBStatementTimeoutSeconds != 60 ||
		got.DBLockTimeoutSeconds != 30 {
		t.Fatalf("onUpdate settings = %+v", got)
	}
	settings, err := svc.GetAdminSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.DBPoolRestartPending {
		t.Fatal("expected pending true after set")
	}
}

func TestSetAdminSettings_DBPool_Partial(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	uid := uuid.New()

	open := 80
	if err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{DBMaxOpenConns: &open}, uid); err != nil {
		t.Fatal(err)
	}
	settings, err := svc.GetAdminSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.DBMaxOpenConns != 80 {
		t.Fatalf("max_open = %d", settings.DBMaxOpenConns)
	}
	if settings.DBMaxIdleConns != 5 {
		t.Fatalf("max_idle should default, got %d", settings.DBMaxIdleConns)
	}
	if !settings.DBPoolRestartPending {
		t.Fatal("expected pending true")
	}
	if _, exists := repo.vals["db_max_idle_conns"]; exists {
		t.Fatalf("idle must stay untouched: %+v", repo.vals)
	}
}

func TestSetAdminSettings_DBPool_Validation(t *testing.T) {
	cases := []struct {
		name string
		req  updateAdminSettingsRequest
	}{
		{"open 0", updateAdminSettingsRequest{DBMaxOpenConns: intPtr(0)}},
		{"open 101", updateAdminSettingsRequest{DBMaxOpenConns: intPtr(101)}},
		{"idle -1", updateAdminSettingsRequest{DBMaxIdleConns: intPtr(-1)}},
		{"idle 101", updateAdminSettingsRequest{DBMaxIdleConns: intPtr(101)}},
		{"conn -1", updateAdminSettingsRequest{DBConnMaxIdleTimeSeconds: intPtr(-1)}},
		{"conn 3601", updateAdminSettingsRequest{DBConnMaxIdleTimeSeconds: intPtr(3601)}},
		{"stmt -1", updateAdminSettingsRequest{DBStatementTimeoutSeconds: intPtr(-1)}},
		{"stmt 301", updateAdminSettingsRequest{DBStatementTimeoutSeconds: intPtr(301)}},
		{"lock -1", updateAdminSettingsRequest{DBLockTimeoutSeconds: intPtr(-1)}},
		{"lock 121", updateAdminSettingsRequest{DBLockTimeoutSeconds: intPtr(121)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &mockRepo{vals: map[string]string{}}
			svc := NewService(repo)
			ctx := context.Background()
			err := svc.SetAdminSettings(ctx, tc.req, uuid.New())
			if err == nil {
				t.Fatal("expected validation error")
			}
			appErr, ok := err.(*domain.AppError)
			if !ok || appErr.Code != domain.ErrCodeValidation {
				t.Fatalf("expected validation error, got %v", err)
			}
			if len(repo.vals) != 0 {
				t.Fatalf("invalid value must not be persisted: %+v", repo.vals)
			}
		})
	}
	// zero allowed for timeouts (disable override)
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	ctx := context.Background()
	zero := 0
	if err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{
		DBConnMaxIdleTimeSeconds:  &zero,
		DBStatementTimeoutSeconds: &zero,
		DBLockTimeoutSeconds:      &zero,
	}, uuid.New()); err != nil {
		t.Fatalf("zero timeouts must pass: %v", err)
	}
	settings, err := svc.GetAdminSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.DBConnMaxIdleTimeSeconds != 0 || settings.DBStatementTimeoutSeconds != 0 || settings.DBLockTimeoutSeconds != 0 {
		t.Fatalf("settings = %+v", settings)
	}
	if !settings.DBPoolRestartPending {
		t.Fatal("expected pending true")
	}
}

func TestSetAdminSettings_DBPool_IdleGreaterThanOpen_ExistingOpen(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{"db_max_open_conns": "5"}}
	svc := NewService(repo)
	ctx := context.Background()
	idle := 10
	err := svc.SetAdminSettings(ctx, updateAdminSettingsRequest{DBMaxIdleConns: &idle}, uuid.New())
	if err == nil {
		t.Fatal("expected validation error when idle > existing open")
	}
	appErr, ok := err.(*domain.AppError)
	if !ok || appErr.Code != domain.ErrCodeValidation {
		t.Fatalf("expected validation error, got %v", err)
	}
}

func intPtr(v int) *int { return &v }
