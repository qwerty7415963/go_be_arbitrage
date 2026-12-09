package trader

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// ErrWalletNotPriority is returned by Retain when the wallet is not yet in
// the realtime priority set; callers may retry on the next reconcile.
var ErrWalletNotPriority = errors.New("wallet is not in the realtime priority set")

// ConnectionState is the per-wallet reconnect state machine
// (LIVE-CONTRACT v1.2 A2), surfaced to FE via wallet.connection.updated.
// Never display non-LIVE data with a LIVE badge.
type ConnectionState string

const (
	ConnDisconnected ConnectionState = "DISCONNECTED"
	ConnReconnect    ConnectionState = "RECONNECT"
	ConnResync       ConnectionState = "RESYNC"
	ConnReconcile    ConnectionState = "RECONCILE"
	ConnLive         ConnectionState = "LIVE"
	ConnFailed       ConnectionState = "FAILED"
)

// Wallet event envelope types (contract §2: normalized backend WS events).
const (
	EvtPositionUpdated   = "wallet.position.updated"
	EvtFillCreated       = "wallet.fill.created"
	EvtFundingCreated    = "wallet.funding.created"
	EvtOrderUpdated      = "wallet.order.updated"
	EvtOrderCreated      = "wallet.order.created"
	EvtActivityCreated   = "wallet.activity.created"
	EvtTransferCreated   = "wallet.transfer.created"
	EvtStateUpdated      = "wallet.state.updated"
	EvtConnectionUpdated = "wallet.connection.updated"
)

// OrderCreatedPayload is the wallet.order.created data (SIDEBAR-3EVENTS D2):
// OrderDTO fields flattened + status:"open" for sidebar limit rows
// (coin, oid, status open, side, limit_px, size/orig_size, timestamp).
type OrderCreatedPayload struct {
	OrderDTO
	Status string `json:"status"`
}

// toOrderCreatedPayload wraps an open order with status open.
func toOrderCreatedPayload(o OrderDTO) OrderCreatedPayload {
	return OrderCreatedPayload{OrderDTO: o, Status: "open"}
}

// WalletEvent is the wallet.* envelope sent to browser subscribers.
type WalletEvent struct {
	Type   string          `json:"type"`
	Wallet string          `json:"wallet"`
	UserID uuid.UUID       `json:"user_id,omitempty"`
	Data   any             `json:"data,omitempty"`
	At     time.Time       `json:"at"`
	State  ConnectionState `json:"state,omitempty"`
}

// WalletSnapshot is the in-memory per-wallet snapshot (contract §2):
// recent fills buffer, funding buffer, last order states.
type WalletSnapshot struct {
	Fills    []FillDTO
	Fundings []hyperliquid.FundingPayment
	Orders   map[int64]OrderDTO
	AsOf     time.Time
}

// UpstreamSubscriptions counts the 4-feed subscribe set (observability +
// conformance: 10+ subscribers ⇒ exactly 1 upstream watcher).
type UpstreamStats struct {
	Watchers               int
	UpstreamSubscribes     int64
	Resyncs                int64
	ObserverDropped        int64
	PositionRefreshes      int64
	PositionRefreshDropped int64
	PositionRefreshErrors  int64
}

// UpstreamDialer subscribes the 4 per-wallet feeds. Production dials
// wss://api.hyperliquid.xyz/ws and multiplexes; tests inject a fake.
// Nil means REST-resync only (state machine still runs; streaming events are
// no-ops until a dialer is attached).
type UpstreamDialer interface {
	Subscribe(ctx context.Context, addr string) error
	Unsubscribe(addr string) error
}

// nilUpstream is the default no-op dialer (REST-resync only).
type nilUpstream struct{}

func (nilUpstream) Subscribe(context.Context, string) error { return nil }
func (nilUpstream) Unsubscribe(string) error                { return nil }

// PositionSnapshotProvider builds a full position snapshot DTO for a wallet.
type PositionSnapshotProvider func(ctx context.Context, wallet string) (*PositionSnapshotDTO, error)

// activityProvider is the seam for server-side bootstrap (trades); *Service
// satisfies it. Tests may inject a fake.
type activityProvider interface {
	Activity(ctx context.Context, venueCode, rawAddr string, q ActivityQuery) (*ActivityPage, error)
}

// WalletWatcher is one per-watched-address upstream subscription set,
// refcounted by browser subscribers. Positions have no WS stream → served by
// §1.1 REST (short TTL), NOT by the watcher; the watcher emits
// wallet.position.updated on REST bootstrap/resync only.
type WalletWatcher struct {
	addr string
	mu   sync.Mutex
	// browserRefs mirrors hub subscriber count; retained is non-browser refcount.
	browserRefs  int
	retained     int
	bootstrapped bool
	state        ConnectionState
	snapshot     WalletSnapshot
	// upstreamSubscribeCalls counts Subscribe calls for this watcher
	// (conformance: exactly 1 per watcher lifetime regardless of subs).
	upstreamSubscribeCalls int
	upstreamUserSubscribed bool
	tornDown               bool
	stopCh                 chan struct{}

	// Position refresh machinery (contract v2.3).
	positionTimer      *time.Timer
	positionPending    bool
	positionRefreshing bool
	lastPositionDTO    *PositionSnapshotDTO

	// Channel subscription (contract v3.0).
	channels   map[string]bool
	droppedSeq int64
}

// WatcherManager owns one WalletWatcher per watched address (refcounted) +
// the shared upstream WS connection management + concurrency gate.
type WatcherManager struct {
	mu       sync.Mutex
	hub      *ActivityHub
	live     OnDemandClient
	upstream UpstreamDialer
	watchers map[string]*WalletWatcher
	// gate bounds concurrent RESYNCs (REST bootstrap) – contract concurrency
	// gate, default 4 (same as the interactive client).
	gate chan struct{}
	// stats for conformance (10+ subs → 1 upstream watcher).
	upstreamSubscribes int64
	resyncs            int64

	// Position snapshot provider (contract v2.3).
	positionProvider PositionSnapshotProvider

	// Service for server-side bootstrap (trades) (contract v3.0).
	service activityProvider

	// position refresh counters.
	positionRefreshes      int64
	positionRefreshDropped int64
	positionRefreshErrors  int64

	// observer fan-out (buffered, non-blocking).
	observerMu   sync.Mutex
	observers    []func(WalletEvent)
	observerCh   chan WalletEvent
	observerDrop int64

	// priority wallets use user-specific WS feeds; all others use public path.
	priority map[string]bool

	// W6: user-specific subscription cap across watchers (priority exempt).
	userSubCap int
	userSubs   int
	// upstreamRefs tracks per-wallet upstream subscription ownership so a
	// stale-generation compensation cannot unsubscribe a replacement watcher
	// (R2).
	upstreamRefs map[string]int

	// W2: shared bootstrap cache (fills/orders/funding) for RESYNC.
	cache          *OnDemandCache
	bootstrapTTL   time.Duration
	cacheMaxWallet int
}

