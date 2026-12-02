package notify

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// CoalesceKey identifies a coalescing bucket.
type CoalesceKey struct {
	Wallet string
	Coin   string
	Dir    string
}

// Coalescer collapses Intents sharing (wallet, coin, dir) within a window.
type Coalescer struct {
	window   time.Duration
	maxFills int
	mu       sync.Mutex
	buckets  map[string][]*coalesceBucket
}

type coalesceBucket struct {
	key   CoalesceKey
	first time.Time
	items []Intent
}

func NewCoalescer(args ...interface{}) *Coalescer {
	w := 3 * time.Second
	maxF := 50
	for _, a := range args {
		switch v := a.(type) {
		case time.Duration:
			if v > 0 {
				w = v
			}
		case int:
			if v > 0 {
				maxF = v
			}
		}
	}
	return &Coalescer{window: w, maxFills: maxF, buckets: map[string][]*coalesceBucket{}}
}

func coalesceKeyOf(i Intent) CoalesceKey {
	wallet := i.Wallet
	coin := ""
	dir := ""
	if i.Data != nil {
		if v, ok := i.Data["coin"]; ok {
			coin = fmt.Sprintf("%v", v)
		}
		if v, ok := i.Data["dir"]; ok {
			dir = fmt.Sprintf("%v", v)
		}
		if dir == "" {
			if v, ok := i.Data["side"]; ok {
				dir = fmt.Sprintf("%v", v)
			}
		}
	}
	return CoalesceKey{Wallet: wallet, Coin: strings.ToUpper(strings.TrimSpace(coin)), Dir: strings.TrimSpace(dir)}
}

func (c *Coalescer) Add(i Intent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := coalesceKeyOf(i)
	bk := k.Wallet + "|" + k.Coin + "|" + k.Dir
	now := time.Now()
	bs := c.buckets[bk]
	// append to last bucket if still within window and under max
	if len(bs) > 0 {
		last := bs[len(bs)-1]
		if now.Sub(last.first) < c.window && len(last.items) < c.maxFills {
			last.items = append(last.items, i)
			return
		}
	}
	// new bucket (never drops old ones)
	c.buckets[bk] = append(bs, &coalesceBucket{key: k, first: now, items: []Intent{i}})
}

func (c *Coalescer) Flush() []Intent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []Intent{}
	for bk, bs := range c.buckets {
		for _, b := range bs {
			if len(b.items) == 0 {
				continue
			}
			out = append(out, coalesceItems(b.key, b.items))
		}
		delete(c.buckets, bk)
	}
	return out
}

func (c *Coalescer) FlushExpired(now time.Time) []Intent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []Intent{}
	for bk, bs := range c.buckets {
		remaining := []*coalesceBucket{}
		for _, b := range bs {
			if len(b.items) == 0 {
				continue
			}
			if now.Sub(b.first) >= c.window {
				out = append(out, coalesceItems(b.key, b.items))
			} else {
				remaining = append(remaining, b)
			}
		}
		if len(remaining) == 0 {
			delete(c.buckets, bk)
		} else {
			c.buckets[bk] = remaining
		}
	}
	return out
}

func coalesceItems(k CoalesceKey, items []Intent) Intent {
	// unchanged implementation
	if len(items) == 0 {
		return Intent{}
	}
	if len(items) == 1 {
		return items[0]
	}
	totalSize := 0.0
	weightedPrice := 0.0
	totalEntryNotional := 0.0
	entrySize := 0.0
	totalPnL := 0.0
	totalFees := 0.0
	var latestClose time.Time
	for _, it := range items {
		if t, ok := timeValue(it.Data["time"]); ok && t.After(latestClose) {
			latestClose = t
		}
		sz := toFloatAny(it.Data["size"])
		pr := toFloatAny(it.Data["price"])
		totalSize += sz
		weightedPrice += sz * pr
		if entry := toFloatAny(it.Data["entry"]); entry > 0 {
			totalEntryNotional += sz * entry
			entrySize += sz
		}
		totalPnL += toFloatAny(it.Data["closed_pnl"])
		if v := toFloatAny(it.Data["pnl"]); v != 0 && totalPnL == 0 {
			totalPnL += v
		}
		totalFees += toFloatAny(it.Data["fee"])
		if v := toFloatAny(it.Data["fees"]); v != 0 && totalFees == 0 {
			totalFees += v
		}
	}
	avgPrice := 0.0
	if totalSize != 0 {
		avgPrice = weightedPrice / totalSize
	}
	merged := items[0]
	if merged.Data == nil {
		merged.Data = map[string]any{}
	}
	merged.Data["size"] = totalSize
	merged.Data["price"] = avgPrice
	merged.Data["notional"] = weightedPrice
	merged.Data["exit"] = avgPrice
	merged.Data["closed_pnl"] = totalPnL
	merged.Data["pnl"] = totalPnL
	merged.Data["net"] = totalPnL - totalFees
	merged.Data["fee"] = totalFees
	merged.Data["fees"] = totalFees
	if !latestClose.IsZero() {
		merged.Data["time"] = latestClose
	}
	if entrySize > 0 {
		merged.Data["entry"] = totalEntryNotional / entrySize
	} else {
		delete(merged.Data, "entry")
	}
	merged.DedupKey = items[0].DedupKey
	return merged
}

func toFloatAny(v any) float64 {
	switch val := v.(type) {
	case float64:
		return val
	case float32:
		return float64(val)
	case int:
		return float64(val)
	case int64:
		return float64(val)
	case string:
		var f float64
		fmt.Sscanf(val, "%f", &f)
		return f
	}
	return 0
}
