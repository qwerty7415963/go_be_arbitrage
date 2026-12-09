package notify

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/telegram"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

type DispatchMeta struct {
	UserID uuid.UUID
	ChatID int64
	Locale telegram.Locale
	Group  string
	Who    string
	Link   string
	Wallet string
}

type CloseDurationProvider interface {
	CloseDurationForFill(wallet string, fill trader.FillDTO) (int64, bool)
}

type Dispatcher struct {
	repo              *Repository
	coalescer         *Coalescer
	digester          *Digester
	hftOrderThreshold int
	hftHold           time.Duration
	appPublicURL      string
	events            chan trader.WalletEvent
	durationProvider  CloseDurationProvider
	fillHandler       func(context.Context, Intent)
	mu                sync.Mutex

	// liquidation hysteresis state keyed by wallet|coin|side.
	liqMu    sync.Mutex
	liqArmed map[string]bool
	liqGen   map[string]int

	hftMu     sync.Mutex
	hftOrders map[string]*hftOrderWindow
}

type hftOrderWindow struct {
	start time.Time
	count int
	until time.Time
}

func NewDispatcher(args ...interface{}) *Dispatcher {
	d := &Dispatcher{
		coalescer:         NewCoalescer(3 * time.Second),
		digester:          NewDigester(0, 2, 6),
		appPublicURL:      "http://localhost:3000",
		events:            make(chan trader.WalletEvent, 1024),
		hftOrderThreshold: 20,
		hftHold:           5 * time.Minute,
	}
	for _, a := range args {
		switch v := a.(type) {
		case *Repository:
			d.repo = v
		case Repository:
			d.repo = &v
		case string:
			if d.appPublicURL == "http://localhost:3000" {
				d.appPublicURL = v
			}
		case time.Duration:
			if v > 0 {
				d.coalescer = NewCoalescer(v)
			}
		case DigestConfig:
			d.digester = NewDigester(v.Window, v.MinEvents, v.MaxGroups)
			if v.HFTOrderThreshold > 0 {
				d.hftOrderThreshold = v.HFTOrderThreshold
			}
			if v.HFTHold > 0 {
				d.hftHold = v.HFTHold
			}
		case *telegram.Service:
			// no-op; service used for config only
		case CloseDurationProvider:
			d.durationProvider = v
		}
	}
	return d
}

func (d *Dispatcher) Enqueue(ev trader.WalletEvent) bool {
	if d == nil {
		return false
	}
	select {
	case d.events <- ev:
		return true
	default:
		return false
	}
}

func (d *Dispatcher) Start(ctx context.Context) {
	if d == nil {
		return
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// flush remaining
			_ = d.Flush(ctx)
			return
		case ev := <-d.events:
			_ = d.HandleEvent(ctx, ev)
		case <-ticker.C:
			for _, ci := range d.coalescer.FlushExpired(time.Now()) {
				_ = d.dispatchCoalesced(ctx, ci)
			}
			d.flushDigests(ctx, false)
		}
	}
}

// SetFillHandler registers the copy-trade ingest hook, invoked once per
// mapped position_opened / position_closed intent (contract §4.1).
func (d *Dispatcher) SetFillHandler(h func(context.Context, Intent)) {
	if d == nil {
		return
	}
	d.fillHandler = h
}

func (d *Dispatcher) HandleEvent(ctx context.Context, ev trader.WalletEvent) error {
	if d == nil {
		return nil
	}
	for _, intent := range MapWalletEvents(ev) {
		if intent.Kind == "liquidation_warning" {
			admitted, adjusted := d.admitLiquidation(intent)
			if !admitted {
				continue
			}
			intent = adjusted
		}
		if d.fillHandler != nil && (intent.Kind == "position_opened" || intent.Kind == "position_closed") {
			d.fillHandler(ctx, intent)
		}
		d.coalescer.Add(intent)
	}
	for _, ci := range d.coalescer.FlushExpired(time.Now()) {
		_ = d.dispatchCoalesced(ctx, ci)
	}
	return nil
}

func (d *Dispatcher) Flush(ctx context.Context) error {
	if d == nil {
		return nil
	}
	for _, ci := range d.coalescer.Flush() {
		_ = d.dispatchCoalesced(ctx, ci)
	}
	d.flushDigests(ctx, true)
	return nil
}

// admitLiquidation applies the <=5% warning threshold and >10% re-arm
// hysteresis. The first approach keeps the contract dedup key; later
// approaches (after re-arm) get a generation suffix so they can enqueue again.
func (d *Dispatcher) admitLiquidation(intent Intent) (bool, Intent) {
	dist := toFloat(intent.Data["distance"])
	coin, _ := intent.Data["coin"].(string)
	side, _ := intent.Data["side"].(string)
	key := strings.ToLower(strings.TrimSpace(intent.Wallet)) + "|" + coin + "|" + side

	d.liqMu.Lock()
	defer d.liqMu.Unlock()
	if d.liqArmed == nil {
		d.liqArmed = map[string]bool{}
		d.liqGen = map[string]int{}
	}
	if dist > 10.0 {
		d.liqArmed[key] = true
		return false, Intent{}
	}
	if dist > 5.0 {
		return false, Intent{}
	}
	armed, ok := d.liqArmed[key]
	if ok && !armed {
		return false, Intent{}
	}
	gen := d.liqGen[key]
	d.liqArmed[key] = false
	d.liqGen[key] = gen + 1
	adjusted := intent
	if gen > 0 {
		adjusted.DedupKey = fmt.Sprintf("%s:g%d", intent.DedupKey, gen)
	}
	return true, adjusted
}

