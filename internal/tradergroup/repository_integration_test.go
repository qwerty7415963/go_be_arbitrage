//go:build integration

package tradergroup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

var addrSeq atomic.Uint64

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

func testUser(t *testing.T, pool *pgxpool.Pool) (tenantID, userID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	tenantID, userID = uuid.New(), uuid.New()
	run := time.Now().UnixNano()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`,
		tenantID, fmt.Sprintf("tg-%d", run)); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, tenant_id, email, password_hash) VALUES ($1, $2, $3, 'x')`,
		userID, tenantID, fmt.Sprintf("tg-%d-%d@test.com", run, addrSeq.Add(1))); err != nil {
		t.Fatalf("user: %v", err)
	}
	return tenantID, userID
}

func testVenueID(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO venues (code, name, venue_type)
		VALUES ('tradergroup-test-venue', 'Tradergroup Test Venue', 'PERP_DEX')
		ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("venue: %v", err)
	}
	tr := trader.NewRepository(pool)
	id, err := tr.VenueIDByCode(context.Background(), "tradergroup-test-venue")
	if err != nil {
		t.Fatalf("venue: %v", err)
	}
	return id
}

func testAddr() string {
	return fmt.Sprintf("0x%040x", uint64(time.Now().UnixNano())%0xffff+addrSeq.Add(1)*0x10000)
}

