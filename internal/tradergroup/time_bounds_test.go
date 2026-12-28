package tradergroup

import (
	"strings"
	"testing"
	"time"
)

func TestAppendTimeBounds_TraderGroup_LeadingAndInclusive(t *testing.T) {
	var b strings.Builder
	b.WriteString("(venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[]))")
	args := []any{"vids", "addrs"}
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.FixedZone("X", 2*3600))
	to := time.Date(2026, 5, 31, 23, 59, 59, 0, time.UTC)
	appendTimeBounds(&b, &args, "occurred_at", from, to)
	want := "(venue_id, wallet_address) IN (SELECT unnest($1::uuid[]), unnest($2::text[])) AND occurred_at >= $3 AND occurred_at <= $4"
	if b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
	if len(args) != 4 {
		t.Fatalf("expected 4 args, got %d", len(args))
	}
	for i := 2; i < len(args); i++ {
		tt := args[i].(time.Time)
		if tt.Location() != time.UTC {
			t.Fatalf("arg %d location %v, want UTC", i, tt.Location())
		}
	}
}

func TestAppendTimeBounds_TraderGroup_UnboundedWhenZero(t *testing.T) {
	var b strings.Builder
	b.WriteString("venue_id = $1")
	args := []any{1}
	appendTimeBounds(&b, &args, "occurred_at", time.Time{}, time.Time{})
	if b.String() != "venue_id = $1" {
		t.Fatalf("got %q", b.String())
	}
	if len(args) != 1 {
		t.Fatalf("expected 1 arg, got %d", len(args))
	}
}