package realtime

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/config"
	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/notify"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

// WatchedWalletProvider supplies notify-watched wallets.
type WatchedWalletProvider interface {
	WatchedWalletDetails(ctx context.Context) ([]notify.WatchedWalletDetail, error)
}

// CursorStore supplies durable notify fill cursors.
type CursorStore interface {
	GetNotifyFillCursor(ctx context.Context, venueID uuid.UUID, wallet string) (*notify.NotifyFillCursor, error)
	UpsertNotifyFillCursor(ctx context.Context, c *notify.NotifyFillCursor) error
}

// FillFetcher supplies exact fills for a wallet and time window.
type FillFetcher interface {
	FetchUserFillsDetailed(ctx context.Context, address string, startMs, endMs int64) ([]hyperliquid.Fill, bool, error)
}

// Dispatcher is the existing notify dispatcher.
type Dispatcher interface {
	Enqueue(ev trader.WalletEvent) bool
}

// PrioritySetter receives the priority wallet set.
type PrioritySetter interface {
	SetPriorityWallets(wallets []string)
}

// hint is a public-trade fill hint.
type hint struct {
	wallet   string
	venueID  uuid.UUID
	fill     hyperliquid.WSTradeFill
	side     string
	received time.Time
}

type fillBatch struct {
	wallet  string
	venueID uuid.UUID
	hints   []hint
}

// Matcher implements the public trades path.
type Matcher struct {
	cfg            config.RealtimeConfig
	hl             FillFetcher
	repo           *notify.Repository
	dispatcher     Dispatcher
	tracker        *Tracker
	prioritySetter PrioritySetter
	tradeStream    *hyperliquid.TradeStream

	mu      sync.Mutex
	watched map[string]uuid.UUID // wallet -> venue
	pending map[string]*fillBatch
	timers  map[string]*time.Timer
	jobs    chan *fillBatch

	restMu     sync.Mutex
	restTokens int
	restLast   time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewMatcher(cfg config.RealtimeConfig, hl FillFetcher, repo *notify.Repository, dispatcher Dispatcher, tracker *Tracker, prioritySetter PrioritySetter, tradeStream *hyperliquid.TradeStream) *Matcher {
	return &Matcher{
		cfg:            cfg,
		hl:             hl,
		repo:           repo,
		dispatcher:     dispatcher,
		tracker:        tracker,
		prioritySetter: prioritySetter,
		tradeStream:    tradeStream,
		watched:        map[string]uuid.UUID{},
		pending:        map[string]*fillBatch{},
		timers:         map[string]*time.Timer{},
		jobs:           make(chan *fillBatch, 10000),
		restTokens:     cfg.RestWeightBudget,
		restLast:       time.Now(),
	}
}

func (m *Matcher) Start(ctx context.Context) {
	m.ctx, m.cancel = context.WithCancel(ctx)
	if m.tracker != nil {
		m.tracker.SetEnabled(m.cfg.FillNotifyEnabled)
		m.tracker.SubscriptionWarn = m.cfg.WSSubscriptionWarn
		m.tracker.SubscriptionLimit = m.cfg.WSSubscriptionMax
	}
	for i := 0; i < m.cfg.RestConcurrency; i++ {
		m.wg.Add(1)
		go m.worker(m.ctx)
	}
	m.refreshWatched(m.ctx)
	m.backfillAll(m.ctx)
	m.wg.Add(1)
	go m.refreshLoop(m.ctx)
	m.wg.Add(1)
	go m.gapLoop(m.ctx)
}

func (m *Matcher) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}

func (m *Matcher) Submit(fills []hyperliquid.WSTradeFill) {
	if !m.cfg.FillNotifyEnabled {
		return
	}
	for _, f := range fills {
		buyer := normalizeAddr(f.Buyer)
		seller := normalizeAddr(f.Seller)
		if buyer != "" {
			m.enqueueHint(buyer, f, "BUY")
		}
		if seller != "" && seller != buyer {
			m.enqueueHint(seller, f, "SELL")
		}
	}
}

