//go:build integration

package notificationpref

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

func seedUser(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	tenantID, userID := uuid.New(), uuid.New()
	run := time.Now().UnixNano()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`,
		tenantID, fmt.Sprintf("np-%d", run)); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'x')`,
		userID, tenantID, fmt.Sprintf("np-%d@test.com", run)); err != nil {
		t.Fatalf("user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM user_notification_preferences WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM tenants WHERE id=$1`, tenantID)
	})
	return userID
}

func TestRepo_Preferences_DefaultsAndPatch(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	userID := seedUser(t, pool)

	p, err := repo.Get(ctx, userID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !p.LiquidationWarnings || !p.OrderAlgoFills || !p.DepositsWithdrawals {
		t.Fatalf("defaults: %+v", p)
	}

	off := false
	p, err = repo.Update(ctx, userID, Patch{LiquidationWarnings: &off})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if p.LiquidationWarnings || !p.OrderAlgoFills || !p.DepositsWithdrawals {
		t.Fatalf("after partial patch: %+v", p)
	}

	// Upsert on absent row: another user has no row yet.
	userID2 := seedUser(t, pool)
	p2, err := repo.Update(ctx, userID2, Patch{DepositsWithdrawals: &off})
	if err != nil {
		t.Fatalf("upsert update: %v", err)
	}
	if !p2.LiquidationWarnings || !p2.OrderAlgoFills || p2.DepositsWithdrawals {
		t.Fatalf("upsert defaults: %+v", p2)
	}
}
