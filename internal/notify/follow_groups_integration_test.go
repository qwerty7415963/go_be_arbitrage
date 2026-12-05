//go:build integration

package notify

import (
	"context"
	"fmt"
	"os"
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
