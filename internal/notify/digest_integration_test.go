//go:build integration

package notify

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDispatcher_DigestFlush(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	userID := seedNotifyUser(t, pool)
	d := NewDispatcher(repo, DigestConfig{
		Window: time.Second, MinEvents: 2, MaxGroups: 6,
		HFTOrderThreshold: 1, HFTHold: time.Minute,
	})

	meta := DispatchMeta{UserID: userID, ChatID: 12345, Wallet: "0xabc"}
	for i := 0; i < 4; i++ {
		intent := Intent{
			Kind:     "limit_placed",
			DedupKey: fmt.Sprintf("user:%s:order:%d:created", userID, i),
			Wallet:   "0xabc",
			Data:     map[string]any{"coin": "BTC", "side": "BUY", "size": 1.0, "price": 100.0},
		}
		if err := d.Dispatch(ctx, intent, meta); err != nil {
			t.Fatalf("dispatch: %v", err)
		}
	}
	if err := d.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*)::int FROM telegram_outbox WHERE user_id=$1 AND dedup_key LIKE '%:digest:%'`,
		userID).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("digest rows=%d want 1", count)
	}
	var body string
	if err := pool.QueryRow(ctx,
		`SELECT body FROM telegram_outbox WHERE user_id=$1 AND dedup_key LIKE '%:digest:%'`,
		userID).Scan(&body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if !strings.Contains(body, "3×") || !strings.Contains(body, "ĐẶT LIMIT") {
		t.Fatalf("unexpected digest body:\n%s", body)
	}
}

func TestDispatcher_DigestSingleEventPassThrough(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	userID := seedNotifyUser(t, pool)
	d := NewDispatcher(repo, DigestConfig{Window: time.Second, MinEvents: 2, MaxGroups: 6})

	meta := DispatchMeta{UserID: userID, ChatID: 12346, Wallet: "0xabc"}
	intent := Intent{
		Kind:     "limit_placed",
		DedupKey: fmt.Sprintf("user:%s:order:1:created", userID),
		Wallet:   "0xabc",
		Data:     map[string]any{"coin": "BTC", "side": "BUY", "size": 1.0, "price": 100.0},
	}
	if err := d.Dispatch(ctx, intent, meta); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if err := d.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*)::int FROM telegram_outbox WHERE user_id=$1 AND (dedup_key IS NULL OR dedup_key NOT LIKE '%:digest:%')`,
		userID).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("individual rows=%d want 1", count)
	}
	var body string
	if err := pool.QueryRow(ctx,
		`SELECT body FROM telegram_outbox WHERE user_id=$1 ORDER BY id DESC LIMIT 1`,
		userID).Scan(&body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if !strings.Contains(body, "ĐẶT LIMIT") || strings.Contains(body, "TỔNG HỢP") {
		t.Fatalf("unexpected individual body:\n%s", body)
	}
}

func TestDispatcher_FillsBypassHFTDigest(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	userID := seedNotifyUser(t, pool)
	d := NewDispatcher(repo, DigestConfig{
		Window: time.Second, MinEvents: 2, MaxGroups: 6,
		HFTOrderThreshold: 1, HFTHold: time.Minute,
	})

	meta := DispatchMeta{UserID: userID, ChatID: 12347, Wallet: "0xabc"}
	for i, kind := range []string{"position_opened", "position_closed"} {
		intent := Intent{
			Kind:     kind,
			DedupKey: fmt.Sprintf("user:%s:fill:%d", userID, i),
			Wallet:   "0xabc",
			Data:     map[string]any{"coin": "BTC", "side": "BUY", "size": 1.0, "price": 100.0, "net": 1.0},
		}
		if err := d.Dispatch(ctx, intent, meta); err != nil {
			t.Fatalf("dispatch %s: %v", kind, err)
		}
	}
	if err := d.Flush(ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}

	var rows, digests int
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*)::int FROM telegram_outbox WHERE user_id=$1`, userID).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT COUNT(*)::int FROM telegram_outbox WHERE user_id=$1 AND dedup_key LIKE '%:digest:%'`,
		userID).Scan(&digests); err != nil {
		t.Fatalf("digest count: %v", err)
	}
	if rows != 2 || digests != 0 {
		t.Fatalf("rows=%d digests=%d want 2/0", rows, digests)
	}
}
