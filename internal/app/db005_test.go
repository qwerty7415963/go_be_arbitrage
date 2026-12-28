package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/config"
	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

// DB-005 AC3: collectMetricsSnapshot propagates non-zero ws harvest pending
// and oldest-pending-age from the live source, and logFields emits them.
// The service ctx is intentionally never cancelled: with a nil repo the
// on-cancel flush would dereference it; the goroutine ends with the binary.
func TestCollectMetricsSnapshot_WSHarvestNonNull(t *testing.T) {
	svc := trader.NewWSHarvestService(nil, uuid.Nil, 500, time.Hour)
	go svc.Start(context.Background())

	addr := "0x" + strings.Repeat("a", 40)
	svc.Submit([]trader.WSTradeEvent{
		{Coin: "BTC", Time: time.Now().UTC(), Buyer: addr},
	})
	deadline := time.Now().Add(2 * time.Second)
	for svc.Stats().Pending != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("pending never became 1: %+v", svc.Stats())
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(25 * time.Millisecond)

	now := time.Now().UTC()
	snap := collectMetricsSnapshot(metricsSources{wsHarvest: svc}, newRetentionRunState().snapshot(), now)
	if snap.WSHarvestPending != 1 {
		t.Errorf("WSHarvestPending = %d, want 1", snap.WSHarvestPending)
	}
	if snap.WSHarvestOldestPendingAgeMs < 15 {
		t.Errorf("WSHarvestOldestPendingAgeMs = %d, want >= 15", snap.WSHarvestOldestPendingAgeMs)
	}
	m, _ := logFieldsMap(t, snap.logFields())
	if got := valueString(m, "ws_harvest_pending"); got != "1" {
		t.Errorf("ws_harvest_pending = %q, want 1", got)
	}
	if valueString(m, "ws_harvest_oldest_pending_age_ms") == "0" {
		t.Errorf("ws_harvest_oldest_pending_age_ms emitted as 0, want > 0")
	}
}

// DB-005 AC4: config.SyncDrainTimeout flows into SyncOptions.DrainTimeout;
// zero config keeps the 10s default.
func TestTraderSyncOptions_DrainTimeout(t *testing.T) {
	opts := traderSyncOptions(&config.Config{SyncDrainTimeout: 4 * time.Second})
	if opts.DrainTimeout != 4*time.Second {
		t.Errorf("DrainTimeout = %v, want 4s", opts.DrainTimeout)
	}
	def := traderSyncOptions(&config.Config{})
	if def.DrainTimeout != 10*time.Second {
		t.Errorf("zero config DrainTimeout = %v, want 10s", def.DrainTimeout)
	}
	if nilCfg := traderSyncOptions(nil); nilCfg.DrainTimeout != 10*time.Second {
		t.Errorf("nil config DrainTimeout = %v, want 10s", nilCfg.DrainTimeout)
	}
}
