package copytrade

import "testing"

func validCreateConfigV2() CreateConfigRequest {
	p := 100.0
	gw := 250
	return CreateConfigRequest{
		PaperAccountID:        [16]byte{1},
		Venue:                 "hyperliquid",
		WalletAddress:         "0xabc",
		TriggerMode:           TriggerAuto,
		SizingMode:            SizingFixed,
		SizingValue:           p,
		MaxNotionalPerSignal:  &p,
		EntryGuard:            GuardStrictValue,
		ExistingPositionsMode: ExistingPositionsNewOnly,
		GroupWindowMS:         &gw,
	}
}

func TestCreateConfigRequestV2Validation(t *testing.T) {
	if err := validCreateConfigV2().Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	badGuard := validCreateConfigV2()
	badGuard.EntryGuard = "tolerance"
	if err := badGuard.Validate(); err == nil {
		t.Fatal("tolerance must be rejected")
	}
	badMode := validCreateConfigV2()
	badMode.ExistingPositionsMode = "sync"
	if err := badMode.Validate(); err == nil {
		t.Fatal("invalid existing mode must be rejected")
	}
	badWindow := validCreateConfigV2()
	gw := 300
	badWindow.GroupWindowMS = &gw
	if err := badWindow.Validate(); err == nil {
		t.Fatal("invalid group window must be rejected")
	}
	neg := -1.0
	badCap := validCreateConfigV2()
	badCap.MaxNotionalPerPosition = &neg
	if err := badCap.Validate(); err == nil {
		t.Fatal("negative cap must be rejected")
	}
}

func TestUpdateConfigRequestV2Validation(t *testing.T) {
	gw := 500
	req := UpdateConfigRequest{GroupWindowMS: &gw}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := 300
	req.GroupWindowMS = &bad
	if err := req.Validate(); err == nil {
		t.Fatal("invalid group window must be rejected")
	}
	guard := "tolerance"
	req = UpdateConfigRequest{EntryGuard: &guard}
	if err := req.Validate(); err == nil {
		t.Fatal("tolerance must be rejected")
	}
}
