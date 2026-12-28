package storage

import (
	"testing"
)

func TestRetentionResult_PartitionsDropped(t *testing.T) {
	result := &RetentionResult{PartitionsDropped: 4}
	if result.PartitionsDropped != 4 {
		t.Fatalf("expected 4, got %d", result.PartitionsDropped)
	}
}