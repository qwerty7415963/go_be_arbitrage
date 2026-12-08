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
		err := (TelegramSettings{MaxWalletsPerUser: c.v}).Validate()
		if c.ok && err != nil {
			t.Errorf("value %d expected ok, got %v", c.v, err)
		}
		if !c.ok && err == nil {
			t.Errorf("value %d expected error", c.v)
		}
	}
}
