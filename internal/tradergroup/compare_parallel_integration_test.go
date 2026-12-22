//go:build integration

package tradergroup

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

func TestRepo_Compare_ParallelRequestOrderAndOverlap(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	_, userA := testUser(t, pool)
	venueID := testVenueID(t, pool)
	addrs := seedRegistry(t, pool, venueID, 4)

	memberIdx := [][]int{{0, 1}, {1, 2}, {2, 3}, {0, 3}}
	groups := make([]*Group, len(memberIdx))
	names := map[uuid.UUID]string{}
	var groupIDsAll []uuid.UUID
	for i := range memberIdx {
		g, err := repo.Create(ctx, userA, "Cmp-"+string(rune('A'+i)), "")
		if err != nil {
			t.Fatalf("create group %d: %v", i, err)
		}
		groups[i] = g
		names[g.ID] = g.Name
		groupIDsAll = append(groupIDsAll, g.ID)
	}
	t.Cleanup(func() {
		for _, id := range groupIDsAll {
			_, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE id=$1`, id)
		}
	})
	for i, g := range groups {
		items := make([]MemberInput, 0, len(memberIdx[i]))
		for _, idx := range memberIdx[i] {
			items = append(items, MemberInput{Venue: "tradergroup-test-venue", WalletAddress: addrs[idx]})
		}
		if _, _, err := repo.AddMembers(ctx, g.ID, userA, items); err != nil {
			t.Fatalf("add members group %d: %v", i, err)
		}
	}

	membersByID := map[uuid.UUID][]int{}
	for i, g := range groups {
		membersByID[g.ID] = memberIdx[i]
	}
	shared := func(a, b uuid.UUID) int {
		set := map[int]bool{}
		for _, idx := range membersByID[a] {
			set[idx] = true
		}
		n := 0
		for _, idx := range membersByID[b] {
			if set[idx] {
				n++
			}
		}
		return n
	}

	order := []uuid.UUID{groups[2].ID, groups[0].ID, groups[3].ID, groups[1].ID}
	resp, err := repo.Compare(ctx, userA, order, "30D")
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if len(resp.Groups) != len(order) || len(resp.Series) != len(order) {
		t.Fatalf("lengths groups=%d series=%d want %d", len(resp.Groups), len(resp.Series), len(order))
	}
	for i, id := range order {
		if resp.Groups[i].ID != id {
			t.Errorf("Groups[%d].ID=%s want %s", i, resp.Groups[i].ID, id)
		}
		if resp.Groups[i].Name != names[id] {
			t.Errorf("Groups[%d].Name=%s want %s", i, resp.Groups[i].Name, names[id])
		}
		if resp.Groups[i].MemberCount != len(membersByID[id]) {
			t.Errorf("Groups[%d].MemberCount=%d want %d", i, resp.Groups[i].MemberCount, len(membersByID[id]))
		}
		if resp.Groups[i].Stats.MembersTotal != len(membersByID[id]) {
			t.Errorf("Groups[%d].Stats.MembersTotal=%d want %d", i, resp.Groups[i].Stats.MembersTotal, len(membersByID[id]))
		}
		if resp.Series[i].GroupID != id {
			t.Errorf("Series[%d].GroupID=%s want %s", i, resp.Series[i].GroupID, id)
		}
		if resp.Series[i].Points == nil {
			t.Errorf("Series[%d].Points must be non-nil", i)
		}
	}

	pairIdx := 0
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			if pairIdx >= len(resp.Overlap.Pairwise) {
				t.Fatalf("missing pairwise overlap at %d", pairIdx)
			}
			p := resp.Overlap.Pairwise[pairIdx]
			wantShared := shared(order[i], order[j])
			if p.A != order[i] || p.B != order[j] || p.SharedWallets != wantShared {
				t.Errorf("pair[%d]=%+v want A=%s B=%s shared=%d", pairIdx, p, order[i], order[j], wantShared)
			}
			pairIdx++
		}
	}
	if pairIdx != len(resp.Overlap.Pairwise) {
		t.Errorf("pairwise len=%d want %d", len(resp.Overlap.Pairwise), pairIdx)
	}
	if len(resp.Warnings) != 1 {
		t.Errorf("warnings=%v want shared-wallet warning", resp.Warnings)
	}

	// Concurrent calls remain race-free and preserve order.
	var wg sync.WaitGroup
	errCh := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := repo.Compare(context.Background(), userA, order, "30D")
			if err != nil {
				errCh <- err
				return
			}
			if len(r.Groups) != len(order) || len(r.Series) != len(order) {
				errCh <- errors.New("unexpected compare response length")
				return
			}
			for idx, id := range order {
				if r.Groups[idx].ID != id || r.Series[idx].GroupID != id {
					errCh <- errors.New("compare response order mismatch")
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Compare: %v", err)
	}

	// Ownership and not-found errors are unchanged.
	_, userB := testUser(t, pool)
	var appErr *domain.AppError
	if _, err := repo.Compare(ctx, userB, []uuid.UUID{groups[0].ID, groups[1].ID}, "30D"); !errors.As(err, &appErr) || appErr.Code != domain.ErrCodeGroupForbidden {
		t.Fatalf("foreign group compare error=%v want GROUP-003", err)
	}
	if _, err := repo.Compare(ctx, userA, []uuid.UUID{groups[0].ID, uuid.New()}, "30D"); !errors.As(err, &appErr) || appErr.Code != domain.ErrCodeNotFound {
		t.Fatalf("missing group compare error=%v want NOT_FOUND", err)
	}
}
