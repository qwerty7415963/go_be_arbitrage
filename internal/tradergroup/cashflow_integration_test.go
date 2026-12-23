//go:build integration

package tradergroup

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/database"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func setupCashflowFixture(t *testing.T, n int) (*pgxpool.Pool, *Repository, *trader.Repository, uuid.UUID, uuid.UUID, *Group, []string) {
	t.Helper()
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userID := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, n)

	g, err := repo.Create(ctx, userID, "CF-"+uuid.NewString()[:8], "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE id=$1`, g.ID) })
	if n > 0 {
		items := make([]MemberInput, 0, n)
		for _, a := range addrs {
			items = append(items, MemberInput{Venue: "tradergroup-test-venue", WalletAddress: a})
		}
		if added, _, err := repo.AddMembers(ctx, g.ID, userID, items); err != nil || int(added) != n {
			t.Fatalf("add members: err=%v added=%d want=%d", err, added, n)
		}
	}
	return pool, repo, trader.NewRepository(pool), userID, venueID, g, addrs
}

type equitySeed struct {
	day        time.Time
	start, end float64
}

func seedWalletEquityAndSync(t *testing.T, tr *trader.Repository, pool *pgxpool.Pool, venueID uuid.UUID, addr string, days []equitySeed) {
	t.Helper()
	ctx := context.Background()
	for _, d := range days {
		start, end, peak := d.start, d.end, d.end
		if err := tr.UpsertEquityDaily(ctx, venueID, addr, trader.EquityDay{
			Date: d.day.UTC().Truncate(24 * time.Hour), StartEquity: &start, EndEquity: &end, PeakEquity: &peak,
		}); err != nil {
			t.Fatalf("seed equity: %v", err)
		}
	}
	if _, err := tr.EnsureSyncState(ctx, venueID, addr); err != nil {
		t.Fatalf("ensure sync state: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE trader_sync_state SET sync_status='ready', last_positions_sync_at=NOW()
		WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr); err != nil {
		t.Fatalf("mark sync ready: %v", err)
	}
}

type cfStateSeed struct {
	status      string
	lookback    int
	lastSuccess *time.Time
	lastAttempt time.Time
	attempts    int
	nextRetry   *time.Time
	lastError   *string
}

func seedCFState(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr string, s cfStateSeed) {
	t.Helper()
	if s.lastAttempt.IsZero() {
		s.lastAttempt = time.Now().UTC()
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO trader_wallet_cashflow_state
			(venue_id, wallet_address, status, lookback_days, last_success_at,
			 last_attempt_at, attempts, next_retry_at, last_error, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$6)
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET
			status=EXCLUDED.status, lookback_days=EXCLUDED.lookback_days,
			last_success_at=EXCLUDED.last_success_at, last_attempt_at=EXCLUDED.last_attempt_at,
			attempts=EXCLUDED.attempts, next_retry_at=EXCLUDED.next_retry_at,
			last_error=EXCLUDED.last_error, updated_at=EXCLUDED.updated_at`,
		venueID, addr, s.status, s.lookback, s.lastSuccess, s.lastAttempt, s.attempts, s.nextRetry, s.lastError); err != nil {
		t.Fatalf("seed cashflow state: %v", err)
	}
}

func seedCFDaily(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr string, flows map[time.Time]float64) {
	t.Helper()
	for day, cf := range flows {
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO trader_wallet_daily_cashflow (venue_id, wallet_address, stat_date, cashflow, updated_at)
			VALUES ($1,$2,$3,$4,NOW())
			ON CONFLICT (venue_id, wallet_address, stat_date) DO UPDATE SET cashflow=EXCLUDED.cashflow`,
			venueID, addr, day.UTC().Truncate(24*time.Hour), cf); err != nil {
			t.Fatalf("seed daily cashflow: %v", err)
		}
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func findListItem(t *testing.T, items []*GroupListItem, id uuid.UUID) *GroupListItem {
	t.Helper()
	for _, it := range items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("group %s not found in list", id)
	return nil
}

func setupP2MigrateTestDB(t *testing.T) string {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	const dbName = "arbitrage_p2_cashflow_migrate_test"
	adminDSN := fmt.Sprintf("postgres://test:test@%s:%s/postgres?sslmode=disable", host, port)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect maintenance db: %v", err)
	}
	if err := admin.Ping(ctx); err != nil {
		admin.Close()
		t.Fatalf("ping maintenance db: %v", err)
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName)); err != nil {
		admin.Close()
		t.Fatalf("drop test db: %v", err)
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", dbName)); err != nil {
		admin.Close()
		t.Fatalf("create test db: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ccancel()
		_, _ = admin.Exec(cctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
		admin.Close()
	})
	return fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, dbName)
}

