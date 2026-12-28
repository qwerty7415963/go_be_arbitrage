//go:build integration

package tradergroup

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
	"github.com/qwerty7415963/go_be_arbitrage/internal/database"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func setupP3MigrateTestDB(t *testing.T) string {
	t.Helper()
	host := "localhost"
	if v := os.Getenv("ARBITRAGE_DB_HOST"); v != "" {
		host = v
	}
	port := "5433"
	if v := os.Getenv("ARBITRAGE_DB_PORT"); v != "" {
		port = v
	}
	const dbName = "arbitrage_p3_group_summary_migrate_test"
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

func TestMigrate_000071_PerfPhase3UpDownUp(t *testing.T) {
	url := setupP3MigrateTestDB(t)
	if _, err := database.RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect migrated db: %v", err)
	}
	defer pool.Close()
	exists := func(name string) bool {
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok); err != nil {
			t.Fatalf("check %s: %v", name, err)
		}
		return ok
	}
	for _, name := range []string{"trader_group_summaries", "trader_group_summary_versions", "idx_group_summaries_computed_at", "idx_equity_wallet_date_perp"} {
		if !exists(name) {
			t.Fatalf("%s missing after up", name)
		}
	}
	if !exists("idx_equity_wallet_date") {
		t.Fatal("existing idx_equity_wallet_date must be kept")
	}
	if _, err := database.RunMigrate(url, []string{"goto", "70"}); err != nil {
		t.Fatalf("migrate goto 70: %v", err)
	}
	for _, name := range []string{"trader_group_summaries", "trader_group_summary_versions", "idx_group_summaries_computed_at", "idx_equity_wallet_date_perp"} {
		if exists(name) {
			t.Fatalf("%s still present after down", name)
		}
	}
	if !exists("idx_equity_wallet_date") {
		t.Fatal("down migration dropped existing idx_equity_wallet_date")
	}
	if _, err := database.RunMigrate(url, []string{"up"}); err != nil {
		t.Fatalf("migrate re-up: %v", err)
	}
	for _, name := range []string{"trader_group_summaries", "trader_group_summary_versions", "idx_group_summaries_computed_at", "idx_equity_wallet_date_perp"} {
		if !exists(name) {
			t.Fatalf("%s missing after re-up", name)
		}
	}
}

func floatPtrEqualTol(a, b *float64, tol float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return math.Abs(*a-*b) <= tol
}

func compareGroupItems(t *testing.T, label string, got, want []*GroupListItem) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: item count=%d want %d", label, len(got), len(want))
	}
	const tol = 1e-8
	for i := range want {
		g, w := got[i], want[i]
		if g.ID != w.ID || g.Name != w.Name || g.Description != w.Description ||
			g.IsFavorite != w.IsFavorite || g.NotifyEnabled != w.NotifyEnabled ||
			g.MemberCount != w.MemberCount || g.FollowedCount != w.FollowedCount ||
			g.WindowDays != w.WindowDays || g.OpenPositions != w.OpenPositions ||
			g.DataStatus != w.DataStatus || g.Partial != w.Partial ||
			g.MissingWallets != w.MissingWallets || !g.UpdatedAt.Equal(w.UpdatedAt) {
			t.Errorf("%s[%d] scalar mismatch:\n got=%+v\nwant=%+v", label, i, g, w)
		}
		if !floatPtrEqualTol(g.AccountValue, w.AccountValue, tol) ||
			!floatPtrEqualTol(g.UnrealizedPnL, w.UnrealizedPnL, tol) ||
			!floatPtrEqualTol(g.ROI, w.ROI, tol) ||
			!floatPtrEqualTol(g.Volume, w.Volume, tol) ||
			!floatPtrEqualTol(g.WinRate, w.WinRate, tol) {
			t.Errorf("%s[%d] metric mismatch:\n got=%+v\nwant=%+v", label, i, g, w)
		}
	}
}

