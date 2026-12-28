package trader

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// DB-016 / 3.8 Queue saturation: submitting more batches than the bounded
// 4096-slot queue can hold never blocks; dropped events are counted by batch
// size; pending stays bounded; only accepted batches are merged/drained.
// Doc: docs/database-optimization/09-reliability-and-recovery.md §3.8, §6.
func TestDB016_QueueSaturation_BoundedQueueDropsByBatchSize(t *testing.T) {
	svc := NewWSHarvestService(nil, uuid.Nil, 4096, time.Hour)
	svc.logf = func(string, ...any) {}
	svc.persistFn = func(ctx context.Context, _ uuid.UUID, _ []string, _ []time.Time) error {
		return nil
	}
	addr := "0x" + strings.Repeat("a", 40)
	const batches = 5000
	const batchLen = 3

	for i := 0; i < batches; i++ {
		evs := make([]WSTradeEvent, batchLen)
		for j := range evs {
			evs[j] = WSTradeEvent{Coin: "BTC", Time: time.Unix(0, int64(i*1000+j)), Buyer: addr}
		}
		svc.Submit(evs) // must never block
	}

	acceptedBatches := int64(svc.queueCap)
	wantDropped := int64(batches-int(acceptedBatches)) * batchLen
	if got := svc.Stats().Dropped; got != wantDropped {
		t.Fatalf("Dropped = %d, want %d", got, wantDropped)
	}
	if got := svc.Stats().Pending; got != 0 {
		t.Errorf("Pending before Start = %d, want 0", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		svc.Start(ctx)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for svc.Stats().Merged == 0 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("Start did not consume queued batches")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-svc.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("Done not closed after cancel")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("Start did not return after Done")
	}

	st := svc.Stats()
	if wantMerged := acceptedBatches * batchLen; st.Merged != wantMerged {
		t.Errorf("Merged = %d, want %d (accepted batches only)", st.Merged, wantMerged)
	}
	if st.Pending != 0 {
		t.Errorf("Pending after drain = %d, want 0", st.Pending)
	}
	if st.Dropped != wantDropped {
		t.Errorf("Dropped after drain = %d, want %d", st.Dropped, wantDropped)
	}
}