func (m *Matcher) enqueueHint(wallet string, f hyperliquid.WSTradeFill, side string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	venueID, ok := m.watched[wallet]
	if !ok {
		return
	}
	b := m.pending[wallet]
	if b == nil {
		b = &fillBatch{wallet: wallet, venueID: venueID}
		m.pending[wallet] = b
	}
	b.hints = append(b.hints, hint{wallet: wallet, venueID: venueID, fill: f, side: side, received: time.Now()})
	if len(b.hints) >= m.cfg.CoalesceMaxFills {
		m.flushLocked(wallet)
		return
	}
	if _, ok := m.timers[wallet]; !ok {
		wallet := wallet
		m.timers[wallet] = time.AfterFunc(m.cfg.CoalesceWindow, func() {
			m.mu.Lock()
			m.flushLocked(wallet)
			m.mu.Unlock()
		})
	}
}

func (m *Matcher) flushLocked(wallet string) {
	b := m.pending[wallet]
	if b == nil || len(b.hints) == 0 {
		delete(m.pending, wallet)
		if t, ok := m.timers[wallet]; ok {
			t.Stop()
			delete(m.timers, wallet)
		}
		return
	}
	delete(m.pending, wallet)
	if t, ok := m.timers[wallet]; ok {
		t.Stop()
		delete(m.timers, wallet)
	}
	select {
	case m.jobs <- b:
	default:
		log.Printf("realtime: job queue full, dropping batch for %s", wallet)
		if m.tracker != nil {
			m.tracker.mu.Lock()
			m.tracker.FillsEnrichmentDroppedTotal++
			m.tracker.mu.Unlock()
		}
	}
}

func (m *Matcher) worker(ctx context.Context) {
	defer m.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-m.jobs:
			m.processBatch(ctx, b)
		}
	}
}

func (m *Matcher) processBatch(ctx context.Context, b *fillBatch) {
	if m.tracker != nil {
		m.tracker.mu.Lock()
		m.tracker.RestQueueDepth++
		m.tracker.mu.Unlock()
	}
	defer func() {
		if m.tracker != nil {
			m.tracker.mu.Lock()
			if m.tracker.RestQueueDepth > 0 {
				m.tracker.RestQueueDepth--
			}
			m.tracker.mu.Unlock()
		}
	}()

	if len(b.hints) == 0 || m.hl == nil || m.dispatcher == nil {
		return
	}
	minTime := b.hints[0].fill.Time
	maxTime := b.hints[0].fill.Time
	for _, h := range b.hints[1:] {
		if h.fill.Time.Before(minTime) {
			minTime = h.fill.Time
		}
		if h.fill.Time.After(maxTime) {
			maxTime = h.fill.Time
		}
	}
	start := minTime.Add(-m.cfg.FillRestOverlap)
	end := maxTime.Add(m.cfg.FillRestOverlap)
	m.consumeWeight(20 + len(b.hints))
	fills, _, err := m.hl.FetchUserFillsDetailed(ctx, b.wallet, start.UnixMilli(), end.UnixMilli())
	if err != nil {
		log.Printf("realtime: REST enrich failed for %s: %v", b.wallet, err)
		if m.tracker != nil {
			m.tracker.mu.Lock()
			m.tracker.Rest429Total++
			m.tracker.mu.Unlock()
		}
		return
	}
	hintTids := map[int64]bool{}
	for _, h := range b.hints {
		hintTids[h.fill.Tid] = true
	}
	for _, f := range fills {
		if !hintTids[f.Tid] {
			continue
		}
		dto := trader.FillDTO{
			Coin:          f.Coin,
			Side:          sideFromFill(f),
			Dir:           f.Dir,
			Size:          parseFloat(f.Sz),
			Price:         parseFloat(f.Px),
			ClosedPnl:     parseFloat(f.ClosedPnl),
			Fee:           parseFloat(f.Fee),
			Time:          time.UnixMilli(f.Time).UTC(),
			Tid:           f.Tid,
			Oid:           f.Oid,
			Crossed:       f.Crossed,
			StartPosition: f.StartPosition,
		}
		ev := trader.WalletEvent{
			Type:   trader.EvtFillCreated,
			Wallet: b.wallet,
			Data:   dto,
			At:     dto.Time,
		}
		ok := m.dispatcher.Enqueue(ev)
		if m.tracker != nil {
			m.tracker.mu.Lock()
			m.tracker.FillsMatchedTotal++
			m.tracker.FillsEnrichedTotal++
			if !ok {
				m.tracker.FillsDedupedTotal++
			}
			m.tracker.mu.Unlock()
		}
	}
	if m.tracker != nil {
		now := time.Now()
		m.tracker.mu.Lock()
		m.tracker.LastFillProcessedAt = &now
		m.tracker.mu.Unlock()
	}
	// advance cursor
	c, err := m.repo.GetNotifyFillCursor(ctx, b.venueID, b.wallet)
	if err != nil {
		return
	}
	maxT := maxHintTime(b.hints)
	maxCoin := b.hints[0].fill.Coin
	maxTid := b.hints[0].fill.Tid
	for _, h := range b.hints[1:] {
		if h.fill.Time.After(maxT) {
			maxT = h.fill.Time
			maxCoin = h.fill.Coin
			maxTid = h.fill.Tid
		} else if h.fill.Time.Equal(maxT) && h.fill.Tid > maxTid {
			maxTid = h.fill.Tid
			maxCoin = h.fill.Coin
		}
	}
	if c == nil {
		c = &notify.NotifyFillCursor{VenueID: b.venueID, WalletAddress: b.wallet}
	}
	tt := maxT.UTC()
	c.LastTradeTime = &tt
	cn := maxCoin
	c.LastCoin = &cn
	tid := maxTid
	c.LastTid = &tid
	_ = m.repo.UpsertNotifyFillCursor(ctx, c)
}

