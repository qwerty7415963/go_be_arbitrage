package notify

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func digestTestIntent(key, kind, coin, side string, size float64, pnl float64) Intent {
	data := map[string]any{"coin": coin, "side": side, "size": size}
	if pnl != 0 {
		data["net"] = pnl
	}
	return Intent{Kind: kind, DedupKey: key, Data: data, Wallet: "0xabc"}
}

func TestDigester_FlushWindowAndDedup(t *testing.T) {
	g := NewDigester(20*time.Second, 2, 6)
	meta := DispatchMeta{UserID: uuid.New(), ChatID: 7, Wallet: "0xabc"}
	start := time.Unix(1000, 0)

	g.Add(digestTestIntent("k1", "limit_placed", "BTC", "BUY", 1, 0), meta, start)
	g.Add(digestTestIntent("k1", "limit_placed", "BTC", "BUY", 1, 0), meta, start)
	g.Add(digestTestIntent("k2", "limit_placed", "BTC", "BUY", 2, 0), meta, start)

	if buckets := g.FlushExpired(start.Add(19 * time.Second)); len(buckets) != 0 {
		t.Fatalf("buckets before window: %d", len(buckets))
	}
	buckets := g.FlushExpired(start.Add(20 * time.Second))
	if len(buckets) != 1 {
		t.Fatalf("buckets=%d want 1", len(buckets))
	}
	if len(buckets[0].entries) != 2 {
		t.Fatalf("entries=%d want 2 (dedup by key)", len(buckets[0].entries))
	}
}

func TestDigester_SeparateWallets(t *testing.T) {
	g := NewDigester(time.Second, 2, 6)
	user := uuid.New()
	start := time.Unix(2000, 0)
	g.Add(digestTestIntent("a", "limit_placed", "BTC", "BUY", 1, 0), DispatchMeta{UserID: user, ChatID: 1, Wallet: "0xaaa"}, start)
	g.Add(digestTestIntent("b", "limit_placed", "BTC", "BUY", 1, 0), DispatchMeta{UserID: user, ChatID: 1, Wallet: "0xbbb"}, start)
	buckets := g.FlushExpired(start.Add(time.Second))
	if len(buckets) != 2 {
		t.Fatalf("buckets=%d want 2", len(buckets))
	}
}

func TestDigester_BuildDataGroupsAndLimits(t *testing.T) {
	g := NewDigester(20*time.Second, 2, 2)
	meta := DispatchMeta{UserID: uuid.New(), ChatID: 7, Wallet: "0xabc", Link: "https://app/traders/0xabc", Group: "Alpha"}
	start := time.Unix(3000, 0)

	g.Add(digestTestIntent("1", "limit_placed", "@206", "BUY", 100, 0), meta, start)
	g.Add(digestTestIntent("2", "limit_placed", "@206", "BUY", 50, 0), meta, start)
	g.Add(digestTestIntent("3", "order_canceled", "@206", "SELL", 10, 0), meta, start)
	g.Add(digestTestIntent("4", "position_closed", "SOL", "LONG", 2, 5.5), meta, start)

	buckets := g.FlushExpired(start.Add(20 * time.Second))
	if len(buckets) != 1 {
		t.Fatalf("buckets=%d want 1", len(buckets))
	}
	data := g.buildData(buckets[0])
	if data.Wallet != "0xabc" || data.Link != "https://app/traders/0xabc" || data.Group != "Alpha" {
		t.Fatalf("meta: %+v", data)
	}
	if data.Total != 4 {
		t.Fatalf("total=%d want 4", data.Total)
	}
	if len(data.Items) != 2 || data.More != 1 {
		t.Fatalf("items=%d more=%d want 2/1", len(data.Items), data.More)
	}
	if data.Items[0].Count != 2 || data.Items[0].Size != 150 {
		t.Fatalf("grouped limit item: %+v", data.Items[0])
	}
}

func TestDispatcher_ShouldDigestOrder(t *testing.T) {
	d := NewDispatcher(DigestConfig{
		Window: time.Second, MinEvents: 2, MaxGroups: 6,
		HFTOrderThreshold: 2, HFTHold: time.Minute,
	})
	meta := DispatchMeta{UserID: uuid.New(), ChatID: 1, Wallet: "0xabc"}
	order := Intent{Kind: "limit_placed", Wallet: "0xabc", Data: map[string]any{"coin": "BTC", "side": "BUY"}}
	fill := Intent{Kind: "position_opened", Wallet: "0xabc", Data: map[string]any{"coin": "BTC", "side": "BUY"}}
	start := time.Unix(4000, 0)

	if d.shouldDigestOrder(order, meta, start) {
		t.Fatal("first order must stay individual")
	}
	if d.shouldDigestOrder(order, meta, start.Add(time.Second)) {
		t.Fatal("second order must stay individual")
	}
	if !d.shouldDigestOrder(order, meta, start.Add(2*time.Second)) {
		t.Fatal("threshold-crossing order must digest")
	}
	if !d.shouldDigestOrder(order, meta, start.Add(30*time.Second)) {
		t.Fatal("order during HFT hold must digest")
	}
	if d.shouldDigestOrder(fill, meta, start.Add(30*time.Second)) {
		t.Fatal("fills must never digest")
	}
	if d.shouldDigestOrder(order, meta, start.Add(2*time.Minute)) {
		t.Fatal("order after hold expiry must stay individual")
	}
}
