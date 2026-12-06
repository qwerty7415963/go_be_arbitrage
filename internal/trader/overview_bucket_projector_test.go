package trader

import (
	"strings"
	"testing"
)

// TestProjectorLockSQL_UsesSessionLock asserts the projector serializes on a
// session-level advisory lock (not the transaction-scoped _xact_ variant), so
// no transaction spans the rebuild.
func TestProjectorLockSQL_UsesSessionLock(t *testing.T) {
	if !strings.Contains(projectorLockSQL, "pg_try_advisory_lock") {
		t.Fatalf("lock SQL missing pg_try_advisory_lock: %q", projectorLockSQL)
	}
	if strings.Contains(projectorLockSQL, "_xact_") {
		t.Fatalf("lock SQL must not use transaction-scoped lock: %q", projectorLockSQL)
	}
	if !strings.Contains(projectorLockSQL, "trader_bucket_projector:") {
		t.Fatalf("lock SQL missing lock key: %q", projectorLockSQL)
	}
	if !strings.Contains(projectorUnlockSQL, "pg_advisory_unlock") {
		t.Fatalf("unlock SQL missing pg_advisory_unlock: %q", projectorUnlockSQL)
	}
	if !strings.Contains(projectorUnlockSQL, "trader_bucket_projector:") {
		t.Fatalf("unlock SQL missing lock key: %q", projectorUnlockSQL)
	}
}
