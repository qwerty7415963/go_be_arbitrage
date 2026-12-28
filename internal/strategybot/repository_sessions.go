package strategybot

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/state"
)

var _ state.SessionStore = (*Repository)(nil)

const ownedSessionSelect = `
	SELECT s.id, s.strategy_id, s.tenant_id, s.mode, s.status,
	       s.venue_id, s.instrument_id, s.venue_account_id, s.started_at, s.ended_at,
	       sb.created_by
	FROM strategy_sessions s
	JOIN strategy_bots sb ON sb.id = s.strategy_id`

const outboxColumns = `o.id, o.session_id, o.idempotency_key, o.client_order_id, o.payload, o.status, o.attempts, o.created_at, o.sent_at`

func scanOwnedSession(row rowScanner) (*state.Session, error) {
	var s state.Session
	var tenantID *uuid.UUID
	if err := row.Scan(&s.ID, &s.StrategyID, &tenantID, &s.Mode, &s.Status,
		&s.VenueID, &s.InstrumentID, &s.VenueAccountID, &s.StartedAt, &s.EndedAt,
		&s.OwnerID); err != nil {
		return nil, err
	}
	if tenantID != nil {
		s.TenantID = *tenantID
	}
	if s.StartedAt != nil {
		t := s.StartedAt.UTC()
		s.StartedAt = &t
	}
	if s.EndedAt != nil {
		t := s.EndedAt.UTC()
		s.EndedAt = &t
	}
	return &s, nil
}

// CreateSession inserts a strategy_sessions row (tenant_id best-effort).
func (r *Repository) CreateSession(ctx context.Context, s *state.Session) error {
	var started, ended any
	if s.StartedAt != nil {
		started = s.StartedAt.UTC()
	}
	if s.EndedAt != nil {
		ended = s.EndedAt.UTC()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO strategy_sessions (id, strategy_id, tenant_id, mode, status, venue_id, instrument_id, venue_account_id, started_at, ended_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		s.ID, s.StrategyID, nullableUUID(s.TenantID), s.Mode, s.Status,
		s.VenueID, s.InstrumentID, s.VenueAccountID, started, ended)
	return err
}

// GetSession returns a session owned by ownerID via strategy_bots.created_by.
func (r *Repository) GetSession(ctx context.Context, ownerID, sessionID uuid.UUID) (*state.Session, error) {
	row := r.pool.QueryRow(ctx, ownedSessionSelect+`
		WHERE s.id = $1 AND sb.created_by = $2`, sessionID, ownerID)
	s, err := scanOwnedSession(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, state.ErrSessionNotFound
		}
		return nil, err
	}
	return s, nil
}

// GetActiveSessionByStrategy returns the latest STARTING/RUNNING session for a
// strategy owned by ownerID.
func (r *Repository) GetActiveSessionByStrategy(ctx context.Context, ownerID, strategyID uuid.UUID) (*state.Session, error) {
	row := r.pool.QueryRow(ctx, ownedSessionSelect+`
		WHERE sb.created_by = $1 AND s.strategy_id = $2 AND s.status IN ('STARTING', 'RUNNING')
		ORDER BY s.started_at DESC NULLS LAST, s.id DESC
		LIMIT 1`, ownerID, strategyID)
	s, err := scanOwnedSession(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, state.ErrSessionNotFound
		}
		return nil, err
	}
	return s, nil
}