func (d *Dispatcher) Dispatch(ctx context.Context, intent Intent, meta DispatchMeta) error {
	if d == nil {
		return nil
	}
	prefUser := meta.UserID
	if prefUser == uuid.Nil {
		prefUser = intent.UserID
	}
	if prefUser != uuid.Nil && d.repo != nil {
		if cat := PreferenceCategory(intent.Kind); cat != "" {
			prefs, err := d.repo.NotificationPreferences(ctx, prefUser)
			if err == nil && !prefs.Enabled(cat) {
				return nil
			}
		}
	}
	if meta.UserID != uuid.Nil {
		if intent.UserID == uuid.Nil {
			intent.UserID = meta.UserID
		}
		intent.DedupKey = perUserDedupKey(meta.UserID, intent.DedupKey)
	}
	if intent.DedupKey != "" && d.repo != nil {
		exists, err := d.repo.HasDedupKey(ctx, intent.DedupKey)
		if err == nil && exists {
			return nil
		}
	}
	d.enrichCloseDuration(&intent)
	now := time.Now()
	if d.shouldDigestOrder(intent, meta, now) {
		d.digester.Add(intent, meta, now)
		return nil
	}
	return d.dispatchNow(ctx, intent, meta)
}

// shouldDigestOrder routes only order-lifecycle events of wallets that exceed
// the HFT order rate into the order digest. Fills always dispatch individually.
// ApplyDigestSettings applies admin-configurable HFT digest settings at runtime.
func (d *Dispatcher) ApplyDigestSettings(window time.Duration, hftOrderThreshold int, hftHold time.Duration) {
	if d == nil {
		return
	}
	if d.digester == nil {
		d.digester = NewDigester(window, 2, 6)
	} else {
		d.digester.UpdateWindow(window)
	}
	d.hftMu.Lock()
	if hftOrderThreshold > 0 {
		d.hftOrderThreshold = hftOrderThreshold
	}
	if hftHold > 0 {
		d.hftHold = hftHold
	}
	d.hftMu.Unlock()
}

func (d *Dispatcher) shouldDigestOrder(intent Intent, meta DispatchMeta, now time.Time) bool {
	if d == nil || d.digester == nil || !d.digester.Enabled() {
		return false
	}
	if !isOrderLifecycleKind(intent.Kind) {
		return false
	}
	wallet := meta.Wallet
	if wallet == "" {
		wallet = intent.Wallet
	}
	wallet = stringsLower(strings.TrimSpace(wallet))
	if wallet == "" {
		return false
	}

	d.hftMu.Lock()
	defer d.hftMu.Unlock()
	if d.hftOrders == nil {
		d.hftOrders = map[string]*hftOrderWindow{}
	}
	window := d.hftOrders[wallet]
	if window == nil {
		window = &hftOrderWindow{start: now}
		d.hftOrders[wallet] = window
	}
	if now.Sub(window.start) >= time.Minute {
		window.start = now
		window.count = 0
	}
	window.count++
	if d.hftOrderThreshold > 0 && window.count > d.hftOrderThreshold {
		window.until = now.Add(d.hftHold)
	}
	return now.Before(window.until)
}

func isOrderLifecycleKind(kind string) bool {
	switch kind {
	case "limit_placed", "close_limit_placed", "order_canceled", "tp_placed", "sl_placed":
		return true
	}
	return false
}

func (d *Dispatcher) dispatchNow(ctx context.Context, intent Intent, meta DispatchMeta) error {
	if d == nil {
		return nil
	}
	if intent.DedupKey != "" && d.repo != nil {
		exists, err := d.repo.HasDedupKey(ctx, intent.DedupKey)
		if err == nil && exists {
			return nil
		}
	}
	wallet := intent.Wallet
	if meta.Wallet != "" {
		wallet = meta.Wallet
	}
	if wallet == "" {
		wallet = stringsLower(intent.Wallet)
	}
	locale := meta.Locale
	if !locale.IsValid() {
		locale = telegram.LocaleVI
	}
	group := meta.Group
	who := meta.Who
	if who == "" {
		who = wallet
	}
	link := meta.Link
	if link == "" && d.appPublicURL != "" {
		link = fmt.Sprintf("%s/%s/traders/%s", d.appPublicURL, string(locale), wallet)
	}
	data := map[string]any{}
	for k, v := range intent.Data {
		data[k] = v
	}
	data["group"] = group
	data["who"] = who
	data["wallet"] = wallet
	data["link"] = link

	body := telegram.RenderMessage(intent.Kind, locale, data)

	row := &OutboxRow{
		UserID:   meta.UserID,
		ChatID:   meta.ChatID,
		DedupKey: nil,
		Body:     body,
		Attempts: 0,
	}
	if intent.DedupKey != "" {
		k := intent.DedupKey
		row.DedupKey = &k
	}
	if d.repo != nil {
		_, err := d.repo.InsertOutbox(ctx, row)
		if err != nil {
			slog.Warn("notify: outbox insert failed",
				"user_id", meta.UserID,
				"chat_id", meta.ChatID,
				"kind", intent.Kind,
				"wallet", wallet,
				"err", err)
		}
		return err
	}
	return nil
}