func (m *Matcher) refreshWatched(ctx context.Context) {
	details, err := m.repo.WatchedWalletDetails(ctx)
	if err != nil {
		log.Printf("realtime: watched wallets: %v", err)
		return
	}
	watched := map[string]uuid.UUID{}
	ws := make([]WatchedWallet, 0, len(details))
	for _, d := range details {
		wallet := normalizeAddr(d.WalletAddress)
		if wallet == "" {
			continue
		}
		watched[wallet] = d.VenueID
		ws = append(ws, WatchedWallet{
			VenueID:         d.VenueID.String(),
			WalletAddress:   wallet,
			HasGroupAlert:   d.HasGroupAlert,
			FollowCreatedAt: d.FollowCreatedAt,
			GroupAddedAt:    d.GroupAddedAt,
		})
	}
	priority := SelectPriorityWallets(ws, m.cfg.PriorityWallets)
	m.mu.Lock()
	m.watched = watched
	m.mu.Unlock()
	if m.prioritySetter != nil {
		m.prioritySetter.SetPriorityWallets(priority)
	}
	if m.tracker != nil {
		coinSubs := 0
		failedCoins := []string{}
		if m.tradeStream != nil {
			coinSubs = int(m.tradeStream.Stats().Subscribed)
			failedCoins = m.tradeStream.FailedCoins()
		}
		m.tracker.mu.Lock()
		m.tracker.NotifyWatchedWallets = len(watched)
		m.tracker.PriorityWallets = len(priority)
		m.tracker.PrioritySubs = len(priority) * 2
		m.tracker.CoinSubscriptions = coinSubs
		m.tracker.TotalSubscriptions = coinSubs + len(priority)*2
		m.tracker.FailedCoinSubscriptions = failedCoins
		m.tracker.mu.Unlock()
	}
}

func (m *Matcher) refreshLoop(ctx context.Context) {
	defer m.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.refreshWatched(ctx)
		}
	}
}

func (m *Matcher) backfillAll(ctx context.Context) {
	m.mu.Lock()
	watched := make(map[string]uuid.UUID, len(m.watched))
	for k, v := range m.watched {
		watched[k] = v
	}
	m.mu.Unlock()
	for wallet, venueID := range watched {
		m.backfillWallet(ctx, wallet, venueID)
	}
	if m.tracker != nil {
		m.tracker.mu.Lock()
		m.tracker.GapBackfillsTotal++
		m.tracker.mu.Unlock()
	}
}

