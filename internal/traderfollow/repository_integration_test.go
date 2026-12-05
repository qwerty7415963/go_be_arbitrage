//go:build integration

package traderfollow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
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

func seedUserVenue(t *testing.T, pool *pgxpool.Pool) (uuid.UUID, uuid.UUID, string) {
	t.Helper()
	ctx := context.Background()
	tenantID, userID := uuid.New(), uuid.New()
	run := time.Now().UnixNano()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`,
		tenantID, fmt.Sprintf("tf-%d", run)); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'x')`,
		userID, tenantID, fmt.Sprintf("tf-%d@test.com", run)); err != nil {
		t.Fatalf("user: %v", err)
	}
	code := "traderfollow-test-venue"
	if _, err := pool.Exec(ctx, `
		INSERT INTO venues (code, name, venue_type)
		VALUES ($1, 'Traderfollow Test Venue', 'PERP_DEX')
		ON CONFLICT (code) DO NOTHING`, code); err != nil {
		t.Fatalf("venue: %v", err)
	}
	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM venues WHERE code=$1`, code).Scan(&venueID); err != nil {
		t.Fatalf("venue id: %v", err)
	}
	addr := fmt.Sprintf("0x%040x", uint64(run)%0xffff)
	if _, err := pool.Exec(ctx, `
		INSERT INTO trader_registry (venue_id, wallet_address, discovery_source)
		VALUES ($1, $2, 'manual')
		ON CONFLICT (venue_id, wallet_address) DO NOTHING`, venueID, addr); err != nil {
		t.Fatalf("registry: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM trader_follows WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM trader_registry WHERE venue_id=$1 AND wallet_address=$2`, venueID, addr)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM tenants WHERE id=$1`, tenantID)
	})
	return userID, venueID, addr
}

func mustGroupCode(t *testing.T, err error) domain.ErrorCode {
	t.Helper()
	var appErr *domain.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected AppError, got %T (%v)", err, err)
	}
	return appErr.Code
}

func TestRepo_Follow_LazyCreatesMainAndMembership(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	userID, _, addr := seedUserVenue(t, pool)

	added, skipped, err := repo.Follow(ctx, userID, []MemberInput{{Venue: "traderfollow-test-venue", WalletAddress: addr}}, uuid.Nil)
	if err != nil || added != 1 || skipped != 0 {
		t.Fatalf("follow: %v added=%d skipped=%d", err, added, skipped)
	}
	var mainName string
	var groupID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id, name FROM trader_groups WHERE user_id=$1`, userID).Scan(&groupID, &mainName); err != nil {
		t.Fatalf("main group: %v", err)
	}
	if mainName != "Main" {
		t.Fatalf("group name=%q want Main", mainName)
	}
	var members int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM trader_group_members
		WHERE group_id=$1 AND wallet_address=$2`, groupID, addr).Scan(&members); err != nil {
		t.Fatalf("membership: %v", err)
	}
	if members != 1 {
		t.Fatalf("membership rows=%d want 1", members)
	}

	// Re-follow is skipped but membership stays ensured.
	added, skipped, err = repo.Follow(ctx, userID, []MemberInput{{Venue: "traderfollow-test-venue", WalletAddress: addr}}, uuid.Nil)
	if err != nil || added != 0 || skipped != 1 {
		t.Fatalf("refollow: %v added=%d skipped=%d", err, added, skipped)
	}
}

func TestRepo_Follow_GroupOwnership(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	userA, _, addrA := seedUserVenue(t, pool)
	userB, _, _ := seedUserVenue(t, pool)

	foreign := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO trader_groups (id, user_id, name) VALUES ($1, $2, 'Other')`, foreign, userB); err != nil {
		t.Fatalf("foreign group: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE id=$1`, foreign) })

	if _, _, err := repo.Follow(ctx, userA, []MemberInput{{Venue: "traderfollow-test-venue", WalletAddress: addrA}}, foreign); mustGroupCode(t, err) != domain.ErrCodeGroupForbidden {
		t.Fatalf("foreign group: want GROUP-003, got %v", err)
	}
	if _, _, err := repo.Follow(ctx, userA, []MemberInput{{Venue: "traderfollow-test-venue", WalletAddress: addrA}}, uuid.New()); mustGroupCode(t, err) != domain.ErrCodeGroupNotFound {
		t.Fatalf("missing group: want GROUP-001, got %v", err)
	}
	var follows int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM trader_follows WHERE user_id=$1`, userA).Scan(&follows); err != nil {
		t.Fatalf("follows: %v", err)
	}
	if follows != 0 {
		t.Fatalf("follows=%d; invalid group must not create a follow", follows)
	}
}
