package abi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"unicode/utf8"
)

// Intent types and sides (contract §2.4).
const (
	IntentTypeMarket = "market"
	IntentTypeLimit  = "limit"

	SideBuy  = "buy"
	SideSell = "sell"
)

// Intent is the symbol-level, leg-agnostic trading intent JSON schema:
//
//	{ "type": "market"|"limit", "side": "buy"|"sell", "symbol": "BTCUSDT",
//	  "quantity": 0.1, "limit_price": 0, "client_ref": "s-1" }
type Intent struct {
	Type       string  `json:"type"`
	Side       string  `json:"side"`
	Symbol     string  `json:"symbol"`
	Quantity   float64 `json:"quantity"`
	LimitPrice float64 `json:"limit_price"`
	ClientRef  string  `json:"client_ref,omitempty"`
}

// Intent result statuses delivered to on_intent_result.
const (
	IntentResultStatusReject = "REJECT"
	IntentResultStatusAccept = "ACCEPT"
)

// IntentResultEvent is the JSON payload delivered to the on_intent_result export.
type IntentResultEvent struct {
	Type      string   `json:"type"`
	IntentID  int32    `json:"intent_id"`
	Status    string   `json:"status"`
	Reasons   []string `json:"reasons,omitempty"`
	ClientRef string   `json:"client_ref,omitempty"`
}

// ParseIntent decodes and validates an intent JSON payload. Unknown fields,
// trailing data, invalid UTF-8 and schema violations are rejected.
func ParseIntent(data []byte) (Intent, error) {
	if !utf8.Valid(data) {
		return Intent{}, fmt.Errorf("%w: invalid utf-8", ErrInvalidIntent)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var intent Intent
	if err := dec.Decode(&intent); err != nil {
		return Intent{}, fmt.Errorf("%w: %v", ErrInvalidIntent, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Intent{}, fmt.Errorf("%w: trailing data after JSON object", ErrInvalidIntent)
	}
	if err := intent.Validate(); err != nil {
		return Intent{}, err
	}
	return intent, nil
}

// Validate checks the intent schema (type/side/symbol/quantity/limit_price).
func (i Intent) Validate() error {
	switch i.Type {
	case IntentTypeMarket, IntentTypeLimit:
	default:
		return fmt.Errorf("%w: type %q must be %q or %q", ErrInvalidIntent, i.Type, IntentTypeMarket, IntentTypeLimit)
	}
	switch i.Side {
	case SideBuy, SideSell:
	default:
		return fmt.Errorf("%w: side %q must be %q or %q", ErrInvalidIntent, i.Side, SideBuy, SideSell)
	}
	if i.Symbol == "" {
		return fmt.Errorf("%w: symbol is required", ErrInvalidIntent)
	}
	if !utf8.ValidString(i.Symbol) {
		return fmt.Errorf("%w: symbol is not valid utf-8", ErrInvalidIntent)
	}
	if math.IsNaN(i.Quantity) || math.IsInf(i.Quantity, 0) || i.Quantity <= 0 {
		return fmt.Errorf("%w: quantity must be a positive finite number", ErrInvalidIntent)
	}
	if math.IsNaN(i.LimitPrice) || math.IsInf(i.LimitPrice, 0) || i.LimitPrice < 0 {
		return fmt.Errorf("%w: limit_price must be a non-negative finite number", ErrInvalidIntent)
	}
	if i.Type == IntentTypeLimit && i.LimitPrice <= 0 {
		return fmt.Errorf("%w: limit intent requires limit_price > 0", ErrInvalidIntent)
	}
	return nil
}

// MarshalIntent encodes an intent as compact JSON with deterministic field
// order (the struct field order above).
func MarshalIntent(i Intent) ([]byte, error) {
	if err := i.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(i)
}

// MarshalIntentResult encodes an on_intent_result event payload.
func MarshalIntentResult(ev IntentResultEvent) ([]byte, error) {
	if ev.Type == "" {
		ev.Type = "intent_result"
	}
	return json.Marshal(ev)
}