func TestMigrate_000070_WalletCashflowUpDownUp(t *testing.T) {
	url := setupP2MigrateTestDB(t)
	if _, err := database.RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect migrated db: %v", err)
	}
	defer pool.Close()
	tableExists := func(name string) bool {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", name, err)
		}
		return exists
	}
	for _, name := range []string{"trader_wallet_daily_cashflow", "trader_wallet_cashflow_state"} {
		if !tableExists(name) {
			t.Fatalf("%s missing after up", name)
		}
	}
	if _, err := database.RunMigrate(url, []string{"goto", "69"}); err != nil {
		t.Fatalf("migrate goto 69: %v", err)
	}
	for _, name := range []string{"trader_wallet_daily_cashflow", "trader_wallet_cashflow_state"} {
		if tableExists(name) {
			t.Fatalf("%s still present after down", name)
		}
	}
	if _, err := database.RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate re-up: %v", err)
	}
	if !tableExists("trader_wallet_daily_cashflow") || !tableExists("trader_wallet_cashflow_state") {
		t.Fatal("tables missing after re-up")
	}
}

func TestRepo_List_CashflowDBOnlyBatchQueriesAndZeroRows(t *testing.T) {
	pool, repo, tr, userID, venueID, g1, addrs1 := setupCashflowFixture(t, 1)
	now := time.Now().UTC()
	day := now.AddDate(0, 0, -2).Truncate(24 * time.Hour)
	// First list: 1 member, 2 batch queries.
	seedWalletEquityAndSync(t, tr, pool, venueID, addrs1[0], []equitySeed{{day: day, start: 100, end: 110}})
	seedCFState(t, pool, venueID, addrs1[0], cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now)})
	seedCFDaily(t, pool, venueID, addrs1[0], map[time.Time]float64{day: 5})

	var legacyCalls atomic.Int64
	repo.WithTransferFetcher(func(ctx context.Context, venueCode, addr string, days int) (*trader.TransfersPage, error) {
		legacyCalls.Add(1)
		return nil, errors.New("live fetcher must not be called")
	})
	workerCalls := atomic.Int64{}
	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		workerCalls.Add(1)
		return &trader.TransfersPage{}, nil
	})

	before := repo.CashflowReadQueries()
	items, _, err := repo.List(context.Background(), userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list 1 member: %v", err)
	}
	if got := repo.CashflowReadQueries() - before; got != 2 {
		t.Errorf("cashflow batch queries for 1 member=%d want 2", got)
	}
	item := findListItem(t, items, g1.ID)
	if item.Partial {
		t.Error("valid ready state must not be partial")
	}
	if item.ROI == nil {
		t.Error("valid ready state must compute ROI")
	}
	if legacyCalls.Load() != 0 {
		t.Errorf("legacy transfer fetcher called %d times during List", legacyCalls.Load())
	}
	if workerCalls.Load() != 0 {
		t.Errorf("live cashflow fetcher called %d times from List", workerCalls.Load())
	}
	if c := repo.CashflowCounters(); c.Queued != 0 || c.StaleReads != 0 {
		t.Errorf("valid list must not enqueue; counters=%+v", c)
	}

	// Add a group with 6 more members: query count must stay 2.
	g2, err := repo.Create(context.Background(), userID, "CF-more-"+uuid.NewString()[:8], "")
	if err != nil {
		t.Fatalf("create g2: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE id=$1`, g2.ID) })
	addrs2 := seedRegistry(t, pool, venueID, 6)
	itemsIn := make([]MemberInput, 0, len(addrs2))
	for _, a := range addrs2 {
		seedWalletEquityAndSync(t, tr, pool, venueID, a, []equitySeed{{day: day, start: 200, end: 210}})
		// Zero daily rows but valid ready state => successful zero-flow wallet.
		seedCFState(t, pool, venueID, a, cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now)})
		itemsIn = append(itemsIn, MemberInput{Venue: "tradergroup-test-venue", WalletAddress: a})
	}
	if _, _, err := repo.AddMembers(context.Background(), g2.ID, userID, itemsIn); err != nil {
		t.Fatalf("add g2 members: %v", err)
	}
	before = repo.CashflowReadQueries()
	items, _, err = repo.List(context.Background(), userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list 7 members: %v", err)
	}
	if got := repo.CashflowReadQueries() - before; got != 2 {
		t.Errorf("cashflow batch queries for 7 members=%d want 2", got)
	}
	g2Item := findListItem(t, items, g2.ID)
	if g2Item.Partial || g2Item.ROI == nil {
		t.Errorf("zero-row ready wallets must be valid: partial=%v roi=%v", g2Item.Partial, g2Item.ROI)
	}
}

