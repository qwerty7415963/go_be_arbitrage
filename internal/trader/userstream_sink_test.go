package trader

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/hyperliquid"
)

// sinkFrameConn is a minimal hyperliquid.UserStream transport fake.
type sinkFrameConn struct {
	frames  chan []byte
	mu      sync.Mutex
	closed  bool
	written []any
}

func newSinkFrameConn() *sinkFrameConn {
	return &sinkFrameConn{frames: make(chan []byte, 8)}
}

func (c *sinkFrameConn) ReadMessage() (int, []byte, error) {
	b, ok := <-c.frames
	if !ok {
		return 0, nil, io.EOF
	}
	return 1, b, nil
}

func (c *sinkFrameConn) WriteJSON(v any) error {
	c.mu.Lock()
	c.written = append(c.written, v)
	c.mu.Unlock()
	return nil
}

func (c *sinkFrameConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		close(c.frames)
	}
	return nil
}

// TestHyperliquidUserStreamSink_ConsumesSnapshot proves the production wiring
// path: hyperliquid.UserStream -> HyperliquidUserStreamSink -> WatcherManager
// seeds the watched wallet from the real userFills snapshot frame.
func TestHyperliquidUserStreamSink_ConsumesSnapshot(t *testing.T) {
	wallet := "0xcccccccccccccccccccccccccccccccccccccccc"
	mgr := NewWatcherManager(NewActivityHub(), nil, nil, 4)
	c := mgr.Subscribe(wallet)
	_ = drainRawEvents(c)

	sink := &HyperliquidUserStreamSink{Mgr: mgr}
	conn := newSinkFrameConn()
	us := hyperliquid.NewUserStream("wss://example/ws", sink,
		func(_ context.Context, _ string) (*sinkFrameConn, error) { return conn, nil })

	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		_ = conn.Close()
	}()
	if err := us.Subscribe(ctx, wallet); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	frame, _ := json.Marshal(map[string]any{
		"channel": "userFills",
		"data": map[string]any{
			"isSnapshot": true,
			"user":       wallet,
			"fills": []map[string]any{{
				"coin": "BTC", "side": "B", "sz": "1", "px": "50000",
				"time": time.Now().UnixMilli(), "dir": "Open Long",
				"closedPnl": "0", "tid": 42,
			}},
		},
	})
	conn.frames <- frame

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap := mgr.Snapshot(wallet); len(snap.Fills) == 1 && snap.Fills[0].Tid == 42 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("real sink did not consume userFills snapshot: %+v", mgr.Snapshot(wallet))
}

// TestHyperliquidUserStreamSink_ImplementsSnapshotSink is the compile-time /
// runtime shape check used by UserStream.callSinkSnapshot's type assertion.
func TestHyperliquidUserStreamSink_ImplementsSnapshotSink(t *testing.T) {
	var sink any = &HyperliquidUserStreamSink{}
	if _, ok := sink.(interface {
		OnUserFillsSnapshot(string, []hyperliquid.Fill)
	}); !ok {
		t.Fatal("sink must implement OnUserFillsSnapshot")
	}
	// Nil-manager calls are safe no-ops.
	sink.(interface {
		OnUserFillsSnapshot(string, []hyperliquid.Fill)
	}).OnUserFillsSnapshot("0xabc", nil)
}
