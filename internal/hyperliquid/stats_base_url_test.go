package hyperliquid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWithStatsBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Mainnet/leaderboard" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"leaderboardRows":[]}`))
	}))
	defer srv.Close()

	c := NewClient("http://unused", 0, 0).WithStatsBaseURL(srv.URL + "/")
	if c.statsBaseURL != srv.URL {
		t.Fatalf("statsBaseURL = %q, want %q", c.statsBaseURL, srv.URL)
	}
	rows, err := c.FetchLeaderboard(context.Background())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0", len(rows))
	}

	live := NewLiveClient(srv.URL, 0, 0, 1).WithStatsBaseURL(srv.URL)
	if live.inner.statsBaseURL != srv.URL {
		t.Fatalf("live statsBaseURL = %q", live.inner.statsBaseURL)
	}
	// Empty override keeps whatever was already configured.
	c.WithStatsBaseURL("")
	if c.statsBaseURL != srv.URL {
		t.Fatalf("empty override changed statsBaseURL to %q", c.statsBaseURL)
	}
}
