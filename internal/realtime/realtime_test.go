package realtime

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSubscriptionBudget_Total(t *testing.T) {
	b := SubscriptionBudget{Coins: 234, Priority: 8, FeedsPer: 2, Warn: 900, Limit: 1000}
	if b.Total() != 250 {
		t.Fatalf("got %d", b.Total())
	}
}

func TestSubscriptionBudget_Validate(t *testing.T) {
	b := SubscriptionBudget{Coins: 300, Priority: 8, FeedsPer: 2, Warn: 900, Limit: 1000}
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	b2 := SubscriptionBudget{Coins: 996, Priority: 8, FeedsPer: 2, Warn: 900, Limit: 1000}
	if err := b2.Validate(); err == nil {
		t.Fatal("expected error")
	}
}

func TestFillKey(t *testing.T) {
	id := uuid.New()
	tm := time.UnixMilli(123)
	k := FillKey(id, "0xabc", "BTC", 42, tm)
	if k == "" {
		t.Fatal("empty")
	}
}

func TestSelectPriorityWallets(t *testing.T) {
	now := time.Now()
	early := now.Add(-time.Hour)
	ws := []WatchedWallet{
		{WalletAddress: "0xbbb", HasGroupAlert: false, FollowCreatedAt: &now},
		{WalletAddress: "0xaaa", HasGroupAlert: true, GroupAddedAt: &early},
	}
	got := SelectPriorityWallets(ws, 1)
	if len(got) != 1 || got[0] != "0xaaa" {
		t.Fatalf("got %v", got)
	}
}
