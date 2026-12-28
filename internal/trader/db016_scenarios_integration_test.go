//go:build integration

package trader

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB-016 scenario integration tests.
// Reference: docs/database-optimization/09-reliability-and-recovery.md §3, §6.
// Manual/staging-only scenarios (3.1, 3.2, 3.3, 3.4, 3.7, 3.11) are covered
// by the procedure section in docs/TESTPLAN.md ("DB-016 manual procedures").

func db016Count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// db016Venue creates an isolated venue for one test and removes it afterwards.
// Cleanup order is LIFO: wallets registered via cleanupAddrs after this call
// are removed before the venue row.
func db016Venue(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	code := fmt.Sprintf("trader-test-venue-db016-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ($1, 'DB-016 Test Venue', 'PERP_DEX')`, code); err != nil {
		t.Fatalf("venue: %v", err)
	}
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM venues WHERE code = $1`, code).Scan(&id); err != nil {
		t.Fatalf("venue id: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM venues WHERE id = $1`, id)
	})
	return id
}

func db016SetupWallet(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID) (*Repository, string) {
	t.Helper()
	repo := NewRepository(pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(context.Background(), venueID, addr,
		SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	return repo, addr
}

func db016WalletRowCounts(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr string) map[string]int {
	t.Helper()
	tables := []string{
		"trader_fill_buffer", "trader_wallet_event", "trader_trades",
		"trader_daily_stats", "trader_period_metrics",
	}
	out := make(map[string]int, len(tables))
	for _, tbl := range tables {
		out[tbl] = db016Count(t, pool,
			`SELECT COUNT(*)::int FROM `+tbl+` WHERE venue_id=$1 AND wallet_address=$2`,
			venueID, addr)
	}
	return out
}

// DB-016 / 3.5 Duplicate replay: replaying identical fills, wallet events and
// a full SyncWallet pass yields zero newly inserted rows, no duplicate rows,
// and stable sync state/metrics (except updated_at).
// Doc: 09-reliability-and-recovery.md §3.5, §4.
func TestDB016_DuplicateReplay_NoDupRowsAndMetricsStable(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	now := time.Now().UTC().Truncate(time.Second)

	// --- Repo-level replay: UpsertBufferFills ---
	repoAddr := testAddr()
	cleanupAddrs(t, pool, venueID, repoAddr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, repoAddr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry repo: %v", err)
	}
	fills := dayFills(now)
	first, err := repo.UpsertBufferFills(ctx, venueID, repoAddr, fills)
	if err != nil {
		t.Fatalf("fills 1: %v", err)
	}
	if len(first) != len(fills) {
		t.Fatalf("first inserted = %d, want %d", len(first), len(fills))
	}
	again, err := repo.UpsertBufferFills(ctx, venueID, repoAddr, fills)
	if err != nil {
		t.Fatalf("fills replay: %v", err)
	}
	if len(again) != 0 {
		t.Errorf("replay inserted = %d, want 0", len(again))
	}
	if n := db016Count(t, pool,
		`SELECT COUNT(*)::int FROM trader_fill_buffer WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, repoAddr); n != len(fills) {
		t.Errorf("fill rows after replay = %d, want %d", n, len(fills))
	}

	// --- Repo-level replay: UpsertWalletEventsBatch + dedup hash ---
	base := now.Add(-time.Hour)
	evs := []WalletEventInput{
		{VenueID: venueID, Addr: repoAddr, Market: "BTC", EventType: "position_opened",
			SizeDelta: 1, Price: 100, OccurredAt: base, DedupKey: "db016-replay-1"},
		{VenueID: venueID, Addr: repoAddr, Market: "BTC", EventType: "position_increased",
			SizeDelta: 1, Price: 101, OccurredAt: base.Add(time.Minute), DedupKey: "db016-replay-2"},
		{VenueID: venueID, Addr: repoAddr, Market: "ETH", EventType: "position_opened",
			SizeDelta: 2, Price: 50, OccurredAt: base.Add(2 * time.Minute), DedupKey: "db016-replay-3"},
	}
	if got := dedupWalletEventBatch(append(append([]WalletEventInput{}, evs...), evs...)); len(got) != len(evs) {
		t.Errorf("dedupWalletEventBatch len = %d, want %d", len(got), len(evs))
	}
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, repoAddr, evs); err != nil {
		t.Fatalf("events 1: %v", err)
	}
	evQ := `SELECT COUNT(*)::int FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2`
	if n := db016Count(t, pool, evQ, venueID, repoAddr); n != len(evs) {
		t.Errorf("event rows after first batch = %d, want %d", n, len(evs))
	}
	// Replay identical events: no new rows.
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, repoAddr, evs); err != nil {
		t.Fatalf("events replay: %v", err)
	}
	if n := db016Count(t, pool, evQ, venueID, repoAddr); n != len(evs) {
		t.Errorf("event rows after replay = %d, want %d", n, len(evs))
	}
	// Replay with changed payload: ON CONFLICT DO NOTHING keeps the first row.
	mutated := append([]WalletEventInput{}, evs...)
	mutated[0].Price = 999
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, repoAddr, mutated); err != nil {
		t.Fatalf("events replay mutated: %v", err)
	}
	var price float64
	if err := pool.QueryRow(ctx, `
		SELECT price::float8 FROM trader_wallet_event
		WHERE venue_id=$1 AND wallet_address=$2 AND dedup_key='db016-replay-1'`,
		venueID, repoAddr).Scan(&price); err != nil {
		t.Fatalf("read replay price: %v", err)
	}
	if price != 100 {
		t.Errorf("replay overwrote price = %v, want 100", price)
	}
	// Dedup hash unique index present (expression md5 index, migration 000072).
	if n := db016Count(t, pool, `
		SELECT COUNT(*)::int FROM pg_indexes
		WHERE schemaname = current_schema()
		  AND tablename = 'trader_wallet_event'
		  AND indexname = 'trader_wallet_event_dedup_hash_uidx'`); n != 1 {
		t.Errorf("trader_wallet_event_dedup_hash_uidx count = %d, want 1", n)
	}

	// --- Full SyncWallet replay ---
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry sync: %v", err)
	}
	svc := NewSyncService(repo, &fakeFills{fills: fills}, venueID, DefaultSyncOptions())
	if err := svc.SyncWallet(ctx, addr, now); err != nil {
		t.Fatalf("sync 1: %v", err)
	}
	beforeState, err := repo.GetSyncState(ctx, venueID, addr)
	if err != nil || beforeState == nil {
		t.Fatalf("state 1: %v %+v", err, beforeState)
	}
	beforeMetrics, err := repo.GetPeriodMetrics(ctx, venueID, addr, Period30D)
	if err != nil || beforeMetrics == nil {
		t.Fatalf("metrics 1: %v %+v", err, beforeMetrics)
	}
	countsBefore := db016WalletRowCounts(t, pool, venueID, addr)

	if err := svc.SyncWallet(ctx, addr, now); err != nil {
		t.Fatalf("sync replay: %v", err)
	}
	countsAfter := db016WalletRowCounts(t, pool, venueID, addr)
	if !reflect.DeepEqual(countsBefore, countsAfter) {
		t.Errorf("row counts changed on replay: before=%v after=%v", countsBefore, countsAfter)
	}
	afterState, err := repo.GetSyncState(ctx, venueID, addr)
	if err != nil || afterState == nil {
		t.Fatalf("state 2: %v %+v", err, afterState)
	}
	afterMetrics, err := repo.GetPeriodMetrics(ctx, venueID, addr, Period30D)
	if err != nil || afterMetrics == nil {
		t.Fatalf("metrics 2: %v %+v", err, afterMetrics)
	}
	bs, as := *beforeState, *afterState
	bs.UpdatedAt, as.UpdatedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(bs, as) {
		t.Errorf("trader_sync_state changed on replay (excluding updated_at):\nbefore=%+v\nafter=%+v", bs, as)
	}
	bm, am := *beforeMetrics, *afterMetrics
	bm.UpdatedAt, am.UpdatedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(bm, am) {
		t.Errorf("period metrics changed on replay:\nbefore=%+v\nafter=%+v", bm, am)
	}
}

// DB-016 / 3.6 Out-of-order events: a fill older than state.FillsLastTime is
// flagged by hasLateOrOutOfOrder, bypasses the incremental path (full
// projection + recomputeAffected), and converges to the same daily rows,
// trades and metrics as a clean single-pass sync. Older occurred_at event
// rows still route to their own monthly partition.
// Doc: 09-reliability-and-recovery.md §3.6, §4.2.
func TestDB016_OutOfOrderEvents_LateFillRebuildsDeterministically(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	venueID := testVenue(t, pool)
	now := time.Now().UTC().Truncate(time.Second)

	oldFill := mkFill("BTC", 1, now.Add(-30*time.Hour), true, 1, 100, 0, 0.1)
	newFill := mkFill("BTC", 2, now.Add(-2*time.Hour), false, 1, 110, 10, 0.1)

	// Wallet A: baseline pass sees only the newer fill, then late pass the older.
	repo, addrA := db016SetupWallet(t, pool, venueID)
	fetch := &fakeFills{fills: []Fill{newFill}}
	svc := NewSyncService(repo, fetch, venueID, DefaultSyncOptions())
	if err := svc.SyncWallet(ctx, addrA, now); err != nil {
		t.Fatalf("sync baseline: %v", err)
	}
	st, err := repo.GetSyncState(ctx, venueID, addrA)
	if err != nil || st == nil || st.FillsLastTime == nil {
		t.Fatalf("state after baseline: %v %+v", err, st)
	}
	if !hasLateOrOutOfOrder(st, []Fill{oldFill}) {
		t.Fatal("hasLateOrOutOfOrder = false for fill older than FillsLastTime")
	}
	fetch.fills = []Fill{oldFill}
	if err := svc.SyncWallet(ctx, addrA, now); err != nil {
		t.Fatalf("sync late: %v", err)
	}
	stAfter, err := repo.GetSyncState(ctx, venueID, addrA)
	if err != nil || stAfter == nil {
		t.Fatalf("state after late: %v %+v", err, stAfter)
	}
	if stAfter.NeedsReprocess {
		t.Error("needs_reprocess still true after successful late pass")
	}
	if stAfter.FillsLastTime == nil || stAfter.FillsLastTime.Before(*st.FillsLastTime) {
		t.Errorf("cursor moved backwards: %v -> %v", st.FillsLastTime, stAfter.FillsLastTime)
	}
	// Older event landed in the partition for its own occurred_at month.
	var oldPart string
	if err := pool.QueryRow(ctx, `
		SELECT tableoid::regclass::text FROM trader_wallet_event
		WHERE venue_id=$1 AND wallet_address=$2 AND occurred_at=$3`,
		venueID, addrA, oldFill.FilledAt.UTC()).Scan(&oldPart); err != nil {
		t.Fatalf("late event partition lookup: %v", err)
	}
	if want := "trader_wallet_event_" + oldFill.FilledAt.UTC().Format("200601"); oldPart != want {
		t.Errorf("late event partition = %s, want %s", oldPart, want)
	}
	if n := db016Count(t, pool, `
		SELECT COUNT(*)::int FROM trader_wallet_event
		WHERE venue_id=$1 AND wallet_address=$2 AND occurred_at=$3`,
		venueID, addrA, oldFill.FilledAt.UTC()); n != 1 {
		t.Errorf("late event rows = %d, want 1", n)
	}

	// Wallet B: clean single-pass sync over both fills.
	_, addrB := db016SetupWallet(t, pool, venueID)
	svcB := NewSyncService(repo, &fakeFills{fills: []Fill{newFill, oldFill}}, venueID, DefaultSyncOptions())
	if err := svcB.SyncWallet(ctx, addrB, now); err != nil {
		t.Fatalf("sync clean: %v", err)
	}

	// Daily rows for both touched days exist and match the clean recompute.
	for _, at := range []time.Time{oldFill.FilledAt, newFill.FilledAt} {
		day := at.UTC().Truncate(24 * time.Hour)
		da, errA := repo.GetDailyStats(ctx, venueID, addrA, day)
		db, errB := repo.GetDailyStats(ctx, venueID, addrB, day)
		if errA != nil || errB != nil || da == nil || db == nil {
			t.Fatalf("daily row %s missing: late=%+v/%v clean=%+v/%v",
				day.Format("2006-01-02"), da, errA, db, errB)
		}
		ca, cb := *da, *db
		ca.WalletAddress, cb.WalletAddress = "", ""
		if !reflect.DeepEqual(ca, cb) {
			t.Errorf("daily %s mismatch:\nlate=%+v\nclean=%+v", day.Format("2006-01-02"), ca, cb)
		}
	}
	// Exactly one closed trade on A (no duplicate after late rebuild), same as B.
	if n := db016Count(t, pool,
		`SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addrA); n != 1 {
		t.Errorf("late rebuild trades = %d, want 1", n)
	}
	nA := db016Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2`, venueID, addrA)
	nB := db016Count(t, pool, `SELECT COUNT(*)::int FROM trader_trades WHERE venue_id=$1 AND wallet_address=$2`, venueID, addrB)
	if nA != nB {
		t.Errorf("trade count differs late=%d clean=%d", nA, nB)
	}
	// Period metrics match the clean recompute.
	mA, errA := repo.GetPeriodMetrics(ctx, venueID, addrA, Period30D)
	mB, errB := repo.GetPeriodMetrics(ctx, venueID, addrB, Period30D)
	if errA != nil || errB != nil || mA == nil || mB == nil {
		t.Fatalf("metrics missing: late=%+v/%v clean=%+v/%v", mA, errA, mB, errB)
	}
	ca, cb := *mA, *mB
	ca.WalletAddress, cb.WalletAddress = "", ""
	ca.UpdatedAt, cb.UpdatedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(ca, cb) {
		t.Errorf("period metrics mismatch:\nlate=%+v\nclean=%+v", ca, cb)
	}

	// Out-of-order wallet-event inserts (newer month first, older month later)
	// still land in the correct monthly partitions.
	partAddr := testAddr()
	cleanupAddrs(t, pool, venueID, partAddr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, partAddr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry partition: %v", err)
	}
	monthNew := time.Date(now.Year(), now.Month(), 10, 12, 0, 0, 0, time.UTC)
	monthOld := monthNew.AddDate(0, -1, 0)
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, partAddr, []WalletEventInput{
		{VenueID: venueID, Addr: partAddr, Market: "BTC", EventType: "position_opened",
			SizeDelta: -1, Price: 110, OccurredAt: monthNew, DedupKey: "db016-ooo-new"},
		{VenueID: venueID, Addr: partAddr, Market: "BTC", EventType: "position_opened",
			SizeDelta: 1, Price: 100, OccurredAt: monthOld, DedupKey: "db016-ooo-old"},
	}); err != nil {
		t.Fatalf("out-of-order events: %v", err)
	}
	gotParts := map[string]string{}
	rows, err := pool.Query(ctx, `
		SELECT dedup_key, tableoid::regclass::text FROM trader_wallet_event
		WHERE venue_id=$1 AND wallet_address=$2`, venueID, partAddr)
	if err != nil {
		t.Fatalf("partition query: %v", err)
	}
	for rows.Next() {
		var key, part string
		if err := rows.Scan(&key, &part); err != nil {
			rows.Close()
			t.Fatalf("partition scan: %v", err)
		}
		gotParts[key] = part
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("partition rows: %v", err)
	}
	if want := "trader_wallet_event_" + monthNew.Format("200601"); gotParts["db016-ooo-new"] != want {
		t.Errorf("newer event partition = %q, want %q", gotParts["db016-ooo-new"], want)
	}
	if want := "trader_wallet_event_" + monthOld.Format("200601"); gotParts["db016-ooo-old"] != want {
		t.Errorf("older event partition = %q, want %q", gotParts["db016-ooo-old"], want)
	}
	if n := db016Count(t, pool,
		`SELECT COUNT(*)::int FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, partAddr); n != 2 {
		t.Errorf("out-of-order event rows = %d, want 2", n)
	}
}

// DB-016 / 3.9 Partial batch failure: events are written in 500-row chunks;
// when chunk 2 fails, chunk 1 stays committed and the failed chunk rolls back
// entirely (no rows, no half-written chunk / orphans).
// Doc: 09-reliability-and-recovery.md §3.9. Fills path covered by
// TestPhase2_UpsertBufferFills_ChunkBoundaryAndPartialError.
func TestDB016_PartialBatchFailure_ChunkRollbackCommitsEarlierOnly(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	base := time.Now().UTC().Truncate(time.Second)

	events := make([]WalletEventInput, 0, batchChunkSize+2)
	for i := 0; i < batchChunkSize; i++ {
		events = append(events, WalletEventInput{
			VenueID: venueID, Addr: addr, Market: "ETH", EventType: "position_opened",
			SizeDelta: 1, Price: 100,
			OccurredAt: base.Add(time.Duration(i) * time.Second),
			DedupKey:   fmt.Sprintf("db016-pf-c1-%d", i),
		})
	}
	// Failing chunk: one valid row followed by a NUMERIC(30,12) overflow row.
	events = append(events,
		WalletEventInput{
			VenueID: venueID, Addr: addr, Market: "ETH", EventType: "position_opened",
			SizeDelta: 1, Price: 100, OccurredAt: base.Add(1000 * time.Second),
			DedupKey: "db016-pf-c2-good",
		},
		WalletEventInput{
			VenueID: venueID, Addr: addr, Market: "ETH", EventType: "position_opened",
			SizeDelta: 1e30, Price: 100, OccurredAt: base.Add(1001 * time.Second),
			DedupKey: "db016-pf-c2-bad",
		},
	)
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, events); err == nil {
		t.Fatal("expected chunk 2 numeric overflow error")
	}
	if n := db016Count(t, pool,
		`SELECT COUNT(*)::int FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addr); n != batchChunkSize {
		t.Errorf("committed rows = %d, want %d (chunk 1 only)", n, batchChunkSize)
	}
	if n := db016Count(t, pool, `
		SELECT COUNT(*)::int FROM trader_wallet_event
		WHERE venue_id=$1 AND wallet_address=$2
		  AND dedup_key IN ('db016-pf-c2-good','db016-pf-c2-bad')`,
		venueID, addr); n != 0 {
		t.Errorf("failed chunk leaked %d rows, want 0", n)
	}
}

// DB-016 / 3.10 Transaction rollback: a constraint failure inside a single
// chunk transaction rolls back the whole chunk; non-deadlock errors are not
// retried and leave state unchanged; a later valid write succeeds.
// Doc: 09-reliability-and-recovery.md §3.10. Deadlock retry attempts/backoff:
// TestRetryDeadlock_Counters (db005_test.go).
func TestDB016_TransactionRollback_SingleChunkFailureLeavesNoRows(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	base := time.Now().UTC().Truncate(time.Second)

	bad := []WalletEventInput{
		{VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_opened",
			SizeDelta: 1, Price: 100, OccurredAt: base, DedupKey: "db016-rb-1"},
		{VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_increased",
			SizeDelta: 1, Price: 101, OccurredAt: base.Add(time.Second), DedupKey: "db016-rb-2"},
		{VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_increased",
			SizeDelta: 1e30, Price: 102, OccurredAt: base.Add(2 * time.Second), DedupKey: "db016-rb-bad"},
	}
	calls := 0
	err := retryDeadlock(ctx, 3, func() error {
		calls++
		return repo.UpsertWalletEventsBatch(ctx, venueID, addr, bad)
	})
	if err == nil {
		t.Fatal("expected numeric overflow error")
	}
	if calls != 1 {
		t.Errorf("non-deadlock error calls = %d, want 1 (no retry)", calls)
	}
	if n := db016Count(t, pool,
		`SELECT COUNT(*)::int FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addr); n != 0 {
		t.Errorf("rows from failed chunk tx = %d, want 0", n)
	}
	good := []WalletEventInput{{
		VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_opened",
		SizeDelta: 1, Price: 100, OccurredAt: base.Add(5 * time.Second), DedupKey: "db016-rb-ok",
	}}
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, good); err != nil {
		t.Fatalf("recovery write: %v", err)
	}
	if n := db016Count(t, pool,
		`SELECT COUNT(*)::int FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2`,
		venueID, addr); n != 1 {
		t.Errorf("rows after recovery = %d, want 1", n)
	}
}

