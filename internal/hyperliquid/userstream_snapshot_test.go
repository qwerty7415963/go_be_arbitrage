package hyperliquid

import (
	"encoding/json"
	"testing"
	"time"
)

type snapshotSink struct {
	addr  string
	fills []Fill
	got   bool
}

func (s *snapshotSink) OnRawUserFill(string, Fill) {}

func (s *snapshotSink) OnUserFillsSnapshot(addr string, fills []Fill) {
	s.addr = addr
	s.fills = fills
	s.got = true
}

// W6: the per-connection subscription cap is configurable.
func TestUserStream_SetMaxSubsPerConn(t *testing.T) {
	us := NewUserStream()
	us.SetMaxSubsPerConn(3)
	if got := us.subsPerConnCap(); got != 3 {
		t.Fatalf("cap = %d, want 3", got)
	}
	us.SetMaxSubsPerConn(0) // zero keeps the package default
	if got := us.subsPerConnCap(); got != MaxSubsPerConn {
		t.Fatalf("default cap = %d, want %d", got, MaxSubsPerConn)
	}
}

// W6: the subscribe snapshot is delivered to a sink that implements
// OnUserFillsSnapshot, bounded downstream by the watcher.
func TestUserStream_UserFillsSnapshotConsumed(t *testing.T) {
	sink := &snapshotSink{}
	us := NewUserStream()
	us.Sink = sink
	conn := &userStreamConn{stream: us, subs: map[string]bool{"0xabc": true}}
	frame, _ := json.Marshal(map[string]any{
		"channel": "userFills",
		"data": map[string]any{
			"isSnapshot": true,
			"user":       "0xABC",
			"fills": []map[string]any{{
				"coin": "BTC", "side": "B", "sz": "1", "px": "50000",
				"time": time.Now().UnixMilli(), "dir": "Open Long", "closedPnl": "0", "tid": 7,
			}},
		},
	})
	us.dispatch(frame, conn)
	if !sink.got {
		t.Fatal("snapshot must reach OnUserFillsSnapshot")
	}
	if sink.addr != "0xabc" {
		t.Fatalf("addr = %q, want 0xabc", sink.addr)
	}
	if len(sink.fills) != 1 || sink.fills[0].Tid != 7 {
		t.Fatalf("fills = %+v", sink.fills)
	}
	if got := us.Stats().UserFillsSnapshotsTaken; got != 1 {
		t.Fatalf("snapshots taken = %d, want 1", got)
	}
	if got := us.Stats().UserFillsSnapshotsIgnored; got != 0 {
		t.Fatalf("snapshots ignored = %d, want 0", got)
	}
}
