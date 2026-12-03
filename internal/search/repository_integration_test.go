//go:build integration

package search

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var integrationSeq atomic.Uint64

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
		t.Fatalf("ping (is docker running?): %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm`); err != nil {
		pool.Close()
		t.Fatalf("pg_trgm extension: %v", err)
	}
	return pool
}

func integrationToken() string {
	return fmt.Sprintf("%d_%d", time.Now().UnixNano(), integrationSeq.Add(1))
}

func newTestVenue(t *testing.T, pool *pgxpool.Pool, status string) (uuid.UUID, string, string) {
	t.Helper()
	token := integrationToken()
	code := "search-test-" + token
	name := "Search Test Venue " + token
	instrumentPrefix := "SEARCHTEST_" + token + "_"
	ctx := context.Background()

	if _, err := pool.Exec(ctx, `
		INSERT INTO venues (code, name, venue_type, status)
		VALUES ($1, $2, 'PERP_DEX', $3)
		ON CONFLICT (code) DO UPDATE SET status = EXCLUDED.status`,
		code, name, status); err != nil {
		t.Fatalf("insert venue: %v", err)
	}
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM venues WHERE code = $1`, code).Scan(&id); err != nil {
		t.Fatalf("venue id: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = pool.Exec(ctx, `DELETE FROM watched_markets WHERE venue_id = $1`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM venue_instruments WHERE venue_id = $1`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM trader_registry WHERE venue_id = $1`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM instruments WHERE canonical_symbol LIKE $1`, instrumentPrefix+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM venues WHERE id = $1`, id)
	})
	return id, code, instrumentPrefix
}

func newTestAddress() string {
	n := uint64(time.Now().UnixNano()) ^ integrationSeq.Add(1)
	return fmt.Sprintf("0x%040x", n)
}

func insertWallet(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, address string, displayName *string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO trader_registry (venue_id, wallet_address, display_name)
		VALUES ($1, $2, $3)
		ON CONFLICT (venue_id, wallet_address) DO UPDATE SET display_name = EXCLUDED.display_name`,
		venueID, address, displayName); err != nil {
		t.Fatalf("insert wallet: %v", err)
	}
}

func insertInstrument(t *testing.T, pool *pgxpool.Pool, prefix, suffix, baseAsset, canonical, instrumentType string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(), `
		INSERT INTO instruments (canonical_symbol, base_asset, quote_asset, instrument_type, price_tick, quantity_step)
		VALUES ($1, $2, 'USD', $3, 0.01, 0.001)
		RETURNING id`,
		prefix+canonical, baseAsset, instrumentType).Scan(&id); err != nil {
		t.Fatalf("insert instrument: %v", err)
	}
	return id
}

func insertVenueInstrument(t *testing.T, pool *pgxpool.Pool, venueID, instrumentID uuid.UUID, symbol string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO venue_instruments (venue_id, instrument_id, venue_symbol, status)
		VALUES ($1, $2, $3, 'ACTIVE')`,
		venueID, instrumentID, symbol); err != nil {
		t.Fatalf("insert venue instrument: %v", err)
	}
}

func insertWatchedMarket(t *testing.T, pool *pgxpool.Pool, venueID uuid.UUID, market string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO watched_markets (venue_id, market, enabled)
		VALUES ($1, $2, TRUE)`,
		venueID, market); err != nil {
		t.Fatalf("insert watched market: %v", err)
	}
}

func findWallet(wallets []WalletResult, address string) *WalletResult {
	for i := range wallets {
		if wallets[i].Address == address {
			return &wallets[i]
		}
	}
	return nil
}

func findMarket(markets []MarketResult, venueID uuid.UUID, market string) *MarketResult {
	for i := range markets {
		if markets[i].VenueID == venueID && markets[i].Market == market {
			return &markets[i]
		}
	}
	return nil
}

