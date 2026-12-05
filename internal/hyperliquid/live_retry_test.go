package hyperliquid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestLiveClient_429RetryOnce (M5): every interactive read method retries a
// single 429 once (bounded one retry) and succeeds.
func TestLiveClient_429RetryOnce(t *testing.T) {
	address := "0xabc"
	cases := []struct {
		name string
		call func(*LiveClient) error
	}{
		{"userFills", func(l *LiveClient) error {
			_, err := l.FetchUserFills(context.Background(), address)
			return err
		}},
		{"historicalOrders", func(l *LiveClient) error {
			_, err := l.FetchHistoricalOrders(context.Background(), address)
			return err
		}},
		{"ledgerUpdates", func(l *LiveClient) error {
			_, err := l.FetchLedgerUpdates(context.Background(), address, time.Now().Add(-time.Hour).UnixMilli())
			return err
		}},
		{"userFunding", func(l *LiveClient) error {
			now := time.Now()
			_, err := l.FetchUserFunding(context.Background(), address,
				now.Add(-time.Hour).UnixMilli(), now.UnixMilli())
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) == 1 {
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"error":"rate limited"}`))
					return
				}
				_, _ = w.Write([]byte(`[]`))
			}))
			defer srv.Close()

			l := NewLiveClient(srv.URL, 2*time.Second, 0, 1)
			l.retryBackoff = time.Millisecond
			if err := tc.call(l); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("attempts = %d, want 2 (one retry)", got)
			}
		})
	}
}

// TestLiveClient_429RetryWaitBoundedByTimeout (R5): a long Retry-After cannot
// make the retry pause exceed the per-request timeout.
func TestLiveClient_429RetryWaitBoundedByTimeout(t *testing.T) {
	var attempts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limited"}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	l := NewLiveClient(srv.URL, 500*time.Millisecond, 0, 1)
	start := time.Now()
	if _, err := l.FetchUserFills(context.Background(), "0xabc"); err != nil {
		t.Fatalf("call: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("retry wait exceeded request timeout bound: %v", elapsed)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
}
