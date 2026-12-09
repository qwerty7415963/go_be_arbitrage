//go:build integration

package notify

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx,
		fmt.Sprintf("postgres://test:test@%s:%s/arbitrage_test?sslmode=disable", host, port))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping: %v", err)
	}
	return pool
}

func seedNotifyUser(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	tenantID, userID := uuid.New(), uuid.New()
	run := time.Now().UnixNano()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`,
		tenantID, fmt.Sprintf("nf-%d", run)); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'x')`,
		userID, tenantID, fmt.Sprintf("nf-%d@test.com", run)); err != nil {
		t.Fatalf("user: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO telegram_bindings (user_id, chat_id, status)
		VALUES ($1, $2, 'active')`, userID, run); err != nil {
		t.Fatalf("binding: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM telegram_outbox WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM user_notification_preferences WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM telegram_bindings WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM tenants WHERE id=$1`, tenantID)
	})
	return userID
}

func TestDispatcher_PreferenceFiltering(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	userID := seedNotifyUser(t, pool)
	d := NewDispatcher(repo)

	off := false
	if _, err := pool.Exec(ctx, `
		INSERT INTO user_notification_preferences (user_id, deposits_withdrawals)
		VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET deposits_withdrawals=$2`, userID, off); err != nil {
		t.Fatalf("prefs: %v", err)
	}
	intent := Intent{Kind: "deposit", Data: map[string]any{"coin": "USDC", "amount": 10.0, "hash": "0x1"}}
	if err := d.Dispatch(ctx, intent, DispatchMeta{UserID: userID, ChatID: 1}); err != nil {
		t.Fatalf("dispatch off: %v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM telegram_outbox WHERE user_id=$1`, userID).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatalf("disabled category enqueued %d rows", count)
	}

	on := true
	if _, err := pool.Exec(ctx, `
		UPDATE user_notification_preferences SET deposits_withdrawals=$2 WHERE user_id=$1`, userID, on); err != nil {
		t.Fatalf("prefs on: %v", err)
	}
	if err := d.Dispatch(ctx, intent, DispatchMeta{UserID: userID, ChatID: 1}); err != nil {
		t.Fatalf("dispatch on: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM telegram_outbox WHERE user_id=$1`, userID).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("enabled category enqueued %d rows want 1", count)
	}
}

// Membership and follow are unified: adding a member auto-follows it with
// notify enabled, so the notify watcher sees the wallet and Telegram rows are
// enqueued. Group-level notify is an alternate path; when both are on the
// per-user dedup key keeps exactly one row.
func TestMembershipFollow_TelegramSignalDelivery(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	userID := seedNotifyUser(t, pool)
	notifyRepo := NewRepository(pool)
	d := NewDispatcher(notifyRepo)

	run := time.Now().UnixNano()
	venueCode := fmt.Sprintf("fgm-venue-%d", run)
	const wallet = "0x3333333333333333333333333333333333333333"
	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ($1, 'FGM Venue', 'PERP_DEX') RETURNING id`, venueCode).Scan(&venueID); err != nil {
		t.Fatalf("venue: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_registry (venue_id, wallet_address, discovery_source)
		VALUES ($1, $2, 'manual')`, venueID, wallet); err != nil {
		t.Fatalf("registry: %v", err)
	}
	var groupID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO trader_groups (user_id, name) VALUES ($1, 'Main') RETURNING id`,
		userID).Scan(&groupID); err != nil {
		t.Fatalf("create group: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pool.Exec(cctx, `DELETE FROM telegram_outbox WHERE user_id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM trader_groups WHERE user_id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM trader_follows WHERE user_id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM trader_registry WHERE venue_id=$1 AND wallet_address=$2`, venueID, wallet)
		pool.Exec(cctx, `DELETE FROM venues WHERE id=$1`, venueID)
	})

	// Mirror the state produced by AddMembers: membership + notify-enabled
	// follow in one shot (the auto-follow itself is covered by the tradergroup
	// integration test).
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_group_members (group_id, venue_id, wallet_address)
		VALUES ($1, $2, $3)`, groupID, venueID, wallet); err != nil {
		t.Fatalf("membership: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_follows (user_id, venue_id, wallet_address, notify_enabled)
		VALUES ($1, $2, $3, TRUE)`, userID, venueID, wallet); err != nil {
		t.Fatalf("follow: %v", err)
	}
	var notify bool
	if err := pool.QueryRow(ctx, `
		SELECT notify_enabled FROM trader_follows
		WHERE user_id=$1 AND venue_id=$2 AND wallet_address=$3`,
		userID, venueID, wallet).Scan(&notify); err != nil {
		t.Fatalf("follow after add: %v", err)
	}
	if !notify {
		t.Fatal("member auto-follow must be notify-enabled")
	}

	watched, err := notifyRepo.WatchedWallets(ctx)
	if err != nil {
		t.Fatalf("watched: %v", err)
	}
	found := false
	for _, w := range watched {
		if strings.EqualFold(w, wallet) {
			found = true
		}
	}
	if !found {
		t.Fatalf("auto-followed member missing from watched set: %v", watched)
	}

	outboxCount := func() int {
		var n int
		if err := pool.QueryRow(ctx,
			`SELECT COUNT(*)::int FROM telegram_outbox WHERE user_id=$1`, userID).Scan(&n); err != nil {
			t.Fatalf("outbox count: %v", err)
		}
		return n
	}
	event := func(tid int) Intent {
		return Intent{
			Kind:     "position_opened",
			Wallet:   wallet,
			DedupKey: fmt.Sprintf("user:%s:fill:%d", userID, tid),
			Data: map[string]any{
				"coin": "BTC", "dir": "Open Long", "size": 1.0, "price": 100.0,
			},
		}
	}
	clearOutbox := func() {
		if _, err := pool.Exec(ctx, `DELETE FROM telegram_outbox WHERE user_id=$1`, userID); err != nil {
			t.Fatalf("clear outbox: %v", err)
		}
	}

	// Follow-notify on (group notify off) â†’ one row.
	if err := d.dispatchCoalesced(ctx, event(1)); err != nil {
		t.Fatalf("dispatch follow: %v", err)
	}
	if n := outboxCount(); n != 1 {
		t.Fatalf("follow notify enqueued %d rows want 1", n)
	}

	// Both paths on â†’ still exactly one row (per-user dedup).
	if _, err := pool.Exec(ctx,
		`UPDATE trader_groups SET notify_enabled=TRUE WHERE id=$1`, groupID); err != nil {
		t.Fatalf("enable group notify: %v", err)
	}
	clearOutbox()
	if err := d.dispatchCoalesced(ctx, event(2)); err != nil {
		t.Fatalf("dispatch both: %v", err)
	}
	if n := outboxCount(); n != 1 {
		t.Fatalf("group+follow enqueued %d rows want 1 (dedup)", n)
	}

	// Follow off, group on → member is muted; no group-path delivery.
	if _, err := pool.Exec(ctx,
		`UPDATE trader_follows SET notify_enabled=FALSE WHERE user_id=$1 AND venue_id=$2 AND wallet_address=$3`,
		userID, venueID, wallet); err != nil {
		t.Fatalf("disable follow notify: %v", err)
	}
	watched, err = notifyRepo.WatchedWallets(ctx)
	if err != nil {
		t.Fatalf("watched after mute: %v", err)
	}
	for _, w := range watched {
		if strings.EqualFold(w, wallet) {
			t.Fatalf("muted member must not be watched: %v", watched)
		}
	}
	clearOutbox()
	if err := d.dispatchCoalesced(ctx, event(3)); err != nil {
		t.Fatalf("dispatch muted: %v", err)
	}
	if n := outboxCount(); n != 0 {
		t.Fatalf("muted member enqueued %d rows want 0", n)
	}

	// Both off â†’ no delivery.
	if _, err := pool.Exec(ctx,
		`UPDATE trader_groups SET notify_enabled=FALSE WHERE id=$1`, groupID); err != nil {
		t.Fatalf("disable group notify: %v", err)
	}
	clearOutbox()
	if err := d.dispatchCoalesced(ctx, event(4)); err != nil {
		t.Fatalf("dispatch off: %v", err)
	}
	if n := outboxCount(); n != 0 {
		t.Fatalf("disabled notify enqueued %d rows want 0", n)
	}
}
