package telegram

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Message kinds.
const (
	MsgLimitPlaced        = "limit_placed"
	MsgCloseLimitPlaced   = "close_limit_placed"
	MsgOrderCanceled      = "order_canceled"
	MsgPositionOpened     = "position_opened"
	MsgPositionClosed     = "position_closed"
	MsgTakeProfit         = "take_profit"
	MsgStopLoss           = "stop_loss"
	MsgTPPlaced           = "tp_placed"
	MsgSLPlaced           = "sl_placed"
	MsgLiquidationWarning = "liquidation_warning"
	MsgDeposit            = "deposit"
	MsgWithdrawal         = "withdrawal"
)

var placeholderRe = regexp.MustCompile(`\{[^}]+\}`)

var templates = map[string]map[Locale]string{
	MsgTakeProfit: {
		LocaleVI: "✅ <b>CHỐT LỜI</b> — {COIN} {SIDE}\n{group_line}<a href=\"{link}\">{wallet}</a>\nGiá vào: {entry}\nGiá ra: {exit}\nKL: {size} · PnL ròng: <b>{net}</b>\nThời gian: {duration}",
		LocaleEN: "✅ <b>TAKE PROFIT</b> — {COIN} {SIDE}\n{group_line}<a href=\"{link}\">{wallet}</a>\nEntry: {entry}\nExit: {exit}\nSize: {size} · Net PnL: <b>{net}</b>\nDuration: {duration}",
	},
	MsgStopLoss: {
		LocaleVI: "❌ <b>CẮT LỖ</b> — {COIN} {SIDE}\n{group_line}<a href=\"{link}\">{wallet}</a>\nGiá vào: {entry}\nGiá ra: {exit}\nKL: {size} · PnL ròng: <b>{net}</b>\nThời gian: {duration}",
		LocaleEN: "❌ <b>STOP LOSS</b> — {COIN} {SIDE}\n{group_line}<a href=\"{link}\">{wallet}</a>\nEntry: {entry}\nExit: {exit}\nSize: {size} · Net PnL: <b>{net}</b>\nDuration: {duration}",
	},
	MsgLiquidationWarning: {
		LocaleVI: "⚠️ <b>CẢNH BÁO THANH LÝ</b> — {coin} {side}\n{group_line}<a href=\"{link}\">{wallet}</a>\nKL: {size} · Giá thanh lý: {liquidation_price}\nKhoảng cách: <b>{distance}%</b>",
		LocaleEN: "⚠️ <b>LIQUIDATION WARNING</b> — {coin} {side}\n{group_line}<a href=\"{link}\">{wallet}</a>\nSize: {size} · Liquidation: {liquidation_price}\nDistance: <b>{distance}%</b>",
	},
	MsgDeposit: {
		LocaleVI: "⬇️ <b>NẠP TIỀN</b>\n{group_line}<a href=\"{link}\">{wallet}</a>\nSố lượng: {amount} {coin}\nGiá trị: {usdc_value} USDC",
		LocaleEN: "⬇️ <b>DEPOSIT</b>\n{group_line}<a href=\"{link}\">{wallet}</a>\nAmount: {amount} {coin}\nValue: {usdc_value} USDC",
	},
	MsgWithdrawal: {
		LocaleVI: "⬆️ <b>RÚT TIỀN</b>\n{group_line}<a href=\"{link}\">{wallet}</a>\nSố lượng: {amount} {coin}\nGiá trị: {usdc_value} USDC",
		LocaleEN: "⬆️ <b>WITHDRAWAL</b>\n{group_line}<a href=\"{link}\">{wallet}</a>\nAmount: {amount} {coin}\nValue: {usdc_value} USDC",
	},
}

func normalizeKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "limitplaced", "limit_placed", "limit placed":
		return MsgLimitPlaced
	case "closelimitplaced", "close_limit_placed", "close order placed", "close_limit":
		return MsgCloseLimitPlaced
	case "ordercanceled", "order_canceled", "order_cancelled", "canceled":
		return MsgOrderCanceled
	case "positionopened", "position_opened", "opened":
		return MsgPositionOpened
	case "positionclosed", "position_closed", "closed":
		return MsgPositionClosed
	case "takeprofit", "take_profit", "tp":
		return MsgTakeProfit
	case "stoploss", "stop_loss", "sl":
		return MsgStopLoss
	case "tpplaced", "tp_placed", "take_profit_set", "tp_set":
		return MsgTPPlaced
	case "slplaced", "sl_placed", "stop_loss_set", "sl_set":
		return MsgSLPlaced
	default:
		return k
	}
}

