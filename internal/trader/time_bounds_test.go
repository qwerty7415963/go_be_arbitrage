package trader

import (
	"strings"
	"testing"
	"time"
)

func TestAppendTimeBounds_UnboundedWhenZero(t *testing.T) {
	var b strings.Builder
	args := []any{}
	appendTimeBounds(&b, &args, "filled_at", time.Time{}, time.Time{})
	if b.String() != "" {
		t.Fatalf("expected nothing appended, got %q", b.String())
	}
	if len(args) != 0 {
		t.Fatalf("expected no args, got %d", len(args))
	}
}

func TestAppendTimeBounds_FromOnly(t *testing.T) {
	from := time.Date(2026, 1, 15, 10, 30, 0, 0, time.FixedZone("X", 3*3600))
	var b strings.Builder
	args := []any{}
	appendTimeBounds(&b, &args, "filled_at", from, time.Time{})
	if b.String() != "filled_at >= $1" {
		t.Fatalf("got %q, want %q", b.String(), "filled_at >= $1")
	}
	if len(args) != 1 {
		t.Fatalf("expected 1 arg, got %d", len(args))
	}
	got, ok := args[0].(time.Time)
	if !ok {
		t.Fatalf("arg type %T", args[0])
	}
	if got.Location() != time.UTC {
		t.Fatalf("expected UTC location, got %v", got.Location())
	}
	if !got.Equal(from) {
		t.Fatalf("expected equal instant, got %v want %v", got, from)
	}
}

func TestAppendTimeBounds_ToOnly(t *testing.T) {
	to := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	var b strings.Builder
	args := []any{}
	appendTimeBounds(&b, &args, "occurred_at", time.Time{}, to)
	if b.String() != "occurred_at <= $1" {
		t.Fatalf("got %q, want %q", b.String(), "occurred_at <= $1")
	}
	if len(args) != 1 {
		t.Fatalf("expected 1 arg, got %d", len(args))
	}
}

func TestAppendTimeBounds_BothInclusive(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 1, 31, 23, 59, 59, 0, time.UTC)
	var b strings.Builder
	args := []any{42} // existing arg to test placeholder numbering
	appendTimeBounds(&b, &args, "filled_at", from, to)
	want := "filled_at >= $2 AND filled_at <= $3"
	if b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
	if len(args) != 3 {
		t.Fatalf("expected 3 args, got %d", len(args))
	}
	if args[1].(time.Time).Location() != time.UTC || args[2].(time.Time).Location() != time.UTC {
		t.Fatalf("expected UTC args")
	}
}

func TestAppendTimeBounds_UTCNormalization(t *testing.T) {
	loc := time.FixedZone("west", -5*3600)
	from := time.Date(2026, 3, 10, 12, 0, 0, 0, loc)
	to := time.Date(2026, 3, 20, 12, 0, 0, 0, loc)
	var b strings.Builder
	args := []any{}
	appendTimeBounds(&b, &args, "occurred_at", from, to)
	if len(args) != 2 {
		t.Fatalf("expected 2 args, got %d", len(args))
	}
	for i, a := range args {
		tt := a.(time.Time)
		if tt.Location() != time.UTC {
			t.Fatalf("arg %d location %v, want UTC", i, tt.Location())
		}
		if !tt.Equal([]time.Time{from, to}[i]) {
			t.Fatalf("arg %d instant mismatch", i)
		}
	}
}

func TestAppendTimeBounds_LeadingAndWhenContentPresent(t *testing.T) {
	var b strings.Builder
	b.WriteString("venue_id = $1")
	args := []any{42}
	from := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 4, 30, 23, 59, 59, 0, time.UTC)
	appendTimeBounds(&b, &args, "filled_at", from, to)
	want := "venue_id = $1 AND filled_at >= $2 AND filled_at <= $3"
	if b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
	if len(args) != 3 {
		t.Fatalf("expected 3 args, got %d", len(args))
	}
}