// NewWatcherManager builds the per-address watcher set. hub must be non-nil
// (browser transport); live may be nil (RESYNC degrades to empty snapshot).
// upstream may be nil (REST-resync only). gateSize <= 0 selects 4.
func NewWatcherManager(hub *ActivityHub, live OnDemandClient, upstream UpstreamDialer, gateSize int) *WatcherManager {
	if hub == nil {
		hub = NewActivityHub()
	}
	if upstream == nil {
		upstream = nilUpstream{}
	}
	if gateSize <= 0 {
		gateSize = 4
	}
	m := &WatcherManager{
		hub: hub, live: live, upstream: upstream,
		watchers:       map[string]*WalletWatcher{},
		gate:           make(chan struct{}, gateSize),
		observerCh:     make(chan WalletEvent, 1024),
		priority:       map[string]bool{},
		userSubCap:     defaultWSMaxUserSubs,
		bootstrapTTL:   LiveCacheTTL,
		cacheMaxWallet: defaultCacheMaxWallets,
		upstreamRefs:   map[string]int{},
	}
	go m.runObserver()
	return m
}

// WithPositionProvider attaches the position snapshot provider.
func (m *WatcherManager) WithPositionProvider(p PositionSnapshotProvider) *WatcherManager {
	if m == nil {
		return m
	}
	m.mu.Lock()
	m.positionProvider = p
	m.mu.Unlock()
	return m
}

// WithService attaches the trader service for server-side bootstrap (trades).
func (m *WatcherManager) WithService(s activityProvider) *WatcherManager {
	if m == nil {
		return m
	}
	m.mu.Lock()
	m.service = s
	m.mu.Unlock()
	return m
}

const defaultWSMaxUserSubs = 50

// WithBootstrapCache attaches the shared on-demand cache used by RESYNC for
// fills/orders/funding (contract hl-rate-budget v1.0 W2/W6).
func (m *WatcherManager) WithBootstrapCache(c *OnDemandCache, ttl time.Duration, maxWallets int) *WatcherManager {
	if m == nil {
		return m
	}
	m.mu.Lock()
	m.cache = c
	if ttl > 0 {
		m.bootstrapTTL = ttl
	}
	if maxWallets > 0 {
		m.cacheMaxWallet = maxWallets
	}
	m.mu.Unlock()
	return m
}

// WithUserSubCap bounds non-priority user WS subscriptions; priority wallets
// are always eligible (contract §4 HL_WS_MAX_USER_SUBS).
func (m *WatcherManager) WithUserSubCap(n int) *WatcherManager {
	if m == nil {
		return m
	}
	m.mu.Lock()
	if n >= 0 {
		m.userSubCap = n
	}
	m.mu.Unlock()
	return m
}

// SetPriorityWallets sets wallets allowed to use user-specific WS feeds.
func (m *WatcherManager) SetPriorityWallets(wallets []string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.priority = map[string]bool{}
	for _, w := range wallets {
		m.priority[strings.ToLower(strings.TrimSpace(w))] = true
	}
}

// IsPriority reports whether wallet may use user-specific WS feeds.
func (m *WatcherManager) IsPriority(wallet string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.priority[strings.ToLower(strings.TrimSpace(wallet))]
}

// acquireUpstreamUserSub claims a user WS subscription slot for the watcher.
// Priority wallets are always eligible; others are bounded by userSubCap.
func (m *WatcherManager) acquireUpstreamUserSub(wallet string, w *WalletWatcher) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.acquireUpstreamUserSubLocked(wallet, w)
}

// acquireUpstreamUserSubLocked is the m.mu-held variant used by bootstrap so
// slot acquisition and teardown are serialized (H4). Caller holds m.mu.
func (m *WatcherManager) acquireUpstreamUserSubLocked(wallet string, w *WalletWatcher) bool {
	if m == nil || m.upstream == nil || w == nil || w.tornDown {
		return false
	}
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	if w.upstreamUserSubscribed {
		return true
	}
	if !m.priority[wallet] && (m.userSubCap <= 0 || m.userSubs >= m.userSubCap) {
		slog.Warn("ws user subscription over cap; REST bootstrap only",
			"wallet", wallet, "cap", m.userSubCap, "subs", m.userSubs)
		return false
	}
	w.upstreamUserSubscribed = true
	m.userSubs++
	m.upstreamRefs[strings.ToLower(strings.TrimSpace(wallet))]++
	return true
}

// releaseUpstreamUserSubLocked frees the watcher's subscription slot and
// reports whether this release dropped the per-wallet upstream refcount to
// zero (caller should then Unsubscribe). Caller holds m.mu (R2).
func (m *WatcherManager) releaseUpstreamUserSubLocked(w *WalletWatcher) bool {
	if m == nil || w == nil || !w.upstreamUserSubscribed {
		return false
	}
	w.upstreamUserSubscribed = false
	if m.userSubs > 0 {
		m.userSubs--
	}
	wallet := strings.ToLower(strings.TrimSpace(w.addr))
	refs := m.upstreamRefs[wallet]
	if refs > 1 {
		m.upstreamRefs[wallet] = refs - 1
		return false
	}
	delete(m.upstreamRefs, wallet)
	return refs > 0
}

// removeWatcherLocked marks the watcher torn down, frees its user WS slot and
// removes it from the map. Caller holds m.mu (H4).
func (m *WatcherManager) removeWatcherLocked(wallet string, w *WalletWatcher) (unsubscribe bool) {
	if m == nil || w == nil {
		return false
	}
	w.tornDown = true
	unsubscribe = m.releaseUpstreamUserSubLocked(w)
	delete(m.watchers, wallet)
	close(w.stopCh)
	return unsubscribe
}

