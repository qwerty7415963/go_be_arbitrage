//go:build integration

package copytrade

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/migrations"
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	dbName := os.Getenv("ARBITRAGE_DB_NAME")
	if dbName == "" {
		dbName = "arbitrage_test"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx,
		fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, dbName))
	if err != nil {
		t.Skipf("integration DB unavailable: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("integration DB unreachable: %v", err)
	}
	// Registered before per-test seeding cleanup so it runs last (LIFO).
	t.Cleanup(pool.Close)
	return pool
}

type seed struct {
	pool      *pgxpool.Pool
	userID    uuid.UUID
	venueID   uuid.UUID
	venueCode string
	wallet    string
}

func seedBase(t *testing.T, pool *pgxpool.Pool) *seed {
	t.Helper()
	ctx := context.Background()
	run := time.Now().UnixNano()
	tenantID, userID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1,$2)`, tenantID, fmt.Sprintf("ct-%d", run)); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1,$2,$3,'x')`,
		userID, tenantID, fmt.Sprintf("ct-%d@test.com", run)); err != nil {
		t.Fatalf("user: %v", err)
	}
	code := fmt.Sprintf("copytrade-test-%d", run%1_000_000)
	if _, err := pool.Exec(ctx, `INSERT INTO venues (code, name, venue_type) VALUES ($1,'Copy Test','PERP_DEX')`, code); err != nil {
		t.Fatalf("venue: %v", err)
	}
	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM venues WHERE code=$1`, code).Scan(&venueID); err != nil {
		t.Fatalf("venue id: %v", err)
	}
	wallet := fmt.Sprintf("0x%040x", uint64(run)%0xffff)
	if _, err := pool.Exec(ctx, `INSERT INTO trader_registry (venue_id, wallet_address, discovery_source) VALUES ($1,$2,'manual')`, venueID, wallet); err != nil {
		t.Fatalf("registry: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO trader_follows (user_id, venue_id, wallet_address) VALUES ($1,$2,$3)`, userID, venueID, wallet); err != nil {
		t.Fatalf("follow: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM paper_accounts WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM trader_follows WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM trader_registry WHERE venue_id=$1`, venueID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM tenants WHERE id=$1`, tenantID)
		_, _ = pool.Exec(ctx, `DELETE FROM venues WHERE id=$1`, venueID)
	})
	return &seed{pool: pool, userID: userID, venueID: venueID, venueCode: code, wallet: wallet}
}

func (s *seed) account(t *testing.T, repo *Repository) *accountRecord {
	t.Helper()
	lev := 3.0
	a, err := repo.CreateAccount(context.Background(), s.userID, CreateAccountRequest{
		Name: "main", StartingBalance: 1000, Leverage: lev,
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	return a
}

func (s *seed) config(t *testing.T, repo *Repository, a *accountRecord, trigger string) *configRecord {
	t.Helper()
	c, err := repo.CreateConfig(context.Background(), s.userID, CreateConfigRequest{
		PaperAccountID: a.ID,
		Venue:          s.venueCode,
		WalletAddress:  s.wallet,
		TriggerMode:    trigger,
		SizingMode:     SizingFixed,
		SizingValue:    100,
	})
	if err != nil {
		t.Fatalf("create config: %v", err)
	}
	return c
}

func TestRepo_CreateSignalIfAbsent_Dedup(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerManual)

	in := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 1, Price: 100, Tid: 42}
	sig1, created, err := repo.CreateSignalIfAbsent(context.Background(), cfg, in, DirOpen)
	if err != nil || !created || sig1 == nil {
		t.Fatalf("first insert: created=%v err=%v", created, err)
	}
	_, created2, err := repo.CreateSignalIfAbsent(context.Background(), cfg, in, DirOpen)
	if err != nil {
		t.Fatalf("second insert err: %v", err)
	}
	if created2 {
		t.Fatal("duplicate (config,tid,coin) must not create a second signal")
	}
}

