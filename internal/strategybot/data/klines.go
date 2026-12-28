package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// DefaultBinanceKlinesBaseURL is the Binance USD-M futures REST base URL.
const DefaultBinanceKlinesBaseURL = "https://fapi.binance.com"

const defaultKlinesPageLimit = 1500

// KlinesClient fetches OHLCV klines from a Binance-compatible
// GET /fapi/v1/klines endpoint. BaseURL, HTTPClient and PageLimit are
// injectable for tests.
type KlinesClient struct {
	BaseURL    string
	HTTPClient *http.Client
	PageLimit  int
}

// NewKlinesClient returns a Binance klines client with sane defaults.
func NewKlinesClient() *KlinesClient {
	return &KlinesClient{
		BaseURL:    DefaultBinanceKlinesBaseURL,
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *KlinesClient) baseURL() string {
	if c != nil && strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return DefaultBinanceKlinesBaseURL
}

func (c *KlinesClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *KlinesClient) pageLimit() int {
	if c != nil && c.PageLimit > 0 {
		if c.PageLimit > defaultKlinesPageLimit {
			return defaultKlinesPageLimit
		}
		return c.PageLimit
	}
	return defaultKlinesPageLimit
}

// FetchKlines pages through GET /fapi/v1/klines for [from, to] inclusive and
// returns parsed OHLCV rows tagged with venueID.
func (c *KlinesClient) FetchKlines(ctx context.Context, venueID uuid.UUID, symbol, timeframe string, from, to time.Time) ([]OHLCV, error) {
	if symbol == "" {
		return nil, errors.New("data: symbol is required")
	}
	interval, err := BinanceInterval(timeframe)
	if err != nil {
		return nil, err
	}
	if _, err := ParseTimeframe(timeframe); err != nil {
		return nil, err
	}
	if from.IsZero() || to.IsZero() || !to.After(from) {
		return nil, errors.New("data: invalid klines range")
	}
	limit := c.pageLimit()
	start := from.UTC().UnixMilli()
	end := to.UTC().UnixMilli()
	out := []OHLCV{}
	for start <= end {
		rows, err := c.fetchPage(ctx, venueID, symbol, timeframe, interval, start, end, limit)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		lastTS := rows[len(rows)-1].TS.UnixMilli()
		out = append(out, rows...)
		if len(rows) < limit || lastTS >= end {
			break
		}
		if lastTS+1 <= start {
			return nil, fmt.Errorf("data: klines pagination did not advance (last ts %d)", lastTS)
		}
		start = lastTS + 1
	}
	return out, nil
}

func (c *KlinesClient) fetchPage(ctx context.Context, venueID uuid.UUID, symbol, timeframe, interval string, startMs, endMs int64, limit int) ([]OHLCV, error) {
	u, err := url.Parse(c.baseURL() + "/fapi/v1/klines")
	if err != nil {
		return nil, fmt.Errorf("data: invalid klines base URL: %w", err)
	}
	q := u.Query()
	q.Set("symbol", symbol)
	q.Set("interval", interval)
	q.Set("startTime", strconv.FormatInt(startMs, 10))
	q.Set("endTime", strconv.FormatInt(endMs, 10))
	q.Set("limit", strconv.Itoa(limit))
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, fmt.Errorf("data: klines rate limited (429): %s", msg)
		}
		return nil, fmt.Errorf("data: klines HTTP %d: %s", resp.StatusCode, msg)
	}
	var raw [][]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("data: decode klines: %w", err)
	}
	out := make([]OHLCV, 0, len(raw))
	for i, row := range raw {
		parsed, err := parseKlineRow(venueID, symbol, timeframe, row)
		if err != nil {
			return nil, fmt.Errorf("data: kline row %d: %w", i, err)
		}
		if len(out) > 0 && parsed.TS.UnixMilli() <= out[len(out)-1].TS.UnixMilli() {
			return nil, fmt.Errorf("data: kline row %d is out of order", i)
		}
		out = append(out, parsed)
	}
	return out, nil
}

func parseKlineRow(venueID uuid.UUID, symbol, timeframe string, row []json.RawMessage) (OHLCV, error) {
	if len(row) < 6 {
		return OHLCV{}, fmt.Errorf("expected at least 6 fields, got %d", len(row))
	}
	tsMs, err := parseRawInt64(row[0])
	if err != nil {
		return OHLCV{}, fmt.Errorf("open time: %w", err)
	}
	values := make([]float64, 5)
	for i := 0; i < 5; i++ {
		v, err := parseRawFloat(row[i+1])
		if err != nil {
			return OHLCV{}, fmt.Errorf("field %d: %w", i+1, err)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return OHLCV{}, fmt.Errorf("field %d is not finite", i+1)
		}
		values[i] = v
	}
	return OHLCV{
		VenueID:   venueID,
		Symbol:    symbol,
		Timeframe: timeframe,
		TS:        time.UnixMilli(tsMs).UTC(),
		O:         values[0],
		H:         values[1],
		L:         values[2],
		C:         values[3],
		V:         values[4],
	}, nil
}

func parseRawInt64(raw json.RawMessage) (int64, error) {
	s := strings.TrimSpace(strings.Trim(string(raw), `"`))
	if s == "" {
		return 0, errors.New("empty integer")
	}
	return strconv.ParseInt(s, 10, 64)
}

func parseRawFloat(raw json.RawMessage) (float64, error) {
	s := strings.TrimSpace(strings.Trim(string(raw), `"`))
	if s == "" {
		return 0, errors.New("empty number")
	}
	return strconv.ParseFloat(s, 64)
}

// OHLCVStore is the persistence seam used by Collector.
type OHLCVStore interface {
	Upsert(ctx context.Context, rows []OHLCV) (int, error)
}

// Collector fetches klines and persists them through OHLCVStore.
type Collector struct {
	Client *KlinesClient
	Store  OHLCVStore
}

// Collect fetches [from, to] klines for (venueID, symbol, timeframe) and
// upserts them, returning the number of rows written.
func (c *Collector) Collect(ctx context.Context, venueID uuid.UUID, symbol, timeframe string, from, to time.Time) (int, error) {
	if c == nil || c.Client == nil || c.Store == nil {
		return 0, errors.New("data: collector is not configured")
	}
	rows, err := c.Client.FetchKlines(ctx, venueID, symbol, timeframe, from, to)
	if err != nil {
		return 0, err
	}
	return c.Store.Upsert(ctx, rows)
}