// watcherAlive reports whether w is still the active watcher for wallet.
func (m *WatcherManager) watcherAlive(wallet string, w *WalletWatcher) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return w != nil && !w.tornDown && m.watchers[wallet] == w
}

// AddObserver registers an observer invoked from emit after fan-out to
// browser clients. The call never blocks emit; events are enqueued into a
// buffered channel (capacity 1024) and dropped on overflow (counted).
func (m *WatcherManager) AddObserver(fn func(WalletEvent)) {
	if fn == nil || m == nil {
		return
	}
	m.observerMu.Lock()
	m.observers = append(m.observers, fn)
	m.observerMu.Unlock()
}

func (m *WatcherManager) runObserver() {
	for ev := range m.observerCh {
		m.observerMu.Lock()
		obs := append([]func(WalletEvent){}, m.observers...)
		m.observerMu.Unlock()
		for _, fn := range obs {
			fn(ev)
		}
	}
}

// Retain keeps a watcher alive for a non-browser subscriber (e.g. notifier).
func (m *WatcherManager) Retain(addr string) error {
	if m == nil {
		return nil
	}
	addr = strings.ToLower(strings.TrimSpace(addr))
	// Non-priority wallets use the public trades path; no user-specific WS.
	if !m.IsPriority(addr) {
		return ErrWalletNotPriority
	}
	m.mu.Lock()
	w, ok := m.watchers[addr]
	if !ok {
		w = &WalletWatcher{addr: addr, state: ConnDisconnected, stopCh: make(chan struct{})}
		w.snapshot.Orders = map[int64]OrderDTO{}
		m.watchers[addr] = w
	}
	w.mu.Lock()
	w.retained++
	needBootstrap := !w.bootstrapped
	if needBootstrap {
		w.bootstrapped = true
	}
	w.mu.Unlock()
	m.mu.Unlock()
	if needBootstrap {
		m.bootstrap(addr, w)
	}
	return nil
}

// Release decrements the non-browser refcount; tears down when both
// browser and retained counts are zero.
func (m *WatcherManager) Release(addr string) {
	if m == nil {
		return
	}
	addr = strings.ToLower(strings.TrimSpace(addr))
	m.mu.Lock()
	w, ok := m.watchers[addr]
	if !ok {
		m.mu.Unlock()
		return
	}
	w.mu.Lock()
	if w.retained > 0 {
		w.retained--
	}
	teardown := w.browserRefs == 0 && w.retained == 0
	if teardown && w.positionTimer != nil {
		w.positionTimer.Stop()
		w.positionTimer = nil
	}
	w.mu.Unlock()
	var unsubscribe bool
	if teardown {
		unsubscribe = m.removeWatcherLocked(addr, w)
	}
	m.mu.Unlock()
	if teardown && unsubscribe && m.upstream != nil {
		_ = m.upstream.Unsubscribe(addr)
	}
}

// ObserverDropped reports the number of observer events dropped on overflow.
func (m *WatcherManager) ObserverDropped() int64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.observerDrop
}

// Hub exposes the browser transport (wiring/tests).
func (m *WatcherManager) Hub() *ActivityHub { return m.hub }

// GateSize reports the concurrency gate (tests).
func (m *WatcherManager) GateSize() int { return cap(m.gate) }

// WatcherCount reports live upstream watchers (conformance/tests).
func (m *WatcherManager) WatcherCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.watchers)
}

// Stats snapshots watcher health.
func (m *WatcherManager) Stats() UpstreamStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return UpstreamStats{Watchers: len(m.watchers), UpstreamSubscribes: m.upstreamSubscribes, Resyncs: m.resyncs, ObserverDropped: m.observerDrop, PositionRefreshes: m.positionRefreshes, PositionRefreshDropped: m.positionRefreshDropped, PositionRefreshErrors: m.positionRefreshErrors}
}

// WatchSet delegates to the hub (currently-watched addresses).
func (m *WatcherManager) WatchSet() []string { return m.hub.WatchSet() }

// IsWatched delegates to the hub.
func (m *WatcherManager) IsWatched(addr string) bool { return m.hub.IsWatched(addr) }

func defaultWatcherChannels() map[string]bool {
	return map[string]bool{"positions": true, "orders": true, "activity": true, "trades": true}
}

func normalizeChannels(chs []string) map[string]bool {
	if len(chs) == 0 {
		return defaultWatcherChannels()
	}
	out := map[string]bool{"positions": false, "orders": false, "activity": false, "trades": false}
	for _, ch := range chs {
		ch = strings.ToLower(strings.TrimSpace(ch))
		if _, ok := out[ch]; ok {
			out[ch] = true
		}
	}
	any := false
	for _, v := range out {
		if v {
			any = true
			break
		}
	}
	if !any {
		return defaultWatcherChannels()
	}
	return out
}

// Subscribe registers one browser client for wallet (lowercased). First
// subscriber creates the upstream watcher (4-feed subscribe + REST bootstrap
// RESYNC → RECONCILE → LIVE); further subscribers share it.
func (m *WatcherManager) Subscribe(wallet string) *ActivityClient {
	return m.SubscribeWithChannels(wallet, nil)
}

// SubscribeWithChannels registers a browser client with an initial channel set.
func (m *WatcherManager) SubscribeWithChannels(wallet string, channels []string) *ActivityClient {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	c := m.hub.Subscribe(wallet, 256)
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	if !ok {
		w = &WalletWatcher{addr: wallet, state: ConnDisconnected, stopCh: make(chan struct{}), channels: normalizeChannels(channels)}
		w.snapshot.Orders = map[int64]OrderDTO{}
		m.watchers[wallet] = w
	} else {
		if channels != nil {
			w.mu.Lock()
			w.channels = normalizeChannels(channels)
			w.mu.Unlock()
		}
		if w.channels == nil {
			w.mu.Lock()
			w.channels = defaultWatcherChannels()
			w.mu.Unlock()
		}
	}
	w.mu.Lock()
	if w.channels == nil {
		w.channels = defaultWatcherChannels()
	}
	w.browserRefs++
	needBootstrap := w.browserRefs == 1 && w.retained == 0 && !w.bootstrapped
	if !w.bootstrapped {
		needBootstrap = true
		w.bootstrapped = true
	}
	w.mu.Unlock()
	m.mu.Unlock()
	if needBootstrap {
		m.bootstrap(wallet, w)
	}
	return c
}

