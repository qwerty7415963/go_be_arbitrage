//go:build integration

package copytrade

import (
	"context"
	"fmt"
	"math"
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
		_, _ = pool.Exec(ctx, `DELETE FROM copy_watch_slots WHERE wallet=$1`, wallet)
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

func TestRepo_CreateGroupedSignal_VWAPAndGroupSeq(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerManual)

	ctx := context.Background()
	fills := []FillIntent{
		{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 1, Price: 100, Tid: 101, Oid: 9001, StartPosition: 10},
		{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 3, Price: 110, Tid: 102, Oid: 9001, StartPosition: 10},
	}
	sig, created, err := repo.CreateGroupedSignal(ctx, cfg, s.wallet, "BTC", "BUY", DirOpen, 9001, fills)
	if err != nil || !created || sig == nil {
		t.Fatalf("group create: created=%v err=%v", created, err)
	}
	if math.Abs(sig.Size-4) > 1e-9 || math.Abs(sig.Price-107.5) > 1e-9 {
		t.Fatalf("group size/price=%v/%v want 4/107.5", sig.Size, sig.Price)
	}

	var groupSeq int
	var sourceOid int64
	var vwap, startPos float64
	if err := pool.QueryRow(ctx, `
		SELECT group_seq, source_oid, trader_vwap, trader_start_position
		FROM copy_signals WHERE id=$1`, sig.ID).Scan(&groupSeq, &sourceOid, &vwap, &startPos); err != nil {
		t.Fatalf("group fields: %v", err)
	}
	if groupSeq != 0 || sourceOid != 9001 || math.Abs(vwap-107.5) > 1e-9 || math.Abs(startPos-10) > 1e-9 {
		t.Fatalf("group fields seq=%d oid=%d vwap=%v start=%v", groupSeq, sourceOid, vwap, startPos)
	}
	var components int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM copy_signal_fills WHERE signal_id=$1`, sig.ID).Scan(&components); err != nil {
		t.Fatalf("component count: %v", err)
	}
	if components != 2 {
		t.Fatalf("components=%d want 2", components)
	}
	bySignal, err := repo.SignalFills(ctx, []uuid.UUID{sig.ID})
	if err != nil || len(bySignal[sig.ID]) != 2 {
		t.Fatalf("signal fills: %v count=%d", err, len(bySignal[sig.ID]))
	}

	late := []FillIntent{{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 2, Price: 120, Tid: 103, Oid: 9001, StartPosition: 10}}
	sig2, created, err := repo.CreateGroupedSignal(ctx, cfg, s.wallet, "BTC", "BUY", DirOpen, 9001, late)
	if err != nil || !created || sig2 == nil {
		t.Fatalf("late group create: created=%v err=%v", created, err)
	}
	var lateSeq int
	if err := pool.QueryRow(ctx, `SELECT group_seq FROM copy_signals WHERE id=$1`, sig2.ID).Scan(&lateSeq); err != nil {
		t.Fatalf("late seq: %v", err)
	}
	if lateSeq != 1 {
		t.Fatalf("late group_seq=%d want 1", lateSeq)
	}

	if _, created, err := repo.CreateGroupedSignal(ctx, cfg, s.wallet, "BTC", "BUY", DirOpen, 9001, late); err != nil || created {
		t.Fatalf("duplicate group must be ignored: created=%v err=%v", created, err)
	}
}

func TestService_OnFillIntent_GroupsOrderFills(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerManual)

	svc := NewService(repo, true, "test-secret", time.Minute)
	svc.Start(context.Background())
	ctx := context.Background()
	for _, in := range []FillIntent{
		{Wallet: s.wallet, Coin: "ETH", Side: "BUY", Dir: "open", Size: 1, Price: 100, Tid: 201, Oid: 9002},
		{Wallet: s.wallet, Coin: "ETH", Side: "BUY", Dir: "open", Size: 1, Price: 102, Tid: 202, Oid: 9002},
	} {
		svc.OnFillIntent(ctx, s.venueID, in)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM copy_signals WHERE config_id=$1`, cfg.ID).Scan(&n); err != nil {
			t.Fatalf("count signals: %v", err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("signals=%d want 1 after grouping window", n)
		}
		time.Sleep(25 * time.Millisecond)
	}
	var size, price float64
	if err := pool.QueryRow(ctx, `SELECT size, price FROM copy_signals WHERE config_id=$1`, cfg.ID).Scan(&size, &price); err != nil {
		t.Fatalf("grouped signal: %v", err)
	}
	if math.Abs(size-2) > 1e-9 || math.Abs(price-101) > 1e-9 {
		t.Fatalf("grouped size/price=%v/%v want 2/101", size, price)
	}
}

