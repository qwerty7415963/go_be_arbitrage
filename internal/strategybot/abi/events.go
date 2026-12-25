package abi

// TickEvent is the JSON payload delivered to the on_tick export in P2.
// Type is "trade" for trade-tape ticks.
type TickEvent struct {
	Type      string  `json:"type"`
	TS        int64   `json:"ts"`
	Symbol    string  `json:"symbol"`
	Price     float64 `json:"price"`
	Qty       float64 `json:"qty"`
	Side      string  `json:"side"`
	Aggressor bool    `json:"aggressor"`
}

// OrderUpdateEvent is the JSON payload delivered to on_order_update. P2
// backtests deliver "FILLED" events for simulated fills.
type OrderUpdateEvent struct {
	Type      string  `json:"type"`
	IntentID  int32   `json:"intent_id,omitempty"`
	Status    string  `json:"status"`
	Symbol    string  `json:"symbol"`
	Side      string  `json:"side"`
	Qty       float64 `json:"qty"`
	Price     float64 `json:"price"`
	Fee       float64 `json:"fee"`
	TS        int64   `json:"ts"`
	ClientRef string  `json:"client_ref,omitempty"`
}