func isNegative(v string) bool {
	v = strings.TrimSpace(v)
	return strings.HasPrefix(v, "-")
}

func toMap(data interface{}) map[string]string {
	out := map[string]string{}
	if data == nil {
		return out
	}
	if m, ok := data.(map[string]string); ok {
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	if m, ok := data.(map[string]interface{}); ok {
		for k, v := range m {
			if t, ok := v.(time.Time); ok {
				out[k] = t.Format(time.RFC3339Nano)
				continue
			}
			out[k] = fmt.Sprintf("%v", v)
		}
		return out
	}
	v := reflect.ValueOf(data)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return out
	}
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		f := t.Field(i)
		name := f.Name
		val := v.Field(i)
		str := ""
		switch val.Kind() {
		case reflect.Pointer:
			if !val.IsNil() {
				if t, ok := val.Elem().Interface().(time.Time); ok {
					str = t.Format(time.RFC3339Nano)
				} else {
					str = fmt.Sprintf("%v", val.Elem().Interface())
				}
			}
		default:
			if t, ok := val.Interface().(time.Time); ok {
				str = t.Format(time.RFC3339Nano)
			} else {
				str = fmt.Sprintf("%v", val.Interface())
			}
		}
		out[name] = str
		out[strings.ToLower(name)] = str
		// json tag
		if tag := f.Tag.Get("json"); tag != "" && tag != "-" {
			key := strings.Split(tag, ",")[0]
			if key != "" {
				out[key] = str
			}
		}
	}
	return out
}

func lookup(data map[string]string, placeholder string) string {
	// exact
	if v, ok := data[placeholder]; ok {
		return v
	}
	// lower
	low := strings.ToLower(placeholder)
	if v, ok := data[low]; ok {
		return v
	}
	// normalized
	norm := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, placeholder)
	for k, v := range data {
		if strings.EqualFold(strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				return r
			}
			return -1
		}, k), norm) {
			return v
		}
	}
	// aliases
	aliasMap := map[string][]string{
		"group":    {"group", "GroupName", "groupname"},
		"who":      {"who", "Who"},
		"coin":     {"coin", "Coin", "COIN"},
		"side":     {"side", "Side", "SIDE"},
		"size":     {"size", "Size"},
		"price":    {"price", "Price"},
		"notional": {"notional", "Notional"},
		"time":     {"time", "Time", "datetime", "Datetime", "HHMMDDMM"},
		"link":     {"link", "Link"},
		"entry":    {"entry", "Entry"},
		"exit":     {"exit", "Exit"},
		"net":      {"net", "Net", "pnl", "PnL", "closedpnl"},
		"fees":     {"fees", "Fees"},
		"duration": {"duration", "Duration"},
		"trigger":  {"trigger", "Trigger"},
		"mark":     {"mark", "Mark"},
	}
	normLow := strings.ToLower(norm)
	for _, cand := range aliasMap[normLow] {
		if v, ok := data[cand]; ok {
			return v
		}
		if v, ok := data[strings.ToLower(cand)]; ok {
			return v
		}
	}
	return ""
}

const missingValue = "—"

