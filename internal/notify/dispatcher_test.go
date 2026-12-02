package notify

import (
	"testing"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/trader"
)

type fakeCloseDurationProvider struct {
	sec       int64
	ok        bool
	calls     int
	gotWallet string
	gotFill   trader.FillDTO
}

func (f *fakeCloseDurationProvider) CloseDurationForFill(wallet string, fill trader.FillDTO) (int64, bool) {
	f.calls++
	f.gotWallet = wallet
	f.gotFill = fill
	return f.sec, f.ok
}

func TestDispatcher_EnrichCloseDuration(t *testing.T) {
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	fake := &fakeCloseDurationProvider{sec: 3661, ok: true}
	d := &Dispatcher{durationProvider: fake}
	intent := Intent{
		Kind:   "position_closed",
		Wallet: "0xabc",
		Data: map[string]any{
			"coin": "BTC", "dir": "Close Long", "time": at, "start_position": "1",
		},
	}

	d.enrichCloseDuration(&intent)

	if got := intent.Data["duration"]; got != int64(3661) {
		t.Fatalf("duration=%v want 3661", got)
	}
	if fake.calls != 1 || fake.gotWallet != "0xabc" {
		t.Fatalf("provider calls=%d wallet=%q", fake.calls, fake.gotWallet)
	}
	if fake.gotFill.Coin != "BTC" || fake.gotFill.Dir != "Close Long" || !fake.gotFill.Time.Equal(at) || fake.gotFill.StartPosition != "1" {
		t.Fatalf("provider fill=%+v", fake.gotFill)
	}
}

func TestDispatcher_EnrichCloseDurationSkipsKnownOrUnknown(t *testing.T) {
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	fake := &fakeCloseDurationProvider{sec: 1, ok: true}
	d := &Dispatcher{durationProvider: fake}

	known := Intent{Kind: "position_closed", Wallet: "0xabc", Data: map[string]any{
		"coin": "BTC", "dir": "Close Long", "time": at, "start_position": "1", "duration": int64(5),
	}}
	d.enrichCloseDuration(&known)
	if fake.calls != 0 || known.Data["duration"] != int64(5) {
		t.Fatalf("known duration must be preserved, calls=%d data=%v", fake.calls, known.Data)
	}

	missingTime := Intent{Kind: "position_closed", Wallet: "0xabc", Data: map[string]any{
		"coin": "BTC", "dir": "Close Long", "start_position": "1",
	}}
	d.enrichCloseDuration(&missingTime)
	if fake.calls != 0 {
		t.Fatalf("missing time must not call provider, calls=%d", fake.calls)
	}

	opened := Intent{Kind: "position_opened", Wallet: "0xabc", Data: map[string]any{
		"coin": "BTC", "dir": "Open Long", "time": at, "start_position": "0",
	}}
	d.enrichCloseDuration(&opened)
	if fake.calls != 0 {
		t.Fatalf("non-close must not call provider, calls=%d", fake.calls)
	}
}