func seedSummaryFixtureGroup(t *testing.T, pool *pgxpool.Pool, trRepo *Repository, userID uuid.UUID, name string, n int) (*Group, []string) {
	t.Helper()
	ctx := context.Background()
	venueID := testVenueID(t, pool)
	addrs := []string{}
	if n > 0 {
		addrs = seedRegistry(t, pool, venueID, n)
	}
	g, err := trRepo.Create(ctx, userID, name, "desc-"+name)
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE id=$1`, g.ID) })
	if n > 0 {
		items := make([]MemberInput, 0, n)
		for _, a := range addrs {
			items = append(items, MemberInput{Venue: "tradergroup-test-venue", WalletAddress: a})
		}
		if added, _, err := trRepo.AddMembers(ctx, g.ID, userID, items); err != nil || int(added) != n {
			t.Fatalf("add members: err=%v added=%d want %d", err, added, n)
		}
	}
	return g, addrs
}

func resetSummaryQueue(r *Repository) {
	if r == nil || r.summaryWorker == nil {
		return
	}
	w := r.summaryWorker
	w.mu.Lock()
	w.pending = map[groupSummaryJob]struct{}{}
	w.dirty = map[groupSummaryJob]struct{}{}
	w.mu.Unlock()
	for {
		select {
		case <-w.queue:
		default:
			return
		}
	}
}

func seedGroupWalletData(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr string, now time.Time) {
	t.Helper()
	tr := trader.NewRepository(pool)
	day := now.Truncate(24 * time.Hour)
	seedWalletEquityAndSync(t, tr, pool, venueID, addr, []equitySeed{
		{day: day.AddDate(0, 0, -2), start: 100, end: 105},
		{day: day.AddDate(0, 0, -1), start: 105, end: 110},
		{day: day, start: 110, end: 120},
	})
	seedCFState(t, pool, venueID, addr, cfStateSeed{status: "ready", lookback: 180, lastSuccess: ptrTime(now)})
	seedCFDaily(t, pool, venueID, addr, map[time.Time]float64{day.AddDate(0, 0, -1): 5})
}

func TestRepo_List_SummaryParityAllPeriods(t *testing.T) {
	ctx := context.Background()
	pool, repo, _, userID, venueID, g1, addrs1 := setupCashflowFixture(t, 2)
	now := time.Now().UTC()
	for _, a := range addrs1 {
		seedGroupWalletData(t, pool, venueID, a, now)
	}
	gEmpty, err := repo.Create(ctx, userID, "Parity-empty-"+uuid.NewString()[:8], "empty")
	if err != nil {
		t.Fatalf("create empty: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE id=$1`, gEmpty.ID) })

	periods := []string{"1D", "7D", "30D", "90D", "ALL"}
	for _, period := range periods {
		for _, p := range []ListGroupsParams{
			{Page: 1, PageSize: 20, Period: period, Sort: "name", Dir: "asc"},
			{Page: 1, PageSize: 1, Period: period, Sort: "account_value", Dir: "desc"},
			{Page: 1, PageSize: 20, Period: period, Sort: "created_at", Dir: "desc", Status: "empty"},
		} {
			liveP, totalP, err := repo.List(ctx, userID, p)
			if err != nil {
				t.Fatalf("live list %s params: %v", period, err)
			}
			if err := repo.refreshGroupSummary(ctx, g1.ID, period, now); err != nil {
				t.Fatalf("refresh g1 %s: %v", period, err)
			}
			if err := repo.refreshGroupSummary(ctx, gEmpty.ID, period, now); err != nil {
				t.Fatalf("refresh empty %s: %v", period, err)
			}
			fastP, fastTotal, err := repo.List(ctx, userID, p)
			if err != nil {
				t.Fatalf("fast list %s: %v", period, err)
			}
			if fastTotal != totalP {
				t.Errorf("%s total=%d want %d", period, fastTotal, totalP)
			}
			compareGroupItems(t, fmt.Sprintf("%s/%+v", period, p), fastP, liveP)
			// Remove summaries so the next param set starts from fallback as well.
			_, _ = pool.Exec(ctx, `DELETE FROM trader_group_summaries WHERE group_id = ANY($1)`, []uuid.UUID{g1.ID, gEmpty.ID})
		}
	}
}

