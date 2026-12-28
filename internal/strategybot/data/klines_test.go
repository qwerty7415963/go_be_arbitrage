package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParseTimeframe(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"1m", time.Minute},
		{"15m", 15 * time.Minute},
		{"1h", time.Hour},
		{"4h", 4 * time.Hour},
		{"1d", 24 * time.Hour},
		{"1w", 7 * 24 * time.Hour},
	}
	for _, tc := range cases {
		got, err := ParseTimeframe(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseTimeframe(%q)=%v err=%v want %v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "0m", "h", "1x", "-1h", "1H"} {
		if _, err := ParseTimeframe(bad); err == nil {
			t.Fatalf("ParseTimeframe(%q) should fail", bad)
		}
	}
}

func TestBinanceInterval(t *testing.T) {
	if got, err := BinanceInterval("1h"); err != nil || got != "1h" {
		t.Fatalf("BinanceInterval(1h)=%q err=%v", got, err)
	}
	for _, bad := range []string{"", "2m", "1M", "1s", "1w2"} {
		if _, err := BinanceInterval(bad); err == nil {
			t.Fatalf("BinanceInterval(%q) should fail", bad)
		}
	}
}

func TestKlinesClient_FetchKlines_PaginationAndParse(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fapi/v1/klines" {
			t.Errorf("path=%s", r.URL.Path)
		}
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		n := len(queries)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_ = json.NewEncoder(w).Encode([][]any{
				{int64(1000), "100.5", "101.5", "99.5", "101.0", "12.5", int64(1999), "0", 5, "0", "0", "0"},
				{int64(2000), "101.0", "102.0", "100.0", "101.5", "10.0", int64(2999), "0", 5, "0", "0", "0"},
			})
			return
		}
		_ = json.NewEncoder(w).Encode([][]any{
			{int64(3000), "101.5", "103.0", "101.0", "102.5", "11.0", int64(3999), "0", 5, "0", "0", "0"},
		})
	}))
	defer srv.Close()

	client := &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client(), PageLimit: 2}
	venueID := uuid.New()
	from := time.UnixMilli(1000).UTC()
	to := time.UnixMilli(4000).UTC()
	rows, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "1h", from, to)
	if err != nil {
		t.Fatalf("FetchKlines: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows=%d want 3", len(rows))
	}
	first := rows[0]
	if first.VenueID != venueID || first.Symbol != "BTCUSDT" || first.Timeframe != "1h" {
		t.Fatalf("row identity mismatch: %+v", first)
	}
	if first.TS.UnixMilli() != 1000 || first.O != 100.5 || first.H != 101.5 || first.L != 99.5 || first.C != 101.0 || first.V != 12.5 {
		t.Fatalf("row values mismatch: %+v", first)
	}
	if rows[2].TS.UnixMilli() != 3000 || rows[2].C != 102.5 {
		t.Fatalf("third row mismatch: %+v", rows[2])
	}
	if len(queries) != 2 {
		t.Fatalf("requests=%d want 2", len(queries))
	}
	if !strings.Contains(queries[0], "symbol=BTCUSDT") || !strings.Contains(queries[0], "interval=1h") ||
		!strings.Contains(queries[0], "limit=2") || !strings.Contains(queries[0], "startTime=1000") {
		t.Fatalf("first query unexpected: %s", queries[0])
	}
	if !strings.Contains(queries[1], "startTime=2001") {
		t.Fatalf("second query should resume at last ts+1: %s", queries[1])
	}
}

func TestKlinesClient_Errors(t *testing.T) {
	venueID := uuid.New()
	from := time.UnixMilli(1000).UTC()
	to := time.UnixMilli(2000).UTC()

	t.Run("http error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()
		client := &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		if _, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "1h", from, to); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("expected HTTP 500 error, got %v", err)
		}
	})

	t.Run("rate limited", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "too many", http.StatusTooManyRequests)
		}))
		defer srv.Close()
		client := &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		if _, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "1h", from, to); err == nil || !strings.Contains(err.Error(), "rate limited") {
			t.Fatalf("expected rate limit error, got %v", err)
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("{not json"))
		}))
		defer srv.Close()
		client := &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		if _, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "1h", from, to); err == nil {
			t.Fatalf("expected decode error")
		}
	})

	t.Run("short row", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[[1000,"1","2"]]`))
		}))
		defer srv.Close()
		client := &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		if _, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "1h", from, to); err == nil || !strings.Contains(err.Error(), "row 0") {
			t.Fatalf("expected short row error, got %v", err)
		}
	})

	t.Run("out of order rows", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[[2000,"1","2","0.5","1.5","10"],[1000,"1","2","0.5","1.5","10"]]`))
		}))
		defer srv.Close()
		client := &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		if _, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "1h", from, to); err == nil || !strings.Contains(err.Error(), "out of order") {
			t.Fatalf("expected out of order error, got %v", err)
		}
	})

	client := &KlinesClient{BaseURL: "http://127.0.0.1:1"}
	if _, err := client.FetchKlines(context.Background(), venueID, "", "1h", from, to); err == nil {
		t.Fatalf("missing symbol should fail")
	}
	if _, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "2m", from, to); err == nil {
		t.Fatalf("unsupported interval should fail")
	}
	if _, err := client.FetchKlines(context.Background(), venueID, "BTCUSDT", "1h", to, from); err == nil {
		t.Fatalf("invalid range should fail")
	}
}

type fakeStore struct {
	rows []OHLCV
}

func (f *fakeStore) Upsert(_ context.Context, rows []OHLCV) (int, error) {
	f.rows = append(f.rows, rows...)
	return len(rows), nil
}

func TestCollector_Collect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[[1000,"1","2","0.5","1.5","10"],[2000,"1.5","2.5","1","2","11"]]`))
	}))
	defer srv.Close()
	store := &fakeStore{}
	collector := &Collector{
		Client: &KlinesClient{BaseURL: srv.URL, HTTPClient: srv.Client()},
		Store:  store,
	}
	venueID := uuid.New()
	n, err := collector.Collect(context.Background(), venueID, "BTCUSDT", "1h", time.UnixMilli(1000).UTC(), time.UnixMilli(3000).UTC())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if n != 2 || len(store.rows) != 2 {
		t.Fatalf("stored=%d rows=%d want 2", n, len(store.rows))
	}
	if store.rows[1].C != 2 || store.rows[1].VenueID != venueID {
		t.Fatalf("stored row mismatch: %+v", store.rows[1])
	}
	if _, err := (&Collector{}).Collect(context.Background(), venueID, "BTCUSDT", "1h", time.Now(), time.Now().Add(time.Hour)); err == nil {
		t.Fatalf("misconfigured collector should fail")
	}
}
