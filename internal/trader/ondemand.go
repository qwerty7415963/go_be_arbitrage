package trader

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
	"golang.org/x/sync/singleflight"
)

// OnDemandClient is the venue on-demand seam for the wallet tabs
// (LIVE-CONTRACT v1.2 §1.1-§1.7: balances/fills/orders/transfers on the
// interactive client; activity/performance window fetches + funding + equity).
// *hyperliquid.Client and *hyperliquid.LiveClient both implement it.
type OnDemandClient interface {
	FetchClearinghouseState(ctx context.Context, address string, dex ...string) (*hyperliquid.ClearinghouseState, error)
	FetchPerpDexs(ctx context.Context) ([]string, error)
	FetchSpotState(ctx context.Context, address string) (*hyperliquid.SpotState, error)
	FetchUserFills(ctx context.Context, address string) ([]hyperliquid.Fill, error)
	FetchOpenOrders(ctx context.Context, address string, dex ...string) ([]hyperliquid.OpenOrder, error)
	FetchHistoricalOrders(ctx context.Context, address string) ([]hyperliquid.HistoricalOrder, error)
	FetchLedgerUpdates(ctx context.Context, address string, startTimeMs int64) ([]hyperliquid.LedgerUpdate, error)
	// Live window seams (§1.2 activity 30d, §1.7 performance windows):
	FetchFillsWindow(ctx context.Context, address string, startMs, endMs int64) ([]hyperliquid.Fill, bool, error)
	FetchUserFunding(ctx context.Context, address string, startMs, endMs int64) ([]hyperliquid.FundingUpdate, error)
	FetchPortfolio(ctx context.Context, address string) (map[string]hyperliquid.PortfolioSeries, error)
}

var _ OnDemandClient = (*hyperliquid.Client)(nil)
var _ OnDemandClient = (*hyperliquid.LiveClient)(nil)

// OnDemandCache is a tiny in-memory TTL cache keyed by (type,wallet,params)
// (LIVE-CONTRACT v1.2 §3: TTL 10-15s, default 12s). Expired entries are kept
// for graceful degradation: on HL error the last value is returned with an
// error data_status instead of an empty failure.
//
// Bursts coalesce via single-flight: concurrent GetOrFetch calls for the same
// key share one upstream fetch (contract §3: repeat views within TTL cost
// zero HL calls).
type OnDemandCache struct {
	mu  sync.Mutex
	ttl time.Duration
	m   map[string]cacheItem
	sf  singleflight.Group
}

type cacheItem struct {
	data      any
	expiresAt time.Time
	fetchedAt time.Time
}

// LiveCacheTTL is the contract §3 default (10-15s window, middle).
const LiveCacheTTL = 60 * time.Second
const SyncCacheTTL = 300 * time.Second

func NewOnDemandCache(ttl time.Duration) *OnDemandCache {
	if ttl <= 0 {
		ttl = LiveCacheTTL
	}
	return &OnDemandCache{ttl: ttl, m: map[string]cacheItem{}}
}

// TTL reports the configured TTL (tests/observability).
func (c *OnDemandCache) TTL() time.Duration {
	if c == nil {
		return 0
	}
	return c.ttl
}