func TestRepo_ExecuteSignal_ConcurrentDoubleCopy(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerAuto)

	in := FillIntent{Wallet: s.wallet, Coin: "ETH", Side: "BUY", Dir: "open", Size: 2, Price: 100, Tid: 7}
	sig, created, err := repo.CreateSignalIfAbsent(context.Background(), cfg, in, DirOpen)
	if err != nil || !created {
		t.Fatalf("create signal: created=%v err=%v", created, err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := repo.ExecuteSignal(context.Background(), sig.ID, DefaultFeeRate, DefaultMaintenanceMarginRatio, nil); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("execute err: %v", err)
	}

	var fills int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*)::int FROM paper_fills WHERE account_id=$1`, acct.ID).Scan(&fills); err != nil {
		t.Fatalf("count fills: %v", err)
	}
	if fills != 1 {
		t.Fatalf("concurrent double-copy wrote %d fills, want 1", fills)
	}
	var status string
	if err := pool.QueryRow(context.Background(), `SELECT status FROM copy_signals WHERE id=$1`, sig.ID).Scan(&status); err != nil {
		t.Fatalf("signal status: %v", err)
	}
	if status != SignalExecuted {
		t.Fatalf("status=%s want EXECUTED", status)
	}
	var cash float64
	if err := pool.QueryRow(context.Background(), `SELECT cash_balance FROM paper_accounts WHERE id=$1`, acct.ID).Scan(&cash); err != nil {
		t.Fatalf("cash: %v", err)
	}
	// One open of 100 notional at 0.05% => 0.05 fee. Cash = 1000 - 0.05.
	if diff := cash - (1000 - 100*DefaultFeeRate); diff > 1e-6 || diff < -1e-6 {
		t.Fatalf("cash=%v want ~999.95", cash)
	}
}

func TestRepo_ResetAccount_Archives(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerAuto)

	in := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 1, Price: 100, Tid: 11}
	sig, _, err := repo.CreateSignalIfAbsent(context.Background(), cfg, in, DirOpen)
	if err != nil {
		t.Fatalf("signal: %v", err)
	}
	if _, err := repo.ExecuteSignal(context.Background(), sig.ID, DefaultFeeRate, DefaultMaintenanceMarginRatio, nil); err != nil {
		t.Fatalf("execute: %v", err)
	}

	reset, err := repo.ResetAccount(context.Background(), s.userID, acct.ID)
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if reset.CashBalance != 1000 {
		t.Fatalf("cash after reset=%v want 1000", reset.CashBalance)
	}
	if reset.ResetAt == nil {
		t.Fatal("reset_at not set")
	}
	positions, err := repo.AccountPositions(context.Background(), acct.ID)
	if err != nil {
		t.Fatalf("positions: %v", err)
	}
	for _, p := range positions {
		if p.Status == PositionOpen {
			t.Fatal("open position survived reset")
		}
	}
	fills, _, err := repo.AccountFills(context.Background(), acct.ID, 1, 20)
	if err != nil {
		t.Fatalf("fills: %v", err)
	}
	if len(fills) == 0 {
		t.Fatal("fills should be archived, not deleted")
	}
}

func TestRepo_CreateConfig_DuplicateConflict(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	_ = s.config(t, repo, acct, TriggerAuto)
	_, err := repo.CreateConfig(context.Background(), s.userID, CreateConfigRequest{
		PaperAccountID: acct.ID,
		Venue:          s.venueCode,
		WalletAddress:  s.wallet,
		TriggerMode:    TriggerAuto,
		SizingMode:     SizingFixed,
		SizingValue:    50,
	})
	if err == nil {
		t.Fatal("expected duplicate config error")
	}
	var ae *domain.AppError
	if !isAppErr(err, &ae) || ae.Code != domain.ErrCodeConflict {
		t.Fatalf("want conflict, got %v", err)
	}
}

func isAppErr(err error, target **domain.AppError) bool {
	ae, ok := err.(*domain.AppError)
	if ok {
		*target = ae
	}
	return ok
}

func TestMigration_CopyTrade_UpDownRoundTrip(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	ctx := context.Background()

	var exists *string
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.paper_accounts')::text`).Scan(&exists); err != nil {
		t.Fatalf("regclass: %v", err)
	}
	if exists == nil {
		t.Skip("copy-trade tables not present; run migrations first")
	}

	down, err := migrations.FS.ReadFile("000058_copy_trade.down.sql")
	if err != nil {
		t.Fatalf("read down: %v", err)
	}
	up, err := migrations.FS.ReadFile("000058_copy_trade.up.sql")
	if err != nil {
		t.Fatalf("read up: %v", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT to_regclass('public.paper_accounts')::text`).Scan(&exists); err != nil {
		t.Fatalf("regclass after down: %v", err)
	}
	if exists != nil {
		t.Fatalf("paper_accounts still exists after down")
	}
	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("up: %v", err)
	}
	for _, tbl := range []string{"paper_accounts", "copy_configs", "copy_signals", "paper_positions", "paper_fills"} {
		if err := tx.QueryRow(ctx, `SELECT to_regclass('public.'||$1)::text`, tbl).Scan(&exists); err != nil {
			t.Fatalf("regclass %s: %v", tbl, err)
		}
		if exists == nil {
			t.Fatalf("%s missing after up", tbl)
		}
	}
}