func TestRepo_ExecuteSignalV2_OrderBudget(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerAuto)
	if _, err := pool.Exec(ctx, `UPDATE paper_accounts SET current_epoch=2 WHERE id=$1`, acct.ID); err != nil {
		t.Fatal(err)
	}
	store := NewMarkStore(nil, uuid.Nil, fakeMids{m: map[string]string{"BTC": "90000"}})
	if err := store.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	oid := int64(7001)
	first, _, err := repo.CreateGroupedSignal(ctx, cfg, s.wallet, "BTC", "BUY", DirOpen, oid,
		[]FillIntent{{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 0.001,
			Price: 90000, Tid: 601, Oid: oid, StartPosition: 0}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := repo.ExecuteSignal(ctx, first.ID, 0.0005, 0.005, store); err != nil || got.Status != SignalExecuted {
		t.Fatalf("first: status=%v err=%v", got, err)
	}
	second, _, err := repo.CreateGroupedSignal(ctx, cfg, s.wallet, "BTC", "BUY", DirOpen, oid,
		[]FillIntent{{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 0.001,
			Price: 90000, Tid: 602, Oid: oid, StartPosition: 0}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.ExecuteSignal(ctx, second.ID, 0.0005, 0.005, store)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SignalSkipped || got.Reason == nil || *got.Reason != ReasonOrderBudget {
		t.Fatalf("second status=%s reason=%v want SKIPPED/%s", got.Status, got.Reason, ReasonOrderBudget)
	}
}

func TestRepo_RejectSignal_Audit(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerManual)

	in := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "open", Size: 1, Price: 100, Tid: 501}
	sig, created, err := repo.CreateSignalIfAbsent(context.Background(), cfg, in, DirOpen)
	if err != nil || !created {
		t.Fatalf("signal: %v created=%v", err, created)
	}
	got, err := repo.RejectSignal(context.Background(), s.userID, sig.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SignalSkipped || got.Reason == nil || *got.Reason != ReasonRejected {
		t.Fatalf("status=%s reason=%v", got.Status, got.Reason)
	}
	var actor *uuid.UUID
	var at *time.Time
	if err := pool.QueryRow(context.Background(), `SELECT action_by, action_at FROM copy_signals WHERE id=$1`, sig.ID).Scan(&actor, &at); err != nil {
		t.Fatal(err)
	}
	if actor == nil || *actor != s.userID || at == nil {
		t.Fatalf("actor=%v at=%v", actor, at)
	}
	// A second reject is idempotent and keeps the first audit timestamp.
	again, err := repo.RejectSignal(context.Background(), s.userID, sig.ID)
	if err != nil || again.Status != SignalSkipped {
		t.Fatalf("second reject: %v status=%s", err, again.Status)
	}
}

func TestService_CreateConfig_CapacityReached(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	acct := s.account(t, repo)
	ctx := context.Background()

	wallets := make([]string, 0, PersistentWatchSlots)
	for i := 0; i < PersistentWatchSlots; i++ {
		w := fmt.Sprintf("0xcap%036d", i)
		wallets = append(wallets, w)
		if _, err := pool.Exec(ctx, `
			INSERT INTO copy_watch_slots (scope_type, scope_key, wallet, slot_group, state)
			VALUES ('global','global',$1,'persistent','active')`, w); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, w := range wallets {
			_, _ = pool.Exec(ctx, `DELETE FROM copy_watch_slots WHERE wallet=$1`, w)
		}
	})

	svc := NewService(repo, true, "test-secret", time.Minute)
	_, err := svc.CreateConfig(ctx, s.userID, CreateConfigRequest{
		PaperAccountID: acct.ID,
		Venue:          s.venueCode,
		WalletAddress:  s.wallet,
		TriggerMode:    TriggerAuto,
		SizingMode:     SizingFixed,
		SizingValue:    100,
	})
	if err == nil {
		t.Fatal("expected capacity error")
	}
	var ae *domain.AppError
	if !isAppErr(err, &ae) || ae.Code != domain.ErrCodeCopyCapacityReached {
		t.Fatalf("want COPY_CAPACITY_REACHED, got %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM copy_configs WHERE user_id=$1 AND deleted_at IS NULL`, s.userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("config count=%d want 0 after rollback", n)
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

func TestRepo_ClosePaperPosition_ManualClose(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerAuto)
	if _, err := pool.Exec(ctx, `UPDATE paper_accounts SET current_epoch=2 WHERE id=$1`, acct.ID); err != nil {
		t.Fatal(err)
	}
	store := NewMarkStore(nil, uuid.Nil, fakeMids{m: map[string]string{"BTC": "90000"}})
	if err := store.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	in := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "Open Long",
		Size: 0.002, Price: 90000, Tid: time.Now().UnixNano()}
	sig, _, err := repo.CreateSignalIfAbsent(ctx, cfg, in, DirOpen)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ExecuteSignal(ctx, sig.ID, 0.0005, 0.005, store); err != nil {
		t.Fatal(err)
	}
	var posID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM paper_positions WHERE account_id=$1 AND status='OPEN'`, acct.ID).Scan(&posID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClosePaperPosition(ctx, s.userID, acct.ID, posID, nil, store); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM paper_positions WHERE id=$1`, posID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != PositionClosed {
		t.Fatalf("status=%s want CLOSED", status)
	}
	var closeFills int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM paper_fills
		WHERE account_id=$1 AND epoch=2 AND dir='close' AND kind='trade'`, acct.ID).Scan(&closeFills); err != nil {
		t.Fatal(err)
	}
	if closeFills != 1 {
		t.Fatalf("close fills=%d want 1", closeFills)
	}
	var openContribs int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM position_contributions
		WHERE account_id=$1 AND epoch=2 AND closed_at IS NULL`, acct.ID).Scan(&openContribs); err != nil {
		t.Fatal(err)
	}
	if openContribs != 0 {
		t.Fatalf("open contributions=%d want 0", openContribs)
	}
	fills, total, err := repo.AccountFills(ctx, acct.ID, 1, 20)
	if err != nil {
		t.Fatalf("account fills after manual close: %v", err)
	}
	if total != 2 || len(fills) != 2 {
		t.Fatalf("account fills total=%d len=%d want 2 (open + close)", total, len(fills))
	}
	closeFill := fills[0]
	if closeFill.Dir != "close" {
		t.Fatalf("first fill dir=%q want close", closeFill.Dir)
	}
	if closeFill.SourceWallet != nil || closeFill.SourceTid != nil {
		t.Fatalf("manual-close fill sources=%v/%v want nil/nil", closeFill.SourceWallet, closeFill.SourceTid)
	}
	if closeFill.Kind != "trade" {
		t.Fatalf("manual-close fill kind=%q want trade", closeFill.Kind)
	}
	openFill := fills[1]
	if openFill.Dir != "open" || openFill.SourceWallet == nil || openFill.SourceTid == nil || openFill.Kind != "trade" {
		t.Fatalf("open fill=%+v want dir=open with source wallet/tid and kind=trade", openFill)
	}
}

func TestRepo_ExecuteSignalV2_RiskExposureSkips(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerAuto)
	if _, err := pool.Exec(ctx, `UPDATE paper_accounts SET current_epoch=2 WHERE id=$1`, acct.ID); err != nil {
		t.Fatal(err)
	}
	enabled := true
	exposure := 1.0
	if _, err := repo.UpdateAccountRisk(ctx, s.userID, acct.ID, UpdateRiskRequest{
		Enabled: &enabled, MaxExposurePct: &exposure,
	}); err != nil {
		t.Fatal(err)
	}

	store := NewMarkStore(nil, uuid.Nil, fakeMids{m: map[string]string{"BTC": "89900"}})
	if err := store.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	in := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "Open Long",
		Size: 0.002, Price: 90000, Tid: time.Now().UnixNano(), StartPosition: 0}
	sig, created, err := repo.CreateSignalIfAbsent(ctx, cfg, in, DirOpen)
	if err != nil || !created {
		t.Fatalf("signal: %v created=%v", err, created)
	}
	got, err := repo.ExecuteSignal(ctx, sig.ID, 0.0005, 0.005, store)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SignalSkipped || got.Reason == nil || *got.Reason != ReasonRiskExposure {
		t.Fatalf("status=%s reason=%v want SKIPPED/%s", got.Status, got.Reason, ReasonRiskExposure)
	}
	var positions int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM paper_positions WHERE account_id=$1 AND status='OPEN'`, acct.ID).Scan(&positions); err != nil {
		t.Fatal(err)
	}
	if positions != 0 {
		t.Fatalf("positions=%d want 0", positions)
	}
	var dayStart, peak float64
	if err := pool.QueryRow(ctx, `SELECT day_start_equity, peak_equity FROM paper_accounts WHERE id=$1`, acct.ID).Scan(&dayStart, &peak); err != nil {
		t.Fatal(err)
	}
	if dayStart != 1000 || peak != 1000 {
		t.Fatalf("risk state day=%v peak=%v want 1000/1000", dayStart, peak)
	}
}

func TestRepo_ResetAccountV2_EpochAndLedger(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerAuto)
	if _, err := pool.Exec(ctx, `UPDATE paper_accounts SET current_epoch=2 WHERE id=$1`, acct.ID); err != nil {
		t.Fatal(err)
	}
	store := NewMarkStore(nil, uuid.Nil, fakeMids{m: map[string]string{"BTC": "90000"}})
	if err := store.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	in := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "Open Long",
		Size: 0.002, Price: 90000, Tid: time.Now().UnixNano()}
	sig, _, err := repo.CreateSignalIfAbsent(ctx, cfg, in, DirOpen)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ExecuteSignal(ctx, sig.ID, 0.0005, 0.005, store); err != nil {
		t.Fatal(err)
	}
	enabled := true
	manual := "manual"
	if _, err := repo.UpdateAccountRisk(ctx, s.userID, acct.ID, UpdateRiskRequest{Enabled: &enabled, PausedBy: &manual}); err != nil {
		t.Fatal(err)
	}

	req := ResetAccountRequest{IdempotencyKey: "reset-test-1"}
	reset, err := repo.ResetAccountV2(ctx, s.userID, acct.ID, req, store)
	if err != nil {
		t.Fatal(err)
	}
	if reset.CurrentEpoch != 3 || reset.CashBalance != 1000 {
		t.Fatalf("epoch=%d cash=%v want 3/1000", reset.CurrentEpoch, reset.CashBalance)
	}
	var open int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM paper_positions WHERE account_id=$1 AND status='OPEN'`, acct.ID).Scan(&open); err != nil {
		t.Fatal(err)
	}
	if open != 0 {
		t.Fatalf("open positions=%d want 0", open)
	}
	var resets int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM paper_account_resets WHERE account_id=$1 AND idempotency_key=$2`,
		acct.ID, req.IdempotencyKey).Scan(&resets); err != nil {
		t.Fatal(err)
	}
	if resets != 1 {
		t.Fatalf("reset rows=%d want 1", resets)
	}
	var stale bool
	var kind, source string
	if err := pool.QueryRow(ctx, `
		SELECT kind, mark_stale, price_source FROM paper_fills
		WHERE account_id=$1 AND epoch=2 AND kind='reset_close' ORDER BY created_at DESC LIMIT 1`,
		acct.ID).Scan(&kind, &stale, &source); err != nil {
		t.Fatal(err)
	}
	if kind != "reset_close" || stale || source == "" {
		t.Fatalf("reset fill kind=%s stale=%v source=%s", kind, stale, source)
	}
	var paused *string
	var peak *float64
	if err := pool.QueryRow(ctx, `SELECT paused_by, peak_equity FROM paper_accounts WHERE id=$1`, acct.ID).Scan(&paused, &peak); err != nil {
		t.Fatal(err)
	}
	if paused == nil || *paused != "manual" || peak != nil {
		t.Fatalf("risk state paused=%v peak=%v want manual/nil", paused, peak)
	}

	again, err := repo.ResetAccountV2(ctx, s.userID, acct.ID, req, store)
	if err != nil {
		t.Fatal(err)
	}
	if again.CurrentEpoch != 3 {
		t.Fatalf("idempotent reset advanced epoch to %d", again.CurrentEpoch)
	}
	history, err := repo.AccountHistory(ctx, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].Epoch != 2 || !history[1].IsCurrent || history[1].Epoch != 3 {
		t.Fatalf("history=%+v", history)
	}
	if history[0].EquityBefore == nil {
		t.Fatal("older epoch must keep equity_before")
	}
}

func TestService_ResetAccount_FirstEpochUsesV2(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	svc := NewService(repo, true, "test-secret", time.Minute)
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

	reset, err := svc.ResetAccount(context.Background(), s.userID, acct.ID, ResetAccountRequest{
		IdempotencyKey: uuid.NewString(),
	})
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if reset == nil || reset.ResetAt == nil {
		t.Fatal("reset_at not set")
	}
	if reset.CashBalance != 1000 {
		t.Fatalf("cash after reset=%v want 1000", reset.CashBalance)
	}

	var epoch int
	if err := pool.QueryRow(context.Background(), `SELECT current_epoch FROM paper_accounts WHERE id=$1`, acct.ID).Scan(&epoch); err != nil {
		t.Fatalf("epoch: %v", err)
	}
	if epoch != 2 {
		t.Fatalf("current_epoch=%d want 2", epoch)
	}
	var resets int
	if err := pool.QueryRow(context.Background(), `
		SELECT COUNT(*)::int FROM paper_account_resets
		WHERE account_id=$1 AND epoch_from=1 AND epoch_to=2`, acct.ID).Scan(&resets); err != nil {
		t.Fatalf("resets: %v", err)
	}
	if resets != 1 {
		t.Fatalf("reset rows=%d want 1", resets)
	}
	history, err := repo.AccountHistory(context.Background(), acct.ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 2 || history[0].Epoch != 1 || history[0].IsCurrent || history[1].Epoch != 2 || !history[1].IsCurrent {
		t.Fatalf("history=%+v want epoch 1 ended + epoch 2 current", history)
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

func TestRepo_UpdateConfig_MoveAccount(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()

	first := s.account(t, repo)
	second, err := repo.CreateAccount(ctx, s.userID, CreateAccountRequest{
		Name: "second", StartingBalance: 500, Leverage: 2,
	})
	if err != nil {
		t.Fatalf("create second account: %v", err)
	}
	cfg := s.config(t, repo, first, TriggerManual)

	cfg.PaperAccountID = second.ID
	updated, err := repo.UpdateConfig(ctx, s.userID, cfg.ID, cfg)
	if err != nil {
		t.Fatalf("update config: %v", err)
	}
	if updated.PaperAccountID != second.ID {
		t.Fatalf("paper_account_id = %s, want %s", updated.PaperAccountID, second.ID)
	}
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
	// Later v2 tables depend on the v1 tables; remove them inside this
	// transaction so the v1 round-trip remains testable.
	if _, err := tx.Exec(ctx, `
		DROP TABLE IF EXISTS copy_signal_fills, position_contributions, paper_account_resets,
			copy_watch_slots, mark_snapshot, fee_schedule, migration_state CASCADE`); err != nil {
		t.Fatalf("drop v2 tables: %v", err)
	}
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

func TestRepo_ExecuteSignalV2_OpenStrict(t *testing.T) {
	pool := testPool(t)
	s := seedBase(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()
	acct := s.account(t, repo)
	cfg := s.config(t, repo, acct, TriggerAuto)
	if _, err := pool.Exec(ctx, `UPDATE paper_accounts SET current_epoch=2 WHERE id=$1`, acct.ID); err != nil {
		t.Fatal(err)
	}

	store := NewMarkStore(nil, uuid.Nil, fakeMids{m: map[string]string{"BTC": "89900"}})
	if err := store.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	in := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "BUY", Dir: "Open Long",
		Size: 0.002, Price: 90000, Tid: time.Now().UnixNano(), StartPosition: 0}
	sig, created, err := repo.CreateSignalIfAbsent(ctx, cfg, in, DirOpen)
	if err != nil || !created {
		t.Fatalf("signal: %v created=%v", err, created)
	}
	got, err := repo.ExecuteSignal(ctx, sig.ID, 0.0005, 0.005, store)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SignalExecuted {
		t.Fatalf("status=%s reason=%v", got.Status, got.Reason)
	}

	var size, entry float64
	var src uuid.UUID
	if err := pool.QueryRow(ctx, `
		SELECT size, entry_price, source_config_id FROM paper_positions
		WHERE account_id=$1 AND epoch=2 AND status='OPEN'`, acct.ID).Scan(&size, &entry, &src); err != nil {
		t.Fatal(err)
	}
	wantQty := 100.0 / 90000.0
	if math.Abs(size-wantQty) > 1e-9 || entry != 90000 || src != cfg.ID {
		t.Fatalf("position size=%v entry=%v src=%v", size, entry, src)
	}

	var traderPrice, mark float64
	var pv float64
	var source string
	if err := pool.QueryRow(ctx, `
		SELECT trader_price, mark, price_vs_trader_bps, price_source FROM paper_fills
		WHERE account_id=$1 AND epoch=2 AND kind='trade' ORDER BY created_at DESC LIMIT 1`, acct.ID).
		Scan(&traderPrice, &mark, &pv, &source); err != nil {
		t.Fatal(err)
	}
	if traderPrice != 90000 || mark != 89900 || math.Abs(pv) > 1e-9 || source == "" {
		t.Fatalf("fill trader=%v mark=%v pv=%v source=%s", traderPrice, mark, pv, source)
	}

	// Close half of the trader position: copy must close the same fraction.
	if err := store.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	store.fetcher = fakeMids{m: map[string]string{"BTC": "90900"}}
	if err := store.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	closeIn := FillIntent{Wallet: s.wallet, Coin: "BTC", Side: "SELL", Dir: "Close Long",
		Size: 0.001, Price: 91000, Tid: time.Now().UnixNano(), StartPosition: 0.002}
	closeSig, created, err := repo.CreateSignalIfAbsent(ctx, cfg, closeIn, DirClose)
	if err != nil || !created {
		t.Fatalf("close signal: %v created=%v", err, created)
	}
	got, err = repo.ExecuteSignal(ctx, closeSig.ID, 0.0005, 0.005, store)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != SignalExecuted {
		t.Fatalf("close status=%s reason=%v", got.Status, got.Reason)
	}
	var remaining, contribRemaining float64
	if err := pool.QueryRow(ctx, `
		SELECT size FROM paper_positions
		WHERE account_id=$1 AND epoch=2 AND coin='BTC' AND side='LONG' AND status='OPEN'`, acct.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT size FROM position_contributions
		WHERE account_id=$1 AND epoch=2 AND config_id=$2 AND coin='BTC' AND side='LONG' AND closed_at IS NULL`,
		acct.ID, cfg.ID).Scan(&contribRemaining); err != nil {
		t.Fatal(err)
	}
	wantRemaining := wantQty * 0.5
	if math.Abs(remaining-wantRemaining) > 1e-9 || math.Abs(contribRemaining-wantRemaining) > 1e-9 {
		t.Fatalf("remaining position=%v contrib=%v want=%v", remaining, contribRemaining, wantRemaining)
	}
	var closePrice float64
	if err := pool.QueryRow(ctx, `
		SELECT price FROM paper_fills
		WHERE account_id=$1 AND epoch=2 AND dir='close' ORDER BY created_at DESC LIMIT 1`, acct.ID).Scan(&closePrice); err != nil {
		t.Fatal(err)
	}
	wantClose := 90900 * (1 - 5.0/1e4)
	if math.Abs(closePrice-wantClose) > 1e-6 {
		t.Fatalf("close price=%v want=%v", closePrice, wantClose)
	}
}