// SetClientChannels updates channel subscription for a watcher by wallet.
func (m *WatcherManager) SetClientChannels(wallet string, channels []string) {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	m.mu.Unlock()
	if !ok {
		return
	}
	w.mu.Lock()
	w.channels = normalizeChannels(channels)
	w.mu.Unlock()
}

// BootstrapChannels emits wallet.bootstrap.<channel> for the given channels.
func (m *WatcherManager) BootstrapChannels(wallet string, channels []string) {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	m.mu.Unlock()
	if !ok {
		return
	}
	if w.channels == nil {
		w.mu.Lock()
		w.channels = normalizeChannels(channels)
		w.mu.Unlock()
	}
	// ensure requested channels enabled
	if channels != nil {
		m.SetClientChannels(wallet, channels)
		// re-fetch watcher
		m.mu.Lock()
		w, _ = m.watchers[wallet]
		m.mu.Unlock()
	}
	if w == nil {
		return
	}
	m.mu.Lock()
	snap := w.snapshot
	m.mu.Unlock()
	m.emitBootstrapChannels(wallet, w, &snap)
}

// ChannelsEnabled reports channel subscription for wallet.
func (m *WatcherManager) ChannelsEnabled(wallet string) map[string]bool {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	m.mu.Unlock()
	if !ok {
		return defaultWatcherChannels()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.channels == nil {
		return defaultWatcherChannels()
	}
	out := make(map[string]bool, len(w.channels))
	for k, v := range w.channels {
		out[k] = v
	}
	return out
}

// Unsubscribe removes one browser client; last unsubscribe tears down the
// upstream watcher (unsubscribe + memory release).
func (m *WatcherManager) Unsubscribe(c *ActivityClient) {
	if c == nil {
		return
	}
	wallet := c.wallet
	m.hub.Unsubscribe(c)
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	if !ok {
		m.mu.Unlock()
		return
	}
	w.mu.Lock()
	if w.browserRefs > 0 {
		w.browserRefs--
	}
	teardown := w.browserRefs == 0 && w.retained == 0
	if teardown && w.positionTimer != nil {
		w.positionTimer.Stop()
		w.positionTimer = nil
	}
	w.mu.Unlock()
	var unsubscribe bool
	if teardown {
		unsubscribe = m.removeWatcherLocked(wallet, w)
	}
	m.mu.Unlock()
	if teardown && unsubscribe && m.upstream != nil {
		_ = m.upstream.Unsubscribe(wallet)
	}
}

// bootstrap runs DISCONNECTED → RECONNECT → RESYNC (REST, gated) → RECONCILE
// → LIVE, emitting wallet.connection.updated at each step and
// wallet.position.updated on the REST snapshot (positions have no WS stream).
func (m *WatcherManager) bootstrap(wallet string, w *WalletWatcher) {
	if !m.watcherAlive(wallet, w) {
		return
	}
	m.setState(w, ConnReconnect, "", nil)
	// W6: user-specific WS for priority wallets and for any watched wallet
	// within the subscription cap; over-cap wallets keep the REST path.
	// H4: slot acquisition and the post-subscribe install are serialized with
	// teardown; if the watcher disappeared while Subscribe was in flight we
	// undo the upstream subscription so neither the DTO nor the cap slot leaks.
	m.mu.Lock()
	subscribed := !w.tornDown && m.watchers[wallet] == w &&
		m.acquireUpstreamUserSubLocked(wallet, w)
	m.mu.Unlock()
	if subscribed {
		subErr := m.upstream.Subscribe(context.Background(), wallet)
		m.mu.Lock()
		m.upstreamSubscribes++
		alive := !w.tornDown && m.watchers[wallet] == w
		if !alive {
			m.releaseUpstreamUserSubLocked(w)
		}
		refs := m.upstreamRefs[wallet]
		m.mu.Unlock()
		w.mu.Lock()
		w.upstreamSubscribeCalls++
		w.mu.Unlock()
		if !alive {
			// Compensation must not kill a replacement watcher's shared
			// upstream subscription (R2): only unsubscribe at refcount 0.
			if refs == 0 {
				_ = m.upstream.Unsubscribe(wallet)
			}
			return
		}
		if subErr != nil {
			m.mu.Lock()
			unsubscribe := m.releaseUpstreamUserSubLocked(w)
			refs = m.upstreamRefs[wallet]
			m.mu.Unlock()
			if unsubscribe && refs == 0 {
				_ = m.upstream.Unsubscribe(wallet)
			}
			m.setState(w, ConnFailed, "upstream_subscribe_failed", subErr.Error())
			// Continue with REST bootstrap; public path still works.
		}
	}
	if !m.watcherAlive(wallet, w) {
		return
	}
	m.setState(w, ConnResync, "", nil)
	// Concurrency gate around the REST resync (never block teardown on full).
	select {
	case m.gate <- struct{}{}:
		snap := m.resyncSnapshot(wallet)
		<-m.gate
		m.mu.Lock()
		m.resyncs++
		m.mu.Unlock()
		m.applySnapshot(w, snap)

		bsnap := m.Snapshot(wallet)

		m.emitPositionSnapshot(wallet, w, snap, ConnResync)
		m.emitBootstrapChannels(wallet, w, &bsnap)
		m.setState(w, ConnReconcile, "", nil)
		// RECONCILE: diff stub (snapshot is the bootstrap; no prior state to
		// reconcile against on first subscribe). Emit state for FE badge.
		m.emit(wallet, EvtStateUpdated, map[string]any{"as_of": snap.AsOf}, ConnReconcile)
		m.setState(w, ConnLive, "", nil)
	default:
		// Gate full: stay RECONNECT and retry on next tick (never hang the
		// subscribe path; FE shows non-LIVE badge until LIVE).
		m.setState(w, ConnReconnect, "gate_full_retry", nil)
		go func() {
			select {
			case m.gate <- struct{}{}:
				snap := m.resyncSnapshot(wallet)
				<-m.gate
				m.mu.Lock()
				m.resyncs++
				m.mu.Unlock()
				m.applySnapshot(w, snap)
				bsnap := m.Snapshot(wallet)
				m.emitPositionSnapshot(wallet, w, snap, ConnResync)
				m.emitBootstrapChannels(wallet, w, &bsnap)
				m.setState(w, ConnReconcile, "", nil)
				m.emit(wallet, EvtStateUpdated, map[string]any{"as_of": snap.AsOf}, ConnReconcile)
				m.setState(w, ConnLive, "", nil)
			case <-w.stopCh:
			}
		}()
	}
}

func (m *WatcherManager) setState(w *WalletWatcher, to ConnectionState, reason string, extra any) {
	w.mu.Lock()
	from := w.state
	w.state = to
	w.mu.Unlock()
	data := map[string]any{"from": string(from), "to": string(to)}
	if reason != "" {
		data["reason"] = reason
	}
	if extra != nil {
		data["extra"] = extra
	}
	m.emit(w.addr, EvtConnectionUpdated, data, to)
	_ = from
}

// State reports the watcher's connection state (tests/FE badge).
func (m *WatcherManager) State(wallet string) ConnectionState {
	m.mu.Lock()
	w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return ConnDisconnected
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

// Snapshot returns a copy of the in-memory snapshot (tests).
func (m *WatcherManager) Snapshot(wallet string) WalletSnapshot {
	m.mu.Lock()
	w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return WalletSnapshot{Orders: map[int64]OrderDTO{}}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	cpy := WalletSnapshot{
		Fills:    append([]FillDTO(nil), w.snapshot.Fills...),
		Fundings: append([]hyperliquid.FundingPayment(nil), w.snapshot.Fundings...),
		Orders:   map[int64]OrderDTO{},
		AsOf:     w.snapshot.AsOf,
	}
	for k, v := range w.snapshot.Orders {
		cpy.Orders[k] = v
	}
	return cpy
}

// resyncSnapshot fetches the REST bootstrap (fills + orders + funding) for
// RECONCILE. W2: each call is cached (fills/orders/funding) with stale-on-
// error so repeated subscriptions and tab switches reuse the same data.
// Failures degrade to an empty snapshot (never nil maps/slices); positions
// are served by §1.1 REST separately.
func (m *WatcherManager) resyncSnapshot(wallet string) *WalletSnapshot {
	snap := &WalletSnapshot{Orders: map[int64]OrderDTO{}, AsOf: time.Now().UTC()}
	if m.live == nil {
		return snap
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	venue := DefaultVenue
	fillsKey := "fills|" + venue + "|" + wallet
	// Fills keep the existing live TTL so the fills tab contract is unchanged.
	if v, _ := m.bootstrapValue(ctx, fillsKey, 0, func() (any, error) {
		fills, err := m.live.FetchUserFills(ctx, wallet)
		if err != nil {
			return nil, err
		}
		// Cache the full set (shared with the fills tab); bootstrap seeds
		// only the newest 200 rows below.
		return mapUserFills(fills), nil
	}); v != nil {
		if fills, ok := v.([]FillDTO); ok {
			if len(fills) > 200 {
				fills = fills[:200]
			}
			snap.Fills = fills
		}
	}

	ordersKey := "bootstrap-orders|" + venue + "|" + wallet
	if v, _ := m.bootstrapValue(ctx, ordersKey, -1, func() (any, error) {
		orders, err := m.live.FetchOpenOrders(ctx, wallet)
		if err != nil {
			return nil, err
		}
		return mapOpenOrders(orders, false), nil
	}); v != nil {
		if orders, ok := v.([]OrderDTO); ok {
			for _, o := range orders {
				snap.Orders[o.Oid] = o
			}
		}
	}

	now := time.Now().UTC()
	startMs := now.Add(-LiveActivityWindow).UnixMilli()
	fundingKey := "bootstrap|" + venue + "|" + wallet
	if v, _ := m.bootstrapValue(ctx, fundingKey, -1, func() (any, error) {
		fraw, err := m.live.FetchUserFunding(ctx, wallet, startMs, now.UnixMilli())
		if err != nil {
			return nil, err
		}
		out := parseFundingPayments(fraw)
		if len(out) > 200 {
			out = out[:200]
		}
		return out, nil
	}); v != nil {
		if fundings, ok := v.([]hyperliquid.FundingPayment); ok {
			snap.Fundings = fundings
		}
	}
	return snap
}

// bootstrapValue serves key from the shared cache when fresh/retained, else
// coalesces one upstream fetch (single-flight) and caches it for bootstrapTTL.
// On fetch error a retained (stale) value is returned with the error.
func (m *WatcherManager) bootstrapValue(ctx context.Context, key string, ttl time.Duration, fetch func() (any, error)) (any, error) {
	m.mu.Lock()
	cache := m.cache
	if ttl < 0 {
		ttl = m.bootstrapTTL
	}
	maxWallets := m.cacheMaxWallet
	m.mu.Unlock()
	if cache == nil {
		return fetch()
	}
	if ttl == 0 {
		ttl = cache.TTL()
	}
	if ttl <= 0 {
		ttl = LiveCacheTTL
	}
	if it, ok := cache.getEntry(key); ok && time.Now().Before(it.expiresAt) {
		return it.data, nil
	}
	v, err, _ := cache.sf.Do(key, func() (any, error) {
		if it, ok := cache.getEntry(key); ok && time.Now().Before(it.expiresAt) {
			return it.data, nil
		}
		val, ferr := fetch()
		if ferr != nil {
			return nil, ferr
		}
		cache.setWithTTL(key, val, ttl)
		evictWalletCachesIfNeeded(cache, maxWallets)
		return val, nil
	})
	if err != nil {
		if it, ok := cache.getEntry(key); ok {
			slog.Debug("watcher bootstrap cache stale-on-error", "key", key, "err", err)
			return it.data, err
		}
		return nil, err
	}
	// A concurrent GetOrFetch may have won the shared singleflight with its
	// internal outcome envelope; unwrap it (R1).
	if out, ok := v.(fetchOutcome); ok {
		v = out.val
	}
	return v, nil
}

// emit publishes one wallet.* envelope to the wallet's browser subscribers
// (non-blocking; drops on full buffers like the hub).
func (m *WatcherManager) emit(wallet, evtType string, data any, state ConnectionState) {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	ch := channelForEvt(evtType)
	// Filter by channel subscription.
	m.mu.Lock()
	w, _ := m.watchers[wallet]
	m.mu.Unlock()
	if w != nil && ch != "" && !w.channelEnabled(ch) {
		return
	}
	ev := WalletEvent{Type: evtType, Wallet: wallet, Data: data, At: time.Now().UTC(), State: state}
	msg, err := json.Marshal(ev)
	if err != nil {
		return
	}
	m.hub.mu.RLock()
	for c := range m.hub.subs[wallet] {
		select {
		case c.send <- msg:
		default:
			// backpressure: emit dropped marker
			m.mu.Lock()
			if w2, ok := m.watchers[wallet]; ok {
				w2.droppedSeq++
				seq := w2.droppedSeq
				m.mu.Unlock()
				dropped := map[string]any{"type": "wallet.dropped", "data": map[string]any{"channel": ch, "seq": seq}}
				if b, err := json.Marshal(dropped); err == nil {
					select {
					case c.send <- b:
					default:
					}
				}
			} else {
				m.mu.Unlock()
			}
		}
	}
	m.hub.mu.RUnlock()

	// Observer enqueue (non-blocking) after fan-out, without holding locks.
	if m.observerCh != nil {
		select {
		case m.observerCh <- ev:
		default:
			m.mu.Lock()
			m.observerDrop++
			m.mu.Unlock()
		}
	}
}

// RecordFill updates the in-memory fill history without emitting events.
// The public-trade matcher uses it so close notifications can derive the
// position open time from the same snapshot the user-fill stream maintains.
func (m *WatcherManager) RecordFill(wallet string, fill FillDTO) {
	if m == nil {
		return
	}
	m.mu.Lock()
	w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if fill.Tid != 0 {
		for _, f := range w.snapshot.Fills {
			if f.Tid == fill.Tid && strings.EqualFold(f.Coin, fill.Coin) {
				return
			}
		}
	}
	w.snapshot.Fills = append([]FillDTO{fill}, w.snapshot.Fills...)
	if len(w.snapshot.Fills) > 500 {
		w.snapshot.Fills = w.snapshot.Fills[:500]
	}
}

// CloseDurationForFill derives how long the position being closed was open.
// It walks the snapshot backwards from the close fill to the fill that opened
// the current position cycle. Unknown history returns false.
func (m *WatcherManager) CloseDurationForFill(wallet string, close FillDTO) (int64, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.Lock()
	w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return 0, false
	}
	w.mu.Lock()
	fills := append([]FillDTO(nil), w.snapshot.Fills...)
	w.mu.Unlock()
	return closeDurationSec(fills, close)
}

func closeDurationSec(fills []FillDTO, close FillDTO) (int64, bool) {
	if close.Time.IsZero() {
		return 0, false
	}
	before, ok := parseFloat(close.StartPosition)
	if !ok {
		dir := strings.ToLower(strings.TrimSpace(close.Dir))
		switch {
		case strings.Contains(dir, "long"):
			before = 1
		case strings.Contains(dir, "short"):
			before = -1
		default:
			return 0, false
		}
	}
	if before == 0 {
		return 0, false
	}
	targetSign := 1
	if before < 0 {
		targetSign = -1
	}
	var openedAt time.Time
	for _, f := range fills {
		if !strings.EqualFold(strings.TrimSpace(f.Coin), strings.TrimSpace(close.Coin)) {
			continue
		}
		if !fillBefore(f, close) {
			continue
		}
		start, ok := parseFloat(f.StartPosition)
		if !ok {
			continue
		}
		delta, ok := signedFillSize(f)
		if !ok {
			continue
		}
		after := start + delta
		if after == 0 {
			continue
		}
		afterSign := 1
		if after < 0 {
			afterSign = -1
		}
		if afterSign != targetSign {
			continue
		}
		startSign := 0
		if start > 0 {
			startSign = 1
		} else if start < 0 {
			startSign = -1
		}
		if startSign == targetSign {
			continue
		}
		if f.Time.After(openedAt) {
			openedAt = f.Time
		}
	}
	if openedAt.IsZero() || openedAt.After(close.Time) {
		return 0, false
	}
	return int64(close.Time.Sub(openedAt) / time.Second), true
}

func fillBefore(f, close FillDTO) bool {
	if f.Time.Before(close.Time) {
		return true
	}
	return f.Time.Equal(close.Time) && f.Tid < close.Tid
}

func signedFillSize(f FillDTO) (float64, bool) {
	switch normalizeSideForOrder(f.Side) {
	case "BUY":
		return f.Size, true
	case "SELL":
		return -f.Size, true
	}
	return 0, false
}

// OnFill ingests one upstream fill (userFills WS): appends to the snapshot
// buffer and emits wallet.fill.created + wallet.activity.created (when the
// fill closes a cycle �?" best-effort via single-coin reconstruct) + state.
func (m *WatcherManager) OnFill(wallet string, fill FillDTO) {
	m.mu.Lock()
	w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return
	}
	w.mu.Lock()
	if w.state != ConnLive {
		// Buffer but do not present as LIVE (contract: never display non-LIVE
		// data with a LIVE badge; events carry the current state).
		w.snapshot.Fills = append([]FillDTO{fill}, w.snapshot.Fills...)
		if len(w.snapshot.Fills) > 500 {
			w.snapshot.Fills = w.snapshot.Fills[:500]
		}
		st := w.state
		w.mu.Unlock()
		m.emit(wallet, EvtFillCreated, fill, st)
		m.schedulePositionRefresh(wallet)
		return
	}
	w.snapshot.Fills = append([]FillDTO{fill}, w.snapshot.Fills...)
	if len(w.snapshot.Fills) > 500 {
		w.snapshot.Fills = w.snapshot.Fills[:500]
	}
	w.mu.Unlock()
	m.emit(wallet, EvtFillCreated, fill, ConnLive)
	m.emit(wallet, EvtStateUpdated, map[string]any{"fills": len(w.snapshot.Fills)}, ConnLive)
	m.schedulePositionRefresh(wallet)
}

// OnUserFillsSnapshot seeds the wallet activity buffer from the userFills
// subscribe snapshot (contract hl-rate-budget v1.0 W6): bounded 200, deduped,
// no individual fill.created events (bootstrap channels carry the seed).
func (m *WatcherManager) OnUserFillsSnapshot(wallet string, fills []hyperliquid.Fill) {
	if m == nil || len(fills) == 0 {
		return
	}
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	m.mu.Unlock()
	if !ok {
		return
	}
	seeded := mapUserFills(fills)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.snapshot.Fills = mergeFills(w.snapshot.Fills, seeded, 200)
}

// mergeFills dedupes by (coin, tid), orders newest-first and bounds the result
// (W6/M1): REST bootstrap must not replace fresher WS-seeded fills.
func mergeFills(existing, incoming []FillDTO, max int) []FillDTO {
	merged := make([]FillDTO, 0, len(existing)+len(incoming))
	seen := make(map[string]bool, len(existing)+len(incoming))
	for _, f := range existing {
		key := fillKey(f)
		if seen[key] {
			continue
		}
		seen[key] = true
		merged = append(merged, f)
	}
	for _, f := range incoming {
		key := fillKey(f)
		if seen[key] {
			continue
		}
		seen[key] = true
		merged = append(merged, f)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if !merged[i].Time.Equal(merged[j].Time) {
			return merged[i].Time.After(merged[j].Time)
		}
		return merged[i].Tid > merged[j].Tid
	})
	if max > 0 && len(merged) > max {
		merged = merged[:max]
	}
	return merged
}

