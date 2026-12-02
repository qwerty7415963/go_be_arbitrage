package telegram

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type MessageView struct {
	Title  string
	Group  string
	Wallet string
	Link   string
	Rows   []MessageRow
}

type MessageRow struct {
	Label string
	Value string
}

func isEventViewKind(kind string) bool {
	switch kind {
	case MsgPositionOpened, MsgLimitPlaced, MsgCloseLimitPlaced, MsgOrderCanceled, MsgTPPlaced, MsgSLPlaced:
		return true
	}
	return false
}

func renderEventMessage(kind string, locale Locale, m map[string]string) string {
	view := buildEventView(kind, locale, m)
	if view.Title == "" {
		return ""
	}
	return renderEventView(view, locale)
}

func buildEventView(kind string, locale Locale, m map[string]string) MessageView {
	coin := strings.ToUpper(strings.TrimSpace(lookup(m, "coin")))
	side := strings.ToUpper(strings.TrimSpace(lookup(m, "side")))
	view := MessageView{
		Title:  eventTitle(kind, locale, coin, side),
		Group:  strings.TrimSpace(lookup(m, "group")),
		Wallet: strings.TrimSpace(lookup(m, "wallet")),
		Link:   strings.TrimSpace(lookup(m, "link")),
	}
	if view.Title == "" {
		return MessageView{}
	}

	size := formatSizeValue(lookup(m, "size"))
	timeText := formatEventTimeValue(m)
	sizeLabel := eventLabel(locale, "KL", "Size")
	valueLabel := eventLabel(locale, "Giá trị", "Value")
	timeLabel := eventLabel(locale, "Thời gian", "Time")

	switch kind {
	case MsgPositionOpened:
		view.Rows = []MessageRow{
			{Label: eventLabel(locale, "Giá vào", "Entry"), Value: formatPriceValue(lookup(m, "price"))},
			{Label: sizeLabel, Value: size},
			{Label: valueLabel, Value: eventValue(m, false)},
			{Label: timeLabel, Value: timeText},
		}
	case MsgLimitPlaced, MsgCloseLimitPlaced, MsgOrderCanceled:
		view.Rows = []MessageRow{
			{Label: eventLabel(locale, "Giá đặt", "Order price"), Value: formatPriceValue(lookup(m, "price"))},
			{Label: sizeLabel, Value: size},
			{Label: valueLabel, Value: eventValue(m, false)},
			{Label: timeLabel, Value: timeText},
		}
	case MsgTPPlaced, MsgSLPlaced:
		rows := []MessageRow{
			{Label: eventLabel(locale, "Giá kích hoạt", "Trigger"), Value: formatPriceValue(lookup(m, "trigger"))},
		}
		if limit, ok := parseFloatValue(lookup(m, "price")); ok && limit > 0 {
			rows = append(rows, MessageRow{
				Label: eventLabel(locale, "Giá giới hạn", "Limit"),
				Value: formatPriceValue(lookup(m, "price")),
			})
		}
		rows = append(rows,
			MessageRow{Label: sizeLabel, Value: size},
			MessageRow{Label: valueLabel, Value: eventValue(m, true)},
			MessageRow{Label: timeLabel, Value: timeText},
		)
		view.Rows = rows
	default:
		return MessageView{}
	}
	return view
}

func eventTitle(kind string, locale Locale, coin, side string) string {
	var emoji, vi, en string
	switch kind {
	case MsgPositionOpened:
		emoji, vi, en = "🟢", "MỞ VỊ THẾ", "OPEN POSITION"
	case MsgLimitPlaced:
		emoji, vi, en = "📌", "ĐẶT LIMIT", "PLACE LIMIT"
	case MsgCloseLimitPlaced:
		emoji, vi, en = "📌", "ĐẶT LIMIT ĐÓNG", "PLACE CLOSE LIMIT"
	case MsgOrderCanceled:
		emoji, vi, en = "🗑", "HỦY LỆNH", "CANCEL ORDER"
	case MsgTPPlaced:
		emoji, vi, en = "🎯", "ĐẶT TP", "SET TP"
	case MsgSLPlaced:
		emoji, vi, en = "🛑", "ĐẶT SL", "SET SL"
	default:
		return ""
	}
	action := vi
	if locale == LocaleEN {
		action = en
	}
	title := fmt.Sprintf("%s <b>%s</b>", emoji, action)
	if coin != "" {
		title += " — " + coin
		if side != "" {
			title += " " + side
		}
	}
	return title
}

func eventLabel(locale Locale, vi, en string) string {
	if locale == LocaleEN {
		return en
	}
	return vi
}

func eventValue(m map[string]string, useTrigger bool) string {
	size, ok := parseFloatValue(lookup(m, "size"))
	if !ok || size <= 0 {
		return missingValue
	}
	if useTrigger {
		price, ok := parseFloatValue(lookup(m, "trigger"))
		if !ok || price <= 0 {
			return missingValue
		}
		return formatPriceValue(strconv.FormatFloat(size*price, 'f', -1, 64))
	}
	if notional, ok := parseFloatValue(lookup(m, "notional")); ok && notional > 0 {
		return formatPriceValue(lookup(m, "notional"))
	}
	price, ok := parseFloatValue(lookup(m, "price"))
	if !ok || price <= 0 {
		return missingValue
	}
	return formatPriceValue(strconv.FormatFloat(size*price, 'f', -1, 64))
}

func formatEventTimeValue(m map[string]string) string {
	if t, ok := parseMessageTime(m); ok {
		return t.Format("15:04 02/01")
	}
	return missingValue
}

func parseMessageTime(m map[string]string) (time.Time, bool) {
	for _, key := range []string{"time", "Time", "timestamp", "Timestamp", "occurred_at", "at", "datetime", "Datetime"} {
		raw := strings.TrimSpace(m[key])
		if raw == "" {
			continue
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			"2006-01-02 15:04:05.999999999 -0700 MST",
			"2006-01-02 15:04:05 -0700 MST",
			"2006-01-02 15:04:05",
			"15:04 02/01",
			"02/01 15:04",
		} {
			if t, err := time.Parse(layout, raw); err == nil && !t.IsZero() {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func formatGroupText(group string, locale Locale) string {
	group = strings.TrimSpace(group)
	if group == "" || strings.EqualFold(group, "Following") {
		return ""
	}
	label := "Nhóm"
	if locale == LocaleEN {
		label = "Group"
	}
	return fmt.Sprintf("%s: %s", label, group)
}

func renderEventView(view MessageView, locale Locale) string {
	var b strings.Builder
	b.WriteString(view.Title)
	b.WriteString("\n")
	if group := formatGroupText(view.Group, locale); group != "" {
		b.WriteString(group)
		b.WriteString("\n")
	}
	if view.Wallet != "" {
		if view.Link != "" {
			fmt.Fprintf(&b, "<a href=\"%s\">%s</a>\n", view.Link, view.Wallet)
		} else {
			b.WriteString(view.Wallet)
			b.WriteString("\n")
		}
	}
	for _, row := range view.Rows {
		if row.Label == "" {
			continue
		}
		fmt.Fprintf(&b, "%s: %s\n", row.Label, row.Value)
	}
	return strings.TrimRight(b.String(), "\n")
}