func TestRepo_List_CashflowMatchesLegacyFixture(t *testing.T) {
	pool, repo, tr, userID, venueID, g, addrs := setupCashflowFixture(t, 1)
	ctx := context.Background()
	now := time.Now().UTC()
	d1 := now.AddDate(0, 0, -2).Truncate(24 * time.Hour)
	d2 := now.AddDate(0, 0, -1).Truncate(24 * time.Hour)
	seedWalletEquityAndSync(t, tr, pool, venueID, addrs[0], []equitySeed{
		{day: d1, start: 100, end: 120},
		{day: d2, start: 120, end: 130},
	})

	rows := []trader.TransferDTO{
		{Time: d1.Add(5 * time.Hour), UsdcValue: f64(10), IsDeposit: bptr(true)},
		{Time: d2.Add(5 * time.Hour), UsdcValue: f64(4), IsDeposit: bptr(false)},
	}
	legacyRepo := NewRepository(pool).WithTransferFetcher(func(ctx context.Context, venueCode, addr string, days int) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{Rows: rows}, nil
	})
	k := walletKey{venueID: venueID, addr: addrs[0]}
	legacyFlows, ok := legacyRepo.walletCashFlows(ctx, k, 30)
	if !ok {
		t.Fatal("legacy walletCashFlows fixture failed")
	}
	seedCFState(t, pool, venueID, addrs[0], cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now)})
	seedCFDaily(t, pool, venueID, addrs[0], legacyFlows)

	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{}, nil
	})
	items, _, err := repo.List(ctx, userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	item := findListItem(t, items, g.ID)
	// Expected TWR with legacy cash flows subtracted from day ends.
	points := []TWREquityPoint{
		{Date: d1, Start: 100, End: 120 - legacyFlows[d1], Valid: true},
		{Date: d2, Start: 120, End: 130 - legacyFlows[d2], Valid: true},
	}
	want := TWRChain(points)
	if item.Partial {
		t.Error("fixture must not be partial")
	}
	if item.ROI == nil || want == nil {
		t.Fatalf("roi missing: got=%v want=%v", item.ROI, want)
	}
	if math.Abs(*item.ROI-*want) > 1e-9 {
		t.Errorf("roi=%v want=%v", *item.ROI, *want)
	}
}

