//go:build integration

package tradergroup

import (
	"context"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func TestRepo_Activity_BoundedParity(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	repo.cursorSecret = []byte("test-secret")
	_, user := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 1)
	addr := addrs[0]

	g, err := repo.Create(ctx, user, "ActGroup", "")
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE id = $1`, g.ID) })
	if _, _, err := repo.AddMembers(ctx, g.ID, user, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addr},
	}); err != nil {
		t.Fatalf("add member: %v", err)
	}

	tr := trader.NewRepository(pool)
	t1 := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)
	if err := tr.UpsertWalletEvent(ctx, venueID, addr, "BTC", "position_opened", 1.0, 100.0, nil, t1, "k1"); err != nil {
		t.Fatalf("event1: %v", err)
	}
	if err := tr.UpsertWalletEvent(ctx, venueID, addr, "BTC", "position_opened", 2.0, 200.0, nil, t2, "k2"); err != nil {
		t.Fatalf("event2: %v", err)
	}

	all, err := repo.Activity(ctx, g.ID, user, ActivityFilter{Limit: 100})
	if err != nil {
		t.Fatalf("activity all: %v", err)
	}
	from, to := t1, t1
	bounded, err := repo.Activity(ctx, g.ID, user, ActivityFilter{From: &from, To: &to, Limit: 100})
	if err != nil {
		t.Fatalf("activity bounded: %v", err)
	}

	// Count wallet-event-derived events in each result.
	countType := func(page *ActivityPage, needle string) int {
		n := 0
		for _, ev := range page.Items {
			if ev.Type == "position_opened" {
				n++
			}
		}
		_ = needle
		return n
	}
	if countType(all, "") < 2 {
		t.Fatalf("expected at least 2 opened events unbounded, got %d", countType(all, ""))
	}
	if countType(bounded, "") != 1 {
		t.Fatalf("expected 1 opened event bounded, got %d", countType(bounded, ""))
	}
}