type db016GatedFetcher struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	fills   []Fill
}

func (f *db016GatedFetcher) FetchTraderFills(ctx context.Context, _ string, _, _ int64) ([]Fill, bool, error) {
	f.once.Do(func() { close(f.started) })
	select {
	case <-f.release:
		return f.fills, false, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

// DB-016 / 3.12 Graceful shutdown: cancelling the root ctx (SIGTERM analogue)
// stops new passes while the in-flight sync pass completes and commits under
// the drain window; Done closes only after the pass has committed.
// Doc: 09-reliability-and-recovery.md §3.12, §3.3; unit DB-005 drain tests in
// db005_test.go.
func TestDB016_GracefulShutdown_SyncServiceInFlightPassCompletes(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	venueID := db016Venue(t, pool)
	repo, addr := db016SetupWallet(t, pool, venueID)
	now := time.Now().UTC().Truncate(time.Second)
	fills := []Fill{
		mkFill("BTC", 1, now.Add(-2*time.Hour), true, 1, 100, 0, 0.1),
		mkFill("BTC", 2, now.Add(-time.Hour), false, 1, 110, 10, 0.1),
	}
	fetch := &db016GatedFetcher{
		started: make(chan struct{}),
		release: make(chan struct{}),
		fills:   fills,
	}
	opts := DefaultSyncOptions()
	opts.Workers = 1
	opts.DrainTimeout = 3 * time.Second
	svc := NewSyncService(repo, fetch, venueID, opts)
	svc.logf = func(string, ...any) {}

	runCtx, cancel := context.WithCancel(ctx)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		svc.Start(runCtx, time.Hour)
	}()

	select {
	case <-fetch.started:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("sync pass did not reach fetch")
	}
	cancel() // SIGTERM analogue while the pass is in flight
	select {
	case <-svc.Done():
		close(fetch.release)
		t.Fatal("Done closed while in-flight pass was still running")
	case <-time.After(150 * time.Millisecond):
	}
	close(fetch.release)
	select {
	case <-svc.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("Done not closed after in-flight pass finished")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("Start did not return after Done")
	}

	st, err := repo.GetSyncState(ctx, venueID, addr)
	if err != nil || st == nil || st.SyncStatus != "ready" || st.BackfillCompletedAt == nil {
		t.Fatalf("sync state after drain = %+v err=%v", st, err)
	}
	m, err := repo.GetPeriodMetrics(ctx, venueID, addr, Period30D)
	if err != nil || m == nil || m.TradeCount == nil || *m.TradeCount != 1 {
		t.Fatalf("metrics after drained pass = %+v err=%v", m, err)
	}
}

// DB-016 / 3.12 Graceful shutdown: WSHarvest final drain on cancel flushes
// pending sightings to DB, Done closes, pending is empty.
// Doc: 09-reliability-and-recovery.md §3.12; unit drain test
// TestWSHarvest_Start_DrainsQueueOnCancel.
func TestDB016_GracefulShutdown_WSHarvestFlushesPendingToDB(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	venueID := db016Venue(t, pool)
	repo := NewRepository(pool)
	a, b := testAddr(), testAddr()
	cleanupAddrs(t, pool, venueID, a, b)

	svc := NewWSHarvestService(repo, venueID, 500, time.Hour)
	svc.logf = func(string, ...any) {}
	base := time.Now().UTC().Truncate(time.Second)
	svc.Submit([]WSTradeEvent{
		{Coin: "BTC", Time: base, Buyer: a},
		{Coin: "BTC", Time: base.Add(-10 * time.Minute), Buyer: b},
		{Coin: "BTC", Time: base.Add(-5 * time.Minute), Buyer: a},
	})

	runCtx, cancel := context.WithCancel(ctx)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		svc.Start(runCtx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for svc.Stats().Pending < 2 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("queued events not merged into pending: %+v", svc.Stats())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-svc.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("WSHarvest Done not closed after cancel")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("WSHarvest Start did not return after Done")
	}

	for addr, want := range map[string]time.Time{a: base, b: base.Add(-10 * time.Minute)} {
		got, err := repo.GetRegistry(ctx, venueID, addr)
		if err != nil || got == nil {
			t.Fatalf("registry %s: %v", addr, err)
		}
		if got.DiscoverySource != SourceWSTrade {
			t.Errorf("%s source = %s, want %s", addr, got.DiscoverySource, SourceWSTrade)
		}
		if got.LastTradeAt == nil || !got.LastTradeAt.Equal(want) {
			t.Errorf("%s last_trade_at = %v, want %v", addr, got.LastTradeAt, want)
		}
	}
	if st := svc.Stats(); st.Pending != 0 || st.Flushes < 1 {
		t.Errorf("stats after drain = %+v, want Pending=0 Flushes>=1", st)
	}
}
