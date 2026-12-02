package notify

import (
	"testing"
	"time"
)

func TestCoalescing(t *testing.T) {
	c := NewCoalescer(3 * 1e9) // 3s in nanoseconds? time.Duration
	_ = c
	// Use seconds duration
	c = NewCoalescer(3 * 1000000000)
	for i := 0; i < 3; i++ {
		it := Intent{
			Kind:     "position_opened",
			DedupKey: "fill:1",
			Wallet:   "0xabc",
			Data: map[string]any{
				"coin": "BTC", "dir": "Open Long", "size": 1.0, "price": 100.0 + float64(i),
			},
		}
		// distinct tid for dedup not relevant
		it.DedupKey = "fill:" + string(rune('1'+i))
		c.Add(it)
	}
	// force flush
	out := c.Flush()
	if len(out) != 1 {
		t.Fatalf("expected 1 coalesced intent, got %d", len(out))
	}
	if sz := toFloatAny(out[0].Data["size"]); sz != 3 {
		t.Fatalf("size=%v", sz)
	}
}

func TestCoalescing_CloseTotals(t *testing.T) {
	c := NewCoalescer(3 * 1000000000)
	first := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	second := first.Add(2 * time.Second)
	c.Add(Intent{Kind: "position_closed", Wallet: "0xabc", Data: map[string]any{
		"coin": "ETH", "dir": "Close Long", "size": 1.0, "price": 110.0, "entry": 100.0,
		"closed_pnl": 10.0, "fee": 1.0, "time": first, "start_position": "1",
	}})
	c.Add(Intent{Kind: "position_closed", Wallet: "0xabc", Data: map[string]any{
		"coin": "ETH", "dir": "Close Long", "size": 1.0, "price": 120.0, "entry": 110.0,
		"closed_pnl": 20.0, "fee": 2.0, "time": second, "start_position": "0.5",
	}})
	out := c.Flush()
	if len(out) != 1 {
		t.Fatalf("expected 1 intent, got %d", len(out))
	}
	if got := toFloatAny(out[0].Data["size"]); got != 2 {
		t.Fatalf("size=%v want 2", got)
	}
	if got := toFloatAny(out[0].Data["price"]); got != 115 {
		t.Fatalf("price=%v want 115", got)
	}
	if got := toFloatAny(out[0].Data["exit"]); got != 115 {
		t.Fatalf("exit=%v want 115", got)
	}
	if got := toFloatAny(out[0].Data["notional"]); got != 230 {
		t.Fatalf("notional=%v want 230", got)
	}
	if got := toFloatAny(out[0].Data["net"]); got != 27 {
		t.Fatalf("net=%v want 27", got)
	}
	if got := toFloatAny(out[0].Data["entry"]); got != 105 {
		t.Fatalf("entry=%v want 105", got)
	}
	if got, _ := out[0].Data["time"].(time.Time); !got.Equal(second) {
		t.Fatalf("time=%v want %v", got, second)
	}
}