func seedRegistry(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, n int) []string {
	t.Helper()
	tr := trader.NewRepository(pool)
	addrs := make([]string, n)
	for i := range addrs {
		addrs[i] = fmt.Sprintf("0x%040x", uint64(time.Now().UnixNano())%0xffff+addrSeq.Add(1)*0x10000)
		if _, _, err := tr.UpsertRegistry(context.Background(), venueID, addrs[i],
			trader.SourceLeaderboard, nil, nil); err != nil {
			t.Fatalf("seed registry: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, a := range addrs {
			_, _ = pool.Exec(context.Background(),
				`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, venueID, a)
		}
	})
	return addrs
}

func mustCode(t *testing.T, err error) domain.ErrorCode {
	t.Helper()
	var appErr *domain.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected AppError, got %T (%v)", err, err)
	}
	return appErr.Code
}

// GRP: full lifecycle — create, duplicate 409, list, update, members with
// note, idempotent re-add (BE-029), remove, delete keeps registry (BE-030).
func TestRepo_GroupLifecycle(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userA := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 2)

	g, err := repo.Create(ctx, userA, "Alphas", "top HL wallets")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE id = $1`, g.ID) })

	if _, err := repo.Create(ctx, userA, "Alphas", ""); mustCode(t, err) != domain.ErrCodeGroupDuplicate {
		t.Errorf("duplicate name: want GROUP-002, got %v", err)
	}

	added, skipped, err := repo.AddMembers(ctx, g.ID, userA, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0], Note: "watch"},
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[1]},
	})
	if err != nil || added != 2 {
		t.Fatalf("add: %v added=%d skipped=%d", err, added, skipped)
	}
	// Idempotent re-add keeps note (BE-029).
	added, skipped, err = repo.AddMembers(ctx, g.ID, userA, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0], Note: "CHANGED"},
	})
	if err != nil || added != 0 || skipped != 1 {
		t.Fatalf("re-add: %v added=%d skipped=%d", err, added, skipped)
	}
	members, _, err := repo.ListMembers(ctx, g.ID, userA, ListMembersParams{Page: 1, PageSize: 20})
	if err != nil || len(members) != 2 {
		t.Fatalf("members: %v n=%d", err, len(members))
	}
	if members[0].Note == nil || *members[0].Note != "watch" {
		t.Errorf("note lost: %+v", members[0])
	}

	got, err := repo.Get(ctx, g.ID, userA)
	if err != nil || got.MemberCount != 2 {
		t.Fatalf("get: %v %+v", err, got)
	}
	list, _, err := repo.List(ctx, userA, ListGroupsParams{Page: 1, PageSize: 20})
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v n=%d", err, len(list))
	}

	rename := "Betas"
	updated, err := repo.Update(ctx, g.ID, userA, &rename, nil, nil, nil)
	if err != nil || updated.Name != "Betas" {
		t.Fatalf("update: %v %+v", err, updated)
	}

	removed, err := repo.RemoveMembers(ctx, g.ID, userA, venueID, []string{addrs[1]})
	if err != nil || removed != 1 {
		t.Fatalf("remove: %v removed=%d", err, removed)
	}
	removed, err = repo.RemoveMembers(ctx, g.ID, userA, venueID, []string{addrs[1]})
	if err != nil || removed != 0 {
		t.Fatalf("re-remove must be no-op: %v removed=%d", err, removed)
	}

	// Keep a second group so deleting this one is allowed (GROUP-004 guard).
	spare, err := repo.Create(ctx, userA, "Spare", "")
	if err != nil {
		t.Fatalf("create spare: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE id = $1`, spare.ID) })
	if err := repo.Delete(ctx, g.ID, userA); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// Registry rows survive the group delete (BE-030).
	tr := trader.NewRepository(pool)
	if _, err := tr.GetRegistry(ctx, venueID, addrs[0]); err != nil {
		t.Errorf("registry row must survive group delete: %v", err)
	}
	if _, err := repo.Get(ctx, g.ID, userA); mustCode(t, err) != domain.ErrCodeNotFound {
		t.Errorf("deleted group: want 404, got %v", err)
	}
}

// GRP-H-03/BE-028: tenant isolation on every owner-scoped path.
func TestRepo_GroupIsolation(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userA := testUser(t, pool)
	_, userB := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 1)

	g, err := repo.Create(ctx, userA, "Private", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE id = $1`, g.ID) })

	for name, fn := range map[string]func() error{
		"get":    func() error { _, err := repo.Get(ctx, g.ID, userB); return err },
		"update": func() error { _, err := repo.Update(ctx, g.ID, userB, nil, nil, nil, nil); return err },
		"delete": func() error { return repo.Delete(ctx, g.ID, userB) },
		"add": func() error {
			_, _, err := repo.AddMembers(ctx, g.ID, userB,
				[]MemberInput{{Venue: "tradergroup-test-venue", WalletAddress: addrs[0]}})
			return err
		},
		"members": func() error {
			_, _, err := repo.ListMembers(ctx, g.ID, userB, ListMembersParams{Page: 1, PageSize: 20})
			return err
		},
		"remove": func() error {
			_, err := repo.RemoveMembers(ctx, g.ID, userB, venueID, addrs)
			return err
		},
	} {
		if code := mustCode(t, fn()); code != domain.ErrCodeGroupForbidden {
			t.Errorf("%s: want GROUP-003, got %s", name, code)
		}
	}
	if _, err := repo.Get(ctx, uuid.New(), userA); mustCode(t, err) != domain.ErrCodeNotFound {
		t.Errorf("unknown group: want 404, got %v", err)
	}
	if _, err := repo.OwnerOf(ctx, g.ID); err != nil {
		t.Errorf("owner: %v", err)
	}
}

// GRP-M-03: set / clear-to-NULL / absent no-op / isolation / unknowns.
func TestRepo_UpdateMembers(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userA := testUser(t, pool)
	_, userB := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 2)

	g, err := repo.Create(ctx, userA, "PatchMe", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE id = $1`, g.ID) })
	if _, _, err := repo.AddMembers(ctx, g.ID, userA, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0], Note: "n1"},
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[1]},
	}); err != nil {
		t.Fatalf("add: %v", err)
	}

	// Set note on one, clear note on the other (note currently "" — set first).
	if _, err := repo.UpdateMembers(ctx, g.ID, userA, []ValidatedMemberUpdate{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[1], SetNote: true, Note: "temp"},
	}); err != nil {
		t.Fatalf("preset note: %v", err)
	}
	updated, err := repo.UpdateMembers(ctx, g.ID, userA, []ValidatedMemberUpdate{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0], SetNote: true, Note: "n1x"},
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[1], SetNote: true, Note: ""},
	})
	if err != nil || updated != 2 {
		t.Fatalf("update: %v updated=%d", err, updated)
	}
	members, _, _ := repo.ListMembers(ctx, g.ID, userA, ListMembersParams{Page: 1, PageSize: 20})
	byAddr := map[string]*MemberRow{}
	for _, m := range members {
		byAddr[m.WalletAddress] = m
	}
	if byAddr[addrs[0]].Note == nil || *byAddr[addrs[0]].Note != "n1x" {
		t.Errorf("note set: %+v", byAddr[addrs[0]].Note)
	}
	if byAddr[addrs[1]].Note != nil {
		t.Errorf("empty clears to NULL: %+v", byAddr[addrs[1]].Note)
	}

	// Idempotent rerun: same values → 0 changed.
	updated, err = repo.UpdateMembers(ctx, g.ID, userA, []ValidatedMemberUpdate{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0], SetNote: true, Note: "n1x"},
	})
	if err != nil || updated != 0 {
		t.Errorf("no-op rerun: %v updated=%d", err, updated)
	}
	// Absent membership (wallet known, not in group) → no-op, not an error.
	outsider := testAddr()
	if _, _, err := trader.NewRepository(pool).UpsertRegistry(ctx, venueID, outsider,
		trader.SourceLeaderboard, nil, nil); err != nil {
		t.Fatalf("outsider registry: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM trader_registry WHERE venue_id = $1 AND wallet_address = $2`, venueID, outsider)
	})
	updated, err = repo.UpdateMembers(ctx, g.ID, userA, []ValidatedMemberUpdate{
		{Venue: "tradergroup-test-venue", WalletAddress: outsider, SetNote: true, Note: "x"},
	})
	if err != nil || updated != 0 {
		t.Errorf("absent member: %v updated=%d", err, updated)
	}
	// Unknown venue / unknown wallet fail the batch.
	if _, err := repo.UpdateMembers(ctx, g.ID, userA, []ValidatedMemberUpdate{
		{Venue: "nope", WalletAddress: addrs[0], SetNote: true, Note: "x"},
	}); mustCode(t, err) != domain.ErrCodeValidation {
		t.Errorf("unknown venue: %v", err)
	}
	if _, err := repo.UpdateMembers(ctx, g.ID, userA, []ValidatedMemberUpdate{
		{Venue: "tradergroup-test-venue", WalletAddress: testAddr(), SetNote: true, Note: "x"},
	}); mustCode(t, err) != domain.ErrCodeNotFound {
		t.Errorf("unknown wallet: %v", err)
	}
	// Foreign user → 403.
	if _, err := repo.UpdateMembers(ctx, g.ID, userB, []ValidatedMemberUpdate{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0], SetNote: true, Note: "x"},
	}); mustCode(t, err) != domain.ErrCodeGroupForbidden {
		t.Errorf("foreign: %v", err)
	}
}