// applySnapshot installs a REST snapshot while preserving fresher in-memory
// fills seeded from the WS subscription (M1).
func (m *WatcherManager) applySnapshot(w *WalletWatcher, snap *WalletSnapshot) {
	if w == nil || snap == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	merged := mergeFills(w.snapshot.Fills, snap.Fills, 500)
	w.snapshot = *snap
	w.snapshot.Fills = merged
}

func fillKey(f FillDTO) string {
	return strings.ToUpper(strings.TrimSpace(f.Coin)) + ":" + strconv.FormatInt(f.Tid, 10)
}

// OnFunding ingests one upstream funding payment.
func (m *WatcherManager) OnFunding(wallet string, p hyperliquid.FundingPayment) {
	m.mu.Lock()
	w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return
	}
	w.mu.Lock()
	st := w.state
	w.snapshot.Fundings = append([]hyperliquid.FundingPayment{p}, w.snapshot.Fundings...)
	if len(w.snapshot.Fundings) > 500 {
		w.snapshot.Fundings = w.snapshot.Fundings[:500]
	}
	w.mu.Unlock()
	m.emit(wallet, EvtFundingCreated, p, st)
}

// OnRawUserFill ingests one upstream userFills WS row (hyperliquid.Fill):
// maps via the same mapUserFills rules (side/sz/px/time validation) so the
// wallet.fill.created envelope always carries dir + closedPnl
// (SIDEBAR-3EVENTS D1). Returns false when the row is skipped (invalid) or
// the wallet is unwatched, true when emitted via OnFill.
func (m *WatcherManager) OnRawUserFill(wallet string, f hyperliquid.Fill) bool {
	mapped := mapUserFills([]hyperliquid.Fill{f})
	if len(mapped) != 1 {
		return false
	}
	m.mu.Lock()
	_, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return false
	}
	m.OnFill(wallet, mapped[0])
	return true
}

