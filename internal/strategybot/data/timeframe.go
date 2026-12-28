// Package data owns strategy-bot OHLCV storage and klines collection
// (contract v1.2 §4.2, D3).
package data

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

var timeframePattern = regexp.MustCompile(`^([1-9][0-9]*)([smhdw])$`)

// ParseTimeframe parses a P1 timeframe token (e.g. "1m", "1h", "4h", "1d",
// "1w") into its bar duration.
func ParseTimeframe(timeframe string) (time.Duration, error) {
	m := timeframePattern.FindStringSubmatch(timeframe)
	if m == nil {
		return 0, fmt.Errorf("invalid timeframe %q", timeframe)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid timeframe %q", timeframe)
	}
	var unit time.Duration
	switch m[2] {
	case "s":
		unit = time.Second
	case "m":
		unit = time.Minute
	case "h":
		unit = time.Hour
	case "d":
		unit = 24 * time.Hour
	case "w":
		unit = 7 * 24 * time.Hour
	default:
		return 0, fmt.Errorf("invalid timeframe %q", timeframe)
	}
	if n > 100000 {
		return 0, fmt.Errorf("invalid timeframe %q", timeframe)
	}
	return time.Duration(n) * unit, nil
}

var binanceIntervals = map[string]bool{
	"1m": true, "3m": true, "5m": true, "15m": true, "30m": true,
	"1h": true, "2h": true, "4h": true, "6h": true, "8h": true, "12h": true,
	"1d": true, "3d": true, "1w": true,
}

// BinanceInterval validates that timeframe is supported by the Binance klines
// endpoint and returns it unchanged.
func BinanceInterval(timeframe string) (string, error) {
	if !binanceIntervals[timeframe] {
		return "", fmt.Errorf("unsupported binance klines interval %q", timeframe)
	}
	return timeframe, nil
}
