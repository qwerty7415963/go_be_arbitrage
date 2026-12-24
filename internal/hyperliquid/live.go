package hyperliquid

import (
	"context"
	"log"
	"strings"
	"time"
)

// LiveClient is the interactive read-path HL client (LIVE-CONTRACT v1.2 §3).
//
// Separate from the sync client: OWN pacer with a small floor (~200ms),
// own 429 backoff (via the inner AdaptivePacer), bounded concurrency (~4)
// and per-request ctx timeouts. The sync client's 2s-floor pacer is untouched.
//
// All methods acquire the concurrency gate, then run with a per-request
// timeout. Callers treat ctx timeouts as truncated/partial (never hang).
type LiveClient struct {
	inner   *Client
	sem     chan struct{}
	timeout time.Duration
	// windowTimeout bounds multi-call window fetches (30d fills, funding).
	windowTimeout time.Duration
	// retryBackoff is used when a 429 has no Retry-After hint.
	retryBackoff time.Duration
}

// Live defaults per contract §3: floor ~150-250ms (200ms), concurrency ~4,
// single-call timeout 12s, window timeout 25s.
const (
	LivePacerFloor      = 200 * time.Millisecond
	LiveConcurrency     = 4
	LiveSingleTimeout   = 12 * time.Second
	LiveWindowTimeout   = 10 * time.Second
	LiveCacheTTL        = 60 * time.Second
	LiveCacheTTLSeconds = 60
	LiveRetryBackoff    = 1 * time.Second
)

// NewLiveClient builds the interactive client. Zero values select the
// contract defaults (floor 200ms, concurrency 4, timeouts 12s/25s).
func NewLiveClient(baseURL string, httpTimeout, floor time.Duration, concurrency int) *LiveClient {
	if floor <= 0 {
		floor = LivePacerFloor
	}
	if concurrency <= 0 {
		concurrency = LiveConcurrency
	}
	if httpTimeout <= 0 {
		httpTimeout = LiveSingleTimeout
	}
	inner := NewClient(baseURL, httpTimeout, floor, 2*time.Second)
	inner.WithPriority(PriorityInteractive)
	return &LiveClient{
		inner:         inner,
		sem:           make(chan struct{}, concurrency),
		timeout:       httpTimeout,
		windowTimeout: LiveWindowTimeout,
		retryBackoff:  LiveRetryBackoff,
	}
}

// WithBudget wires the shared weighted budget into the interactive client.
func (l *LiveClient) WithBudget(b *Budget) *LiveClient {
	if l != nil && l.inner != nil {
		l.inner.WithBudget(b)
	}
	return l
}

// WithStatsBaseURL overrides the stats/leaderboard API base URL on the inner
// client. Empty keeps the default.
func (l *LiveClient) WithStatsBaseURL(baseURL string) *LiveClient {
	if l != nil && l.inner != nil {
		l.inner.WithStatsBaseURL(baseURL)
	}
	return l
}

// WithWindowTimeout overrides the window-fetch bound (tests).
func (l *LiveClient) WithWindowTimeout(d time.Duration) *LiveClient {
	if d > 0 {
		l.windowTimeout = d
	}
	return l
}

// Interval reports the current pacer spacing (observability/tests).
func (l *LiveClient) Interval() time.Duration {
	if l == nil || l.inner == nil || l.inner.pacer == nil {
		return 0
	}
	return l.inner.pacer.Interval()
}

// Concurrency reports the gate size (tests/conformance).
func (l *LiveClient) Concurrency() int {
	if l == nil {
		return 0
	}
	return cap(l.sem)
}

func (l *LiveClient) acquire(ctx context.Context) (release func(), err error) {
	select {
	case l.sem <- struct{}{}:
		return func() { <-l.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *LiveClient) singleCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, l.timeout)
}

// doWithRetry runs fn once; on an error containing "status 429" it waits for
// the Retry-After hint (fallback LiveRetryBackoff) and retries once
// (contract §8 W4: interactive max 1 retry respecting Retry-After).
func (l *LiveClient) doWithRetry(ctx context.Context, fn func() error) error {
	return l.doWithRetryWithin(ctx, l.timeout, fn)
}

// doWithRetryWithin retries a single 429, bounding the pause by the
// per-request timeout and the caller ctx (R5) so a long Retry-After cannot
// outlive the request budget.
func (l *LiveClient) doWithRetryWithin(ctx context.Context, requestTimeout time.Duration, fn func() error) error {
	err := fn()
	if err == nil {
		return nil
	}
	if !strings.Contains(err.Error(), "status 429") {
		return err
	}
	wait := l.inner.lastRetryAfter()
	if wait <= 0 {
		wait = l.retryBackoff
		if wait <= 0 {
			wait = LiveRetryBackoff
		}
	}
	if requestTimeout > 0 && wait > requestTimeout {
		wait = requestTimeout
	}
	log.Printf("hyperliquid live: 429 received, retrying after %v", wait)
	select {
	case <-time.After(wait):
	case <-ctx.Done():
		return ctx.Err()
	}
	return fn()
}

func (l *LiveClient) windowCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, l.windowTimeout)
}

// FetchClearinghouseState implements the perp account summary (positions §1.1,
// balances §1.3) behind the concurrency gate + ctx timeout. Optional dex
// selects a named perp dex (HIP-3); empty/absent = default dex.
func (l *LiveClient) FetchClearinghouseState(ctx context.Context, address string, dex ...string) (*ClearinghouseState, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res *ClearinghouseState
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchClearinghouseState(ctx2, address, dex...)
		return e
	})
	return res, err
}