func TestRepo_List_SummaryFreshnessFastPathAndStaleFallback(t *testing.T) {
	ctx := context.Background()
	pool, repo, _, userID, venueID, g, addrs := setupCashflowFixture(t, 1)
	now := time.Now().UTC()
	seedGroupWalletData(t, pool, venueID, addrs[0], now)

	// Fresh summary with distinctive synthetic values proves the fast path.
	av, mc := 12345.0, 99
	fresh := groupSummary{
		GroupID: g.ID, Period: "30D", MemberCount: mc, WindowDays: 30,
		AccountValue: &av, DataStatus: "ready", Partial: false, MissingWallets: 0,
		ComputedAt: now.Add(-14 * time.Minute),
	}
	if err := repo.upsertGroupSummary(ctx, fresh); err != nil {
		t.Fatalf("seed fresh summary: %v", err)
	}
	resetSummaryQueue(repo)
	before := repo.GroupSummaryCounters()
	items, _, err := repo.List(ctx, userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list fresh: %v", err)
	}
	item := findListItem(t, items, g.ID)
	if item.MemberCount != 99 || item.AccountValue == nil || *item.AccountValue != 12345 {
		t.Errorf("fresh summary not used: member_count=%d account=%v", item.MemberCount, item.AccountValue)
	}
	if c := repo.GroupSummaryCounters(); c.StaleReads != before.StaleReads || c.Queued != before.Queued {
		t.Errorf("fresh fast path must not read stale/enqueue: before=%+v after=%+v", before, c)
	}

	// Stale (>15m) summary must fall back to live and enqueue non-blocking.
	if _, err := pool.Exec(ctx, `UPDATE trader_group_summaries SET computed_at = $2 WHERE group_id=$1 AND period='30D'`,
		g.ID, now.Add(-15*time.Minute-time.Second)); err != nil {
		t.Fatalf("age summary: %v", err)
	}
	before = repo.GroupSummaryCounters()
	items, _, err = repo.List(ctx, userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list stale: %v", err)
	}
	item = findListItem(t, items, g.ID)
	if item.MemberCount != 1 || item.AccountValue == nil || *item.AccountValue == 12345 {
		t.Errorf("stale summary must use live fallback: member_count=%d account=%v", item.MemberCount, item.AccountValue)
	}
	after := repo.GroupSummaryCounters()
	if after.StaleReads != before.StaleReads+1 {
		t.Errorf("stale_reads delta=%d want 1", after.StaleReads-before.StaleReads)
	}
	if after.Queued != before.Queued+1 {
		t.Errorf("queued delta=%d want 1", after.Queued-before.Queued)
	}
}

