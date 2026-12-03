package search

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	DefaultLimit = 5
	MinLimit     = 1
	MaxLimit     = 10

	MinQueryLen      = 2
	MaxQueryLen      = 100
	FuzzyMinQueryLen = 3
	FuzzyMinResults  = 3

	HyperliquidVenue = "hyperliquid"
)

const (
	WalletMatchExactAddress  = "exact_address"
	WalletMatchAddressPrefix = "address_prefix"
	WalletMatchDisplayName   = "display_name"
	WalletMatchFuzzy         = "fuzzy"

	MarketMatchExactSymbol  = "exact_symbol"
	MarketMatchSymbolPrefix = "symbol_prefix"
	MarketMatchBaseAsset    = "base_asset"
	MarketMatchContains     = "contains"
	MarketMatchFuzzy        = "fuzzy"
)

// NormalizedQuery is the trimmed, lowercased, whitespace-collapsed form of the
// raw search query together with its address classification.
type NormalizedQuery struct {
	Raw           string
	Lower         string
	Compact       string
	Address       string
	IsFullAddress bool
}

func (q NormalizedQuery) TooShort() bool {
	return utf8.RuneCountInString(q.Compact) < MinQueryLen
}

func (q NormalizedQuery) TooLong() bool {
	return utf8.RuneCountInString(q.Raw) > MaxQueryLen
}

func Normalize(raw string) NormalizedQuery {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	compact := strings.Join(strings.Fields(lower), " ")

	q := NormalizedQuery{
		Raw:     trimmed,
		Lower:   lower,
		Compact: compact,
	}
	q.IsFullAddress = isFullAddress(lower)
	switch {
	case strings.HasPrefix(lower, "0x"):
		q.Address = lower
	case isHex(lower):
		q.Address = "0x" + lower
	}
	return q
}

func isFullAddress(s string) bool {
	if len(s) != 42 || !strings.HasPrefix(s, "0x") {
		return false
	}
	return isHex(s[2:])
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func ParseLimit(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultLimit
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return DefaultLimit
	}
	return ClampLimit(n)
}

func ClampLimit(n int) int {
	switch {
	case n < MinLimit:
		return MinLimit
	case n > MaxLimit:
		return MaxLimit
	default:
		return n
	}
}

type VenueOption struct {
	Code string `json:"code" example:"hyperliquid"`
	Name string `json:"name" example:"Hyperliquid"`
}

type WalletResult struct {
	Address     string        `json:"address" example:"0x1234567890abcdef1234567890abcdef12345678"`
	DisplayName *string       `json:"display_name"`
	Venue       string        `json:"venue" example:"hyperliquid"`
	Venues      []VenueOption `json:"venues"`
	Match       string        `json:"match" example:"address_prefix"`

	VenueID   uuid.UUID `json:"-"`
	VenueName string    `json:"-"`
	Score     float64   `json:"-"`
}

type MarketResult struct {
	Venue           string  `json:"venue" example:"hyperliquid"`
	VenueName       string  `json:"venue_name" example:"Hyperliquid"`
	Market          string  `json:"market" example:"BTC"`
	BaseAsset       *string `json:"base_asset"`
	CanonicalSymbol *string `json:"canonical_symbol"`
	InstrumentType  *string `json:"instrument_type"`
	Watched         bool    `json:"watched"`
	Match           string  `json:"match" example:"exact_symbol"`

	VenueID uuid.UUID `json:"-"`
	Score   float64   `json:"-"`
}

type MarketKey struct {
	VenueID uuid.UUID
	Market  string
}

type SuggestResponse struct {
	Query   string         `json:"query" example:"btc"`
	Wallets []WalletResult `json:"wallets"`
	Markets []MarketResult `json:"markets"`
}

func EmptySuggestResponse(query string) SuggestResponse {
	return SuggestResponse{
		Query:   query,
		Wallets: []WalletResult{},
		Markets: []MarketResult{},
	}
}
