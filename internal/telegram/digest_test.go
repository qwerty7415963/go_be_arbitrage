package telegram

import (
	"strings"
	"testing"
)

func TestRenderDigest_VI(t *testing.T) {
	body := RenderDigest(LocaleVI, DigestData{
		Wallet:        "0xabc",
		Link:          "https://app/traders/0xabc",
		Group:         "Alpha",
		WindowSeconds: 20,
		Total:         5,
		Items: []DigestItem{
			{Kind: "limit_placed", Coin: "@206", Side: "BUY", Count: 3, Size: 1200},
			{Kind: "position_closed", Coin: "SOL", Side: "LONG", Count: 2, Size: 4, PnL: 12.3},
		},
		More: 1,
	})
	for _, want := range []string{
		"TỔNG HỢP",
		"https://app/traders/0xabc",
		"Nhóm: Alpha",
		"20s · 5 sự kiện",
		"3× ĐẶT LIMIT @206 BUY",
		"KL 1,200",
		"2× ĐÓNG VỊ THẾ SOL LONG",
		"PnL +$12.3",
		"+1 nhóm khác",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("digest missing %q:\n%s", want, body)
		}
	}
}

func TestRenderDigest_EN(t *testing.T) {
	body := RenderDigest(LocaleEN, DigestData{
		Wallet:        "0xabc",
		WindowSeconds: 30,
		Total:         1,
		Items:         []DigestItem{{Kind: "order_canceled", Coin: "BTC", Side: "SELL", Count: 1}},
	})
	for _, want := range []string{"ACTIVITY DIGEST", "30s · 1 events", "1× CANCEL BTC SELL"} {
		if !strings.Contains(body, want) {
			t.Fatalf("digest missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Nhóm") {
		t.Fatalf("following/empty group must be omitted:\n%s", body)
	}
}