func TestRepo_SummaryWorker_FailureLeavesOldRowAndCountsFailure(t *testing.T) {
	ctx := context.Background()
	pool, repo, _, userID, venueID, g, addrs := setupCashflowFixture(t, 1)
	now := time.Now().UTC()
	seedGroupWalletData(t, pool, venueID, addrs[0], now)
	oldTime := now.Add(-time.Hour).Truncate(time.Microsecond)
	if err := repo.refreshGroupSummary(ctx, g.ID, "30D", oldTime); err != nil {
		t.Fatalf("seed old summary: %v", err)
	}
	oldRows, err := repo.loadGroupSummaries(ctx, []uuid.UUID{g.ID}, "30D")
	if err != nil || len(oldRows) != 1 {
		t.Fatalf("load old summary: %v rows=%d", err, len(oldRows))
	}

	badPool, err := pgxpool.New(ctx, pool.Config().ConnString())
	if err != nil {
		t.Fatalf("open bad pool: %v", err)
	}
	badPool.Close()
	badRepo := NewRepository(badPool)
	// HandlerList should still work via fallback if read model query fails; here
	// verify worker failure path counts and leaves the row untouched.
	w := newGroupSummaryWorker(badRepo)
	err = w.processJob(ctx, groupSummaryJob{groupID: g.ID, period: "30D"})
	if err == nil {
		t.Fatal("expected worker failure on closed pool")
	}
	if c := w.counters(); c.Failed != 1 || c.Refreshed != 0 {
		t.Errorf("worker counters=%+v want failed=1", c)
	}
	rows, err := repo.loadGroupSummaries(ctx, []uuid.UUID{g.ID}, "30D")
	if err != nil || len(rows) != 1 {
		t.Fatalf("load summary after failure: %v rows=%d", err, len(rows))
	}
	if !rows[g.ID].ComputedAt.Equal(oldRows[g.ID].ComputedAt) {
		t.Errorf("failed refresh changed existing row: got=%v want=%v", rows[g.ID].ComputedAt, oldRows[g.ID].ComputedAt)
	}
	_ = userID
}