func TestRepo_WalletSearch_ExactPrefixDisplayFuzzy(t *testing.T) {
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	ctx := context.Background()

	venueID, _, _ := newTestVenue(t, pool, "ACTIVE")
	addr := newTestAddress()
	display := "Alpha Whale"
	insertWallet(t, pool, venueID, addr, &display)

	exact, err := repo.WalletCandidatesTier1(ctx, Normalize(addr), 10)
	if err != nil {
		t.Fatalf("exact: %v", err)
	}
	if w := findWallet(exact, addr); w == nil || w.Score != 1000 {
		t.Fatalf("exact wallet = %+v", w)
	}

	prefix, err := repo.WalletCandidatesTier1(ctx, Normalize(addr[:10]), 10)
	if err != nil {
		t.Fatalf("prefix: %v", err)
	}
	if w := findWallet(prefix, addr); w == nil || w.Score != 900 {
		t.Fatalf("prefix wallet = %+v", w)
	}

	name, err := repo.WalletCandidatesTier1(ctx, Normalize("Alpha Whale"), 10)
	if err != nil {
		t.Fatalf("display exact: %v", err)
	}
	if w := findWallet(name, addr); w == nil || w.Score != 800 {
		t.Fatalf("display wallet = %+v", w)
	}

	namePrefix, err := repo.WalletCandidatesTier1(ctx, Normalize("Alpha"), 10)
	if err != nil {
		t.Fatalf("display prefix: %v", err)
	}
	if w := findWallet(namePrefix, addr); w == nil || w.Score != 700 {
		t.Fatalf("display prefix wallet = %+v", w)
	}

	fuzzy, err := repo.WalletCandidatesFuzzy(ctx, Normalize("alpha wale"), 10, nil)
	if err != nil {
		t.Fatalf("fuzzy: %v", err)
	}
	if w := findWallet(fuzzy, addr); w == nil || w.Score <= 0 {
		t.Fatalf("fuzzy wallet = %+v", w)
	}

	excluded, err := repo.WalletCandidatesFuzzy(ctx, Normalize("alpha wale"), 10, []string{addr})
	if err != nil {
		t.Fatalf("fuzzy exclude: %v", err)
	}
	if w := findWallet(excluded, addr); w != nil {
		t.Fatalf("excluded wallet returned: %+v", w)
	}
}

func TestRepo_WalletSearch_ExcludesDisabledVenue(t *testing.T) {
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	ctx := context.Background()

	venueID, _, _ := newTestVenue(t, pool, "DISABLED")
	addr := newTestAddress()
	insertWallet(t, pool, venueID, addr, nil)

	rows, err := repo.WalletCandidatesTier1(ctx, Normalize(addr), 10)
	if err != nil {
		t.Fatalf("wallet search: %v", err)
	}
	if w := findWallet(rows, addr); w != nil {
		t.Fatalf("disabled venue wallet returned: %+v", w)
	}
}

func TestRepo_MarketSearch_ExactPrefixBaseFuzzy(t *testing.T) {
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	ctx := context.Background()

	venueID, _, prefix := newTestVenue(t, pool, "ACTIVE")
	btcID := insertInstrument(t, pool, prefix, "BTC", "BTCX", "BTCUSD", "PERP")
	insertVenueInstrument(t, pool, venueID, btcID, "BTCUSDT")
	ethID := insertInstrument(t, pool, prefix, "ETH", "ETHX", "ETHUSD", "PERP")
	insertVenueInstrument(t, pool, venueID, ethID, "ETHEREUM")

	exact, err := repo.MarketCandidatesTier1(ctx, Normalize("BTCUSDT"), 10)
	if err != nil {
		t.Fatalf("exact: %v", err)
	}
	if m := findMarket(exact, venueID, "BTCUSDT"); m == nil || m.Score != 1000 || m.Watched {
		t.Fatalf("exact market = %+v", m)
	}

	prefixRows, err := repo.MarketCandidatesTier1(ctx, Normalize("BTC"), 10)
	if err != nil {
		t.Fatalf("prefix: %v", err)
	}
	if m := findMarket(prefixRows, venueID, "BTCUSDT"); m == nil || m.Score != 850 {
		t.Fatalf("prefix market = %+v", m)
	}

	base, err := repo.MarketCandidatesTier1(ctx, Normalize("BTCX"), 10)
	if err != nil {
		t.Fatalf("base exact: %v", err)
	}
	if m := findMarket(base, venueID, "BTCUSDT"); m == nil || m.Score != 950 {
		t.Fatalf("base market = %+v", m)
	}

	fuzzy, err := repo.MarketCandidatesFuzzy(ctx, Normalize("etherem"), 10, nil)
	if err != nil {
		t.Fatalf("fuzzy: %v", err)
	}
	if m := findMarket(fuzzy, venueID, "ETHEREUM"); m == nil || m.Score <= 0 {
		t.Fatalf("fuzzy market = %+v", m)
	}

	excluded, err := repo.MarketCandidatesFuzzy(ctx, Normalize("etherem"), 10,
		[]MarketKey{{VenueID: venueID, Market: "ETHEREUM"}})
	if err != nil {
		t.Fatalf("fuzzy exclude: %v", err)
	}
	if m := findMarket(excluded, venueID, "ETHEREUM"); m != nil {
		t.Fatalf("excluded market returned: %+v", m)
	}
}

