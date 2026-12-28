//go:build integration

package trader

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func p2Fill(market string, tid int64, at time.Time, qty, price float64) Fill {
	return Fill{Market: market, Tid: tid, FilledAt: at, Buy: qty > 0, Quantity: qty, Price: price}
}

func TestPhase2_UpsertBufferFills_DuplicatesOrderChunksAndPartitionCache(t *testing.T) {
	ctx := context.Background()
	rec := &queryRecorder{}
	pool := testPoolWithRecorder(t, rec)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	fills := make([]Fill, 0, 1202)
	for i := 0; i < 1200; i++ {
		fills = append(fills, Fill{
			Market: "BTC", Tid: int64(i + 1), FilledAt: now.Add(time.Duration(i) * time.Second),
			Buy: i%2 == 0, Quantity: 1, Price: float64(100 + i),
		})
	}
	// Duplicate within the same chunk and across chunks.
	fills = append(fills, fills[10], fills[700])

	inserted, err := repo.UpsertBufferFills(ctx, venueID, addr, fills)
	if err != nil {
		t.Fatalf("upsert fills: %v", err)
	}
	if len(inserted) != 1200 {
		t.Fatalf("inserted = %d, want 1200 unique rows", len(inserted))
	}
	for i := 0; i < 1200; i++ {
		if inserted[i].Tid != int64(i+1) {
			t.Fatalf("inserted order mismatch at %d: tid=%d", i, inserted[i].Tid)
		}
	}
	// Re-upserting everything returns zero newly inserted rows.
	again, err := repo.UpsertBufferFills(ctx, venueID, addr, fills[:10])
	if err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("duplicates must not be returned: got %d", len(again))
	}

	// Partition ensure is cached in-process: a second write in the same month
	// must not query to_regclass again.
	rec.reset()
	extra := p2Fill("ETH", 999999, now, 1, 50)
	if _, err := repo.UpsertBufferFills(ctx, venueID, addr, []Fill{extra}); err != nil {
		t.Fatalf("extra fill: %v", err)
	}
	if got := rec.count("SELECT to_regclass"); got != 0 {
		t.Fatalf("same-month write issued %d to_regclass checks, want 0 (cached)", got)
	}
}

