package hyperliquid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// DefaultBaseURL is the Hyperliquid mainnet public API.
	DefaultBaseURL = "https://api.hyperliquid.xyz"
	// TestnetBaseURL is the Hyperliquid testnet public API.
	TestnetBaseURL = "https://api.hyperliquid-testnet.xyz"

	// maxFillsPerResponse is the documented per-response cap for
	// userFillsByTime. A full page means the window must be subdivided.
	maxFillsPerResponse = 2000

	// minSliceMs is the subdivision floor: a full page at this slice means
	// the venue cannot serve the window granularity — the result is flagged
	// truncated (ING-I-03). 1h keeps backfill call counts sane.
	minSliceMs = int64(3_600_000)

	// maxFillsFetchCalls bounds FetchAll pagination to avoid explosion for
	// ultra-high-frequency wallets.
	maxFillsFetchCalls = 60
	// fillsFetchDeadline is the wall-clock budget for a single FetchAll.
	fillsFetchDeadline = 10 * time.Second
)

// VenueCode is the venues.code row seeded by migration 000015.
const VenueCode = "hyperliquid"

// Fill is one row of the public userFillsByTime response. Numeric fields
// arrive as decimal strings; unknown fields are ignored by encoding/json.
type Fill struct {
	Coin          string `json:"coin"`
	Px            string `json:"px"`
	Sz            string `json:"sz"`
	Side          string `json:"side"` // B (bid/buy) | A (ask/sell)
	Time          int64  `json:"time"` // ms since epoch
	StartPosition string `json:"startPosition"`
	Dir           string `json:"dir"` // e.g. "Open Long", "Close Short"
	ClosedPnl     string `json:"closedPnl"`
	Hash          string `json:"hash"`
	Oid           int64  `json:"oid"`
	Tid           int64  `json:"tid"`
	Crossed       bool   `json:"crossed"`
	Fee           string `json:"fee"`
	FeeToken      string `json:"feeToken"`
}

// Client queries the public Hyperliquid info API (no auth). Calls are paced
// by minInterval to respect the venue weight limits.
type Client struct {
	baseURL      string
	statsBaseURL string
	http         *http.Client
	minInterval  time.Duration
	pacer        *AdaptivePacer
	// Global weighted budget (contract hl-rate-budget v1.0 W4). Nil keeps the
	// legacy AdaptivePacer-only behavior (HL_BUDGET_ENFORCE=false).
	budget       *Budget
	priority     Priority
	retryAfterNs atomic.Int64
}

// WithBudget wires the shared weighted budget (nil = pacer-only behavior).
func (c *Client) WithBudget(b *Budget) *Client {
	c.budget = b
	return c
}

// WithPriority sets the budget class for this client's calls.
func (c *Client) WithPriority(p Priority) *Client {
	c.priority = p
	return c
}

// WithStatsBaseURL overrides the stats/leaderboard API base URL (used when the
// server runs with -hl-base-url against a local mock). Empty keeps the default.
func (c *Client) WithStatsBaseURL(baseURL string) *Client {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL != "" {
		c.statsBaseURL = baseURL
	}
	return c
}

// acquire waits for admission: budget when enforced, else the adaptive pacer
// (exact pre-budget behavior).
func (c *Client) acquire(ctx context.Context, weight int) error {
	if c.budget != nil {
		return c.budget.Acquire(ctx, weight, c.priority)
	}
	return c.pacer.Wait(ctx)
}

// acquireOptional counts toward the budget when enforced but preserves the
// legacy unpaced behavior when the budget is disabled (calls that never used
// the adaptive pacer before W4).
func (c *Client) acquireOptional(ctx context.Context, weight int) error {
	if c.budget == nil {
		return nil
	}
	return c.budget.Acquire(ctx, weight, c.priority)
}

// lastRetryAfter reports the most recent 429 Retry-After duration.
func (c *Client) lastRetryAfter() time.Duration {
	return time.Duration(c.retryAfterNs.Load())
}

// noteResp records status side effects including the 429 Retry-After header
// (global pause when a budget is wired).
func (c *Client) noteResp(resp *http.Response) {
	if resp == nil {
		return
	}
	c.noteStatus(resp.StatusCode)
	if resp.StatusCode == http.StatusTooManyRequests {
		d := ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		c.retryAfterNs.Store(int64(d))
		if c.budget != nil {
			c.budget.Report429(d)
		}
		path := ""
		if resp.Request != nil && resp.Request.URL != nil {
			path = resp.Request.URL.Path
		}
		slog.Warn("hyperliquid 429", "path", path, "priority", c.priority.String(), "retry_after_s", d.Seconds())
	}
}

func NewClient(baseURL string, timeout, minInterval time.Duration, maxBackoff ...time.Duration) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	mb := 30 * time.Second
	if len(maxBackoff) > 0 && maxBackoff[0] > 0 {
		mb = maxBackoff[0]
	}
	return &Client{
		baseURL:      baseURL,
		statsBaseURL: StatsBaseURL,
		http:         &http.Client{Timeout: timeout},
		minInterval:  minInterval,
		pacer:        NewAdaptivePacer(minInterval, mb),
	}
}