func TestRepo_MarketSearch_WatchedUnionAndDedupe(t *testing.T) {
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	ctx := context.Background()

	venueID, _, prefix := newTestVenue(t, pool, "ACTIVE")
	dualID := insertInstrument(t, pool, prefix, "DUAL", "DUALX", "DUALUSD", "PERP")
	insertVenueInstrument(t, pool, venueID, dualID, "DUALUSDT")
	insertWatchedMarket(t, pool, venueID, "DUALUSDT")
	insertWatchedMarket(t, pool, venueID, "WATCHONLY")

	rows, err := repo.MarketCandidatesTier1(ctx, Normalize("DUALUSDT"), 10)
	if err != nil {
		t.Fatalf("dual search: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("expected union candidate rows, got %d", len(rows))
	}

	markets := dedupeMarkets(rows)
	var dual *MarketResult
	for i := range markets {
		if markets[i].Market == "DUALUSDT" {
			dual = &markets[i]
		}
	}
	if dual == nil {
		t.Fatal("DUALUSDT missing after dedupe")
	}
	if !dual.Watched {
		t.Fatalf("DUALUSDT watched = false, want true")
	}
	if dual.BaseAsset == nil || *dual.BaseAsset != "DUALX" {
		t.Fatalf("DUALUSDT base asset = %v", dual.BaseAsset)
	}

	watched, err := repo.MarketCandidatesTier1(ctx, Normalize("WATCHONLY"), 10)
	if err != nil {
		t.Fatalf("watched search: %v", err)
	}
	if m := findMarket(watched, venueID, "WATCHONLY"); m == nil || !m.Watched {
		t.Fatalf("watched-only market = %+v", m)
	}
}

func TestRepo_MarketSearch_ExcludesDisabledVenue(t *testing.T) {
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	ctx := context.Background()

	venueID, _, prefix := newTestVenue(t, pool, "DISABLED")
	instrumentID := insertInstrument(t, pool, prefix, "OFF", "OFFX", "OFFUSD", "PERP")
	insertVenueInstrument(t, pool, venueID, instrumentID, "DISABLEDMC")
	insertWatchedMarket(t, pool, venueID, "DISABLEDWATCH")

	rows, err := repo.MarketCandidatesTier1(ctx, Normalize("DISABLED"), 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("disabled venue rows = %+v, want none", rows)
	}
}

func TestService_WalletVenueDedupe(t *testing.T) {
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	service := NewService(repo)
	ctx := context.Background()

	venueA, _, _ := newTestVenue(t, pool, "ACTIVE")
	venueB, _, _ := newTestVenue(t, pool, "ACTIVE")
	addr := newTestAddress()
	display := "Shared Wallet"
	insertWallet(t, pool, venueA, addr, &display)
	insertWallet(t, pool, venueB, addr, &display)

	resp, err := service.Suggest(ctx, addr, 5)
	if err != nil {
		t.Fatalf("suggest: %v", err)
	}
	if len(resp.Wallets) != 1 {
		t.Fatalf("wallets = %d, want 1 (%+v)", len(resp.Wallets), resp.Wallets)
	}
	w := resp.Wallets[0]
	if len(w.Venues) != 2 {
		t.Fatalf("venues = %+v, want 2", w.Venues)
	}
	if w.Match != WalletMatchExactAddress {
		t.Fatalf("match = %q", w.Match)
	}
	if strings.TrimSpace(w.Address) != addr {
		t.Fatalf("address = %q, want %q", w.Address, addr)
	}
}