func TestPhase2_UpsertBufferFills_ChunkBoundaryAndPartialError(t *testing.T) {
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
	now := time.Now().UTC().Truncate(time.Second)

	// Exactly at the chunk boundary: 500 rows.
	boundary := make([]Fill, 0, 500)
	for i := 0; i < 500; i++ {
		boundary = append(boundary, Fill{Market: "BTC", Tid: int64(1000 + i), FilledAt: now.Add(time.Duration(i) * time.Second), Buy: true, Quantity: 1, Price: 100})
	}
	ins, err := repo.UpsertBufferFills(ctx, venueID, addr, boundary)
	if err != nil || len(ins) != 500 {
		t.Fatalf("boundary insert: n=%d err=%v", len(ins), err)
	}

	// 501 rows: first chunk commits, second chunk rolled back on numeric overflow.
	bad := make([]Fill, 0, 1000)
	for i := 0; i < 500; i++ {
		bad = append(bad, Fill{Market: "ETH", Tid: int64(2000 + i), FilledAt: now.Add(time.Duration(i) * time.Second), Buy: true, Quantity: 1, Price: 100})
	}
	// Row 501 overflows NUMERIC(30,12) on quantity.
	bad = append(bad, Fill{Market: "ETH", Tid: 2500, FilledAt: now, Buy: true, Quantity: 1e30, Price: 100})
	ins, err = repo.UpsertBufferFills(ctx, venueID, addr, bad)
	if err == nil {
		t.Fatal("expected numeric overflow error in second chunk")
	}
	if len(ins) != 500 {
		t.Fatalf("partial insert count = %d, want 500 from committed first chunk", len(ins))
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM trader_fill_buffer WHERE venue_id=$1 AND wallet_address=$2 AND market='ETH'`, venueID, addr).Scan(&stored); err != nil {
		t.Fatalf("count: %v", err)
	}
	if stored != 500 {
		t.Fatalf("stored ETH fills = %d, want 500", stored)
	}
}

func TestPhase2_UpsertWalletEventsBatch_DuplicatesChunksAndWrapper(t *testing.T) {
	ctx := context.Background()
	rec := &queryRecorder{}
	pool := testPoolWithRecorder(t, rec)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}
	base := time.Now().UTC().Truncate(time.Second)

	events := make([]WalletEventInput, 0, 1202)
	for i := 0; i < 1200; i++ {
		at := base.Add(time.Duration(i) * time.Second)
		events = append(events, WalletEventInput{
			VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_opened",
			SizeDelta: 1, Price: 100 + float64(i), OccurredAt: at,
			DedupKey: fmt.Sprintf("p2-%d", i),
		})
	}
	events = append(events, events[0], events[600])
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, events); err != nil {
		t.Fatalf("batch: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1200 {
		t.Fatalf("events stored = %d, want 1200", n)
	}
	// Re-batch conflicts ignored.
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, events[:5]); err != nil {
		t.Fatalf("re-batch: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr).Scan(&n); err != nil || n != 1200 {
		t.Fatalf("events after dup = %d err=%v", n, err)
	}

	// Single-row wrapper preserves NULL price/realized_pnl.
	at := base.Add(2000 * time.Second)
	if err := repo.UpsertWalletEvent(ctx, venueID, addr, "BTC", "position_opened",
		1.5, nil, (*float64)(nil), at, "p2-null"); err != nil {
		t.Fatalf("wrapper nil: %v", err)
	}
	var priceNull, pnlNull bool
	if err := pool.QueryRow(ctx, `
		SELECT price IS NULL, realized_pnl IS NULL FROM trader_wallet_event
		WHERE venue_id=$1 AND wallet_address=$2 AND dedup_key='p2-null'`, venueID, addr).Scan(&priceNull, &pnlNull); err != nil {
		t.Fatalf("read null row: %v", err)
	}
	if !priceNull || !pnlNull {
		t.Fatalf("null flags price=%v pnl=%v", priceNull, pnlNull)
	}

	// Partition ensure once per batch: warm then reset and insert same-month batch.
	rec.reset()
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, []WalletEventInput{{
		VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_opened",
		SizeDelta: 1, Price: 1, OccurredAt: at.Add(time.Second), DedupKey: "p2-warm",
	}}); err != nil {
		t.Fatalf("warm batch: %v", err)
	}
	rec.reset()
	if err := repo.UpsertWalletEventsBatch(ctx, venueID, addr, []WalletEventInput{
		{VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_opened", SizeDelta: 1, Price: 1, OccurredAt: at.Add(2 * time.Second), DedupKey: "p2-cache-1"},
		{VenueID: venueID, Addr: addr, Market: "BTC", EventType: "position_opened", SizeDelta: 1, Price: 1, OccurredAt: at.Add(3 * time.Second), DedupKey: "p2-cache-2"},
	}); err != nil {
		t.Fatalf("cached batch: %v", err)
	}
	if got := rec.count("SELECT to_regclass"); got != 0 {
		t.Fatalf("same-month event batch issued %d to_regclass checks, want 0", got)
	}
}

func TestPhase2_WalletEventsIncremental_ParityLateMissingStateAndAtomicRollback(t *testing.T) {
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
	base := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

	step1 := []Fill{mkFill("BTC", 1, base, true, 1, 100, 0, 0)}
	step2 := []Fill{
		mkFill("BTC", 2, base.Add(time.Minute), true, 1, 101, 0, 0),
		mkFill("BTC", 3, base.Add(2*time.Minute), false, 1, 102, 10, 0),
	}
	all := append(append([]Fill{}, step1...), step2...)
	if _, err := repo.UpsertBufferFills(ctx, venueID, addr, all); err != nil {
		t.Fatalf("buffer: %v", err)
	}

	// Incremental path: first batch then second batch.
	if err := ProjectWalletEventsIncremental(ctx, repo, venueID, addr, step1); err != nil {
		t.Fatalf("inc step1: %v", err)
	}
	if err := ProjectWalletEventsIncremental(ctx, repo, venueID, addr, step2); err != nil {
		t.Fatalf("inc step2: %v", err)
	}
	incEvents := readEventRows(t, pool, venueID, addr)
	incState, err := repo.GetWalletEventState(ctx, venueID, addr, "BTC")
	if err != nil || incState == nil {
		t.Fatalf("state: %v %+v", err, incState)
	}
	if incState.NetPosition != 1 || incState.LastFilledAt == nil || !incState.LastFilledAt.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("inc state: %+v", incState)
	}

	// Full path on a fresh wallet yields the same events/state.
	addrFull := testAddr()
	cleanupAddrs(t, pool, venueID, addrFull)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addrFull, SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("registry full: %v", err)
	}
	if _, err := repo.UpsertBufferFills(ctx, venueID, addrFull, all); err != nil {
		t.Fatalf("buffer full: %v", err)
	}
	if err := ProjectWalletEvents(ctx, repo, venueID, addrFull); err != nil {
		t.Fatalf("full project: %v", err)
	}
	fullEvents := readEventRows(t, pool, venueID, addrFull)
	// dedup_key embeds the wallet address, which differs per run; normalize it
	// back to the incremental wallet so the parity comparison is meaningful.
	fullNorm := make([]string, len(fullEvents))
	for i, ev := range fullEvents {
		fullNorm[i] = strings.ReplaceAll(ev, addrFull, addr)
	}
	if len(fullNorm) != len(incEvents) || strings.Join(fullNorm, ";") != strings.Join(incEvents, ";") {
		t.Fatalf("incremental/full event mismatch:\ninc=%v\nfull=%v", incEvents, fullNorm)
	}

	// Late/out-of-order fill => atomic rebuild from full buffer.
	late := Fill{Market: "BTC", Tid: 0, FilledAt: base.Add(30 * time.Second), Buy: true, Quantity: 1, Price: 99}
	if _, err := repo.UpsertBufferFills(ctx, venueID, addr, []Fill{late}); err != nil {
		t.Fatalf("late buffer: %v", err)
	}
	if err := ProjectWalletEventsIncremental(ctx, repo, venueID, addr, []Fill{late}); err != nil {
		t.Fatalf("late incremental: %v", err)
	}
	st, _ := repo.GetWalletEventState(ctx, venueID, addr, "BTC")
	if st == nil || st.NetPosition != 2 {
		t.Fatalf("state after late rebuild: %+v", st)
	}
	if got := len(readEventRows(t, pool, venueID, addr)); got != len(incEvents)+1 {
		// late buy increased position (+1) -> one new event, same count as full replay
		t.Fatalf("events after late rebuild = %d, want %d", got, len(incEvents)+1)
	}

	// Missing state => rebuild all buffered fills and repopulate state.
	if _, err := pool.Exec(ctx, `DELETE FROM trader_wallet_event_state WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr); err != nil {
		t.Fatalf("delete state: %v", err)
	}
	if err := ProjectWalletEventsIncremental(ctx, repo, venueID, addr, []Fill{late}); err != nil {
		t.Fatalf("missing-state incremental: %v", err)
	}
	st, _ = repo.GetWalletEventState(ctx, venueID, addr, "BTC")
	if st == nil || st.NetPosition != 2 || st.LastFilledAt == nil || !st.LastFilledAt.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("state after missing-state rebuild: %+v", st)
	}

	// Atomic rollback: a late fill that overflows numeric during rebuild must
	// leave the previous events and state untouched.
	beforeEvents := readEventRows(t, pool, venueID, addr)
	beforeState, _ := repo.GetWalletEventState(ctx, venueID, addr, "BTC")
	bad := Fill{Market: "BTC", Tid: -1, FilledAt: base.Add(10 * time.Second), Buy: true, Quantity: 1e30, Price: 100}
	if err := ProjectWalletEventsIncremental(ctx, repo, venueID, addr, []Fill{bad}); err == nil {
		t.Fatal("expected overflow error during rebuild")
	}
	afterEvents := readEventRows(t, pool, venueID, addr)
	if strings.Join(beforeEvents, ";") != strings.Join(afterEvents, ";") {
		t.Fatalf("events changed after failed rebuild:\nbefore=%v\nafter=%v", beforeEvents, afterEvents)
	}
	afterState, _ := repo.GetWalletEventState(ctx, venueID, addr, "BTC")
	if afterState == nil || afterState.NetPosition != beforeState.NetPosition ||
		!afterState.LastFilledAt.Equal(*beforeState.LastFilledAt) {
		t.Fatalf("state changed after failed rebuild: before=%+v after=%+v", beforeState, afterState)
	}
}

func readEventRows(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, addr string) []string {
	t.Helper()
	ctx := context.Background()
	rows, err := pool.Query(ctx, `
		SELECT coin, event_type, size_delta::text, COALESCE(price::text, 'NULL'),
		       COALESCE(realized_pnl::text, 'NULL'), occurred_at::text, dedup_key
		FROM trader_wallet_event
		WHERE venue_id = $1 AND wallet_address = $2
		ORDER BY occurred_at, dedup_key`, venueID, addr)
	if err != nil {
		t.Fatalf("query events: %v", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var coin, eventType, size, price, pnl, occurredAt, dedup string
		if err := rows.Scan(&coin, &eventType, &size, &price, &pnl, &occurredAt, &dedup); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s", coin, eventType, size, price, pnl, occurredAt, dedup))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}
