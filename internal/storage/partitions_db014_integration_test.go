//go:build integration

package storage

import (
	"context"
	"testing"
	"time"
)

func TestStorageEnsureTraderPartitions_DB014_Coverage(t *testing.T) {
	ctx := context.Background()
	pool := retentionPool(t)
	svc := NewRetentionService(pool)
	now := time.Now().UTC()
	if err := svc.EnsureTraderPartitions(ctx, now); err != nil {
		t.Fatalf("ensure: %v", err)
	}

	firstMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, table := range []string{"trader_trades", "trader_wallet_event"} {
		for i := 0; i < 3; i++ {
			month := firstMonth.AddDate(0, i, 0)
			name := table + "_" + month.Format("200601")
			var exists bool
			if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
				t.Fatalf("check %s: %v", name, err)
			}
			if !exists {
				t.Errorf("expected monthly partition %s", name)
			}
		}
	}

	start := weekStartUTC(now)
	for i := 0; i < 5; i++ {
		ws := start.AddDate(0, 0, 7*i)
		name := "trader_fill_buffer_" + weekKey(ws)
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
			t.Fatalf("check %s: %v", name, err)
		}
		if !exists {
			t.Errorf("expected weekly partition %s", name)
		}
	}
}

func TestRetention_RunFullCleanup_PartitionsDroppedField(t *testing.T) {
	ctx := context.Background()
	pool := retentionPool(t)
	svc := NewRetentionService(pool)
	res, err := svc.RunFullCleanup(ctx, DefaultRetentionConfig())
	if res == nil {
		t.Fatalf("result nil: %v", err)
	}
	_ = res.PartitionsDropped
}