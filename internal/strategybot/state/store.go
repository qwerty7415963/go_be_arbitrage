package state

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// SessionStore is the persistence seam for P3 sessions, checkpoints, events
// and the transactional outbox. The PostgreSQL implementation is
// strategybot.Repository; MemoryStore is used by unit tests.
type SessionStore interface {
	CreateSession(ctx context.Context, s *Session) error
	GetSession(ctx context.Context, ownerID, sessionID uuid.UUID) (*Session, error)
	GetActiveSessionByStrategy(ctx context.Context, ownerID, strategyID uuid.UUID) (*Session, error)
	UpdateSession(ctx context.Context, s *Session) error

	LatestCheckpoint(ctx context.Context, ownerID, sessionID uuid.UUID) (*Checkpoint, error)
	ListEventsAfter(ctx context.Context, ownerID, sessionID uuid.UUID, cursor int64, limit int) ([]Event, error)
	// CommitStep atomically persists one checkpoint, its events and any outbox
	// entries (intent in the same transaction as state/event, contract §6).
	CommitStep(ctx context.Context, ckpt *Checkpoint, events []Event, outbox []OutboxEntry) error

	CountOutbox(ctx context.Context, ownerID, sessionID uuid.UUID) (int, error)
	ListOutboxBySession(ctx context.Context, ownerID, sessionID uuid.UUID, limit int) ([]OutboxEntry, error)
	ListPendingOutbox(ctx context.Context, ownerID *uuid.UUID, sessionID *uuid.UUID, limit int) ([]OutboxEntry, error)
	MarkOutboxSent(ctx context.Context, id uuid.UUID, sentAt time.Time) error
	IncrementOutboxAttempts(ctx context.Context, id uuid.UUID) (int, error)
	MarkOutboxFailed(ctx context.Context, id uuid.UUID) error
}
