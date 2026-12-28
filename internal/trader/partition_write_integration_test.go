//go:build integration

package trader

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestRepo_PartitionedWritePaths exercises the three upsert/replace paths
// against the partitioned tables after migration 000054.
func TestRepo_PartitionedWritePaths(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	venueID := testVenue(t, pool)
	addr := testAddr()
	cleanupAddrs(t, pool, venueID, addr)
	if _, _, err := repo.UpsertRegistry(ctx, venueID, addr, SourceManual, nil, nil); err != nil {
		t.Fatalf("registry: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)

	// Fill buffer: idempotent on the widened conflict target.
	fill := Fill{Market: "PART-W", Tid: now.UnixNano(), FilledAt: now, Buy: true, Quantity: 1.5, Price: 2.5}
	inserted, err := repo.UpsertBufferFills(ctx, venueID, addr, []Fill{fill})
	if err != nil {
		t.Fatalf("upsert fills: %v", err)
	}
	if len(inserted) != 1 {
		t.Fatalf("first fill insert = %d, want 1", len(inserted))
	}
	inserted, err = repo.UpsertBufferFills(ctx, venueID, addr, []Fill{fill})
	if err != nil {
		t.Fatalf("re-upsert fills: %v", err)
	}
	if len(inserted) != 0 {
		t.Fatalf("duplicate fill insert = %d, want 0", len(inserted))
	}
	loaded, err := repo.LoadBufferFills(ctx, venueID, addr, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("load fills: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("loaded fills = %d, want 1", len(loaded))
	}

	// A historical backfill can target a week retention already pruned: the
	// write path must recreate that weekly partition (ISO week 2020w03).
	historic := time.Date(2020, 1, 15, 12, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS trader_fill_buffer_2020w03`); err != nil {
		t.Fatalf("pre-drop historic partition: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP TABLE IF EXISTS trader_fill_buffer_2020w03`)
	})
	historicFill := Fill{Market: "PART-W", Tid: historic.UnixNano(), FilledAt: historic, Buy: true, Quantity: 1, Price: 1}
	if inserted, err := repo.UpsertBufferFills(ctx, venueID, addr, []Fill{historicFill}); err != nil {
		t.Fatalf("historic fill: %v", err)
	} else if len(inserted) != 1 {
		t.Fatalf("historic fill insert = %d, want 1", len(inserted))
	}
	var historicRows int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM trader_fill_buffer
		WHERE venue_id = $1 AND wallet_address = $2 AND filled_at = $3`,
		venueID, addr, historic).Scan(&historicRows); err != nil {
		t.Fatalf("historic count: %v", err)
	}
	if historicRows != 1 {
		t.Fatalf("historic rows = %d, want 1", historicRows)
	}

	// Wallet events: dedup on (dedup_key, occurred_at) after partitioning.
	dedup := fmt.Sprintf("part-dedup-%d", now.UnixNano())
	for i := 0; i < 2; i++ {
		if err := repo.UpsertWalletEvent(ctx, venueID, addr, "PART-W", "position_opened",
			float64(1), float64(2), float64(0), now, dedup); err != nil {
			t.Fatalf("wallet event %d: %v", i, err)
		}
	}
	var events int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM trader_wallet_event
		WHERE venue_id = $1 AND wallet_address = $2 AND dedup_key = $3`,
		venueID, addr, dedup).Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if events != 1 {
		t.Fatalf("events after duplicate upsert = %d, want 1", events)
	}
	// The same dedup key at a different occurred_at is a distinct partitioned
	// row (D6 widened uniqueness).
	if err := repo.UpsertWalletEvent(ctx, venueID, addr, "PART-W", "position_opened",
		float64(1), float64(2), float64(0), now.Add(time.Minute), dedup); err != nil {
		t.Fatalf("wallet event other time: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM trader_wallet_event
		WHERE venue_id = $1 AND wallet_address = $2 AND dedup_key = $3`,
		venueID, addr, dedup).Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if events != 2 {
		t.Fatalf("events after widened upsert = %d, want 2", events)
	}

	// Closed trades: replace-for-day is idempotent on the partitioned PK.
	day := now.Truncate(24 * time.Hour)
	trade := func(market string, closed time.Time) CompletedTrade {
		return CompletedTrade{
			Market: market, Long: true,
			OpenTime: closed.Add(-time.Hour), CloseTime: closed,
			Volume: 10, PnL: 1, Fees: 0.1, Fills: 2,
		}
	}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day,
		[]CompletedTrade{trade("PART-A", day.Add(2*time.Hour))}); err != nil {
		t.Fatalf("replace trades 1: %v", err)
	}
	if err := repo.ReplaceTradesForDay(ctx, venueID, addr, day,
		[]CompletedTrade{trade("PART-A", day.Add(2*time.Hour)), trade("PART-B", day.Add(3*time.Hour))}); err != nil {
		t.Fatalf("replace trades 2: %v", err)
	}
	trades, err := repo.ListAllTrades(ctx, venueID, addr)
	if err != nil {
		t.Fatalf("list trades: %v", err)
	}
	if len(trades) != 2 {
		t.Fatalf("trades after replace = %d, want 2", len(trades))
	}
}
