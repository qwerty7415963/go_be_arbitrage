package storage

import (
	"testing"
	"time"
)

func TestStorageWeekStartUTC_Monday(t *testing.T) {
	in := time.Date(2026, 1, 7, 15, 30, 0, 0, time.UTC)
	got := weekStartUTC(in)
	want := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestStorageWeekKey_Format(t *testing.T) {
	got := weekKey(time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC))
	if len(got) != 7 || got[4] != 'w' {
		t.Errorf("unexpected: %s", got)
	}
}

func TestTraderPartitionUpperBound_Weekly(t *testing.T) {
	ub, ok := traderPartitionUpperBound("trader_fill_buffer_2026w02", "trader_fill_buffer")
	if !ok {
		t.Fatal("expected ok")
	}
	// 2026 week 2 Monday Jan 5 + 7 days = Jan 12
	if ub.Day() != 12 || ub.Month() != time.January {
		t.Errorf("got %v", ub)
	}
}

func TestTraderPartitionUpperBound_Monthly_DB014(t *testing.T) {
	ub, ok := traderPartitionUpperBound("trader_trades_202601", "trader_trades")
	if !ok {
		t.Fatal("expected ok")
	}
	if ub.Year() != 2026 || ub.Month() != time.February || ub.Day() != 1 {
		t.Errorf("got %v", ub)
	}
}

func TestTraderPartitionUpperBound_Unknown_DB014(t *testing.T) {
	if _, ok := traderPartitionUpperBound("trader_trades_foo", "trader_trades"); ok {
		t.Fatal("expected not ok")
	}
	if _, ok := traderPartitionUpperBound("other_table_202601", "trader_trades"); ok {
		t.Fatal("expected not ok")
	}
}
