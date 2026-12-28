package copytrade

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// isDeadlockError reports whether err is a PostgreSQL deadlock (40P01).
func isDeadlockError(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "40P01"
	}
	return false
}

// retryDeadlock runs fn up to 3 times total when it returns a deadlock error,
// with a small backoff between attempts. Non-deadlock errors (and nil) are
// returned immediately without retrying.
func retryDeadlock(ctx context.Context, fn func() error) error {
	const maxAttempts = 3
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return lastErr
			}
			return err
		}
		lastErr = fn()
		if lastErr == nil {
			return nil
		}
		if !isDeadlockError(lastErr) {
			return lastErr
		}
		if attempt < maxAttempts-1 {
			select {
			case <-time.After(50 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return lastErr
}