func (c *OnDemandCache) get(key string) (any, bool, bool) {
	if c == nil {
		return nil, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.m[key]
	if !ok {
		return nil, false, false
	}
	return it.data, time.Now().Before(it.expiresAt), true
}

func (c *OnDemandCache) set(key string, data any) {
	c.setWithTTL(key, data, 0)
}

// setWithTTL stores an entry with a per-key TTL. ttl <= 0 uses the cache-
// wide TTL (same as set).
func (c *OnDemandCache) setWithTTL(key string, data any, ttl time.Duration) {
	if c == nil {
		return
	}
	if ttl <= 0 {
		ttl = c.ttl
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.m[key] = cacheItem{data: data, expiresAt: now.Add(ttl), fetchedAt: now}
}

// getEntry returns the stored entry including fetchedAt/expiresAt so callers
// can implement stale-while-revalidate without extending the TTL.
func (c *OnDemandCache) getEntry(key string) (cacheItem, bool) {
	if c == nil {
		return cacheItem{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.m[key]
	return it, ok
}

// setIfFresher stores data only when the key has no entry or the existing
// entry is older than fetchedAt (best-effort cache warming: never replaces a
// fresher live value with an older published one). It reports whether the
// entry was written.
func (c *OnDemandCache) setIfFresher(key string, data any, ttl time.Duration, fetchedAt time.Time) bool {
	if c == nil {
		return false
	}
	if ttl <= 0 {
		ttl = c.ttl
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if it, ok := c.m[key]; ok && !it.fetchedAt.Before(fetchedAt) {
		return false
	}
	c.m[key] = cacheItem{data: data, expiresAt: fetchedAt.Add(ttl), fetchedAt: fetchedAt}
	return true
}

// fetchOutcome is the single-flight payload. fromCache marks the inner
// re-check hit without comparing arbitrary values (slices are not comparable),
// and skipCache lets callers refuse to retain degraded results (M4).
type fetchOutcome struct {
	val       any
	fromCache bool
	skipCache bool
}

// GetOrFetch returns the fresh cached value when present, else coalesces
// concurrent fetches for key via single-flight, caches the success and
// returns it. fetch runs at most once per burst; shared reports whether the
// result was shared with another caller. Errors are NOT cached: callers fall
// back to stale entries via get (graceful degradation).
func (c *OnDemandCache) GetOrFetch(key string, fetch func() (any, error)) (val any, freshHit bool, shared bool, err error) {
	return c.getOrFetch(key, fetch, nil)
}

// GetOrFetchCacheable is GetOrFetch with an extra predicate: when cacheable
// reports false the fetched value is served to this burst but NOT stored, so
// degraded snapshots cannot poison the TTL cache (contract hl-rate-budget
// v1.0 M4).
func (c *OnDemandCache) GetOrFetchCacheable(key string, fetch func() (any, error), cacheable func(any) bool) (val any, freshHit bool, shared bool, err error) {
	return c.getOrFetch(key, fetch, cacheable)
}

func (c *OnDemandCache) getOrFetch(key string, fetch func() (any, error), cacheable func(any) bool) (val any, freshHit bool, shared bool, err error) {
	if c == nil {
		return fetchSingle(fetch)
	}
	if data, fresh, found := c.get(key); found && fresh {
		return data, true, false, nil
	}
	res, err, shared := c.sf.Do(key, func() (any, error) {
		if data, fresh, found := c.get(key); found && fresh {
			return fetchOutcome{val: data, fromCache: true}, nil
		}
		v, ferr := fetch()
		if ferr != nil {
			return nil, ferr
		}
		return fetchOutcome{val: v, skipCache: cacheable != nil && !cacheable(v)}, nil
	})
	if err != nil {
		return nil, false, shared, err
	}
	out, ok := res.(fetchOutcome)
	if !ok {
		// A foreign single-flight winner (e.g. watcher.bootstrapValue) owns
		// its own caching; serve its raw value without re-setting (R1).
		return res, false, shared, nil
	}
	if out.fromCache {
		return out.val, false, shared, nil
	}
	if !out.skipCache {
		c.set(key, out.val)
	}
	return out.val, false, shared, nil
}

func fetchSingle(fetch func() (any, error)) (any, bool, bool, error) {
	v, err := fetch()
	if err != nil {
		return nil, false, false, err
	}
	return v, false, false, nil
}

// BalancesDTO is GET /traders/{wallet}/balances (§1.3).
type BalancesDTO struct {
	Perp              *PerpBalancesDTO `json:"perp"`
	Spot              *SpotBalancesDTO `json:"spot"`
	DataStatus        DataStatus       `json:"data_status"`
	TotalAccountValue *float64         `json:"total_account_value"`
}

type PerpBalancesDTO struct {
	AccountValue         *float64   `json:"account_value"`
	TotalNtlPos          *float64   `json:"total_ntl_pos"`
	TotalMarginUsed      *float64   `json:"total_margin_used"`
	Withdrawable         *float64   `json:"withdrawable"`
	CrossAccountValue    *float64   `json:"cross_account_value"`
	CrossTotalNtlPos     *float64   `json:"cross_total_ntl_pos"`
	CrossTotalMarginUsed *float64   `json:"cross_total_margin_used"`
	AssetPositionsValue  *float64   `json:"asset_positions_value"`
	AsOf                 *time.Time `json:"as_of"`
}

type SpotBalancesDTO struct {
	Balances     []SpotBalanceDTO `json:"balances"`
	AsOf         *time.Time       `json:"as_of"`
	TotalUsd     *float64         `json:"total_usd"`
	AvailableUsd *float64         `json:"available_usd"`
}

type SpotBalanceDTO struct {
	Coin     string   `json:"coin"`
	Token    string   `json:"token"`
	Total    *float64 `json:"total"`
	Hold     *float64 `json:"hold"`
	EntryNtl *float64 `json:"entry_ntl"`
	ValueUsd *float64 `json:"value_usd"`
}

// FillsPage is GET /traders/{wallet}/fills (§1.4). Rows newest-first
// (time DESC, tid DESC); cursor opaque over (time, tid).
type FillsPage struct {
	Rows       []FillDTO `json:"rows"`
	NextCursor string    `json:"next_cursor,omitempty"`
	HasMore    bool      `json:"has_more"`
}

type FillDTO struct {
	Coin          string    `json:"coin"`
	Side          string    `json:"side"` // BUY | SELL
	Dir           string    `json:"dir"`
	Size          float64   `json:"size"`
	Price         float64   `json:"price"`
	ClosedPnl     float64   `json:"closed_pnl"`
	Fee           float64   `json:"fee"`
	FeeToken      string    `json:"fee_token"`
	Time          time.Time `json:"time"`
	Tid           int64     `json:"tid"`
	Oid           int64     `json:"oid"`
	Crossed       bool      `json:"crossed"`
	StartPosition string    `json:"start_position"`
}

// OrdersDTO is GET /traders/{wallet}/orders (§1.5).
type OrdersDTO struct {
	Status string     `json:"status"` // open | historical
	Rows   []OrderDTO `json:"rows"`
}

type OrderDTO struct {
	Coin             string     `json:"coin"`
	Side             string     `json:"side"` // BUY | SELL
	LimitPx          float64    `json:"limit_px"`
	Size             float64    `json:"size"`
	OrigSize         float64    `json:"orig_size"`
	Oid              int64      `json:"oid"`
	Timestamp        time.Time  `json:"timestamp"`
	ReduceOnly       bool       `json:"reduce_only"`
	OrderType        string     `json:"order_type"`
	TriggerCondition string     `json:"trigger_condition"`
	TriggerPx        *float64   `json:"trigger_px"`
	IsPositionTpsl   bool       `json:"is_position_tpsl"`
	OrderStatus      *string    `json:"order_status"`
	StatusTimestamp  *time.Time `json:"status_timestamp"`
}

// TransfersPage is GET /traders/{wallet}/transfers (§1.6). Rows newest-first
// (time DESC, hash ASC); cursor opaque over (time, hash).
type TransfersPage struct {
	Rows       []TransferDTO `json:"rows"`
	NextCursor string        `json:"next_cursor,omitempty"`
	HasMore    bool          `json:"has_more"`
}

type TransferDTO struct {
	Time           time.Time `json:"time"`
	Hash           string    `json:"hash"`
	Type           string    `json:"type"`
	Usdc           *float64  `json:"usdc"`
	Token          *string   `json:"token"`
	Amount         *float64  `json:"amount"`
	UsdcValue      *float64  `json:"usdc_value"`
	IsDeposit      *bool     `json:"is_deposit"`
	SourceDex      *string   `json:"source_dex"`
	DestinationDex *string   `json:"destination_dex"`
	Counterparty   *string   `json:"counterparty"`
}

// PerformanceDTO is GET /traders/{wallet}/performance (§1.7 + v1.7 series).
type PerformanceDTO struct {
	Period        string                    `json:"period"`
	Mode          string                    `json:"mode"`
	Metrics       *PerformanceMetricsDTO    `json:"metrics"`
	Equity        []EquityPointDTO          `json:"equity"`
	Series        map[string]RangeSeriesDTO `json:"series"`
	MetricsSource string                    `json:"metrics_source"`
}

// SeriesPointDTO is one timestamped portfolio sample.
type SeriesPointDTO struct {
	Time  time.Time `json:"time"`
	Value float64   `json:"value"`
}

// RangeSeriesDTO is one chart range (account value + PnL histories).
type RangeSeriesDTO struct {
	AccountValue []SeriesPointDTO `json:"account_value"`
	PnL          []SeriesPointDTO `json:"pnl"`
}

type PerformanceMetricsDTO struct {
	ROI            *float64   `json:"roi"`
	PnL            *float64   `json:"pnl"`
	WinRate        *float64   `json:"win_rate"`
	Volume         *float64   `json:"volume"`
	TradeCount     *int64     `json:"trade_count"`
	ProfitFactor   *float64   `json:"profit_factor"`
	MaxDrawdownPct *float64   `json:"max_drawdown_pct"`
	LongWins       *int64     `json:"long_wins"`
	LongCount      *int64     `json:"long_count"`
	ShortWins      *int64     `json:"short_wins"`
	ShortCount     *int64     `json:"short_count"`
	DataStatus     DataStatus `json:"data_status"`
	IsPartial      bool       `json:"is_partial"`
	MetricsAsOf    *time.Time `json:"metrics_as_of"`
}

type EquityPointDTO struct {
	Date        string   `json:"date"`
	EndEquity   *float64 `json:"end_equity"`
	DailyReturn *float64 `json:"daily_return"`
}

// fillCursor is the HMAC-sealed keyset for fills (time DESC, tid DESC).
type fillCursor struct {
	FP string `json:"fp"`
	T  string `json:"t"` // time RFC3339Nano
	I  int64  `json:"i"` // tid
}

func fillsFingerprint(venueID uuid.UUID, addr string) string {
	sum := sha256.Sum256([]byte(venueID.String() + "|fills|" + addr))
	return fmt.Sprintf("%x", sum[:])
}

func encodeFillsCursor(secret []byte, fp string, t time.Time, tid int64) (string, error) {
	raw, err := json.Marshal(fillCursor{FP: fp, T: t.UTC().Format(time.RFC3339Nano), I: tid})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func decodeFillsCursor(secret []byte, fp, raw string) (time.Time, int64, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return time.Time{}, 0, invalidFilter("malformed cursor")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return time.Time{}, 0, invalidFilter("malformed cursor")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, 0, invalidFilter("malformed cursor")
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	if !hmac.Equal(mac.Sum(nil), sig) {
		return time.Time{}, 0, invalidFilter("invalid cursor signature")
	}
	var c fillCursor
	if err := json.Unmarshal(payload, &c); err != nil {
		return time.Time{}, 0, invalidFilter("malformed cursor")
	}
	if c.FP != fp {
		return time.Time{}, 0, invalidFilter("cursor does not match this query")
	}
	tt, err := time.Parse(time.RFC3339Nano, c.T)
	if err != nil {
		return time.Time{}, 0, invalidFilter("malformed cursor")
	}
	return tt.UTC(), c.I, nil
}

// transferCursor is the HMAC-sealed keyset for transfers (time DESC, hash ASC).
type transferCursor struct {
	FP string `json:"fp"`
	T  string `json:"t"`
	H  string `json:"h"`
}

func transfersFingerprint(venueID uuid.UUID, addr string, days int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|transfers|%s|%d", venueID.String(), addr, days)))
	return fmt.Sprintf("%x", sum[:])
}

func encodeTransfersCursor(secret []byte, fp string, t time.Time, hash string) (string, error) {
	raw, err := json.Marshal(transferCursor{FP: fp, T: t.UTC().Format(time.RFC3339Nano), H: hash})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func decodeTransfersCursor(secret []byte, fp, raw string) (time.Time, string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return time.Time{}, "", invalidFilter("malformed cursor")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return time.Time{}, "", invalidFilter("malformed cursor")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, "", invalidFilter("malformed cursor")
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	if !hmac.Equal(mac.Sum(nil), sig) {
		return time.Time{}, "", invalidFilter("invalid cursor signature")
	}
	var c transferCursor
	if err := json.Unmarshal(payload, &c); err != nil {
		return time.Time{}, "", invalidFilter("malformed cursor")
	}
	if c.FP != fp {
		return time.Time{}, "", invalidFilter("cursor does not match this query")
	}
	if c.H == "" {
		return time.Time{}, "", invalidFilter("malformed cursor")
	}
	tt, err := time.Parse(time.RFC3339Nano, c.T)
	if err != nil {
		return time.Time{}, "", invalidFilter("malformed cursor")
	}
	return tt.UTC(), c.H, nil
}
