package notify

import (
	"context"
	"time"

	"github.com/qwerty7415963/go_be_arbitrage/internal/telegram"
)

type outboxStore interface {
	ExpireOutboxBefore(ctx context.Context, cutoff time.Time) (int64, error)
	ListPendingOutboxLimit(ctx context.Context, limit int) ([]OutboxRow, error)
	MarkSent(ctx context.Context, id int64) error
	MarkAttempt(ctx context.Context, id int64, attempts int, next time.Time, lastErr string) error
}

type Worker struct {
	repo         outboxStore
	sender       *telegram.Sender
	interval     time.Duration
	batchSize    int
	maxAge       time.Duration
	chatInterval time.Duration
	now          func() time.Time

	pauseUntil time.Time
	lastExpire time.Time
	lastSent   map[int64]time.Time
}

func NewWorker(args ...interface{}) *Worker {
	w := &Worker{
		interval:     500 * time.Millisecond,
		batchSize:    50,
		maxAge:       time.Hour,
		chatInterval: time.Second,
		now:          time.Now,
		lastSent:     map[int64]time.Time{},
	}
	for _, a := range args {
		switch v := a.(type) {
		case *Repository:
			w.repo = v
		case outboxStore:
			w.repo = v
		case *telegram.Sender:
			w.sender = v
		case time.Duration:
			if v > 0 {
				w.interval = v
			}
		}
	}
	return w
}

func (w *Worker) Start(ctx context.Context) {
	if w == nil {
		return
	}
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = w.RunOnce(ctx)
		}
	}
}

func (w *Worker) RunOnce(ctx context.Context) error {
	if w == nil || w.repo == nil {
		return nil
	}
	now := w.now()
	if w.maxAge > 0 && (w.lastExpire.IsZero() || now.Sub(w.lastExpire) >= time.Minute) {
		w.lastExpire = now
		_, _ = w.repo.ExpireOutboxBefore(ctx, now.Add(-w.maxAge))
	}
	if !w.pauseUntil.IsZero() && now.Before(w.pauseUntil) {
		return nil
	}
	rows, err := w.repo.ListPendingOutboxLimit(ctx, w.batchSize)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := w.waitChat(ctx, row.ChatID); err != nil {
			return err
		}
		attempts := row.Attempts + 1
		var sendErr error
		if w.sender != nil {
			sendErr = w.sender.SendMessage(ctx, row.ChatID, row.Body)
		}
		now = w.now()
		if sendErr == nil {
			w.lastSent[row.ChatID] = now
			_ = w.repo.MarkSent(ctx, row.ID)
			continue
		}
		if telegram.IsPermanent(sendErr) {
			_ = w.repo.MarkAttempt(ctx, row.ID, outboxMaxAttempts, now, sendErr.Error())
			continue
		}
		next := now.Add(backoffFor(attempts))
		if ra := telegram.RetryAfterOf(sendErr); ra > 0 {
			w.pauseUntil = now.Add(ra)
			if next.Before(w.pauseUntil) {
				next = w.pauseUntil
			}
		}
		_ = w.repo.MarkAttempt(ctx, row.ID, attempts, next, sendErr.Error())
		if !w.pauseUntil.IsZero() && now.Before(w.pauseUntil) {
			return nil
		}
	}
	return nil
}

func (w *Worker) waitChat(ctx context.Context, chatID int64) error {
	if w.chatInterval <= 0 {
		return nil
	}
	last := w.lastSent[chatID]
	if last.IsZero() {
		return nil
	}
	wait := w.chatInterval - w.now().Sub(last)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func backoffFor(attempts int) time.Duration {
	backoff := time.Duration(1<<uint(attempts)) * time.Second
	if backoff > 5*time.Minute {
		backoff = 5 * time.Minute
	}
	return backoff
}