func (d *Dispatcher) flushDigests(ctx context.Context, all bool) {
	if d == nil || d.digester == nil {
		return
	}
	var buckets []*digestBucket
	if all {
		buckets = d.digester.Flush()
	} else {
		buckets = d.digester.FlushExpired(time.Now())
	}
	minEvents := d.digester.MinEvents()
	for _, bucket := range buckets {
		if len(bucket.entries) <= minEvents {
			for _, entry := range bucket.entries {
				_ = d.dispatchNow(ctx, entry.intent, entry.meta)
			}
			continue
		}
		if err := d.dispatchDigest(ctx, bucket); err != nil {
			slog.Warn("notify: digest insert failed",
				"wallet", bucket.key.wallet,
				"user_id", bucket.key.userID,
				"err", err)
		}
	}
}

func (d *Dispatcher) dispatchDigest(ctx context.Context, bucket *digestBucket) error {
	if d == nil || d.digester == nil || bucket == nil || len(bucket.entries) == 0 {
		return nil
	}
	first := bucket.entries[0]
	data := d.digester.buildData(bucket)
	locale := first.meta.Locale
	if !locale.IsValid() {
		locale = telegram.LocaleVI
	}
	if data.Link == "" && d.appPublicURL != "" {
		data.Link = fmt.Sprintf("%s/%s/traders/%s", d.appPublicURL, string(locale), data.Wallet)
	}
	body := telegram.RenderDigest(locale, data)
	if body == "" {
		for _, entry := range bucket.entries {
			_ = d.dispatchNow(ctx, entry.intent, entry.meta)
		}
		return nil
	}

	var dedupKey *string
	if first.meta.UserID != uuid.Nil {
		key := fmt.Sprintf("user:%s:digest:%s:%d", first.meta.UserID, data.Wallet, bucket.first.Unix())
		if d.repo != nil {
			exists, err := d.repo.HasDedupKey(ctx, key)
			if err == nil && exists {
				return nil
			}
		}
		dedupKey = &key
	}

	row := &OutboxRow{
		UserID:   first.meta.UserID,
		ChatID:   first.meta.ChatID,
		DedupKey: dedupKey,
		Body:     body,
		Attempts: 0,
	}
	if d.repo != nil {
		_, err := d.repo.InsertOutbox(ctx, row)
		return err
	}
	return nil
}

func (d *Dispatcher) enrichCloseDuration(intent *Intent) {
	if d == nil || d.durationProvider == nil || intent == nil || intent.Data == nil {
		return
	}
	if intent.Kind != "position_closed" {
		return
	}
	if _, ok := intent.Data["duration"]; ok {
		return
	}
	coin, _ := intent.Data["coin"].(string)
	if coin == "" {
		return
	}
	closeTime, ok := timeValue(intent.Data["time"])
	if !ok {
		return
	}
	dir, _ := intent.Data["dir"].(string)
	startPosition, _ := intent.Data["start_position"].(string)
	fill := trader.FillDTO{
		Coin:          coin,
		Dir:           dir,
		Time:          closeTime,
		StartPosition: startPosition,
	}
	if sec, ok := d.durationProvider.CloseDurationForFill(intent.Wallet, fill); ok {
		intent.Data["duration"] = sec
	}
}

func timeValue(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case *time.Time:
		if x != nil {
			return *x, true
		}
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (d *Dispatcher) dispatchCoalesced(ctx context.Context, intent Intent) error {
	if d == nil || d.repo == nil {
		return nil
	}
	targets, err := d.repo.TargetsForWallet(ctx, intent.Wallet)
	if err != nil {
		slog.Warn("notify: resolve targets failed", "wallet", intent.Wallet, "err", err)
		return err
	}
	for _, t := range targets {
		meta := DispatchMeta{
			UserID: t.UserID,
			ChatID: t.ChatID,
			Locale: t.Locale,
			Group:  t.GroupName,
			Who:    t.Who,
			Wallet: t.Wallet,
		}
		_ = d.Dispatch(ctx, intent, meta)
	}
	return nil
}

func perUserDedupKey(userID uuid.UUID, key string) string {
	if strings.TrimSpace(key) == "" {
		return key
	}
	if strings.HasPrefix(key, "user:") {
		rest := key[len("user:"):]
		if idx := strings.Index(rest, ":"); idx >= 0 {
			rest = rest[idx+1:]
			return fmt.Sprintf("user:%s:%s", userID, rest)
		}
	}
	return fmt.Sprintf("user:%s:%s", userID, key)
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
