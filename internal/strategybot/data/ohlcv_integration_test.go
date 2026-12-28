//go:build integration

package data

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func integrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	host := os.Getenv("ARBITRAGE_DB_HOST")
	if host == "" {
		host = "localhost"
	}
	port := os.Getenv("ARBITRAGE_DB_PORT")
	if port == "" {
		port = "5433"
	}
	dbName := os.Getenv("ARBITRAGE_DB_NAME")
	if dbName == "" {
		dbName = "arbitrage_test"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, dbName))
	if err != nil {
		t.Skipf("integration DB unavailable: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("integration DB unreachable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func seedVenue(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	code := fmt.Sprintf("sbot-data-it-%d", time.Now().UnixNano())
	var venueID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO venues (code, name, venue_type) VALUES ($1, 'Sbot Data IT', 'CEX') RETURNING id`, code).Scan(&venueID); err != nil {
		t.Fatalf("seed venue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ohlcv WHERE venue_id = $1`, venueID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM venues WHERE id = $1`, venueID)
	})
	return venueID
}

func TestRepo_OHLCV_UpsertQueryCoverage(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	pool := integrationPool(t)
	venueID := seedVenue(t, pool)
	repo := NewRepository(pool)
	ctx := context.Background()
	base := time.Date(2023, 11, 14, 0, 0, 0, 0, time.UTC)

	rows := []OHLCV{
		{VenueID: venueID, Symbol: "BTCUSDT", Timeframe: "1h", TS: base, O: 100, H: 101, L: 99, C: 100.5, V: 10},
		{VenueID: venueID, Symbol: "BTCUSDT", Timeframe: "1h", TS: base.Add(time.Hour), O: 100.5, H: 102, L: 100, C: 101.5, V: 11},
		{VenueID: venueID, Symbol: "ETHUSDT", Timeframe: "4h", TS: base, O: 10, H: 11, L: 9, C: 10.5, V: 5},
	}
	n, err := repo.Upsert(ctx, rows)
	if err != nil || n != 3 {
		t.Fatalf("Upsert: n=%d err=%v", n, err)
	}
	updated := []OHLCV{{VenueID: venueID, Symbol: "BTCUSDT", Timeframe: "1h", TS: base, O: 100, H: 101, L: 99, C: 100.75, V: 12}}
	n, err = repo.Upsert(ctx, updated)
	if err != nil || n != 1 {
		t.Fatalf("Upsert update: n=%d err=%v", n, err)
	}

	candles, err := repo.QueryRange(ctx, venueID, "BTCUSDT", "1h", base, base.Add(time.Hour), 0)
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if len(candles) != 2 {
		t.Fatalf("candles=%d want 2", len(candles))
	}
	if candles[0].TS != base.UnixMilli() || candles[0].Close != 100.75 || candles[1].TS != base.Add(time.Hour).UnixMilli() || candles[1].Close != 101.5 {
		t.Fatalf("candles mismatch: %+v", candles)
	}
	limited, err := repo.QueryRange(ctx, venueID, "BTCUSDT", "1h", base, base.Add(time.Hour), 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limited query: len=%d err=%v", len(limited), err)
	}
	none, err := repo.QueryRange(ctx, venueID, "BTCUSDT", "1h", base.Add(2*time.Hour), base.Add(3*time.Hour), 0)
	if err != nil || len(none) != 0 {
		t.Fatalf("out-of-range query: len=%d err=%v", len(none), err)
	}

	cov, err := repo.Coverage(ctx, &venueID)
	if err != nil {
		t.Fatalf("Coverage: %v", err)
	}
	if len(cov) != 2 {
		t.Fatalf("coverage rows=%d want 2: %+v", len(cov), cov)
	}
	byKey := map[string]*Coverage{}
	for _, c := range cov {
		byKey[c.Symbol+"/"+c.Timeframe] = c
	}
	btc := byKey["BTCUSDT/1h"]
	if btc == nil || btc.Bars != 2 || btc.From.UnixMilli() != base.UnixMilli() || btc.To.UnixMilli() != base.Add(time.Hour).UnixMilli() {
		t.Fatalf("BTC coverage mismatch: %+v", btc)
	}
	eth := byKey["ETHUSDT/4h"]
	if eth == nil || eth.Bars != 1 {
		t.Fatalf("ETH coverage mismatch: %+v", eth)
	}
	other := uuid.New()
	empty, err := repo.Coverage(ctx, &other)
	if err != nil || len(empty) != 0 {
		t.Fatalf("other venue coverage: len=%d err=%v", len(empty), err)
	}
	all, err := repo.Coverage(ctx, nil)
	if err != nil {
		t.Fatalf("all coverage: %v", err)
	}
	found := false
	for _, c := range all {
		if c.VenueID == venueID {
			found = true
		}
	}
	if !found {
		t.Fatalf("unfiltered coverage missing seeded venue")
	}
}

func TestCollector_HTTPKlinesStored(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}
	pool := integrationPool(t)
	venueID := seedVenue(t, pool)
	repo := NewRepository(pool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fapi/v1/klines" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[[1700000000000,"100","101","99","100.5","10"],[1700003600000,"100.5","102","100","101.5","11"]]`))
	}))
	defer srv.Close()

	col := &Collector{
		Client: &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client()},
		Store:  repo,
	}
	from := time.UnixMilli(1700000000000).UTC()
	to := time.UnixMilli(1700003600000).UTC()
	n, err := col.Collect(context.Background(), venueID, "BTCUSDT", "1h", from, to)
	if err != nil || n != 2 {
		t.Fatalf("Collect: n=%d err=%v", n, err)
	}
	cov, err := repo.Coverage(context.Background(), &venueID)
	if err != nil {
		t.Fatalf("Coverage: %v", err)
	}
	if len(cov) != 1 || cov[0].Symbol != "BTCUSDT" || cov[0].Timeframe != "1h" || cov[0].Bars != 2 {
		t.Fatalf("coverage=%+v", cov)
	}
}
