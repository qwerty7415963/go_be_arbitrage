package telegram

import (
	"fmt"
	"strconv"
	"strings"
)

// DigestItem is one grouped line in a digest message.
type DigestItem struct {
	Kind  string
	Coin  string
	Side  string
	Count int
	Size  float64
	PnL   float64
}

// DigestData is the render input for a digest message.
type DigestData struct {
	Wallet        string
	Link          string
	Group         string
	WindowSeconds int
	Total         int
	Items         []DigestItem
	More          int
}

// RenderDigest renders one aggregated activity message.
func RenderDigest(locale Locale, data DigestData) string {
	if data.Total <= 0 {
		return ""
	}
	title := "📊 <b>TỔNG HỢP</b>"
	eventsLabel := "sự kiện"
	if locale == LocaleEN {
		title = "📊 <b>ACTIVITY DIGEST</b>"
		eventsLabel = "events"
	}

	var b strings.Builder
	b.WriteString(title)
	if data.Wallet != "" {
		b.WriteString(" — ")
		if data.Link != "" {
			fmt.Fprintf(&b, `<a href="%s">%s</a>`, data.Link, data.Wallet)
		} else {
			b.WriteString(data.Wallet)
		}
	}
	b.WriteString("\n")
	if group := strings.TrimSpace(data.Group); group != "" && !strings.EqualFold(group, "Following") {
		if locale == LocaleEN {
			fmt.Fprintf(&b, "Group: %s\n", group)
		} else {
			fmt.Fprintf(&b, "Nhóm: %s\n", group)
		}
	}
	window := data.WindowSeconds
	if window <= 0 {
		window = 20
	}
	fmt.Fprintf(&b, "%ds · %d %s\n", window, data.Total, eventsLabel)

	for _, item := range data.Items {
		b.WriteString("• ")
		fmt.Fprintf(&b, "%d× %s", item.Count, digestAction(locale, item.Kind))
		coin := strings.ToUpper(strings.TrimSpace(item.Coin))
		if coin != "" {
			b.WriteString(" ")
			b.WriteString(coin)
			if side := strings.ToUpper(strings.TrimSpace(item.Side)); side != "" {
				b.WriteString(" ")
				b.WriteString(side)
			}
		}
		if item.Size > 0 {
			if locale == LocaleEN {
				b.WriteString(" · Size ")
			} else {
				b.WriteString(" · KL ")
			}
			b.WriteString(formatGroupedTrimmed(item.Size, 4))
		}
		if item.PnL != 0 {
			b.WriteString(" · PnL ")
			b.WriteString(formatSignedUSDValue(strconv.FormatFloat(item.PnL, 'f', -1, 64)))
		}
		b.WriteString("\n")
	}
	if data.More > 0 {
		if locale == LocaleEN {
			fmt.Fprintf(&b, "… +%d more groups\n", data.More)
		} else {
			fmt.Fprintf(&b, "… +%d nhóm khác\n", data.More)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func digestAction(locale Locale, kind string) string {
	vi, en := "SỰ KIỆN", "EVENT"
	switch normalizeKind(kind) {
	case MsgLimitPlaced:
		vi, en = "ĐẶT LIMIT", "PLACE LIMIT"
	case MsgCloseLimitPlaced:
		vi, en = "ĐẶT LIMIT ĐÓNG", "PLACE CLOSE LIMIT"
	case MsgOrderCanceled:
		vi, en = "HỦY LỆNH", "CANCEL"
	case MsgTPPlaced:
		vi, en = "ĐẶT TP", "SET TP"
	case MsgSLPlaced:
		vi, en = "ĐẶT SL", "SET SL"
	case MsgPositionOpened:
		vi, en = "MỞ VỊ THẾ", "OPEN"
	case MsgPositionClosed:
		vi, en = "ĐÓNG VỊ THẾ", "CLOSE"
	case MsgTakeProfit:
		vi, en = "CHỐT LỜI", "TAKE PROFIT"
	case MsgStopLoss:
		vi, en = "CẮT LỖ", "STOP LOSS"
	}
	if locale == LocaleEN {
		return en
	}
	return vi
}
