//go:build integration

package trader

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRepo_LoadBufferFillsByMarket_BoundedParity(t *testing.T) {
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

	t1 := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 2, 10, 0, 0, 0, time.UTC)
	if _, err := repo.UpsertBufferFills(ctx, venueID, addr, []Fill{
		{Market: "BTC", Tid: 1, FilledAt: t1, Buy: true, Quantity: 1, Price: 100},
		{Market: "BTC", Tid: 2, FilledAt: t2, Buy: true, Quantity: 2, Price: 200},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	bounded, err := repo.LoadBufferFillsByMarket(ctx, venueID, addr, "BTC", t1, t1)
	if err != nil {
		t.Fatalf("bounded: %v", err)
	}
	if len(bounded) != 1 || bounded[0].Tid != 1 {
		t.Fatalf("bounded = %+v, want tid 1", bounded)
	}

	unbounded, err := repo.LoadBufferFillsByMarket(ctx, venueID, addr, "BTC", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("unbounded: %v", err)
	}
	// Go-side filter parity.
	var want []Fill
	for _, f := range unbounded {
		if !f.FilledAt.Before(t1) && !f.FilledAt.After(t1) {
			want = append(want, f)
		}
	}
	if len(want) != len(bounded) {
		t.Fatalf("parity count mismatch: got %d want %d", len(bounded), len(want))
	}
	for i := range want {
		if want[i].Tid != bounded[i].Tid {
			t.Fatalf("parity tid mismatch at %d: got %d want %d", i, bounded[i].Tid, want[i].Tid)
		}
	}
}

func TestRepo_LoadBufferFillsByMarket_PartitionPruning(t *testing.T) {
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

	t1 := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 2, 10, 0, 0, 0, time.UTC)
	if _, err := repo.UpsertBufferFills(ctx, venueID, addr, []Fill{
		{Market: "BTC", Tid: 1, FilledAt: t1, Buy: true, Quantity: 1, Price: 100},
		{Market: "BTC", Tid: 2, FilledAt: t2, Buy: true, Quantity: 2, Price: 200},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	// Partition names for the two rows.
	names := map[int]string{}
	rows, err := pool.Query(ctx, `SELECT exchange_tid, tableoid::regclass::text FROM trader_fill_buffer WHERE venue_id=$1 AND wallet_address=$2 AND market='BTC'`, venueID, addr)
	if err != nil {
		t.Fatalf("partition lookup: %v", err)
	}
	for rows.Next() {
		var tid int
		var name string
		if err := rows.Scan(&tid, &name); err != nil {
			rows.Close()
			t.Fatalf("scan: %v", err)
		}
		names[tid] = name
	}
	rows.Close()
	if len(names) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(names))
	}
	if names[1] == names[2] {
		t.Skip("partitions not split; pruning not applicable")
	}

	// Build an EXPLAIN query mirroring the bounded access path.
	q := `EXPLAIN (COSTS OFF) SELECT market, exchange_tid, filled_at, side, quantity, price, closed_pnl, fee
		FROM trader_fill_buffer
		WHERE venue_id = $1 AND wallet_address = $2 AND market = $3
		  AND filled_at >= $4 AND filled_at <= $5
		ORDER BY filled_at ASC, exchange_tid ASC`
	prows, err := pool.Query(ctx, q, venueID, addr, "BTC", t1, t1)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer prows.Close()
	var plan strings.Builder
	for prows.Next() {
		var line string
		if err := prows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(line)
		plan.WriteString("\n")
	}
	ptext := plan.String()
	if !strings.Contains(ptext, names[1]) {
		t.Fatalf("plan missing relevant partition %s:\n%s", names[1], ptext)
	}
	if strings.Contains(ptext, names[2]) {
		t.Fatalf("plan scanned unrelated partition %s:\n%s", names[2], ptext)
	}
}

func TestRepo_DeleteWalletEventsForMarket_Bounded(t *testing.T) {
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

	t1 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	if err := repo.UpsertWalletEvent(ctx, venueID, addr, "BTC", "position_opened", 1.0, 100.0, nil, t1, "k1"); err != nil {
		t.Fatalf("event1: %v", err)
	}
	if err := repo.UpsertWalletEvent(ctx, venueID, addr, "BTC", "position_opened", 2.0, 200.0, nil, t2, "k2"); err != nil {
		t.Fatalf("event2: %v", err)
	}

	if err := repo.DeleteWalletEventsForMarket(ctx, venueID, addr, "BTC", t1, t1); err != nil {
		t.Fatalf("delete bounded: %v", err)
	}

	var remaining int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM trader_wallet_event WHERE venue_id=$1 AND wallet_address=$2 AND coin='BTC'`, venueID, addr).Scan(&remaining); err != nil {
		t.Fatalf("count: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("remaining = %d, want 1", remaining)
	}
}
