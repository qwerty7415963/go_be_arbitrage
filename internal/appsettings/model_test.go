package appsettings

import (
	"testing"
)

func TestAdminSettings_ValidateTraderBatchSize(t *testing.T) {
	valid := AdminSettings{
		MaxWalletsPerUser:                  50,
		OverviewSnapshotIntervalSeconds:    900,
		TraderSyncHotIntervalSeconds:       1800,
		TraderPortfolioIntervalSeconds:     1800,
		TraderPortfolioColdIntervalSeconds: 259200,
		TraderSyncBatchSize:                100,
		TelegramDigestWindowSeconds:        20,
		TelegramHFTOrderThreshold:          20,
		TelegramHFTHoldSeconds:             300,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid settings: %v", err)
	}
	for _, value := range []int{9, 501} {
		bad := valid
		bad.TraderSyncBatchSize = value
		if err := bad.Validate(); err == nil {
			t.Fatalf("batch %d must be rejected", value)
		}
	}
}

func TestTelegramSettings_Validate(t *testing.T) {
	cases := []struct {
		v  int
		ok bool
	}{
		{0, false},
		{1001, false},
		{1, true},
		{1000, true},
		{100, true},
	}
	for _, c := range cases {
		err := (TelegramSettings{
			MaxWalletsPerUser:   c.v,
			DigestWindowSeconds: 20,
			HFTOrderThreshold:   20,
			HFTHoldSeconds:      300,
		}).Validate()
		if c.ok && err != nil {
			t.Errorf("value %d expected ok, got %v", c.v, err)
		}
		if !c.ok && err == nil {
			t.Errorf("value %d expected error", c.v)
		}
	}
}

func TestTelegramSettings_ValidateDigestRanges(t *testing.T) {
	base := TelegramSettings{
		MaxWalletsPerUser:   50,
		DigestWindowSeconds: 20,
		HFTOrderThreshold:   20,
		HFTHoldSeconds:      300,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("base: %v", err)
	}
	bad := base
	bad.HFTOrderThreshold = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("threshold 0 must be rejected")
	}
	bad = base
	bad.HFTHoldSeconds = 10
	if err := bad.Validate(); err == nil {
		t.Fatal("hold 10 must be rejected")
	}
	bad = base
	bad.DigestWindowSeconds = 3601
	if err := bad.Validate(); err == nil {
		t.Fatal("window 3601 must be rejected")
	}
}
