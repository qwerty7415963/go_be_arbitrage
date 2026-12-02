//go:build integration

package realtime

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/qwerty7415963/go_be_arbitrage/internal/config"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/notify"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func realtimeTestPool(t *testing.T) *pgxpool.Pool {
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
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/arbitrage_test?sslmode=disable", host, port))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping: %v", err)
	}
	return pool
}

type integrationEnv struct {
	venueID uuid.UUID
	userID  uuid.UUID
	wallet  string
}

func seedNotifyFollow(t *testing.T, pool *pgxpool.Pool) integrationEnv {
	t.Helper()
	ctx := context.Background()
	run := time.Now().UnixNano()
	venueID := uuid.New()
	userID := uuid.New()
	wallet := "0xfeedfacefeedfacefeedfacefeedfacefeedface"

	if _, err := pool.Exec(ctx,
		`INSERT INTO venues (id, code, name, venue_type) VALUES ($1, $2, $3, 'PERP_DEX')`,
		venueID, fmt.Sprintf("rt-it-%d", run), "Realtime IT"); err != nil {
		t.Fatalf("venue: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'x')`,
		userID, fmt.Sprintf("rt-it-%d@test.com", run)); err != nil {
		t.Fatalf("user: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO telegram_bindings (user_id, chat_id, locale, status) VALUES ($1, $2, 'vi', 'active')`,
		userID, run); err != nil {
		t.Fatalf("binding: %v", err)
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pool.Exec(cctx, `DELETE FROM trader_follows WHERE user_id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM telegram_bindings WHERE user_id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM users WHERE id=$1`, userID)
		pool.Exec(cctx, `DELETE FROM venues WHERE id=$1`, venueID)
	})
	return integrationEnv{venueID: venueID, userID: userID, wallet: wallet}
}

func insertFollow(t *testing.T, pool *pgxpool.Pool, env integrationEnv, createdAt time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO trader_follows (user_id, venue_id, wallet_address, notify_enabled, created_at)
		 VALUES ($1, $2, $3, TRUE, $4)
		 ON CONFLICT (user_id, venue_id, wallet_address) DO UPDATE SET notify_enabled=TRUE`,
		env.userID, env.venueID, env.wallet, createdAt); err != nil {
		t.Fatalf("follow: %v", err)
	}
}

type integrationFetcher struct {
	calls atomic.Int64
	fills []hyperliquid.Fill
}

func (f *integrationFetcher) FetchUserFillsDetailed(ctx context.Context, address string, startMs, endMs int64) ([]hyperliquid.Fill, bool, error) {
	f.calls.Add(1)
	return f.fills, false, nil
}

type integrationDispatcher struct {
	mu     sync.Mutex
	events []trader.WalletEvent
}

func (d *integrationDispatcher) Enqueue(ev trader.WalletEvent) bool {
	d.mu.Lock()
	d.events = append(d.events, ev)
	d.mu.Unlock()
	return true
}

func (d *integrationDispatcher) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.events)
}

func integrationRealtimeConfig() config.RealtimeConfig {
	cfg := testRealtimeConfig()
	cfg.CoalesceWindow = 10 * time.Millisecond
	return cfg
}

// RT-I2: following after the matcher started delivers only fills observed
// after the follow. Hints are not fetched or dispatched before the follow.
func TestMatcher_FollowAfterStart_OnlyFutureFills(t *testing.T) {
	pool := realtimeTestPool(t)
	t.Cleanup(pool.Close)
	env := seedNotifyFollow(t, pool)
	repo := notify.NewRepository(pool)

	at := time.Now()
	fetcher := &integrationFetcher{fills: []hyperliquid.Fill{{
		Coin: "BTC", Px: "100", Sz: "1", Side: "B", Time: at.UnixMilli(),
		Dir: "Open Long", ClosedPnl: "0", Fee: "0.1", Tid: 501, Oid: 9,
	}}}
	disp := &integrationDispatcher{}
	m := NewMatcher(integrationRealtimeConfig(), fetcher, repo, disp, nil, nil, nil)
	ctx := context.Background()

	m.refreshWatched(ctx)
	before := hyperliquid.WSTradeFill{Coin: "BTC", Tid: 501, Time: at, Buyer: env.wallet}
	m.Submit([]hyperliquid.WSTradeFill{before})
	time.Sleep(50 * time.Millisecond)
	if got := fetcher.calls.Load(); got != 0 {
		t.Fatalf("pre-follow hint queried REST: calls=%d", got)
	}
	if got := disp.count(); got != 0 {
		t.Fatalf("pre-follow hint dispatched: %d", got)
	}

	insertFollow(t, pool, env, time.Now())
	m.refreshWatched(ctx)

	m.Submit([]hyperliquid.WSTradeFill{{Coin: "BTC", Tid: 501, Time: at, Buyer: env.wallet}})
	select {
	case b := <-m.jobs:
		m.processBatch(ctx, b)
	case <-time.After(2 * time.Second):
		t.Fatal("post-follow hint was not queued")
	}
	if got := fetcher.calls.Load(); got != 1 {
		t.Fatalf("post-follow REST calls=%d, want 1", got)
	}
	if got := disp.count(); got != 1 {
		t.Fatalf("post-follow dispatched=%d, want 1", got)
	}
}

// RT-I3: restart with an existing follow must not query or replay fills that
// happened while the process was down.
func TestMatcher_RestartWithExistingFollow_NoHistory(t *testing.T) {
	pool := realtimeTestPool(t)
	t.Cleanup(pool.Close)
	env := seedNotifyFollow(t, pool)
	insertFollow(t, pool, env, time.Now().Add(-time.Hour))
	repo := notify.NewRepository(pool)

	fetcher := &integrationFetcher{}
	disp := &integrationDispatcher{}
	m := NewMatcher(integrationRealtimeConfig(), fetcher, repo, disp, NewTracker(), nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	m.Start(ctx)
	time.Sleep(100 * time.Millisecond)
	cancel()
	m.Stop()

	if got := fetcher.calls.Load(); got != 0 {
		t.Fatalf("restart queried historical fills: calls=%d", got)
	}
	if got := disp.count(); got != 0 {
		t.Fatalf("restart replayed fills: dispatched=%d", got)
	}
}