// OnOrder ingests one upstream order update (SIDEBAR-3EVENTS D2): first-seen
// oid (absent from snapshot.Orders) emits wallet.order.created once with
// payload OrderDTO + status open; later updates for the same oid keep
// wallet.order.updated as before (never re-emit created).
func (m *WatcherManager) OnOrder(wallet string, o OrderDTO) {
	m.mu.Lock()
	w, ok := m.watchers[strings.ToLower(strings.TrimSpace(wallet))]
	m.mu.Unlock()
	if !ok {
		return
	}
	w.mu.Lock()
	st := w.state
	if w.snapshot.Orders == nil {
		w.snapshot.Orders = map[int64]OrderDTO{}
	}
	_, exists := w.snapshot.Orders[o.Oid]
	w.snapshot.Orders[o.Oid] = o
	w.mu.Unlock()
	if !exists {
		m.emit(wallet, EvtOrderCreated, toOrderCreatedPayload(o), st)
		m.schedulePositionRefresh(wallet)
		return
	}
	m.emit(wallet, EvtOrderUpdated, o, st)
	m.schedulePositionRefresh(wallet)
}

// Reconnect drives DISCONNECTED → RECONNECT → RESYNC → RECONCILE → LIVE for
// an existing watcher (test double kills upstream; production WS failures
// call this). The upstream subscription is owned by bootstrap (and by
// UserStream's own transport reconnect); Reconnect must not re-Subscribe or it
// would leak one UserStream per-address ref and keep active[addr] set after
// final teardown. It only re-runs the gated REST resync.
func (m *WatcherManager) Reconnect(wallet string) {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	m.mu.Unlock()
	if !ok {
		return
	}
	m.setState(w, ConnReconnect, "reconnect_requested", nil)
	m.setState(w, ConnResync, "", nil)
	select {
	case m.gate <- struct{}{}:
		snap := m.resyncSnapshot(wallet)
		m.applySnapshot(w, snap)
		bsnap := m.Snapshot(wallet)
		m.emitPositionSnapshot(wallet, w, snap, ConnResync)
		m.emitBootstrapChannels(wallet, w, &bsnap)
		m.setState(w, ConnReconcile, "", nil)
		m.emit(wallet, EvtStateUpdated, map[string]any{"as_of": snap.AsOf}, ConnReconcile)
		m.setState(w, ConnLive, "", nil)
	default:
		m.setState(w, ConnReconnect, "gate_full_retry", nil)
	}
}