func TestRepo_List_CashflowInvalidStatesAndALL(t *testing.T) {
	now := time.Now().UTC()
	day := now.AddDate(0, 0, -2).Truncate(24 * time.Hour)

	cases := []struct {
		name       string
		period     string
		seedState  bool
		state      cfStateSeed
		wantQueued int64
		wantStale  int64
		wantQuery  int64
	}{
		{
			name:       "stale",
			period:     "30D",
			seedState:  true,
			state:      cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now.Add(-2 * time.Hour))},
			wantQueued: 1, wantStale: 1, wantQuery: 1,
		},
		{
			name:       "error",
			period:     "30D",
			seedState:  true,
			state:      cfStateSeed{status: "error", lookback: 180, lastSuccess: ptrTime(now)},
			wantQueued: 1, wantStale: 1, wantQuery: 1,
		},
		{
			name:       "insufficient_lookback",
			period:     "30D",
			seedState:  true,
			state:      cfStateSeed{status: "ready", lookback: 7, lastSuccess: ptrTime(now)},
			wantQueued: 1, wantStale: 1, wantQuery: 1,
		},
		{
			name:       "missing_state",
			period:     "30D",
			seedState:  false,
			wantQueued: 1, wantStale: 1, wantQuery: 1,
		},
		{
			name:       "ALL_never_enqueues",
			period:     trader.PeriodALL,
			seedState:  true,
			state:      cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now)},
			wantQueued: 0, wantStale: 0, wantQuery: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool, repo, tr, userID, venueID, g, addrs := setupCashflowFixture(t, 1)
			seedWalletEquityAndSync(t, tr, pool, venueID, addrs[0], []equitySeed{{day: day, start: 100, end: 110}})
			if tc.seedState {
				seedCFState(t, pool, venueID, addrs[0], tc.state)
			}
			repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
				return &trader.TransfersPage{}, nil
			})
			before := repo.CashflowReadQueries()
			items, _, err := repo.List(context.Background(), userID, ListGroupsParams{Page: 1, PageSize: 20, Period: tc.period})
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			item := findListItem(t, items, g.ID)
			if !item.Partial {
				t.Error("invalid cash-flow state must yield partial=true")
			}
			if item.ROI != nil {
				t.Errorf("invalid cash-flow state must yield ROI=nil, got %v", *item.ROI)
			}
			if got := repo.CashflowReadQueries() - before; got != tc.wantQuery {
				t.Errorf("read queries=%d want %d", got, tc.wantQuery)
			}
			c := repo.CashflowCounters()
			if c.Queued != tc.wantQueued {
				t.Errorf("queued=%d want %d", c.Queued, tc.wantQueued)
			}
			if c.StaleReads != tc.wantStale {
				t.Errorf("stale_reads=%d want %d", c.StaleReads, tc.wantStale)
			}
		})
	}
}

func TestRepo_AddMembers_TriggersEnqueueOnce(t *testing.T) {
	pool, repo, _, userID, venueID, g, _ := setupCashflowFixture(t, 0)
	ctx := context.Background()
	addrs := seedRegistry(t, pool, venueID, 1)
	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{}, nil
	})
	if added, _, err := repo.AddMembers(ctx, g.ID, userID, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0]},
	}); err != nil || added != 1 {
		t.Fatalf("add: err=%v added=%d", err, added)
	}
	if c := repo.CashflowCounters(); c.Queued != 1 {
		t.Fatalf("queued=%d want 1 after add", c.Queued)
	}
	// Idempotent skip must not enqueue again.
	if added, _, err := repo.AddMembers(ctx, g.ID, userID, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0]},
	}); err != nil || added != 0 {
		t.Fatalf("re-add: err=%v added=%d", err, added)
	}
	if c := repo.CashflowCounters(); c.Queued != 1 {
		t.Errorf("queued=%d want 1 after idempotent skip", c.Queued)
	}
}

