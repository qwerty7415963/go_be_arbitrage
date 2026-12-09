package notify

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/telegram"
)

// DigestConfig controls the HFT order digest.
type DigestConfig struct {
	Window            time.Duration
	MinEvents         int
	MaxGroups         int
	HFTOrderThreshold int
	HFTHold           time.Duration
}

type digestKey struct {
	userID uuid.UUID
	chatID int64
	wallet string
}

type digestEntry struct {
	intent Intent
	meta   DispatchMeta
}

type digestBucket struct {
	key     digestKey
	first   time.Time
	entries []digestEntry
	seen    map[string]struct{}
}

// Digester buffers digestible intents per user/chat/wallet.
type Digester struct {
	window    time.Duration
	minEvents int
	maxGroups int

	mu      sync.Mutex
	buckets map[digestKey]*digestBucket
}

func NewDigester(window time.Duration, minEvents, maxGroups int) *Digester {
	if minEvents < 1 {
		minEvents = 1
	}
	if maxGroups < 1 {
		maxGroups = 6
	}
	return &Digester{
		window:    window,
		minEvents: minEvents,
		maxGroups: maxGroups,
		buckets:   map[digestKey]*digestBucket{},
	}
}

func (g *Digester) Enabled() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.window > 0
}

// UpdateWindow applies an admin window change; window <= 0 disables digest
// and drops buffered order events.
func (g *Digester) UpdateWindow(window time.Duration) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.window = window
	if window <= 0 {
		g.buckets = map[digestKey]*digestBucket{}
	}
}

func (g *Digester) MinEvents() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.minEvents
}

func (g *Digester) Add(intent Intent, meta DispatchMeta, now time.Time) {
	if g == nil {
		return
	}
	wallet := strings.ToLower(strings.TrimSpace(meta.Wallet))
	if wallet == "" {
		wallet = strings.ToLower(strings.TrimSpace(intent.Wallet))
	}
	key := digestKey{userID: meta.UserID, chatID: meta.ChatID, wallet: wallet}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.window <= 0 {
		return
	}
	bucket := g.buckets[key]
	if bucket == nil {
		bucket = &digestBucket{key: key, first: now, seen: map[string]struct{}{}}
		g.buckets[key] = bucket
	}
	if intent.DedupKey != "" {
		if _, ok := bucket.seen[intent.DedupKey]; ok {
			return
		}
		bucket.seen[intent.DedupKey] = struct{}{}
	}
	bucket.entries = append(bucket.entries, digestEntry{intent: intent, meta: meta})
}

func (g *Digester) FlushExpired(now time.Time) []*digestBucket {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.window <= 0 {
		return nil
	}
	out := []*digestBucket{}
	for key, bucket := range g.buckets {
		if len(bucket.entries) == 0 {
			delete(g.buckets, key)
			continue
		}
		if now.Sub(bucket.first) >= g.window {
			out = append(out, bucket)
			delete(g.buckets, key)
		}
	}
	sortBuckets(out)
	return out
}

func (g *Digester) Flush() []*digestBucket {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.window <= 0 {
		return nil
	}
	out := make([]*digestBucket, 0, len(g.buckets))
	for key, bucket := range g.buckets {
		if len(bucket.entries) > 0 {
			out = append(out, bucket)
		}
		delete(g.buckets, key)
	}
	sortBuckets(out)
	return out
}

func sortBuckets(buckets []*digestBucket) {
	sort.SliceStable(buckets, func(i, j int) bool {
		if !buckets[i].first.Equal(buckets[j].first) {
			return buckets[i].first.Before(buckets[j].first)
		}
		return buckets[i].key.wallet < buckets[j].key.wallet
	})
}

func (g *Digester) buildData(bucket *digestBucket) telegram.DigestData {
	g.mu.Lock()
	defer g.mu.Unlock()
	data := telegram.DigestData{
		WindowSeconds: int(g.window.Seconds()),
		Total:         len(bucket.entries),
	}
	if len(bucket.entries) == 0 {
		return data
	}
	first := bucket.entries[0]
	data.Wallet = strings.ToLower(strings.TrimSpace(first.meta.Wallet))
	if data.Wallet == "" {
		data.Wallet = strings.ToLower(strings.TrimSpace(first.intent.Wallet))
	}
	data.Link = first.meta.Link
	data.Group = first.meta.Group

	type groupKey struct {
		kind string
		coin string
		side string
	}
	index := map[groupKey]int{}
	for _, entry := range bucket.entries {
		kind := entry.intent.Kind
		coin := strings.ToUpper(strings.TrimSpace(digestString(entry.intent.Data["coin"])))
		side := strings.ToUpper(strings.TrimSpace(digestString(entry.intent.Data["side"])))
		key := groupKey{kind: kind, coin: coin, side: side}
		idx, ok := index[key]
		if !ok {
			idx = len(data.Items)
			index[key] = idx
			data.Items = append(data.Items, telegram.DigestItem{
				Kind: kind,
				Coin: coin,
				Side: side,
			})
		}
		data.Items[idx].Count++
		data.Items[idx].Size += toFloatAny(entry.intent.Data["size"])
		pnl := toFloatAny(entry.intent.Data["net"])
		if pnl == 0 {
			pnl = toFloatAny(entry.intent.Data["closed_pnl"])
		}
		if pnl == 0 {
			pnl = toFloatAny(entry.intent.Data["pnl"])
		}
		data.Items[idx].PnL += pnl
	}
	if len(data.Items) > g.maxGroups {
		data.More = len(data.Items) - g.maxGroups
		data.Items = data.Items[:g.maxGroups]
	}
	return data
}

func digestString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}