// emitPositionSnapshot emits full position DTO via provider if available, else
// falls back to the legacy {as_of} payload.
func (m *WatcherManager) emitPositionSnapshot(wallet string, w *WalletWatcher, snap *WalletSnapshot, state ConnectionState) {
	if m.positionProvider != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		dto, err := m.positionProvider(ctx, wallet)
		cancel()
		if err == nil {
			if w != nil {
				w.mu.Lock()
				w.lastPositionDTO = dto
				w.mu.Unlock()
			}
			m.emit(wallet, EvtPositionUpdated, dto, state)
			return
		}
		m.mu.Lock()
		m.positionRefreshErrors++
		m.mu.Unlock()
		slog.Warn("position refresh failed", "wallet", wallet, "err", err)
	}
	m.emit(wallet, EvtPositionUpdated, map[string]any{"as_of": snap.AsOf}, state)
}

// schedulePositionRefresh debounces position refreshes per wallet (2s).
func (m *WatcherManager) schedulePositionRefresh(wallet string) {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	if !ok || m.positionProvider == nil {
		m.mu.Unlock()
		return
	}
	w.mu.Lock()
	if w.positionTimer != nil {
		w.positionTimer.Reset(2 * time.Second)
	} else {
		w.positionTimer = time.AfterFunc(2*time.Second, func() {
			m.runPositionRefresh(wallet)
		})
	}
	w.mu.Unlock()
	m.mu.Unlock()
}