// UpdateSession persists mutable session fields (internal, after ownership check).
func (r *Repository) UpdateSession(ctx context.Context, s *state.Session) error {
	var started, ended any
	if s.StartedAt != nil {
		started = s.StartedAt.UTC()
	}
	if s.EndedAt != nil {
		ended = s.EndedAt.UTC()
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE strategy_sessions
		SET mode = $2, status = $3, venue_id = $4, instrument_id = $5,
		    venue_account_id = $6, started_at = $7, ended_at = $8
		WHERE id = $1`,
		s.ID, s.Mode, s.Status, s.VenueID, s.InstrumentID, s.VenueAccountID, started, ended)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return state.ErrSessionNotFound
	}
	return nil
}

// LatestCheckpoint returns the newest checkpoint for an owned session, or (nil, nil).
func (r *Repository) LatestCheckpoint(ctx context.Context, ownerID, sessionID uuid.UUID) (*state.Checkpoint, error) {
	var c state.Checkpoint
	var created time.Time
	err := r.pool.QueryRow(ctx, `
		SELECT c.schema_version, c.state, c.event_cursor, c.created_at
		FROM strategy_checkpoints c
		JOIN strategy_sessions s ON s.id = c.session_id
		JOIN strategy_bots sb ON sb.id = s.strategy_id
		WHERE c.session_id = $1 AND sb.created_by = $2
		ORDER BY c.event_cursor DESC, c.created_at DESC
		LIMIT 1`, sessionID, ownerID).Scan(&c.SchemaVersion, &c.State, &c.EventCursor, &created)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	c.SessionID = sessionID
	c.CreatedAt = created.UTC()
	return &c, nil
}

// ListEventsAfter returns strategy events with seq > cursor for an owned session.
func (r *Repository) ListEventsAfter(ctx context.Context, ownerID, sessionID uuid.UUID, cursor int64, limit int) ([]state.Event, error) {
	query := `
		SELECT e.seq, e.type, e.payload
		FROM strategy_events e
		JOIN strategy_sessions s ON s.id = e.session_id
		JOIN strategy_bots sb ON sb.id = s.strategy_id
		WHERE e.session_id = $1 AND sb.created_by = $2 AND e.seq > $3
		ORDER BY e.seq ASC`
	args := []any{sessionID, ownerID, cursor}
	if limit > 0 {
		args = append(args, limit)
		query += " LIMIT $" + itoa(len(args))
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []state.Event{}
	for rows.Next() {
		var ev state.Event
		var payload []byte
		if err := rows.Scan(&ev.Seq, &ev.Type, &payload); err != nil {
			return nil, err
		}
		ev.SessionID = sessionID
		ev.Payload = append([]byte(nil), payload...)
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// CommitStep atomically persists checkpoint + events + outbox rows in one
// PostgreSQL transaction (intent in the same tx as state/event, contract §6).
func (r *Repository) CommitStep(ctx context.Context, ckpt *state.Checkpoint, events []state.Event, outbox []state.OutboxEntry) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if ckpt != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO strategy_checkpoints (session_id, schema_version, state, event_cursor, created_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (session_id, schema_version, event_cursor) DO UPDATE
			SET state = EXCLUDED.state, created_at = EXCLUDED.created_at`,
			ckpt.SessionID, ckpt.SchemaVersion, ckpt.State, ckpt.EventCursor, ckpt.CreatedAt.UTC()); err != nil {
			return err
		}
	}
	total := len(events) + len(outbox)
	if total > 0 {
		batch := &pgx.Batch{}
		for _, ev := range events {
			payload := ev.Payload
			if len(payload) == 0 {
				payload = []byte("{}")
			}
			batch.Queue(`
				INSERT INTO strategy_events (session_id, seq, type, payload)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (session_id, seq) DO NOTHING`,
				ev.SessionID, ev.Seq, ev.Type, []byte(payload))
		}
		for _, entry := range outbox {
			payload := entry.Payload
			if len(payload) == 0 {
				payload = []byte("{}")
			}
			status := entry.Status
			if status == "" {
				status = state.OutboxPending
			}
			created := entry.CreatedAt
			if created.IsZero() {
				created = time.Now().UTC()
			}
			var sent any
			if entry.SentAt != nil {
				sent = entry.SentAt.UTC()
			}
			batch.Queue(`
				INSERT INTO strategy_intent_outbox (id, session_id, idempotency_key, client_order_id, payload, status, attempts, created_at, sent_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
				ON CONFLICT DO NOTHING`,
				entry.ID, entry.SessionID, entry.IdempotencyKey, entry.ClientOrderID,
				[]byte(payload), status, entry.Attempts, created.UTC(), sent)
		}
		if err := execBatch(ctx, tx, batch, total); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func scanOutbox(row rowScanner) (*state.OutboxEntry, error) {
	var o state.OutboxEntry
	var payload []byte
	var sent *time.Time
	if err := row.Scan(&o.ID, &o.SessionID, &o.IdempotencyKey, &o.ClientOrderID,
		&payload, &o.Status, &o.Attempts, &o.CreatedAt, &sent); err != nil {
		return nil, err
	}
	o.Payload = append([]byte(nil), payload...)
	o.CreatedAt = o.CreatedAt.UTC()
	if sent != nil {
		t := sent.UTC()
		o.SentAt = &t
	}
	return &o, nil
}

// CountOutbox counts outbox rows for an owned session.
func (r *Repository) CountOutbox(ctx context.Context, ownerID, sessionID uuid.UUID) (int, error) {
	var n int
	if err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)::int
		FROM strategy_intent_outbox o
		JOIN strategy_sessions s ON s.id = o.session_id
		JOIN strategy_bots sb ON sb.id = s.strategy_id
		WHERE o.session_id = $1 AND sb.created_by = $2`, sessionID, ownerID).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// ListOutboxBySession lists outbox rows for an owned session ordered by creation.
func (r *Repository) ListOutboxBySession(ctx context.Context, ownerID, sessionID uuid.UUID, limit int) ([]state.OutboxEntry, error) {
	query := `SELECT ` + outboxColumns + `
		FROM strategy_intent_outbox o
		JOIN strategy_sessions s ON s.id = o.session_id
		JOIN strategy_bots sb ON sb.id = s.strategy_id
		WHERE o.session_id = $1 AND sb.created_by = $2
		ORDER BY o.created_at ASC, o.id ASC`
	args := []any{sessionID, ownerID}
	if limit > 0 {
		args = append(args, limit)
		query += " LIMIT $" + itoa(len(args))
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []state.OutboxEntry{}
	for rows.Next() {
		o, err := scanOutbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListPendingOutbox lists PENDING outbox entries, optionally scoped by owner
// (via strategy_bots.created_by) and/or session.
func (r *Repository) ListPendingOutbox(ctx context.Context, ownerID *uuid.UUID, sessionID *uuid.UUID, limit int) ([]state.OutboxEntry, error) {
	query := `SELECT ` + outboxColumns + `
		FROM strategy_intent_outbox o
		JOIN strategy_sessions s ON s.id = o.session_id
		JOIN strategy_bots sb ON sb.id = s.strategy_id
		WHERE o.status = 'PENDING'`
	args := []any{}
	if ownerID != nil {
		args = append(args, *ownerID)
		query += " AND sb.created_by = $" + itoa(len(args))
	}
	if sessionID != nil {
		args = append(args, *sessionID)
		query += " AND o.session_id = $" + itoa(len(args))
	}
	query += " ORDER BY o.created_at ASC, o.id ASC"
	if limit > 0 {
		args = append(args, limit)
		query += " LIMIT $" + itoa(len(args))
	}
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []state.OutboxEntry{}
	for rows.Next() {
		o, err := scanOutbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// MarkOutboxSent marks an outbox entry SENT.
func (r *Repository) MarkOutboxSent(ctx context.Context, id uuid.UUID, sentAt time.Time) error {
	_, err := r.pool.Exec(ctx, `UPDATE strategy_intent_outbox SET status = 'SENT', sent_at = $2 WHERE id = $1`, id, sentAt.UTC())
	return err
}

// IncrementOutboxAttempts increments attempts and returns the new value.
func (r *Repository) IncrementOutboxAttempts(ctx context.Context, id uuid.UUID) (int, error) {
	var attempts int
	if err := r.pool.QueryRow(ctx, `UPDATE strategy_intent_outbox SET attempts = attempts + 1 WHERE id = $1 RETURNING attempts`, id).Scan(&attempts); err != nil {
		return 0, err
	}
	return attempts, nil
}

// MarkOutboxFailed marks an outbox entry FAILED.
func (r *Repository) MarkOutboxFailed(ctx context.Context, id uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `UPDATE strategy_intent_outbox SET status = 'FAILED' WHERE id = $1`, id)
	return err
}