type fillsByTimeRequest struct {
	Type            string `json:"type"`
	User            string `json:"user"`
	StartTime       int64  `json:"startTime"`
	EndTime         int64  `json:"endTime"`
	AggregateByTime bool   `json:"aggregateByTime"`
}

// FetchWindow performs one userFillsByTime call for [startMs, endMs]
// (inclusive). Rows arrive newest-first.
func (c *Client) FetchWindow(ctx context.Context, address string, startMs, endMs int64) ([]Fill, error) {
	// Address-based /info call = weight 2 (contract §8 W4).
	if err := c.acquire(ctx, 2); err != nil {
		return nil, err
	}

	body, err := json.Marshal(fillsByTimeRequest{
		Type:            "userFillsByTime",
		User:            address,
		StartTime:       startMs,
		EndTime:         endMs,
		AggregateByTime: true, // combine partial fills of one crossing order
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/info", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("hyperliquid info: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("hyperliquid read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		c.noteResp(resp)
		return nil, fmt.Errorf("hyperliquid info: status %d: %s", resp.StatusCode, truncate(raw, 300))
	}
	c.noteResp(resp)

	var fills []Fill
	if err := json.Unmarshal(raw, &fills); err != nil {
		return nil, fmt.Errorf("hyperliquid decode: %w", err)
	}
	if fills == nil {
		fills = []Fill{}
	}
	return fills, nil
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}

// noteStatus feeds the adaptive pacer: 429 backs off, 200 counts a success.
func (c *Client) noteStatus(code int) {
	if code == http.StatusTooManyRequests {
		c.pacer.Backoff()
	} else if code == http.StatusOK {
		c.pacer.Success()
	}
}

// FetchAll returns every fill in [startMs, endMs] oldest-first, subdividing
// full pages recursively. truncated=true when a min-slice page is still full
// (the venue's 10k most-recent cap likely hides older fills — ING-I-03).
// Rows are deduplicated by (coin, tid) across overlapping slice boundaries.
func (c *Client) FetchAll(ctx context.Context, address string, startMs, endMs int64) ([]Fill, bool, error) {
	var out []Fill
	truncated := false
	calls := 0
	budgetExceeded := false
	deadline := time.Now().Add(fillsFetchDeadline)

	var walk func(s, e int64) error
	walk = func(s, e int64) error {
		if budgetExceeded {
			return nil
		}
		if err := ctx.Err(); err != nil {
			truncated = true
			return nil
		}
		if time.Now().After(deadline) {
			budgetExceeded = true
			truncated = true
			log.Printf("hyperliquid FetchAll: time budget exceeded for %s", address)
			return nil
		}
		if calls >= maxFillsFetchCalls {
			budgetExceeded = true
			truncated = true
			log.Printf("hyperliquid FetchAll: call budget exceeded (%d) for %s", calls, address)
			return nil
		}
		calls++
		fills, err := c.FetchWindow(ctx, address, s, e)
		if err != nil {
			if len(out) == 0 {
				return err
			}
			log.Printf("hyperliquid FetchAll: FetchWindow error for %s [%d,%d]: %v", address, s, e, err)
			truncated = true
			return nil
		}
		if len(fills) < maxFillsPerResponse {
			out = append(out, fills...)
			return nil
		}
		if e-s <= minSliceMs {
			out = append(out, fills...)
			truncated = true
			return nil
		}
		mid := s + (e-s)/2
		if err := walk(mid, e); err != nil {
			return err
		}
		return walk(s, mid)
	}

	if err := walk(startMs, endMs); err != nil {
		// Deduplicate whatever was collected before the error.
		seen := make(map[string]bool, len(out))
		deduped := make([]Fill, 0, len(out))
		for _, f := range out {
			key := f.Coin + ":" + itoa(f.Tid)
			if seen[key] {
				continue
			}
			seen[key] = true
			deduped = append(deduped, f)
		}
		sortFillsAsc(deduped)
		return deduped, truncated, err
	}

	// Deduplicate (inclusive slice boundaries can overlap on one ms) and
	// order oldest-first for the engine.
	seen := make(map[string]bool, len(out))
	deduped := make([]Fill, 0, len(out))
	for _, f := range out {
		key := f.Coin + ":" + itoa(f.Tid)
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, f)
	}
	sortFillsAsc(deduped)
	return deduped, truncated, nil
}

func itoa(v int64) string {
	return fmt.Sprintf("%d", v)
}

func sortFillsAsc(fills []Fill) {
	for i := 1; i < len(fills); i++ {
		for j := i; j > 0 && lessFill(fills[j], fills[j-1]); j-- {
			fills[j], fills[j-1] = fills[j-1], fills[j]
		}
	}
}

func lessFill(a, b Fill) bool {
	if a.Time != b.Time {
		return a.Time < b.Time
	}
	return a.Tid < b.Tid
}
