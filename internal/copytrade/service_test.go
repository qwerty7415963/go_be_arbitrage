package copytrade

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

func TestCallbackData_RoundTrip(t *testing.T) {
	s := NewService(nil, true, "test-secret", time.Minute)
	id := uuid.New()
	data := s.CallbackData(id)
	if len(data) > 64 {
		t.Fatalf("callback data too long for Telegram (%d): %s", len(data), data)
	}
	pid, token, ok := ParseCallbackData(data)
	if !ok || pid != id {
		t.Fatalf("parse=(%s,%q,%v) want %s", pid, token, ok, id)
	}
	if !s.verifyToken(id, token) {
		t.Fatal("freshly signed token should verify")
	}
	if s.verifyToken(id, token+"x") {
		t.Fatal("tampered token must not verify")
	}
	if s.verifyToken(uuid.New(), token) {
		t.Fatal("token bound to another signal must not verify")
	}
}

func TestParseCallbackData_Invalid(t *testing.T) {
	for _, raw := range []string{"", "ct:", "xx:" + uuid.NewString() + ":abc", "ct:not-a-uuid:abc"} {
		if _, _, ok := ParseCallbackData(raw); ok {
			t.Fatalf("expected invalid: %q", raw)
		}
	}
}

func TestExecuteByCallback_BadToken(t *testing.T) {
	s := NewService(nil, true, "test-secret", time.Minute)
	_, err := s.ExecuteByCallback(context.Background(), uuid.New(), "deadbeef")
	if err == nil {
		t.Fatal("expected error for bad token")
	}
	var ae *domain.AppError
	if !asAppError(err, &ae) || ae.Code != domain.ErrCodeAuthForbidden {
		t.Fatalf("want forbidden, got %v", err)
	}
}

func asAppError(err error, target **domain.AppError) bool {
	ae, ok := err.(*domain.AppError)
	if ok {
		*target = ae
	}
	return ok
}

func TestCreateAccountRequest_Validate(t *testing.T) {
	if err := (CreateAccountRequest{Name: "a", StartingBalance: 1000, Leverage: 3}).Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	bad := []CreateAccountRequest{
		{Name: "", StartingBalance: 1000, Leverage: 3},
		{Name: "a", StartingBalance: 0, Leverage: 3},
		{Name: "a", StartingBalance: 1000, Leverage: 0},
		{Name: "a", StartingBalance: 1000, Leverage: 51},
	}
	for _, r := range bad {
		if err := r.Validate(); err == nil {
			t.Fatalf("expected error for %+v", r)
		}
	}
}

func TestCreateConfigRequest_Validate(t *testing.T) {
	base := CreateConfigRequest{
		PaperAccountID: uuid.New(),
		Venue:          "hyperliquid",
		WalletAddress:  "0xabc",
		TriggerMode:    TriggerAuto,
		SizingMode:     SizingFixed,
		SizingValue:    100,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	neg := -1.0
	cases := []CreateConfigRequest{
		func() CreateConfigRequest { r := base; r.PaperAccountID = uuid.Nil; return r }(),
		func() CreateConfigRequest { r := base; r.Venue = ""; return r }(),
		func() CreateConfigRequest { r := base; r.WalletAddress = "0xABC"; return r }(),
		func() CreateConfigRequest { r := base; r.TriggerMode = "X"; return r }(),
		func() CreateConfigRequest { r := base; r.SizingMode = "X"; return r }(),
		func() CreateConfigRequest { r := base; r.SizingValue = 0; return r }(),
		func() CreateConfigRequest { r := base; r.SizingMode = SizingPctEquity; r.SizingValue = 101; return r }(),
		func() CreateConfigRequest { r := base; r.MaxNotionalUSD = &neg; return r }(),
	}
	for i, r := range cases {
		if err := r.Validate(); err == nil {
			t.Fatalf("case %d expected error: %+v", i, r)
		}
	}
}

func TestUpdateConfigRequest_Validate(t *testing.T) {
	if err := (UpdateConfigRequest{}).Validate(); err != nil {
		t.Fatalf("empty patch should be valid: %v", err)
	}
	zero := 0.0
	if err := (UpdateConfigRequest{SizingValue: &zero}).Validate(); err == nil {
		t.Fatal("zero sizing value should fail")
	}
	pct := 150.0
	mode := SizingPctEquity
	if err := (UpdateConfigRequest{SizingMode: &mode, SizingValue: &pct}).Validate(); err == nil {
		t.Fatal("pct > 100 should fail")
	}
}

func TestExecuteByCallback_FeatureDisabled(t *testing.T) {
	s := NewService(nil, false, "test-secret", time.Minute)
	if s.Enabled() {
		t.Fatal("expected disabled")
	}
	_, err := s.ExecuteByCallback(context.Background(), uuid.New(), "token")
	if err == nil {
		t.Fatal("expected feature-disabled error")
	}
	appErr, ok := err.(*domain.AppError)
	if !ok || appErr.Code != domain.ErrCodeFeatureDisabled {
		t.Fatalf("unexpected error: %v", err)
	}

	s.SetEnabled(true)
	if !s.Enabled() {
		t.Fatal("expected enabled after SetEnabled")
	}
	if _, err := s.ExecuteByCallback(context.Background(), uuid.New(), "bad-token"); err == nil {
		t.Fatal("expected token validation error after enable")
	}
}

func TestGroupFlushDeadline(t *testing.T) {
	first := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	if got, want := groupFlushDeadline(first, first, 250*time.Millisecond), first.Add(250*time.Millisecond); !got.Equal(want) {
		t.Fatalf("first fill: got %v want %v", got, want)
	}
	if got, want := groupFlushDeadline(first, first.Add(200*time.Millisecond), 250*time.Millisecond), first.Add(450*time.Millisecond); !got.Equal(want) {
		t.Fatalf("tail debounce: got %v want %v", got, want)
	}
	if got, want := groupFlushDeadline(first, first.Add(900*time.Millisecond), 250*time.Millisecond), first.Add(time.Second); !got.Equal(want) {
		t.Fatalf("max wait: got %v want %v", got, want)
	}
	if got, want := groupFlushDeadline(first, first.Add(2*time.Second), 250*time.Millisecond), first.Add(2*time.Second); !got.Equal(want) {
		t.Fatalf("late fill: got %v want %v", got, want)
	}
}

func TestNormalizePaging(t *testing.T) {
	cases := []struct{ inP, inS, p, s int }{
		{0, 0, 1, 20},
		{-1, -5, 1, 20},
		{2, 50, 2, 50},
		{1, 500, 1, 100},
	}
	for _, c := range cases {
		p, s := normalizePaging(c.inP, c.inS)
		if p != c.p || s != c.s {
			t.Fatalf("normalizePaging(%d,%d)=(%d,%d) want (%d,%d)", c.inP, c.inS, p, s, c.p, c.s)
		}
	}
}
