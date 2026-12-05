package notify

import (
	"math"
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

func fptr(v float64) *float64 { return &v }
func sptr(v string) *string   { return &v }
func bptr(v bool) *bool       { return &v }

func TestPreferenceCategory(t *testing.T) {
	cases := map[string]string{
		"limit_placed":        "order_algo_fills",
		"position_closed":     "order_algo_fills",
		"liquidation_warning": "liquidation_warnings",
		"deposit":             "deposits_withdrawals",
		"withdrawal":          "deposits_withdrawals",
		"unknown":             "",
	}
	for kind, want := range cases {
		if got := PreferenceCategory(kind); got != want {
			t.Errorf("%s: got %q want %q", kind, got, want)
		}
	}
}

func TestNotificationPreferences_EnabledDefaults(t *testing.T) {
	p := NotificationPreferences{LiquidationWarnings: true, OrderAlgoFills: true, DepositsWithdrawals: true}
	if !p.Enabled("liquidation_warnings") || !p.Enabled("order_algo_fills") || !p.Enabled("deposits_withdrawals") {
		t.Fatal("all-true defaults must enable every category")
	}
	off := NotificationPreferences{}
	if off.Enabled("liquidation_warnings") || off.Enabled("order_algo_fills") || off.Enabled("deposits_withdrawals") {
		t.Fatal("zero-value preferences must disable every category")
	}
	if !off.Enabled("other") {
		t.Fatal("unknown category must not be gated")
	}
}

func TestMapLiquidationWarning_Candidate(t *testing.T) {
	snap := trader.PositionSnapshotDTO{
		AsOf: nil,
		Positions: []trader.PositionDTO{
			{Coin: "btc", Side: "LONG", Size: 2, EntryPrice: fptr(100), MarkPrice: fptr(100), LiquidationPrice: fptr(96)},
			{Coin: "ETH", Side: "SHORT", Size: 1, EntryPrice: fptr(50), MarkPrice: fptr(50), LiquidationPrice: fptr(45)},
		},
	}
	intents := MapWalletEvents(trader.WalletEvent{Type: trader.EvtPositionUpdated, Wallet: "0xAbC", Data: snap})
	if len(intents) != 2 {
		t.Fatalf("got %d intents", len(intents))
	}
	btc := intents[0]
	if btc.Kind != "liquidation_warning" || btc.Data["coin"] != "BTC" || btc.Data["side"] != "LONG" {
		t.Fatalf("unexpected intent: %+v", btc)
	}
	if got := btc.Data["distance"].(float64); math.Abs(got-4.0) > 1e-9 {
		t.Fatalf("distance=%v want 4", got)
	}
	if btc.DedupKey != "user:00000000-0000-0000-0000-000000000000:liq:BTC:LONG" {
		t.Fatalf("dedup=%s", btc.DedupKey)
	}
}

func TestMapWalletEvents_TransferDepositWithdrawal(t *testing.T) {
	at := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	dep := trader.TransferDTO{Time: at, Hash: "0xhash1", Token: sptr("USDC"), Amount: fptr(100), UsdcValue: fptr(100), IsDeposit: bptr(true)}
	it, ok := MapWalletEvent(trader.WalletEvent{Type: trader.EvtTransferCreated, Wallet: "0xAbC", Data: dep})
	if !ok || it.Kind != "deposit" {
		t.Fatalf("got %+v ok=%v", it, ok)
	}
	if it.DedupKey != "user:00000000-0000-0000-0000-000000000000:transfer:0xhash1" {
		t.Fatalf("dedup=%s", it.DedupKey)
	}
	if it.Data["coin"] != "USDC" || it.Data["amount"] != 100.0 {
		t.Fatalf("data=%+v", it.Data)
	}

	wd := dep
	wd.Hash = "0xhash2"
	wd.IsDeposit = bptr(false)
	it2, ok := MapWalletEvent(trader.WalletEvent{Type: trader.EvtTransferCreated, Wallet: "0xabc", Data: wd})
	if !ok || it2.Kind != "withdrawal" {
		t.Fatalf("got %+v ok=%v", it2, ok)
	}
}

func TestMapWalletEvents_TransferSkipsNilIsDeposit(t *testing.T) {
	dep := trader.TransferDTO{Hash: "0xhash", IsDeposit: nil}
	if _, ok := MapWalletEvent(trader.WalletEvent{Type: trader.EvtTransferCreated, Wallet: "0xabc", Data: dep}); ok {
		t.Fatal("nil is_deposit must not map")
	}
}

func TestDispatcher_AdmitLiquidation_Hysteresis(t *testing.T) {
	d := &Dispatcher{}
	intent := func(dist float64) Intent {
		return Intent{Kind: "liquidation_warning", Wallet: "0xabc", DedupKey: "user:u:liq:BTC:LONG", Data: map[string]any{
			"coin": "BTC", "side": "LONG", "distance": dist,
		}}
	}

	ok, first := d.admitLiquidation(intent(4.0))
	if !ok || first.DedupKey != "user:u:liq:BTC:LONG" {
		t.Fatalf("first approach: ok=%v intent=%+v", ok, first)
	}
	if ok, _ := d.admitLiquidation(intent(4.5)); ok {
		t.Fatal("same approach must not emit twice")
	}
	if ok, _ := d.admitLiquidation(intent(6.0)); ok {
		t.Fatal("inside deadband must not emit")
	}
	if ok, _ := d.admitLiquidation(intent(10.5)); ok {
		t.Fatal("re-arm crossing must not emit")
	}
	ok, second := d.admitLiquidation(intent(4.0))
	if !ok || second.DedupKey != "user:u:liq:BTC:LONG:g1" {
		t.Fatalf("re-armed approach: ok=%v intent=%+v", ok, second)
	}
}
