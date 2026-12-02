package telegram

import (
	"strings"
	"testing"
)

func cloneData(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func TestMessage_Render_EventLayouts(t *testing.T) {
	base := map[string]string{
		"group": "Alpha", "who": "alice", "coin": "BTC", "side": "BUY", "size": "1.5",
		"price": "100", "notional": "150", "time": "2026-12-02T12:34:00Z",
		"wallet": "0xabc", "link": "http://x",
	}
	cases := []struct {
		name     string
		kind     string
		locale   Locale
		data     map[string]string
		want     []string
		unwanted []string
	}{
		{
			name: "position opened en", kind: MsgPositionOpened, locale: LocaleEN, data: cloneData(base),
			want: []string{"OPEN POSITION", "BTC BUY", "Group: Alpha", `<a href="http://x">0xabc</a>`, "Entry: $100.00", "Size: 1.5", "Value: $150.00", "Time: 12:34 02/12"},
		},
		{
			name: "limit vi", kind: MsgLimitPlaced, locale: LocaleVI, data: cloneData(base),
			want: []string{"ĐẶT LIMIT", "BTC BUY", "Nhóm: Alpha", "Giá đặt: $100.00", "KL: 1.5", "Giá trị: $150.00", "Thời gian: 12:34 02/12"},
		},
		{
			name: "close limit en", kind: MsgCloseLimitPlaced, locale: LocaleEN, data: cloneData(base),
			want: []string{"PLACE CLOSE LIMIT", "BTC BUY", "Order price: $100.00", "Size: 1.5", "Value: $150.00"},
		},
		{
			name: "canceled without notional", kind: MsgOrderCanceled, locale: LocaleVI, data: func() map[string]string {
				d := cloneData(base)
				delete(d, "notional")
				return d
			}(),
			want: []string{"HỦY LỆNH", "BTC BUY", "Giá đặt: $100.00", "KL: 1.5", "Giá trị: $150.00"},
		},
		{
			name: "tp with limit", kind: MsgTPPlaced, locale: LocaleEN, data: map[string]string{
				"group": "Alpha", "coin": "BTC", "side": "SELL", "size": "2",
				"trigger": "105", "price": "104", "notional": "150",
				"time": "2026-12-02T12:34:00Z", "wallet": "0xabc", "link": "http://x",
			},
			want: []string{"SET TP", "BTC SELL", "Trigger: $105.00", "Limit: $104.00", "Size: 2", "Value: $210.00"},
		},
		{
			name: "sl without limit", kind: MsgSLPlaced, locale: LocaleVI, data: map[string]string{
				"group": "Alpha", "coin": "BTC", "side": "SELL", "size": "2",
				"trigger": "95", "price": "0", "notional": "150",
				"time": "2026-12-02T12:34:00Z", "wallet": "0xabc", "link": "http://x",
			},
			want:     []string{"ĐẶT SL", "BTC SELL", "Giá kích hoạt: $95.00", "KL: 2", "Giá trị: $190.00"},
			unwanted: []string{"Giá giới hạn"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RenderMessage(tc.kind, tc.locale, tc.data)
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q: %s", want, out)
				}
			}
			for _, unwanted := range append([]string{"Following", "alice", "Xem ví", "View wallet", "{", "}"}, tc.unwanted...) {
				if strings.Contains(out, unwanted) {
					t.Fatalf("contains %q: %s", unwanted, out)
				}
			}
		})
	}
}

func TestMessage_Render_EventSuppressesFollowing(t *testing.T) {
	out := RenderMessage(MsgLimitPlaced, LocaleVI, map[string]string{
		"group": "Following", "coin": "BTC", "side": "BUY", "size": "1", "price": "100",
		"wallet": "0xabc", "link": "http://x",
	})
	if strings.Contains(out, "Following") || strings.Contains(out, "Nhóm:") {
		t.Fatalf("following should be suppressed: %s", out)
	}
	withGroup := RenderMessage(MsgLimitPlaced, LocaleVI, map[string]string{
		"group": "Alpha", "coin": "BTC", "side": "BUY", "size": "1", "price": "100",
		"wallet": "0xabc", "link": "http://x",
	})
	if !strings.Contains(withGroup, "Nhóm: Alpha") {
		t.Fatalf("group line missing: %s", withGroup)
	}
}

