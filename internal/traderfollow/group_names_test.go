package traderfollow

import (
	"reflect"
	"testing"

	"github.com/google/uuid"
)

func TestGroupNamesKey_NormalizesAddress(t *testing.T) {
	vid := uuid.New()
	a := groupNamesKey(vid, " 0xAbCd ")
	b := groupNamesKey(vid, "0xabcd")
	if a != b {
		t.Fatalf("keys differ: %q vs %q", a, b)
	}
	if a != vid.String()+"|0xabcd" {
		t.Fatalf("unexpected key: %q", a)
	}
}

func TestSortGroupNames_Ascending(t *testing.T) {
	in := map[string][]string{
		"k": {"Main", "Beta", "Alpha"},
	}
	sortGroupNames(in)
	want := []string{"Alpha", "Beta", "Main"}
	if !reflect.DeepEqual(in["k"], want) {
		t.Fatalf("sorted names=%v want %v", in["k"], want)
	}
}