func TestRepo_Worker_PaginationPersistAndListRoundTrip(t *testing.T) {
	pool, repo, tr, userID, venueID, g, addrs := setupCashflowFixture(t, 1)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	day := now.AddDate(0, 0, -2).Truncate(24 * time.Hour)
	seedWalletEquityAndSync(t, tr, pool, venueID, addrs[0], []equitySeed{{day: day, start: 100, end: 120}})

	// Older-than-window row must be removed on success.
	oldDay := now.AddDate(0, 0, -cashflowLookbackDays-10).Truncate(24 * time.Hour)
	seedCFDaily(t, pool, venueID, addrs[0], map[time.Time]float64{oldDay: 99})

	var calls atomic.Int64
	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		calls.Add(1)
		if days != cashflowLookbackDays || limit != cashflowFetchLimit {
			t.Errorf("fetch args days=%d limit=%d", days, limit)
		}
		switch cursor {
		case "":
			return &trader.TransfersPage{
				Rows:       []trader.TransferDTO{{Time: day.Add(time.Hour), UsdcValue: f64(10), IsDeposit: bptr(true)}},
				HasMore:    true,
				NextCursor: "p2",
			}, nil
		case "p2":
			return &trader.TransfersPage{
				Rows: []trader.TransferDTO{{Time: day.Add(2 * time.Hour), UsdcValue: f64(3), IsDeposit: bptr(true)}},
			}, nil
		default:
			t.Fatalf("unexpected cursor %q", cursor)
			return nil, nil
		}
	})
	w := repo.cashflowWorker
	w.now = func() time.Time { return now }
	k := walletKey{venueID: venueID, addr: addrs[0]}
	if err := w.processJob(ctx, k); err != nil {
		t.Fatalf("processJob: %v", err)
	}
	if calls.Load() != 2 {
		t.Errorf("fetch calls=%d want 2", calls.Load())
	}

	var status string
	var lookback, attempts int
	var lastSuccess, nextRetry *time.Time
	var lastError *string
	if err := pool.QueryRow(ctx, `
		SELECT status, lookback_days, last_success_at, attempts, next_retry_at, last_error
		FROM trader_wallet_cashflow_state WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addrs[0]).Scan(&status, &lookback, &lastSuccess, &attempts, &nextRetry, &lastError); err != nil {
		t.Fatalf("read state: %v", err)
	}
	if status != "ready" || lookback != 180 || attempts != 0 || lastError != nil || nextRetry != nil {
		t.Errorf("state mismatch: status=%s lookback=%d attempts=%d next=%v err=%v", status, lookback, attempts, nextRetry, lastError)
	}
	if lastSuccess == nil || !lastSuccess.Equal(now) {
		t.Errorf("last_success_at=%v want %v", lastSuccess, now)
	}
	var daily float64
	if err := pool.QueryRow(ctx, `
		SELECT cashflow FROM trader_wallet_daily_cashflow
		WHERE venue_id=$1 AND wallet_address=$2 AND stat_date=$3`,
		venueID, addrs[0], day).Scan(&daily); err != nil {
		t.Fatalf("read daily: %v", err)
	}
	if daily != 13 {
		t.Errorf("daily cashflow=%v want 13", daily)
	}
	var oldCount int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM trader_wallet_daily_cashflow
		WHERE venue_id=$1 AND wallet_address=$2 AND stat_date=$3`,
		venueID, addrs[0], oldDay).Scan(&oldCount); err != nil {
		t.Fatalf("count old daily: %v", err)
	}
	if oldCount != 0 {
		t.Error("rows older than lookback window must be deleted")
	}

	items, _, err := repo.List(ctx, userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list after refresh: %v", err)
	}
	item := findListItem(t, items, g.ID)
	if item.Partial || item.ROI == nil {
		t.Errorf("list after worker refresh must be valid: partial=%v roi=%v", item.Partial, item.ROI)
	}
	if c := repo.CashflowCounters(); c.Refreshed != 1 {
		t.Errorf("refreshed counter=%d want 1", c.Refreshed)
	}
}

