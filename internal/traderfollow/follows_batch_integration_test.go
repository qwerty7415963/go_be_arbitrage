//go:build integration

package traderfollow

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type followQueryRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (q *followQueryRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q.mu.Lock()
	q.queries = append(q.queries, data.SQL)
	q.mu.Unlock()
	return ctx
}

func (q *followQueryRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (q *followQueryRecorder) reset() {
	q.mu.Lock()
	q.queries = nil
	q.mu.Unlock()
}

func (q *followQueryRecorder) snapshot() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string(nil), q.queries...)
}

func testPoolWithFollowRecorder(t *testing.T, rec *followQueryRecorder) *pgxpool.Pool {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	dsn := fmt.Sprintf("postgres://test:test@%s:%s/arbitrage_test?sslmode=disable", host, port)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	cfg.ConnConfig.Tracer = rec
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect traced pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping traced pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestRepo_List_FollowsBatchGroupNames(t *testing.T) {
	ctx := context.Background()
	rec := &followQueryRecorder{}
	pool := testPoolWithFollowRecorder(t, rec)
	userID, venueID, _ := seedUserVenue(t, pool)
	repo := NewRepository(pool)

	run := uint64(time.Now().UnixNano())
	addrs := make([]string, 4)
	for i := range addrs {
		addrs[i] = fmt.Sprintf("0x%040x", run+uint64(100+i))
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_registry (venue_id, wallet_address, discovery_source)
			VALUES ($1, $2, 'manual')
			ON CONFLICT (venue_id, wallet_address) DO NOTHING`, venueID, addrs[i]); err != nil {
			t.Fatalf("insert registry %d: %v", i, err)
		}
		a := addrs[i]
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(),
				`DELETE FROM trader_registry WHERE venue_id=$1 AND wallet_address=$2`, venueID, a)
		})
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_follows (user_id, venue_id, wallet_address, notify_enabled)
			VALUES ($1, $2, $3, TRUE)
			ON CONFLICT (user_id, venue_id, wallet_address) DO NOTHING`, userID, venueID, addrs[i]); err != nil {
			t.Fatalf("insert follow %d: %v", i, err)
		}
	}

	groupIDs := map[string]uuid.UUID{}
	for _, name := range []string{"Main", "Alpha", "Beta"} {
		id := uuid.New()
		if _, err := pool.Exec(ctx,
			`INSERT INTO trader_groups (id, user_id, name) VALUES ($1, $2, $3)`,
			id, userID, name); err != nil {
			t.Fatalf("insert group %s: %v", name, err)
		}
		groupIDs[name] = id
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM trader_groups WHERE id=$1`, id)
		})
	}
	memberships := []struct {
		addr  string
		group string
	}{
		{addrs[0], "Main"}, {addrs[0], "Alpha"}, {addrs[0], "Beta"},
		{addrs[1], "Beta"},
		{addrs[3], "Alpha"},
	}
	for _, m := range memberships {
		if _, err := pool.Exec(ctx, `
			INSERT INTO trader_group_members (group_id, venue_id, wallet_address)
			VALUES ($1, $2, $3)
			ON CONFLICT (group_id, venue_id, wallet_address) DO NOTHING`,
			groupIDs[m.group], venueID, m.addr); err != nil {
			t.Fatalf("insert membership %s/%s: %v", m.addr, m.group, err)
		}
	}

	// Default list: all rows, sorted group names, non-nil empty for no groups.
	rec.reset()
	items, total, err := repo.List(ctx, userID, ListFollowsParams{
		Page: 1, PageSize: 20, Sort: "wallet_address", Dir: "asc", Period: "30D",
	})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	queries := rec.snapshot()
	batchGroupQueries := 0
	for _, q := range queries {
		if strings.Contains(q, "m.venue_id = $2 AND m.wallet_address = $3") {
			t.Fatalf("per-follow group-name query still present: %s", q)
		}
		if strings.Contains(q, "trader_group_members m") && strings.Contains(q, "g.name") {
			batchGroupQueries++
		}
	}
	if batchGroupQueries != 1 {
		t.Fatalf("batch group-name queries=%d want 1 (total queries=%d)", batchGroupQueries, len(queries))
	}
	if total != 4 || len(items) != 4 {
		t.Fatalf("total=%d len=%d want 4", total, len(items))
	}
	byAddr := map[string]*FollowListItem{}
	for _, it := range items {
		byAddr[it.WalletAddress] = it
	}
	wantGroups := map[string][]string{
		addrs[0]: {"Alpha", "Beta", "Main"},
		addrs[1]: {"Beta"},
		addrs[2]: {},
		addrs[3]: {"Alpha"},
	}
	for addr, want := range wantGroups {
		it := byAddr[addr]
		if it == nil {
			t.Fatalf("row missing for %s", addr)
		}
		if it.InGroups == nil {
			t.Fatalf("in_groups nil for %s", addr)
		}
		if !reflect.DeepEqual(it.InGroups, want) {
			t.Errorf("in_groups for %s = %v want %v", addr, it.InGroups, want)
		}
	}

	// filter=in_groups keeps all rows with any membership.
	inItems, inTotal, err := repo.List(ctx, userID, ListFollowsParams{
		Page: 1, PageSize: 20, Sort: "wallet_address", Dir: "asc", Period: "30D", Filter: "in_groups",
	})
	if err != nil {
		t.Fatalf("List in_groups: %v", err)
	}
	if inTotal != 3 || len(inItems) != 3 {
		t.Fatalf("in_groups total=%d len=%d want 3", inTotal, len(inItems))
	}
	for _, it := range inItems {
		if it.WalletAddress == addrs[2] || len(it.InGroups) == 0 {
			t.Errorf("unexpected in_groups row: %+v", *it)
		}
	}

	// filter=not_in_groups keeps only the membership-less row, [] not null.
	notItems, notTotal, err := repo.List(ctx, userID, ListFollowsParams{
		Page: 1, PageSize: 20, Sort: "wallet_address", Dir: "asc", Period: "30D", Filter: "not_in_groups",
	})
	if err != nil {
		t.Fatalf("List not_in_groups: %v", err)
	}
	if notTotal != 1 || len(notItems) != 1 || notItems[0].WalletAddress != addrs[2] {
		t.Fatalf("not_in_groups total=%d items=%+v", notTotal, notItems)
	}
	if notItems[0].InGroups == nil || len(notItems[0].InGroups) != 0 {
		t.Fatalf("not_in_groups InGroups=%v want non-nil empty", notItems[0].InGroups)
	}

	// search unchanged.
	needle := addrs[2][len(addrs[2])-8:]
	sItems, sTotal, err := repo.List(ctx, userID, ListFollowsParams{
		Page: 1, PageSize: 20, Sort: "wallet_address", Dir: "asc", Period: "30D", Search: needle,
	})
	if err != nil {
		t.Fatalf("List search: %v", err)
	}
	if sTotal != 1 || len(sItems) != 1 || sItems[0].WalletAddress != addrs[2] {
		t.Fatalf("search total=%d items=%+v", sTotal, sItems)
	}

	// sort/dir/page/total unchanged.
	sorted := append([]string(nil), addrs...)
	sort.Strings(sorted)
	pItems, pTotal, err := repo.List(ctx, userID, ListFollowsParams{
		Page: 2, PageSize: 2, Sort: "wallet_address", Dir: "desc", Period: "30D",
	})
	if err != nil {
		t.Fatalf("List page: %v", err)
	}
	if pTotal != 4 || len(pItems) != 2 {
		t.Fatalf("page total=%d len=%d want 4/2", pTotal, len(pItems))
	}
	if pItems[0].WalletAddress != sorted[1] || pItems[1].WalletAddress != sorted[0] {
		t.Fatalf("page rows=%s,%s want %s,%s", pItems[0].WalletAddress, pItems[1].WalletAddress, sorted[1], sorted[0])
	}
}
