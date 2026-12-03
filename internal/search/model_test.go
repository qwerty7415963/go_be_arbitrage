package search

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalize_TrimsAndCollapsesWhitespace(t *testing.T) {
	q := Normalize("  SMart   Money  ")
	if q.Raw != "SMart   Money" {
		t.Fatalf("Raw = %q", q.Raw)
	}
	if q.Lower != "smart   money" {
		t.Fatalf("Lower = %q", q.Lower)
	}
	if q.Compact != "smart money" {
		t.Fatalf("Compact = %q", q.Compact)
	}
	if q.Address != "" {
		t.Fatalf("Address = %q, want empty", q.Address)
	}
	if q.IsFullAddress {
		t.Fatal("IsFullAddress = true, want false")
	}
}

func TestNormalize_FullAddress(t *testing.T) {
	addr := "0x" + strings.Repeat("a", 40)
	q := Normalize("  " + addr + " ")
	if !q.IsFullAddress {
		t.Fatal("IsFullAddress = false, want true")
	}
	if q.Address != addr {
		t.Fatalf("Address = %q, want %q", q.Address, addr)
	}
}

func TestNormalize_HexPrefixesAddress(t *testing.T) {
	q := Normalize("DEADBEEF")
	if q.Address != "0xdeadbeef" {
		t.Fatalf("Address = %q", q.Address)
	}
	if q.IsFullAddress {
		t.Fatal("IsFullAddress = true, want false")
	}
}

func TestNormalize_ExistingHexPrefix(t *testing.T) {
	q := Normalize("0xABC")
	if q.Address != "0xabc" {
		t.Fatalf("Address = %q", q.Address)
	}
}

func TestNormalizedQuery_LengthBoundaries(t *testing.T) {
	if !Normalize("  b ").TooShort() {
		t.Fatal("single character should be too short")
	}
	if Normalize("ab").TooShort() {
		t.Fatal("two characters should not be too short")
	}
	if Normalize(strings.Repeat("a", MaxQueryLen)).TooLong() {
		t.Fatal("100 characters should not be too long")
	}
	if !Normalize(strings.Repeat("a", MaxQueryLen+1)).TooLong() {
		t.Fatal("101 characters should be too long")
	}
}

func TestParseLimit(t *testing.T) {
	cases := map[string]int{
		"":     DefaultLimit,
		"abc":  DefaultLimit,
		"-3":   MinLimit,
		"0":    MinLimit,
		"1":    1,
		"5":    5,
		"10":   10,
		"11":   MaxLimit,
		" 7 ":  7,
		"9999": MaxLimit,
	}
	for raw, want := range cases {
		if got := ParseLimit(raw); got != want {
			t.Errorf("ParseLimit(%q) = %d, want %d", raw, got, want)
		}
	}
}

func TestEmptySuggestResponse_SerializesEmptyArrays(t *testing.T) {
	raw, err := json.Marshal(EmptySuggestResponse("x"))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	body := string(raw)
	if !strings.Contains(body, `"wallets":[]`) {
		t.Fatalf("wallets not an empty array: %s", body)
	}
	if !strings.Contains(body, `"markets":[]`) {
		t.Fatalf("markets not an empty array: %s", body)
	}
}
