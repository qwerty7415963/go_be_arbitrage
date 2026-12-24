package trader

import (
	"testing"
	"time"
)

func TestWeekStartUTC_Monday(t *testing.T) {
	cases := []struct {
		in   time.Time
		want time.Time
	}{
		{time.Date(2026, 1, 7, 15, 30, 0, 0, time.UTC), time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)},
		{time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)},
		{time.Date(2026, 1, 4, 23, 59, 0, 0, time.UTC), time.Date(2025, 12, 29, 0, 0, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		got := weekStartUTC(c.in)
		if !got.Equal(c.want) {
			t.Errorf("weekStartUTC(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestWeekKey_Format(t *testing.T) {
	got := weekKey(time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC))
	if len(got) != 7 || got[4] != 'w' {
		t.Errorf("weekKey format unexpected: %s", got)
	}
}