// runPositionRefresh performs one debounced position refresh.
func (m *WatcherManager) runPositionRefresh(wallet string) {
	wallet = strings.ToLower(strings.TrimSpace(wallet))
	m.mu.Lock()
	w, ok := m.watchers[wallet]
	if !ok {
		m.mu.Unlock()
		return
	}
	w.mu.Lock()
	if w.positionRefreshing {
		w.positionPending = true
		w.mu.Unlock()
		m.mu.Unlock()
		return
	}
	w.positionRefreshing = true
	w.mu.Unlock()
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		w2, ok := m.watchers[wallet]
		var pending bool
		if ok {
			w2.mu.Lock()
			w2.positionRefreshing = false
			pending = w2.positionPending
			w2.positionPending = false
			w2.mu.Unlock()
		}
		m.mu.Unlock()
		if pending {
			m.schedulePositionRefresh(wallet)
		}
	}()

	// Non-blocking gate acquire.
	select {
	case m.gate <- struct{}{}:
	default:
		m.mu.Lock()
		w.mu.Lock()
		w.positionPending = true
		m.positionRefreshDropped++
		w.mu.Unlock()
		m.mu.Unlock()
		return
	}
	defer func() { <-m.gate }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dto, err := m.positionProvider(ctx, wallet)
	if err != nil {
		m.mu.Lock()
		m.positionRefreshErrors++
		m.mu.Unlock()
		slog.Warn("position refresh failed", "wallet", wallet, "err", err)
		return
	}
	m.mu.Lock()
	w.mu.Lock()
	w.lastPositionDTO = dto
	w.mu.Unlock()
	m.mu.Unlock()
	m.emit(wallet, EvtPositionUpdated, dto, ConnLive)
	m.mu.Lock()
	m.positionRefreshes++
	m.mu.Unlock()
}

// channelEnabled reports whether a channel is subscribed for this watcher.
func (w *WalletWatcher) channelEnabled(ch string) bool {
	if w == nil {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.channels == nil {
		return true
	}
	v, ok := w.channels[ch]
	if !ok {
		return true
	}
	return v
}

func (m *WatcherManager) emitBootstrapChannels(wallet string, w *WalletWatcher, snap *WalletSnapshot) {
	if w == nil {
		return
	}
	// positions
	if w.channelEnabled("positions") {
		var pos *PositionSnapshotDTO
		w.mu.Lock()
		if w.lastPositionDTO != nil {
			pos = w.lastPositionDTO
		}
		w.mu.Unlock()
		if pos == nil && m.positionProvider != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if p, err := m.positionProvider(ctx, wallet); err == nil {
				pos = p
				w.mu.Lock()
				w.lastPositionDTO = p
				w.mu.Unlock()
			}
			cancel()
		}
		// When the provider is unavailable or errored, skip the emit instead of
		// fabricating an empty "ready" snapshot: a false empty would overwrite
		// the client's last good positions (spurious $0 header on bootstrap).
		if pos != nil {
			m.emit(wallet, "wallet.bootstrap.positions", pos, w.state)
		}
	}
	// orders
	if w.channelEnabled("orders") {
		orders := make([]OrderDTO, 0)
		if snap != nil {
			for _, o := range snap.Orders {
				orders = append(orders, o)
			}
		}
		sort.Slice(orders, func(i, j int) bool { return orders[i].Oid < orders[j].Oid })
		m.emit(wallet, "wallet.bootstrap.orders", orders, w.state)
	}
	// activity
	if w.channelEnabled("activity") {
		fills := []FillDTO{}
		if snap != nil {
			fills = append(fills, snap.Fills...)
			if len(fills) > 200 {
				fills = fills[:200]
			}
		}
		if fills == nil {
			fills = []FillDTO{}
		}
		m.emit(wallet, "wallet.bootstrap.activity", fills, w.state)
	}
	// trades
	if w.channelEnabled("trades") {
		page := &ActivityPage{Rows: []ActivityTradeDTO{}, HasMore: false, Counts: ActivityCounts{}, DataStatus: DataError}
		if m.service != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if p, err := m.service.Activity(ctx, DefaultVenue, wallet, ActivityQuery{Limit: 20, Sort: "closed_at", Dir: "desc"}); err == nil && p != nil {
				page = p
			}
			cancel()
		}
		if page.DataStatus == DataError && len(page.Rows) == 0 {
			// Do not emit bootstrap trades on error/empty (avoids overwriting good cache).
		} else {
			m.emit(wallet, "wallet.bootstrap.trades", page, w.state)
		}
	}
}

func channelForEvt(evt string) string {
	switch evt {
	case EvtPositionUpdated, "wallet.bootstrap.positions":
		return "positions"
	case EvtOrderCreated, EvtOrderUpdated, "wallet.bootstrap.orders":
		return "orders"
	case EvtFillCreated, EvtFundingCreated, EvtActivityCreated, "wallet.bootstrap.activity":
		return "activity"
	case "wallet.bootstrap.trades":
		return "trades"
	}
	return ""
}