func TestRepo_Worker_FailureBackoffPreservesLastSuccessAndSkipsNotDue(t *testing.T) {
	pool, repo, _, _, venueID, _, addrs := setupCashflowFixture(t, 1)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	prevSuccess := now.Add(-2 * time.Hour)
	day := now.AddDate(0, 0, -2).Truncate(24 * time.Hour)
	seedCFState(t, pool, venueID, addrs[0], cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(prevSuccess)})
	seedCFDaily(t, pool, venueID, addrs[0], map[time.Time]float64{day: 5})

	var calls atomic.Int64
	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		calls.Add(1)
		return nil, errors.New("upstream 429 retry-after")
	})
	w := repo.cashflowWorker
	w.now = func() time.Time { return now }
	k := walletKey{venueID: venueID, addr: addrs[0]}

	if err := w.processJob(ctx, k); err == nil {
		t.Fatal("expected failure")
	}
	readState := func() (status string, lookback, attempts int, lastSuccess, nextRetry *time.Time, lastError *string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `
			SELECT status, lookback_days, attempts, last_success_at, next_retry_at, last_error
			FROM trader_wallet_cashflow_state WHERE venue_id=$1 AND wallet_address=$2`,
			venueID, addrs[0]).Scan(&status, &lookback, &attempts, &lastSuccess, &nextRetry, &lastError); err != nil {
			t.Fatalf("read state: %v", err)
		}
		return
	}
	status, lookback, attempts, lastSuccess, nextRetry, lastError := readState()
	if status != "error" || lookback != 180 || attempts != 1 {
		t.Errorf("state after 1 failure: status=%s lookback=%d attempts=%d", status, lookback, attempts)
	}
	if lastSuccess == nil || !lastSuccess.Equal(prevSuccess) {
		t.Errorf("last_success_at must be preserved: got %v want %v", lastSuccess, prevSuccess)
	}
	if nextRetry == nil || !nextRetry.Equal(now.Add(time.Minute)) {
		t.Errorf("next_retry_at=%v want %v", nextRetry, now.Add(time.Minute))
	}
	if lastError == nil || *lastError == "" {
		t.Error("last_error must be populated")
	}
	var daily int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM trader_wallet_daily_cashflow WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addrs[0]).Scan(&daily); err != nil || daily != 1 {
		t.Errorf("existing daily rows must be kept on failure: count=%d err=%v", daily, err)
	}

	// Immediate retry must be skipped while next_retry_at is in the future.
	if err := w.processJob(ctx, k); err != nil {
		t.Fatalf("not-due retry returned error: %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("not-due retry fetched again: calls=%d", calls.Load())
	}
	_, _, attempts, _, _, _ = readState()
	if attempts != 1 {
		t.Errorf("not-due retry changed attempts=%d", attempts)
	}

	// Make due and fail again -> attempts 2, backoff 5m.
	past := now.Add(-time.Second)
	if _, err := pool.Exec(ctx, `UPDATE trader_wallet_cashflow_state SET next_retry_at=$3 WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addrs[0], past); err != nil {
		t.Fatalf("make due: %v", err)
	}
	if err := w.processJob(ctx, k); err == nil {
		t.Fatal("expected second failure")
	}
	status, lookback, attempts, lastSuccess, nextRetry, _ = readState()
	if status != "error" || lookback != 180 || attempts != 2 {
		t.Errorf("state after 2 failures: status=%s lookback=%d attempts=%d", status, lookback, attempts)
	}
	if lastSuccess == nil || !lastSuccess.Equal(prevSuccess) {
		t.Errorf("last_success_at must still be preserved: %v", lastSuccess)
	}
	if nextRetry == nil || !nextRetry.Equal(now.Add(5*time.Minute)) {
		t.Errorf("next_retry_at=%v want %v", nextRetry, now.Add(5*time.Minute))
	}
	if c := repo.CashflowCounters(); c.Failed != 2 || c.Refreshed != 0 {
		t.Errorf("counters failed=%d refreshed=%d want 2/0", c.Failed, c.Refreshed)
	}
}

func TestRepo_Worker_PageCapFailsWithoutPartialRows(t *testing.T) {
	pool, repo, _, _, venueID, _, addrs := setupCashflowFixture(t, 1)
	ctx := context.Background()
	now := time.Now().UTC()
	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{
			Rows:       []trader.TransferDTO{{Time: now, UsdcValue: f64(10), IsDeposit: bptr(true)}},
			HasMore:    true,
			NextCursor: "more",
		}, nil
	})
	w := repo.cashflowWorker
	w.now = func() time.Time { return now }
	k := walletKey{venueID: venueID, addr: addrs[0]}
	if err := w.processJob(ctx, k); err == nil {
		t.Fatal("expected page cap failure")
	}
	var daily int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM trader_wallet_daily_cashflow WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addrs[0]).Scan(&daily); err != nil || daily != 0 {
		t.Errorf("partial rows must not persist: count=%d err=%v", daily, err)
	}
	var status string
	var attempts int
	if err := pool.QueryRow(ctx, `
		SELECT status, attempts FROM trader_wallet_cashflow_state WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addrs[0]).Scan(&status, &attempts); err != nil {
		t.Fatalf("read state: %v", err)
	}
	if status != "error" || attempts != 1 {
		t.Errorf("state after cap failure: status=%s attempts=%d", status, attempts)
	}
}

