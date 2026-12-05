package trader

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

type gatedDialer struct {
	started chan string
	release chan struct{}
	mu      sync.Mutex
	active  map[string]int
}

func newGatedDialer() *gatedDialer {
	return &gatedDialer{
		started: make(chan string, 8),
		release: make(chan struct{}),
		active:  map[string]int{},
	}
}

func (d *gatedDialer) Subscribe(_ context.Context, addr string) error {
	d.started <- addr
	<-d.release
	d.mu.Lock()
	d.active[addr]++
	d.mu.Unlock()
	return nil
}

func (d *gatedDialer) Unsubscribe(addr string) error {
	d.mu.Lock()
	delete(d.active, addr)
	d.mu.Unlock()
	return nil
}

func (d *gatedDialer) activeCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.active)
}

// TestWatcher_TeardownDuringSubscribe_NoLeak (H4): teardown while the
// upstream Subscribe is in flight must undo the subscription and free the cap
// slot, leaving no watcher behind.
func TestWatcher_TeardownDuringSubscribe_NoLeak(t *testing.T) {
	dialer := newGatedDialer()
	mgr := NewWatcherManager(NewActivityHub(), nil, dialer, 4).WithUserSubCap(4)
	wallet := "0xffffffffffffffffffffffffffffffffffffffff"

	done := make(chan *ActivityClient, 1)
	go func() { done <- mgr.Subscribe(wallet) }()

	select {
	case <-dialer.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream subscribe did not start")
	}

	// Simulate the last subscriber leaving while Subscribe blocks: teardown
	// removes the watcher and releases its cap slot.
	mgr.mu.Lock()
	w := mgr.watchers[wallet]
	if w == nil {
		mgr.mu.Unlock()
		t.Fatal("watcher missing during bootstrap")
	}
	mgr.removeWatcherLocked(wallet, w)
	mgr.mu.Unlock()
	_ = dialer.Unsubscribe(wallet)

	close(dialer.release)
	select {
	case c := <-done:
		if c == nil {
			t.Fatal("Subscribe returned nil client")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Subscribe did not return after teardown")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && dialer.activeCount() != 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := dialer.activeCount(); got != 0 {
		t.Fatalf("leaked upstream subscription(s): %d", got)
	}
	mgr.mu.Lock()
	subs := mgr.userSubs
	watchers := len(mgr.watchers)
	mgr.mu.Unlock()
	if subs != 0 {
		t.Fatalf("cap slot leaked: userSubs=%d", subs)
	}
	if watchers != 0 {
		t.Fatalf("watcher not torn down: %d", watchers)
	}
}

// refDialer models UserStream's idempotent per-address subscribe with an
// optional block on the first call.
type refDialer struct {
	mu           sync.Mutex
	calls        int
	active       map[string]bool
	firstStart   chan struct{}
	firstRelease chan struct{}
	once         sync.Once
}

func newRefDialer() *refDialer {
	return &refDialer{
		active:       map[string]bool{},
		firstStart:   make(chan struct{}),
		firstRelease: make(chan struct{}),
	}
}

func (d *refDialer) Subscribe(_ context.Context, addr string) error {
	d.mu.Lock()
	d.calls++
	first := d.calls == 1
	d.mu.Unlock()
	if first {
		d.once.Do(func() { close(d.firstStart) })
		<-d.firstRelease
	}
	d.mu.Lock()
	d.active[addr] = true
	d.mu.Unlock()
	return nil
}

func (d *refDialer) Unsubscribe(addr string) error {
	d.mu.Lock()
	delete(d.active, addr)
	d.mu.Unlock()
	return nil
}

func (d *refDialer) activeFor(addr string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active[addr] {
		return 1
	}
	return 0
}

// TestWatcher_StaleCompensationKeepsReplacementSub (R2): a teardown+
// replacement while the first Subscribe is in flight must not unsubscribe the
// replacement's shared upstream subscription.
func TestWatcher_StaleCompensationKeepsReplacementSub(t *testing.T) {
	dialer := newRefDialer()
	mgr := NewWatcherManager(NewActivityHub(), nil, dialer, 4).WithUserSubCap(4)
	wallet := "0xdddddddddddddddddddddddddddddddddddddddd"

	firstDone := make(chan *ActivityClient, 1)
	go func() { firstDone <- mgr.Subscribe(wallet) }()
	select {
	case <-dialer.firstStart:
	case <-time.After(2 * time.Second):
		t.Fatal("first upstream subscribe did not start")
	}

	// Tear down generation 1 while its Subscribe is blocked.
	mgr.mu.Lock()
	w1 := mgr.watchers[wallet]
	unsub := mgr.removeWatcherLocked(wallet, w1)
	mgr.mu.Unlock()
	if unsub {
		_ = dialer.Unsubscribe(wallet)
	}

	// Replacement watcher generation 2 acquires the shared subscription.
	secondDone := make(chan *ActivityClient, 1)
	go func() { secondDone <- mgr.Subscribe(wallet) }()
	var c2 *ActivityClient
	select {
	case c2 = <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("replacement subscribe did not finish")
	}

	// Let generation 1's Subscribe return; its compensation must keep the
	// replacement subscription alive.
	close(dialer.firstRelease)
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("stale subscribe did not return")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && dialer.activeFor(wallet) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := dialer.activeFor(wallet); got != 1 {
		t.Fatalf("replacement upstream sub lost: active=%d", got)
	}
	mgr.mu.Lock()
	subs := mgr.userSubs
	mgr.mu.Unlock()
	if subs != 1 {
		t.Fatalf("cap accounting = %d, want 1", subs)
	}

	// Events still reach the replacement watcher.
	now := time.Now().UTC()
	mgr.OnUserFillsSnapshot(wallet, []hyperliquid.Fill{{
		Coin: "BTC", Side: "B", Sz: "1", Px: "50000", Time: now.UnixMilli(),
		Dir: "Open Long", ClosedPnl: "0", Tid: 314,
	}})
	if snap := mgr.Snapshot(wallet); len(snap.Fills) == 0 || snap.Fills[0].Tid != 314 {
		t.Fatalf("replacement watcher did not receive events: %+v", snap.Fills)
	}

	mgr.Unsubscribe(c2)
	if got := dialer.activeFor(wallet); got != 0 {
		t.Fatalf("last teardown must unsubscribe, active=%d", got)
	}
	mgr.mu.Lock()
	subs = mgr.userSubs
	mgr.mu.Unlock()
	if subs != 0 {
		t.Fatalf("cap refcount leak: %d", subs)
	}
}

// TestWatcher_StaleTeardownKeepsUserStreamSub (R2 overlay): a delayed
// zero-ref teardown must not unsubscribe the replacement watcher's shared
// UserStream address; events still flow and refcounts balance.
func TestWatcher_StaleTeardownKeepsUserStreamSub(t *testing.T) {
	wallet := "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	conn := newSinkFrameConn()
	us := hyperliquid.NewUserStream("wss://example/ws",
		func(_ context.Context, _ string) (*sinkFrameConn, error) { return conn, nil })
	mgr := NewWatcherManager(NewActivityHub(), nil, us, 4).WithUserSubCap(4)

	c1 := mgr.Subscribe(wallet)
	_ = c1
	mgr.mu.Lock()
	w1 := mgr.watchers[wallet]
	staleUnsub := mgr.removeWatcherLocked(wallet, w1)
	mgr.mu.Unlock()
	if !staleUnsub {
		t.Fatal("first teardown should own the last upstream ref")
	}

	// Replacement watcher subscribes before the stale Unsubscribe lands.
	c2 := mgr.Subscribe(wallet)
	if got := us.Stats().ActiveSubscriptions; got != 1 {
		t.Fatalf("replacement active subscriptions = %d", got)
	}
	// Simulate the stale manager's delayed upstream.Unsubscribe(wallet).
	if err := us.Unsubscribe(wallet); err != nil {
		t.Fatalf("stale unsubscribe: %v", err)
	}
	if got := us.Stats().ActiveSubscriptions; got != 1 {
		t.Fatalf("stale teardown killed replacement subscription: active=%d", got)
	}

	// Events still flow into the replacement watcher.
	now := time.Now().UTC()
	mgr.OnUserFillsSnapshot(wallet, []hyperliquid.Fill{{
		Coin: "BTC", Side: "B", Sz: "1", Px: "50000", Time: now.UnixMilli(),
		Dir: "Open Long", ClosedPnl: "0", Tid: 2718,
	}})
	if snap := mgr.Snapshot(wallet); len(snap.Fills) == 0 || snap.Fills[0].Tid != 2718 {
		t.Fatalf("replacement watcher did not receive events: %+v", snap.Fills)
	}

	// Final teardown releases the shared subscription and cap slot.
	mgr.Unsubscribe(c2)
	if got := us.Stats().ActiveSubscriptions; got != 0 {
		t.Fatalf("final teardown must unsubscribe, active=%d", got)
	}
	mgr.mu.Lock()
	subs := mgr.userSubs
	mgr.mu.Unlock()
	if subs != 0 {
		t.Fatalf("cap refcount leak: %d", subs)
	}
}

// TestWatcher_ReconnectKeepsUpstreamRefcount (latent fix): Reconnect must not
// take an extra UserStream ref; final teardown reaches refs 0 and active[addr]
// clears.
func TestWatcher_ReconnectKeepsUpstreamRefcount(t *testing.T) {
	wallet := "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	conn := newSinkFrameConn()
	us := hyperliquid.NewUserStream("wss://example/ws",
		func(_ context.Context, _ string) (*sinkFrameConn, error) { return conn, nil })
	mgr := NewWatcherManager(NewActivityHub(), nil, us, 4).WithUserSubCap(4)

	c := mgr.Subscribe(wallet)
	conn.mu.Lock()
	framesBefore := len(conn.written)
	conn.mu.Unlock()
	if framesBefore != 2 {
		t.Fatalf("initial subscribe frames = %d, want 2", framesBefore)
	}
	if got := us.Stats().ActiveSubscriptions; got != 1 {
		t.Fatalf("active subscriptions = %d, want 1", got)
	}

	mgr.Reconnect(wallet)
	if got := us.Stats().ActiveSubscriptions; got != 1 {
		t.Fatalf("reconnect must keep one active subscription, got %d", got)
	}
	conn.mu.Lock()
	framesAfter := len(conn.written)
	conn.mu.Unlock()
	if framesAfter != framesBefore {
		t.Fatalf("reconnect must not re-subscribe upstream (%d -> %d frames)", framesBefore, framesAfter)
	}

	// Final teardown must fully release the shared UserStream ref.
	mgr.Unsubscribe(c)
	if got := us.Stats().ActiveSubscriptions; got != 0 {
		t.Fatalf("final teardown left active[addr] set: %d", got)
	}
	mgr.mu.Lock()
	subs := mgr.userSubs
	refs := mgr.upstreamRefs[wallet]
	mgr.mu.Unlock()
	if subs != 0 || refs != 0 {
		t.Fatalf("refcount leak after teardown: userSubs=%d upstreamRefs=%d", subs, refs)
	}
}