// FetchPerpDexs implements the perp dex list (HIP-3) behind the concurrency
// gate + ctx timeout.
func (l *LiveClient) FetchPerpDexs(ctx context.Context) ([]string, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res []string
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchPerpDexs(ctx2)
		return e
	})
	return res, err
}

// FetchSpotState implements spot balances (§1.3).
func (l *LiveClient) FetchSpotState(ctx context.Context, address string) (*SpotState, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res *SpotState
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchSpotState(ctx2, address)
		return e
	})
	return res, err
}

// FetchAllMids returns current mids (spot USD valuation).
func (l *LiveClient) FetchAllMids(ctx context.Context) (map[string]string, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res map[string]string
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchAllMids(ctx2)
		return e
	})
	return res, err
}

// FetchUserFills implements recent fills (§1.4, 2000 most recent).
func (l *LiveClient) FetchUserFills(ctx context.Context, address string) ([]Fill, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res []Fill
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchUserFills(ctx2, address)
		return e
	})
	return res, err
}

// FetchOpenOrders implements open orders (§1.5).
func (l *LiveClient) FetchOpenOrders(ctx context.Context, address string, dex ...string) ([]OpenOrder, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res []OpenOrder
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchOpenOrders(ctx2, address, dex...)
		return e
	})
	return res, err
}

// FetchFrontendOpenOrders implements frontend-enriched open orders (wallet-tabs v2.2).
func (l *LiveClient) FetchFrontendOpenOrders(ctx context.Context, address string, dex ...string) ([]OpenOrder, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res []OpenOrder
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchFrontendOpenOrders(ctx2, address, dex...)
		return e
	})
	return res, err
}

// FetchHistoricalOrders implements historical orders (§1.5).
func (l *LiveClient) FetchHistoricalOrders(ctx context.Context, address string) ([]HistoricalOrder, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res []HistoricalOrder
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchHistoricalOrders(ctx2, address)
		return e
	})
	return res, err
}

// FetchLedgerUpdates implements non-funding transfers (§1.6).
func (l *LiveClient) FetchLedgerUpdates(ctx context.Context, address string, startTimeMs int64) ([]LedgerUpdate, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res []LedgerUpdate
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchLedgerUpdates(ctx2, address, startTimeMs)
		return e
	})
	return res, err
}

// FetchUserFillsDetailed fetches raw userFillsByTime rows (including dir/oid/
// crossed/startPosition) for realtime enrichment. Bounded by the window timeout.
func (l *LiveClient) FetchUserFillsDetailed(ctx context.Context, address string, startMs, endMs int64) ([]Fill, bool, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	defer release()
	var fills []Fill
	var truncated bool
	err = l.doWithRetryWithin(ctx, l.windowTimeout, func() error {
		ctx2, cancel := l.windowCtx(ctx)
		defer cancel()
		var e error
		fills, truncated, e = l.inner.FetchAll(ctx2, address, startMs, endMs)
		return e
	})
	return fills, truncated, err
}

// FetchFillsWindow implements the 30d fills fetch for live activity (§1.2)
// and live performance (§1.7): userFillsByTime over [startMs, endMs] with the
// venue's subdivision + truncated flag. Bounded by the window timeout; ctx
// timeouts surface as errors and callers flag partial (never hang).
func (l *LiveClient) FetchFillsWindow(ctx context.Context, address string, startMs, endMs int64) ([]Fill, bool, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	defer release()
	var fills []Fill
	var truncated bool
	err = l.doWithRetryWithin(ctx, l.windowTimeout, func() error {
		ctx2, cancel := l.windowCtx(ctx)
		defer cancel()
		var e error
		fills, truncated, e = l.inner.FetchAll(ctx2, address, startMs, endMs)
		return e
	})
	return fills, truncated, err
}

// FetchUserFunding implements funding attribution (§1.2): userFunding history
// in [startMs, endMs]. Bounded by the window timeout.
func (l *LiveClient) FetchUserFunding(ctx context.Context, address string, startMs, endMs int64) ([]FundingUpdate, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res []FundingUpdate
	err = l.doWithRetryWithin(ctx, l.windowTimeout, func() error {
		ctx2, cancel := l.windowCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchUserFunding(ctx2, address, startMs, endMs)
		return e
	})
	return res, err
}

// FetchPortfolio implements live equity (§1.7).
func (l *LiveClient) FetchPortfolio(ctx context.Context, address string) (map[string]PortfolioSeries, error) {
	release, err := l.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var res map[string]PortfolioSeries
	err = l.doWithRetry(ctx, func() error {
		ctx2, cancel := l.singleCtx(ctx)
		defer cancel()
		var e error
		res, e = l.inner.FetchPortfolio(ctx2, address)
		return e
	})
	return res, err
}

// FetchFillsWindow exposes the window fetch on the base client so both
// *Client and *LiveClient satisfy the extended live seam (the sync client
// keeps its 2s pacer; the live client gates + times out per §3).
func (c *Client) FetchFillsWindow(ctx context.Context, address string, startMs, endMs int64) ([]Fill, bool, error) {
	return c.FetchAll(ctx, address, startMs, endMs)
}