func parseFloatValue(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == missingValue {
		return 0, false
	}
	raw = strings.TrimPrefix(raw, "$")
	raw = strings.ReplaceAll(raw, ",", "")
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func trimZeros(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "" || s == "-" {
		return "0"
	}
	return s
}

func groupIntegers(s string) string {
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	intPart, frac, hasFrac := strings.Cut(s, ".")
	for i := len(intPart) - 3; i > 0; i -= 3 {
		intPart = intPart[:i] + "," + intPart[i:]
	}
	out := intPart
	if hasFrac && frac != "" {
		out += "." + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}

func formatGroupedFixed(v float64, decimals int) string {
	return groupIntegers(strconv.FormatFloat(v, 'f', decimals, 64))
}

func formatGroupedTrimmed(v float64, decimals int) string {
	s := trimZeros(strconv.FormatFloat(v, 'f', decimals, 64))
	return groupIntegers(s)
}

func formatPriceValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == missingValue {
		return missingValue
	}
	if strings.Contains(raw, "$") {
		return raw
	}
	v, ok := parseFloatValue(raw)
	if !ok {
		return missingValue
	}
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	var s string
	switch {
	case v >= 1000:
		s = formatGroupedFixed(v, 2)
	case v >= 1:
		s = strconv.FormatFloat(v, 'f', 2, 64)
	case v >= 0.01:
		s = strconv.FormatFloat(v, 'f', 4, 64)
	case v == 0:
		s = "0.00"
	default:
		log := math.Floor(math.Log10(v))
		decimals := int(math.Min(math.Max(0, 6-log-1), 20))
		s = trimZeros(strconv.FormatFloat(v, 'f', decimals, 64))
	}
	return sign + "$" + s
}

func formatSignedUSDValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == missingValue {
		return missingValue
	}
	if strings.Contains(raw, "$") {
		return raw
	}
	v, ok := parseFloatValue(raw)
	if !ok {
		return missingValue
	}
	sign := "+"
	if v < 0 {
		sign = "-"
		v = -v
	}
	return sign + "$" + formatGroupedTrimmed(v, 2)
}

func formatSizeValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == missingValue {
		return missingValue
	}
	v, ok := parseFloatValue(raw)
	if !ok {
		return raw
	}
	return formatGroupedTrimmed(v, 4)
}

func formatDurationValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == missingValue {
		return missingValue
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return raw
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return missingValue
	}
	total := int64(v)
	days := total / 86400
	hours := (total % 86400) / 3600
	minutes := (total % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%ds", total)
}

func formatCloseMessageData(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+5)
	for k, v := range m {
		out[k] = v
	}
	out["entry"] = formatPriceValue(lookup(m, "entry"))
	out["exit"] = formatPriceValue(lookup(m, "exit"))
	out["size"] = formatSizeValue(lookup(m, "size"))
	out["net"] = formatSignedUSDValue(lookup(m, "net"))
	out["duration"] = formatDurationValue(lookup(m, "duration"))
	return out
}

func groupLine(m map[string]string, locale Locale) string {
	group := formatGroupText(lookup(m, "group"), locale)
	if group == "" {
		return ""
	}
	return group + "\n"
}

func RenderMessage(args ...interface{}) string {
	// parse locale/kind/data
	locale := LocaleVI
	kind := ""
	var data interface{}
	for _, a := range args {
		switch v := a.(type) {
		case Locale:
			locale = v
		case string:
			// could be locale or kind; if valid locale, treat as locale
			if Locale(v).IsValid() {
				locale = Locale(v)
			} else if kind == "" {
				kind = v
			} else {
				// data as string? ignore
			}
		default:
			data = v
		}
	}
	if !locale.IsValid() {
		locale = LocaleVI
	}
	m := toMap(data)
	nk := normalizeKind(kind)
	if nk == MsgPositionClosed {
		netVal := lookup(m, "net")
		if netVal == "" {
			netVal = lookup(m, "pnl")
		}
		if isNegative(netVal) {
			nk = MsgStopLoss
		} else {
			nk = MsgTakeProfit
		}
	}
	if isEventViewKind(nk) {
		return renderEventMessage(nk, locale, m)
	}
	tplMap := templates[nk]
	if tplMap == nil {
		return ""
	}
	tpl, ok := tplMap[locale]
	if !ok {
		tpl = tplMap[LocaleVI]
	}
	m = formatCloseMessageData(m)
	return placeholderRe.ReplaceAllStringFunc(tpl, func(ph string) string {
		key := strings.Trim(ph, "{}")
		if key == "group_line" {
			return groupLine(m, locale)
		}
		if strings.TrimSpace(key) == "HH:MM DD/MM" {
			return resolveMessageTime(m).Format("15:04 02/01")
		}
		val := lookup(m, key)
		if val == "" {
			return ph
		}
		return val
	})
}

func resolveMessageTime(m map[string]string) time.Time {
	if t, ok := parseMessageTime(m); ok {
		return t
	}
	return time.Now()
}

// Aliases
func Render(args ...interface{}) string         { return RenderMessage(args...) }
func RenderTemplate(args ...interface{}) string { return RenderMessage(args...) }
func Message(args ...interface{}) string        { return RenderMessage(args...) }
func Template(args ...interface{}) string       { return RenderMessage(args...) }
func FormatMessage(args ...interface{}) string  { return RenderMessage(args...) }