func TestRepo_SummaryInvalidation_AddRemoveDeleteAndEnqueue(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	seedRepo := NewRepository(pool)
	_, userID := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 3)
	g, err := seedRepo.Create(ctx, userID, "Inv-"+uuid.NewString()[:8], "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE user_id=$1`, userID) })
	if added, _, err := seedRepo.AddMembers(ctx, g.ID, userID, []MemberInput{{Venue: "tradergroup-test-venue", WalletAddress: addrs[0]}}); err != nil || added != 1 {
		t.Fatalf("initial add: %v added=%d", err, added)
	}
	seedAllPeriods := func() {
		t.Helper()
		for _, p := range []string{"1D", "7D", "30D", "90D", "ALL"} {
			if err := seedRepo.upsertGroupSummary(ctx, groupSummary{
				GroupID: g.ID, Period: p, DataStatus: "empty", ComputedAt: time.Now().UTC(),
			}); err != nil {
				t.Fatalf("seed summary %s: %v", p, err)
			}
		}
	}
	countRows := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM trader_group_summaries WHERE group_id=$1`, g.ID).Scan(&n); err != nil {
			t.Fatalf("count summaries: %v", err)
		}
		return n
	}

	// New repo gives a fresh summary queue for assertions.
	repo := NewRepository(pool)
	seedAllPeriods()
	if countRows() != 5 {
		t.Fatalf("expected 5 seeded rows, got %d", countRows())
	}
	before := repo.GroupSummaryCounters()
	if added, _, err := repo.AddMembers(ctx, g.ID, userID, []MemberInput{{Venue: "tradergroup-test-venue", WalletAddress: addrs[1]}}); err != nil || added != 1 {
		t.Fatalf("add member: %v added=%d", err, added)
	}
	if countRows() != 0 {
		t.Errorf("AddMembers must invalidate all periods, rows=%d", countRows())
	}
	after := repo.GroupSummaryCounters()
	if after.Queued != before.Queued+1 {
		t.Errorf("AddMembers queued delta=%d want 1", after.Queued-before.Queued)
	}
	if q := repo.summaryWorker; q != nil {
		q.mu.Lock()
		_, has := q.pending[groupSummaryJob{groupID: g.ID, period: "30D"}]
		q.mu.Unlock()
		if !has {
			t.Error("AddMembers must enqueue 30D summary refresh")
		}
	}

	// Idempotent re-add (skipped) must not invalidate or enqueue.
	seedAllPeriods()
	repo2 := NewRepository(pool)
	before = repo2.GroupSummaryCounters()
	if added, skipped, err := repo2.AddMembers(ctx, g.ID, userID, []MemberInput{{Venue: "tradergroup-test-venue", WalletAddress: addrs[1]}}); err != nil || added != 0 || skipped != 1 {
		t.Fatalf("re-add: err=%v added=%d skipped=%d", err, added, skipped)
	}
	if countRows() != 5 {
		t.Errorf("no-op AddMembers must not invalidate, rows=%d", countRows())
	}
	if c := repo2.GroupSummaryCounters(); c.Queued != before.Queued {
		t.Errorf("no-op AddMembers queued delta=%d want 0", c.Queued-before.Queued)
	}

	// RemoveMembers invalidates rows and enqueues 30D.
	seedAllPeriods()
	before = repo2.GroupSummaryCounters()
	removed, err := repo2.RemoveMembers(ctx, g.ID, userID, venueID, []string{addrs[0]})
	if err != nil || removed != 1 {
		t.Fatalf("remove: %v removed=%d", err, removed)
	}
	if countRows() != 0 {
		t.Errorf("RemoveMembers must invalidate all periods, rows=%d", countRows())
	}
	if c := repo2.GroupSummaryCounters(); c.Queued != before.Queued+1 {
		t.Errorf("RemoveMembers queued delta=%d want 1", c.Queued-before.Queued)
	}

	// Group delete cascades summary rows.
	other, err := seedRepo.Create(ctx, userID, "Inv-keep-"+uuid.NewString()[:8], "")
	if err != nil {
		t.Fatalf("create keep: %v", err)
	}
	_ = other
	seedAllPeriods()
	if err := repo2.Delete(ctx, g.ID, userID); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if countRows() != 0 {
		t.Errorf("group delete must cascade summaries, rows=%d", countRows())
	}
}

func TestRepo_SummaryWorker_SweepBoundedAndSkipsEmpty(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userID := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 1)
	prefix := "Sweep-" + uuid.NewString()[:8]
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE user_id=$1 AND name LIKE $2`, userID, prefix+"%")
	})
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_groups (user_id, name, description)
		SELECT $1, $2 || '-' || i, '' FROM generate_series(1, 105) i`, userID, prefix); err != nil {
		t.Fatalf("insert nonempty groups: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_groups (user_id, name, description)
		SELECT $1, $2 || '-empty-' || i, '' FROM generate_series(1, 5) i`, userID, prefix); err != nil {
		t.Fatalf("insert empty groups: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_group_members (group_id, venue_id, wallet_address)
		SELECT g.id, $2, $3 FROM trader_groups g
		WHERE g.user_id = $1 AND g.name LIKE $4 || '-%' AND g.name NOT LIKE $4 || '-empty-%'`,
		userID, venueID, addrs[0], prefix); err != nil {
		t.Fatalf("insert memberships: %v", err)
	}
	var emptyIDs []uuid.UUID
	rows, err := pool.Query(ctx, `SELECT id FROM trader_groups WHERE user_id=$1 AND name LIKE $2`, userID, prefix+"-empty-%")
	if err != nil {
		t.Fatalf("empty ids: %v", err)
	}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan empty id: %v", err)
		}
		emptyIDs = append(emptyIDs, id)
	}
	rows.Close()

	w := repo.summaryWorker
	w.sweepLimit = 500 // must still cap at 100
	before := w.counters()
	n, err := w.sweep(ctx)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 100 {
		t.Fatalf("sweep selected %d want capped 100", n)
	}
	if c := w.counters(); c.Queued != before.Queued+100 {
		t.Errorf("queued delta=%d want 100", c.Queued-before.Queued)
	}
	w.mu.Lock()
	if len(w.pending) != 100 {
		t.Errorf("pending queue size=%d want 100", len(w.pending))
	}
	for _, id := range emptyIDs {
		if _, ok := w.pending[groupSummaryJob{groupID: id, period: "30D"}]; ok {
			t.Errorf("sweep enqueued empty group %s", id)
		}
	}
	w.mu.Unlock()
}

func waitSummaryMemberCount(t *testing.T, repo *Repository, groupID uuid.UUID, period string, want int) groupSummary {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last groupSummary
	var found bool
	for time.Now().Before(deadline) {
		rows, err := repo.loadGroupSummaries(context.Background(), []uuid.UUID{groupID}, period)
		if err == nil {
			if s, ok := rows[groupID]; ok {
				last = s
				found = true
				if s.MemberCount == want {
					return s
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("summary did not reach member_count=%d (found=%v last=%+v)", want, found, last)
	return groupSummary{}
}

// Deterministically pauses a summary refresh after memberships were loaded and
// rows computed, then commits AddMembers+invalidation. The stale publish must
// be rejected by the persisted version guard; the required re-enqueue/dirty
// retry must publish fresh metrics, and List must never serve the stale row.
func TestRepo_SummaryRefresh_InFlightInvalidationRejectedAndRetried(t *testing.T) {
	ctx := context.Background()
	pool, repo, _, userID, venueID, g, addrs := setupCashflowFixture(t, 1)
	newAddrs := seedRegistry(t, pool, venueID, 1)
	now := time.Now().UTC()
	seedGroupWalletData(t, pool, venueID, addrs[0], now)
	seedGroupWalletData(t, pool, venueID, newAddrs[0], now)
	resetSummaryQueue(repo)

	entered := make(chan struct{})
	release := make(chan struct{})
	var hookOnce sync.Once
	repo.summaryBeforePublish = func(gid uuid.UUID, period string) {
		if gid != g.ID || period != "30D" {
			return
		}
		hookOnce.Do(func() {
			close(entered)
			<-release
		})
	}
	// Seed an old fresh summary; invalidation must delete it atomically with
	// the membership change while the worker is in flight.
	oldAV := 777.0
	if err := repo.upsertGroupSummary(ctx, groupSummary{
		GroupID: g.ID, Period: "30D", MemberCount: 1, WindowDays: 30,
		AccountValue: &oldAV, DataStatus: "ready", ComputedAt: now,
	}); err != nil {
		t.Fatalf("seed old summary: %v", err)
	}

	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		repo.summaryWorker.Start(workerCtx)
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("summary worker did not stop")
		}
	}()
	if !repo.summaryWorker.enqueue(groupSummaryJob{groupID: g.ID, period: "30D"}) {
		t.Fatal("enqueue in-flight job failed")
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not reach pre-publish hook")
	}

	// While the worker holds a computation for the old 1-member membership,
	// commit AddMembers (membership change + version bump + summary delete in
	// one transaction). Required enqueue marks the pending job dirty.
	added, _, err := repo.AddMembers(ctx, g.ID, userID, []MemberInput{{Venue: "tradergroup-test-venue", WalletAddress: newAddrs[0]}})
	if err != nil || added != 1 {
		t.Fatalf("add during in-flight refresh: err=%v added=%d", err, added)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM trader_group_summaries WHERE group_id=$1`, g.ID).Scan(&rows); err != nil {
		t.Fatalf("count summary after invalidation: %v", err)
	}
	if rows != 0 {
		t.Fatalf("invalidation must remove old summary atomically, rows=%d", rows)
	}
	// List during the in-flight invalidation must serve live 2-member output,
	// never the old summary or stale in-flight upsert.
	items, _, err := repo.List(ctx, userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list during invalidation: %v", err)
	}
	if item := findListItem(t, items, g.ID); item.MemberCount != 2 {
		t.Errorf("list member_count=%d want 2", item.MemberCount)
	}
	repo.summaryWorker.mu.Lock()
	_, dirty := repo.summaryWorker.dirty[groupSummaryJob{groupID: g.ID, period: "30D"}]
	repo.summaryWorker.mu.Unlock()
	if !dirty {
		t.Error("invalidation during in-flight job must mark it dirty")
	}

	close(release)
	final := waitSummaryMemberCount(t, repo, g.ID, "30D", 2)
	if final.DataStatus != "ready" {
		t.Errorf("retried summary status=%q want ready", final.DataStatus)
	}
	c := repo.GroupSummaryCounters()
	if c.Failed != 0 {
		t.Errorf("in-flight version rejection must not count as failed: %+v", c)
	}
	if c.Refreshed < 1 {
		t.Errorf("refresh counter=%d want >=1", c.Refreshed)
	}
	// Fast path after retry serves the fresh 2-member summary.
	items, _, err = repo.List(ctx, userID, ListGroupsParams{Page: 1, PageSize: 20, Period: "30D"})
	if err != nil {
		t.Fatalf("list after retry: %v", err)
	}
	if item := findListItem(t, items, g.ID); item.MemberCount != 2 || item.AccountValue == nil || *item.AccountValue == 777 {
		t.Errorf("list after retry=%+v want fresh 2-member summary", item)
	}
}