func TestRepo_Worker_RepairSweepSelection(t *testing.T) {
	pool, repo, _, _, venueID, _, addrs := setupCashflowFixture(t, 5)
	now := time.Now().UTC().Truncate(time.Second)
	freshTime := now
	staleTime := now.Add(-2 * time.Hour)
	futureRetry := now.Add(10 * time.Minute)
	pastRetry := now.Add(-time.Minute)

	// 0: fresh ready -> skip
	seedCFState(t, pool, venueID, addrs[0], cfStateSeed{status: "ready", lookback: 180, lastSuccess: &freshTime})
	// 1: stale ready -> select
	seedCFState(t, pool, venueID, addrs[1], cfStateSeed{status: "ready", lookback: 180, lastSuccess: &staleTime})
	// 2: error due -> select
	seedCFState(t, pool, venueID, addrs[2], cfStateSeed{status: "error", lookback: 180, lastSuccess: &staleTime, nextRetry: &pastRetry})
	// 3: error not due -> skip
	seedCFState(t, pool, venueID, addrs[3], cfStateSeed{status: "error", lookback: 180, lastSuccess: &staleTime, nextRetry: &futureRetry})
	// 4: missing state -> select

	// Non-member wallet with error state due must never be swept.
	extra := seedRegistry(t, pool, venueID, 1)[0]
	seedCFState(t, pool, venueID, extra, cfStateSeed{status: "error", lookback: 180, lastSuccess: &staleTime, nextRetry: &pastRetry})

	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{}, nil
	})
	w := repo.cashflowWorker
	w.now = func() time.Time { return now }
	if _, err := w.repairSweep(context.Background()); err != nil {
		t.Fatalf("repairSweep: %v", err)
	}
	got := map[string]bool{}
	for {
		select {
		case k := <-w.queue:
			got[k.addr] = true
		default:
			goto drained
		}
	}
drained:
	want := map[string]bool{addrs[1]: true, addrs[2]: true, addrs[4]: true}
	for a := range want {
		if !got[a] {
			t.Errorf("expected %s to be swept, got %v", a, got)
		}
	}
	if got[addrs[0]] || got[addrs[3]] || got[extra] {
		t.Errorf("fresh/not-due/non-member wallet was swept: %v", got)
	}
}

func TestRepo_Worker_RepairSweepLimit200(t *testing.T) {
	pool, repo, _, userID, venueID, g, _ := setupCashflowFixture(t, 0)
	ctx := context.Background()
	addrs := seedRegistry(t, pool, venueID, 205)
	// Insert memberships directly to avoid enqueuing during setup.
	for _, a := range addrs {
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_group_members (group_id, venue_id, wallet_address)
			VALUES ($1,$2,$3)`, g.ID, venueID, a); err != nil {
			t.Fatalf("insert member: %v", err)
		}
	}
	_ = userID
	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{}, nil
	})
	n, err := repo.cashflowWorker.repairSweep(ctx)
	if err != nil {
		t.Fatalf("repairSweep: %v", err)
	}
	if n != cashflowRepairBatch {
		t.Errorf("repair sweep selected %d want cap %d", n, cashflowRepairBatch)
	}
}

func TestRepo_Worker_CleanupOrphans(t *testing.T) {
	pool, repo, _, _, venueID, _, addrs := setupCashflowFixture(t, 2)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, a := range addrs {
		seedCFState(t, pool, venueID, a, cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now)})
		seedCFDaily(t, pool, venueID, a, map[time.Time]float64{now.Truncate(24 * time.Hour): 1})
	}
	// Orphan wallet (never a member) with rows.
	orphan := seedRegistry(t, pool, venueID, 1)[0]
	seedCFState(t, pool, venueID, orphan, cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now)})
	seedCFDaily(t, pool, venueID, orphan, map[time.Time]float64{now.Truncate(24 * time.Hour): 1})

	// Removed member also becomes orphan.
	if _, err := pool.Exec(ctx, `DELETE FROM trader_group_members WHERE venue_id=$1 AND wallet_address=$2`, venueID, addrs[1]); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	repo.WithCashflowFetcher(func(ctx context.Context, venueCode, addr string, days, limit int, cursor string) (*trader.TransfersPage, error) {
		return &trader.TransfersPage{}, nil
	})
	if _, err := repo.cashflowWorker.cleanupOrphans(ctx); err != nil {
		t.Fatalf("cleanupOrphans: %v", err)
	}
	countRows := func(addr string) (state, daily int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM trader_wallet_cashflow_state WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr).Scan(&state); err != nil {
			t.Fatalf("count state: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM trader_wallet_daily_cashflow WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr).Scan(&daily); err != nil {
			t.Fatalf("count daily: %v", err)
		}
		return
	}
	if s, d := countRows(addrs[0]); s != 1 || d != 1 {
		t.Errorf("current member rows must be retained: state=%d daily=%d", s, d)
	}
	for _, gone := range []string{orphan, addrs[1]} {
		if s, d := countRows(gone); s != 0 || d != 0 {
			t.Errorf("orphan %s rows must be deleted: state=%d daily=%d", gone, s, d)
		}
	}
}