func (m *Matcher) backfillWallet(ctx context.Context, wallet string, venueID uuid.UUID) {
	c, err := m.repo.GetNotifyFillCursor(ctx, venueID, wallet)
	if err != nil {
		return
	}
	now := time.Now()
	start := now.Add(-m.cfg.GapLookback)
	if c != nil && c.LastTradeTime != nil {
		start = c.LastTradeTime.Add(-m.cfg.FillRestOverlap)
	}
	fills, _, err := m.hl.FetchUserFillsDetailed(ctx, wallet, start.UnixMilli(), now.UnixMilli())
	if err != nil {
		if m.tracker != nil {
			m.tracker.mu.Lock()
			m.tracker.GapBackfillFailuresTotal++
			m.tracker.mu.Unlock()
		}
		return
	}
	for _, f := range fills {
		if c != nil && c.LastTradeTime != nil {
			lastMs := c.LastTradeTime.UTC().UnixMilli()
			if f.Time < lastMs {
				continue
			}
			if f.Time == lastMs && c.LastTid != nil && f.Tid <= *c.LastTid {
				continue
			}
		}
		dto := trader.FillDTO{
			Coin:          f.Coin,
			Side:          sideFromFill(f),
			Dir:           f.Dir,
			Size:          parseFloat(f.Sz),
			Price:         parseFloat(f.Px),
			ClosedPnl:     parseFloat(f.ClosedPnl),
			Fee:           parseFloat(f.Fee),
			Time:          time.UnixMilli(f.Time).UTC(),
			Tid:           f.Tid,
			Oid:           f.Oid,
			Crossed:       f.Crossed,
			StartPosition: f.StartPosition,
		}
		ev := trader.WalletEvent{Type: trader.EvtFillCreated, Wallet: wallet, Data: dto, At: dto.Time}
		m.dispatcher.Enqueue(ev)
	}
	// advance cursor to max
	if len(fills) > 0 {
		maxTime := fills[0].Time
		maxCoin := fills[0].Coin
		maxTid := fills[0].Tid
		for _, f := range fills[1:] {
			if f.Time > maxTime || (f.Time == maxTime && f.Tid > maxTid) {
				maxTime = f.Time
				maxCoin = f.Coin
				maxTid = f.Tid
			}
		}
		if c == nil {
			c = &notify.NotifyFillCursor{VenueID: venueID, WalletAddress: wallet}
		}
		tt := time.UnixMilli(maxTime).UTC()
		c.LastTradeTime = &tt
		cn := maxCoin
		c.LastCoin = &cn
		tid := maxTid
		c.LastTid = &tid
		_ = m.repo.UpsertNotifyFillCursor(m.ctx, c)
	}
}

func (m *Matcher) gapLoop(ctx context.Context) {
	defer m.wg.Done()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.backfillAll(ctx)
		}
	}
}

func (m *Matcher) consumeWeight(w int) {
	m.restMu.Lock()
	defer m.restMu.Unlock()
	for {
		now := time.Now()
		if now.Sub(m.restLast) >= time.Minute {
			m.restTokens = m.cfg.RestWeightBudget
			m.restLast = now
		} else {
			add := int(now.Sub(m.restLast).Minutes() * float64(m.cfg.RestWeightBudget))
			if add > 0 {
				m.restTokens += add
				if m.restTokens > m.cfg.RestWeightBudget {
					m.restTokens = m.cfg.RestWeightBudget
				}
				m.restLast = now
			}
		}
		if m.restTokens >= w {
			m.restTokens -= w
			if m.tracker != nil {
				m.tracker.mu.Lock()
				m.tracker.RestWeightUsed1m = m.cfg.RestWeightBudget - m.restTokens
				m.tracker.mu.Unlock()
			}
			return
		}
		wait := time.Minute - now.Sub(m.restLast)
		if wait < time.Second {
			wait = time.Second
		}
		m.restMu.Unlock()
		time.Sleep(wait)
		m.restMu.Lock()
	}
}

func normalizeAddr(s string) string {
	return stringsLower(strings.TrimSpace(s))
}

func sideFromFill(f hyperliquid.Fill) string {
	if f.Side == "B" {
		return "BUY"
	}
	return "SELL"
}

func parseFloat(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%f", &f)
	return f
}

func maxHintTime(hs []hint) time.Time {
	if len(hs) == 0 {
		return time.Now()
	}
	mx := hs[0].fill.Time
	for _, h := range hs[1:] {
		if h.fill.Time.After(mx) {
			mx = h.fill.Time
		}
	}
	return mx
}

func stringsLower(s string) string {
	out := []byte(s)
	for i := range out {
		if out[i] >= 'A' && out[i] <= 'Z' {
			out[i] += 32
		}
	}
	return string(out)
}

func (m *Matcher) RealtimeStatus() Status {
	if m.tracker != nil {
		return m.tracker.RealtimeStatus()
	}
	return Status{}
}