func TestMessage_Render_EventMissingValues(t *testing.T) {
	out := RenderMessage(MsgLimitPlaced, LocaleEN, map[string]string{
		"coin": "BTC", "side": "BUY", "wallet": "0xabc", "time": "bad",
	})
	for _, want := range []string{"Order price: —", "Size: —", "Value: —", "Time: —", "0xabc"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q: %s", want, out)
		}
	}
	if strings.Contains(out, "<a href") || strings.Contains(out, "{") {
		t.Fatalf("unexpected link or placeholder: %s", out)
	}
}

func TestMessage_Render_TakeProfitStopLoss(t *testing.T) {
	base := map[string]string{
		"group": "Alpha", "coin": "BTC", "side": "LONG",
		"size": "1", "entry": "100", "exit": "110", "net": "10", "fees": "1",
		"duration": "1h", "wallet": "0x3edad0649db466e6e7b9a0caa3e5d6ddc71b5ffe", "link": "http://x",
	}
	tp := RenderMessage(MsgPositionClosed, LocaleEN, base)
	for _, want := range []string{
		"TAKE PROFIT", "BTC LONG", "Group: Alpha", `<a href="http://x">0x3edad0649db466e6e7b9a0caa3e5d6ddc71b5ffe</a>`,
		"Entry: $100.00", "Exit: $110.00", "Size: 1", "Net PnL: <b>+$10</b>", "Duration: 1h",
	} {
		if !strings.Contains(tp, want) {
			t.Fatalf("tp missing %q: %s", want, tp)
		}
	}
	for _, unwanted := range []string{"fees", "Xem ví", "View wallet", "${entry}", "${exit}"} {
		if strings.Contains(tp, unwanted) {
			t.Fatalf("tp contains %q: %s", unwanted, tp)
		}
	}
	neg := map[string]string{}
	for k, v := range base {
		neg[k] = v
	}
	neg["net"] = "-5"
	sl := RenderMessage(MsgPositionClosed, LocaleEN, neg)
	if !strings.Contains(sl, "STOP LOSS") || !strings.Contains(sl, "Net PnL: <b>-$5</b>") {
		t.Fatalf("sl: %s", sl)
	}
}

func TestMessage_Render_CloseMissingFields(t *testing.T) {
	out := RenderMessage(MsgStopLoss, LocaleVI, map[string]string{
		"coin": "IMX", "side": "SELL", "size": "116", "net": "-0.2668",
		"wallet": "0x3edad0649db466e6e7b9a0caa3e5d6ddc71b5ffe", "link": "http://x",
	})
	for _, want := range []string{
		"CẮT LỖ", "IMX SELL", "<a href=\"http://x\">0x3edad0649db466e6e7b9a0caa3e5d6ddc71b5ffe</a>",
		"Giá vào: —", "Giá ra: —", "KL: 116", "PnL ròng: <b>-$0.27</b>", "Thời gian: —",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q: %s", want, out)
		}
	}
	for _, unwanted := range []string{"Following", "${entry}", "${exit}", "{duration}", "phí"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("contains %q: %s", unwanted, out)
		}
	}
}

func TestMessage_Render_CloseNumberFormatting(t *testing.T) {
	out := RenderMessage(MsgStopLoss, LocaleEN, map[string]string{
		"coin": "PEPE", "side": "SELL", "size": "1234.56789",
		"entry": "0.00000123", "exit": "1234.5", "net": "-1234.567", "duration": "90061",
		"wallet": "0xabc", "link": "http://x",
	})
	for _, want := range []string{
		"Entry: $0.00000123", "Exit: $1,234.50", "Size: 1,234.5679",
		"Net PnL: <b>-$1,234.57</b>", "Duration: 1d 1h",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q: %s", want, out)
		}
	}
}

func TestMessage_Render_CloseSuppressesFollowing(t *testing.T) {
	out := RenderMessage(MsgStopLoss, LocaleVI, map[string]string{
		"group": "Following", "coin": "IMX", "side": "SELL", "size": "1", "net": "1",
		"wallet": "0xabc", "link": "http://x",
	})
	if strings.Contains(out, "Following") {
		t.Fatalf("following should be suppressed: %s", out)
	}
	withGroup := RenderMessage(MsgStopLoss, LocaleVI, map[string]string{
		"group": "Alpha", "coin": "IMX", "side": "SELL", "size": "1", "net": "1",
		"wallet": "0xabc", "link": "http://x",
	})
	if !strings.Contains(withGroup, "Nhóm: Alpha") {
		t.Fatalf("group line missing: %s", withGroup)
	}
}
