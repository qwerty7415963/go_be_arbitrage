//go:build integration

package notify

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestRepo_WatchedWalletDetails_GroupAlertAndFollow is a regression for the
// ungrouped m.group_id reference: the group_rows aggregate previously failed
// with SQLSTATE 42803 and left the matcher watched set empty.
func TestRepo_WatchedWalletDetails_GroupAlertAndFollow(t *testing.T) {
	ctx := context.Background()
	pool := testPoolNotify(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)

	_, userID := testUserNotify(t, pool)
	run := time.Now().UnixNano()
	venueID := uuid.New()
	groupID := uuid.New()
	groupWallet := "0x1111111111111111111111111111111111111111"
	followWallet := "0x2222222222222222222222222222222222222222"

	if _, err := pool.Exec(ctx,
		`INSERT INTO venues (id, code, name, venue_type) VALUES ($1, $2, $3, 'PERP_DEX')`,
		venueID, fmt.Sprintf("watched-detail-%d", run), "Watched Detail IT"); err != nil {
		t.Fatalf("venue: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO trader_groups (id, user_id, name, notify_enabled) VALUES ($1, $2, $3, TRUE)`,
		groupID, userID, fmt.Sprintf("g-%d", run)); err != nil {
		t.Fatalf("group: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO trader_group_members (group_id, venue_id, wallet_address) VALUES ($1, $2, $3)`,
		groupID, venueID, groupWallet); err != nil {
		t.Fatalf("group member: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO group_alerts (group_id, user_id, name, type, enabled, notify_telegram)
		 VALUES ($1, $2, $3, 'position_opened', TRUE, TRUE)`,
		groupID, userID, fmt.Sprintf("alert-%d", run)); err != nil {
		t.Fatalf("group alert: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO telegram_bindings (user_id, chat_id, locale, status) VALUES ($1, $2, 'vi', 'active')`,
		userID, run); err != nil {
		t.Fatalf("binding: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO trader_follows (user_id, venue_id, wallet_address, notify_enabled) VALUES ($1, $2, $3, TRUE)`,
		userID, venueID, followWallet); err != nil {
		t.Fatalf("follow: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pool.Exec(cctx, `DELETE FROM group_alerts WHERE group_id=$1`, groupID)
		pool.Exec(cctx, `DELETE FROM trader_group_members WHERE group_id=$1`, groupID)
		pool.Exec(cctx, `DELETE FROM trader_groups WHERE id=$1`, groupID)
		pool.Exec(cctx, `DELETE FROM trader_follows WHERE user_id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM telegram_bindings WHERE user_id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM venues WHERE id=$1`, venueID)
	})

	details, err := repo.WatchedWalletDetails(ctx)
	if err != nil {
		t.Fatalf("WatchedWalletDetails: %v", err)
	}

	byWallet := map[string]WatchedWalletDetail{}
	for _, d := range details {
		byWallet[d.WalletAddress] = d
	}
	group, ok := byWallet[groupWallet]
	if !ok {
		t.Fatalf("group wallet missing from watched details: %+v", details)
	}
	if !group.HasGroupAlert {
		t.Fatal("group wallet should have HasGroupAlert=true")
	}
	if group.GroupAddedAt == nil {
		t.Fatal("group wallet should carry GroupAddedAt")
	}
	follow, ok := byWallet[followWallet]
	if !ok {
		t.Fatalf("follow wallet missing from watched details: %+v", details)
	}
	if follow.HasGroupAlert {
		t.Fatal("follow-only wallet should not have HasGroupAlert")
	}
	if follow.FollowCreatedAt == nil {
		t.Fatal("follow-only wallet should carry FollowCreatedAt")
	}
}