// GRP-M-04: members carry period metrics (null when absent); bad period 400.
func TestRepo_ListMembers_Metrics(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userA := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 2)

	g, err := repo.Create(ctx, userA, "Metrics", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE id = $1`, g.ID) })
	if _, _, err := repo.AddMembers(ctx, g.ID, userA, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0]},
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[1]},
	}); err != nil {
		t.Fatalf("add: %v", err)
	}

	pnl := 12345.0
	tr := trader.NewRepository(pool)
	if err := tr.UpsertPeriodMetrics(ctx, &trader.PeriodMetrics{
		VenueID: venueID, WalletAddress: addrs[0], Period: trader.Period30D,
		AsOf: time.Now().UTC(), PnL: &pnl,
		DataStatus: trader.DataReady, CalculationVersion: trader.CurrentCalculationVersion,
	}); err != nil {
		t.Fatalf("period: %v", err)
	}

	members, _, err := repo.ListMembers(ctx, g.ID, userA, ListMembersParams{Period: "30D", Page: 1, PageSize: 20})
	if err != nil || len(members) != 2 {
		t.Fatalf("list: %v n=%d", err, len(members))
	}
	var withMetrics *MemberRow
	for _, m := range members {
		if m.Metrics != nil && m.Metrics.PnL != nil {
			withMetrics = m
		}
	}
	if withMetrics == nil {
		t.Errorf("expected one member to carry period metrics (pnl=%v)", pnl)
	} else if *withMetrics.Metrics.PnL != pnl {
		t.Errorf("member pnl = %v, want %v", *withMetrics.Metrics.PnL, pnl)
	}

	if _, _, err := repo.ListMembers(ctx, g.ID, userA, ListMembersParams{Period: "10D", Page: 1, PageSize: 20}); mustCode(t, err) != domain.ErrCodeInvalidFilter {
		t.Errorf("bad period: %v", err)
	}
	// 90D is now accepted.
	if _, _, err := repo.ListMembers(ctx, g.ID, userA, ListMembersParams{Period: "90D", Page: 1, PageSize: 20}); err != nil {
		t.Errorf("90D period: %v", err)
	}
	// Empty period defaults to 30D.
	if _, _, err := repo.ListMembers(ctx, g.ID, userA, ListMembersParams{Page: 1, PageSize: 20}); err != nil {
		t.Errorf("default period: %v", err)
	}
}

// GRP-004: deleting the user's last group is rejected with 409 GROUP-004.
func TestRepo_Delete_LastGroup(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userA := testUser(t, pool)

	g1, err := repo.Create(ctx, userA, "Main", "")
	if err != nil {
		t.Fatalf("create g1: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE user_id = $1`, userA) })
	g2, err := repo.Create(ctx, userA, "Second", "")
	if err != nil {
		t.Fatalf("create g2: %v", err)
	}

	if err := repo.Delete(ctx, g1.ID, userA); err != nil {
		t.Fatalf("delete first of two: %v", err)
	}
	if err := repo.Delete(ctx, g2.ID, userA); mustCode(t, err) != domain.ErrCodeGroupLast {
		t.Fatalf("delete last: want GROUP-004, got %v", err)
	}
}