// Invalidation while the same job is still queued (not yet running) must not
// be coalesced away: the queued job computes the post-invalidation state and
// a later refresh still runs.
func TestRepo_SummaryRefresh_QueuedInvalidationNotLost(t *testing.T) {
	ctx := context.Background()
	pool, setupRepo, _, userID, venueID, g, addrs := setupCashflowFixture(t, 1)
	newAddrs := seedRegistry(t, pool, venueID, 1)
	now := time.Now().UTC()
	seedGroupWalletData(t, pool, venueID, addrs[0], now)
	_ = setupRepo

	repo := NewRepository(pool)
	var versionBefore int64
	if err := pool.QueryRow(ctx, `SELECT version FROM trader_group_summary_versions WHERE group_id=$1`, g.ID).Scan(&versionBefore); err != nil {
		t.Fatalf("read version before: %v", err)
	}
	job := groupSummaryJob{groupID: g.ID, period: "30D"}
	if !repo.summaryWorker.enqueue(job) {
		t.Fatal("queue job failed")
	}
	// Invalidate while job is queued: must mark dirty and delete rows.
	added, _, err := repo.AddMembers(ctx, g.ID, userID, []MemberInput{{Venue: "tradergroup-test-venue", WalletAddress: newAddrs[0]}})
	if err != nil || added != 1 {
		t.Fatalf("add while queued: err=%v added=%d", err, added)
	}
	repo.summaryWorker.mu.Lock()
	_, dirty := repo.summaryWorker.dirty[job]
	repo.summaryWorker.mu.Unlock()
	if !dirty {
		t.Fatal("queued invalidation must mark the pending job dirty")
	}

	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		repo.summaryWorker.Start(workerCtx)
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("summary worker did not stop")
		}
	}()
	waitSummaryMemberCount(t, repo, g.ID, "30D", 2)
	// The dirty marker guarantees a follow-up pass; eventually the job leaves
	// pending/dirty and refreshed count reflects at least one publish.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		repo.summaryWorker.mu.Lock()
		_, pending := repo.summaryWorker.pending[job]
		_, stillDirty := repo.summaryWorker.dirty[job]
		repo.summaryWorker.mu.Unlock()
		if !pending && !stillDirty && repo.GroupSummaryCounters().Refreshed >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	c := repo.GroupSummaryCounters()
	if c.Failed != 0 || c.Refreshed < 1 {
		t.Errorf("queued invalidation counters=%+v want failed=0 refreshed>=1", c)
	}
	// Version row advanced once atomically with AddMembers.
	var version int64
	if err := pool.QueryRow(ctx, `SELECT version FROM trader_group_summary_versions WHERE group_id=$1`, g.ID).Scan(&version); err != nil {
		t.Fatalf("version row: %v", err)
	}
	if version != versionBefore+1 {
		t.Errorf("version=%d want %d", version, versionBefore+1)
	}
}
