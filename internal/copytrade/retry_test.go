package copytrade

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsDeadlockError_TrueFor40P01(t *testing.T) {
	err := &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
	if !isDeadlockError(err) {
		t.Fatal("40P01 must be deadlock")
	}
}

func TestIsDeadlockError_FalseForOther(t *testing.T) {
	cases := []error{
		nil,
		errors.New("boom"),
		&pgconn.PgError{Code: "23505", Message: "unique"},
	}
	for _, c := range cases {
		if isDeadlockError(c) {
			t.Fatalf("not deadlock: %v", c)
		}
	}
}

func TestRetryDeadlock_NonDeadlockReturnsImmediately(t *testing.T) {
	boom := errors.New("boom")
	calls := 0
	err := retryDeadlock(context.Background(), func() error {
		calls++
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d want 1", calls)
	}
}

func TestRetryDeadlock_DeadlockRetriesThenFails(t *testing.T) {
	dl := &pgconn.PgError{Code: "40P01"}
	calls := 0
	err := retryDeadlock(context.Background(), func() error {
		calls++
		return dl
	})
	if !isDeadlockError(err) {
		t.Fatalf("err=%v", err)
	}
	if calls != 3 {
		t.Fatalf("calls=%d want 3", calls)
	}
}

func TestRetryDeadlock_SuccessAfterDeadlocks(t *testing.T) {
	dl := &pgconn.PgError{Code: "40P01"}
	calls := 0
	err := retryDeadlock(context.Background(), func() error {
		calls++
		if calls < 3 {
			return dl
		}
		return nil
	})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if calls != 3 {
		t.Fatalf("calls=%d want 3", calls)
	}
}

func TestRetryDeadlock_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := retryDeadlock(ctx, func() error {
		calls++
		return &pgconn.PgError{Code: "40P01"}
	})
	if err == nil {
		t.Fatal("expected error")
	}
	// At most one call before noticing cancellation.
	if calls > 1 {
		t.Fatalf("calls=%d", calls)
	}
}