// Follow/membership unification: adding a member follows the wallet; removing it
// from the last group unfollows while removing from one of several groups keeps
// the follow. Members expose notify_enabled.
func TestRepo_MembershipFollowUnification(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userA := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 2)

	g1, err := repo.Create(ctx, userA, "Unify A", "")
	if err != nil {
		t.Fatalf("create g1: %v", err)
	}
	g2, err := repo.Create(ctx, userA, "Unify B", "")
	if err != nil {
		t.Fatalf("create g2: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM trader_groups WHERE user_id = $1`, userA) })

	followed := func(addr string) bool {
		var ok bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM trader_follows
			WHERE user_id=$1 AND venue_id=$2 AND wallet_address=$3)`,
			userA, venueID, addr).Scan(&ok); err != nil {
			t.Fatalf("follow check: %v", err)
		}
		return ok
	}

	if _, _, err := repo.AddMembers(ctx, g1.ID, userA, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0]},
	}); err != nil {
		t.Fatalf("add g1: %v", err)
	}
	if _, _, err := repo.AddMembers(ctx, g2.ID, userA, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[0]},
	}); err != nil {
		t.Fatalf("add g2: %v", err)
	}
	if !followed(addrs[0]) {
		t.Fatal("adding a member must create a follow")
	}

	if _, err := repo.RemoveMembers(ctx, g1.ID, userA, venueID, []string{addrs[0]}); err != nil {
		t.Fatalf("remove g1: %v", err)
	}
	if !followed(addrs[0]) {
		t.Fatal("follow must remain while the wallet is still in another group")
	}

	if _, err := repo.RemoveMembers(ctx, g2.ID, userA, venueID, []string{addrs[0]}); err != nil {
		t.Fatalf("remove g2: %v", err)
	}
	if followed(addrs[0]) {
		t.Fatal("follow must be deleted after leaving the last group")
	}

	if _, _, err := repo.AddMembers(ctx, g1.ID, userA, []MemberInput{
		{Venue: "tradergroup-test-venue", WalletAddress: addrs[1]},
	}); err != nil {
		t.Fatalf("add notify member: %v", err)
	}
	members, _, err := repo.ListMembers(ctx, g1.ID, userA, ListMembersParams{Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	found := false
	for _, m := range members {
		if m.WalletAddress == addrs[1] {
			found = true
			if !m.IsFollowed || !m.NotifyEnabled {
				t.Fatalf("member must be followed with notify enabled: %+v", m)
			}
		}
	}
	if !found {
		t.Fatal("added member not found in ListMembers")
	}
}
