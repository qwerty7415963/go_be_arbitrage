package state

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

// MemoryStore is an in-memory SessionStore for tests. Fault-injection hooks
// allow deterministic transaction/retry tests.
type MemoryStore struct {
	mu          sync.Mutex
	sessions    map[uuid.UUID]*Session
	checkpoints map[uuid.UUID][]*Checkpoint
	events      map[uuid.UUID][]Event
	outbox      []OutboxEntry

	// FailNextCommit, when set, makes the next CommitStep fail without
	// mutating any state (simulates a DB transaction rollback).
	FailNextCommit error
	// FailNextMarkSent, when set, makes the next MarkOutboxSent fail after the
	// broker already accepted the order (simulates lost ack / retry).
	FailNextMarkSent error
}

// NewMemoryStore creates an empty in-memory session store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		sessions:    map[uuid.UUID]*Session{},
		checkpoints: map[uuid.UUID][]*Checkpoint{},
		events:      map[uuid.UUID][]Event{},
	}
}

func cloneSession(s *Session) *Session {
	if s == nil {
		return nil
	}
	cp := *s
	if s.VenueAccountID != nil {
		id := *s.VenueAccountID
		cp.VenueAccountID = &id
	}
	if s.StartedAt != nil {
		t := *s.StartedAt
		cp.StartedAt = &t
	}
	if s.EndedAt != nil {
		t := *s.EndedAt
		cp.EndedAt = &t
	}
	return &cp
}

func cloneCheckpoint(c *Checkpoint) *Checkpoint {
	if c == nil {
		return nil
	}
	cp := *c
	cp.State = append([]byte(nil), c.State...)
	return &cp
}

func cloneEvent(e Event) Event {
	cp := e
	cp.Payload = append([]byte(nil), e.Payload...)
	return cp
}

func cloneOutbox(o OutboxEntry) OutboxEntry {
	cp := o
	cp.Payload = append([]byte(nil), o.Payload...)
	if o.SentAt != nil {
		t := *o.SentAt
		cp.SentAt = &t
	}
	return cp
}

// CreateSession implements SessionStore.
func (m *MemoryStore) CreateSession(_ context.Context, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.sessions[s.ID]; exists {
		return errors.New("state: duplicate session id")
	}
	m.sessions[s.ID] = cloneSession(s)
	return nil
}

// GetSession implements SessionStore (owner = strategy_bots.created_by).
func (m *MemoryStore) GetSession(_ context.Context, ownerID, sessionID uuid.UUID) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok || s.OwnerID != ownerID {
		return nil, ErrSessionNotFound
	}
	return cloneSession(s), nil
}

// GetActiveSessionByStrategy implements SessionStore.
func (m *MemoryStore) GetActiveSessionByStrategy(_ context.Context, ownerID, strategyID uuid.UUID) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Session
	for _, s := range m.sessions {
		if s.OwnerID != ownerID || s.StrategyID != strategyID {
			continue
		}
		if s.Status != StatusStarting && s.Status != StatusRunning {
			continue
		}
		if best == nil || sessionNewer(s, best) {
			best = s
		}
	}
	if best == nil {
		return nil, ErrSessionNotFound
	}
	return cloneSession(best), nil
}

func (m *MemoryStore) ownsSessionLocked(ownerID, sessionID uuid.UUID) bool {
	s, ok := m.sessions[sessionID]
	return ok && s.OwnerID == ownerID
}

func sessionNewer(a, b *Session) bool {
	if a.StartedAt == nil && b.StartedAt == nil {
		return a.ID.String() > b.ID.String()
	}
	if a.StartedAt == nil {
		return false
	}
	if b.StartedAt == nil {
		return true
	}
	if a.StartedAt.Equal(*b.StartedAt) {
		return a.ID.String() > b.ID.String()
	}
	return a.StartedAt.After(*b.StartedAt)
}

// UpdateSession implements SessionStore.
func (m *MemoryStore) UpdateSession(_ context.Context, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[s.ID]; !ok {
		return ErrSessionNotFound
	}
	m.sessions[s.ID] = cloneSession(s)
	return nil
}

// LatestCheckpoint implements SessionStore.
func (m *MemoryStore) LatestCheckpoint(_ context.Context, ownerID, sessionID uuid.UUID) (*Checkpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownsSessionLocked(ownerID, sessionID) {
		return nil, ErrSessionNotFound
	}
	list := m.checkpoints[sessionID]
	if len(list) == 0 {
		return nil, nil
	}
	best := list[0]
	for _, c := range list[1:] {
		if c.EventCursor > best.EventCursor || (c.EventCursor == best.EventCursor && c.CreatedAt.After(best.CreatedAt)) {
			best = c
		}
	}
	return cloneCheckpoint(best), nil
}

// ListEventsAfter implements SessionStore.
func (m *MemoryStore) ListEventsAfter(_ context.Context, ownerID, sessionID uuid.UUID, cursor int64, limit int) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownsSessionLocked(ownerID, sessionID) {
		return nil, ErrSessionNotFound
	}
	out := []Event{}
	for _, ev := range m.events[sessionID] {
		if ev.Seq <= cursor {
			continue
		}
		out = append(out, cloneEvent(ev))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// CommitStep implements SessionStore atomically.
func (m *MemoryStore) CommitStep(_ context.Context, ckpt *Checkpoint, events []Event, outbox []OutboxEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailNextCommit != nil {
		err := m.FailNextCommit
		m.FailNextCommit = nil
		return err
	}
	if ckpt != nil {
		replaced := false
		for i, existing := range m.checkpoints[ckpt.SessionID] {
			if existing.SchemaVersion == ckpt.SchemaVersion && existing.EventCursor == ckpt.EventCursor {
				m.checkpoints[ckpt.SessionID][i] = cloneCheckpoint(ckpt)
				replaced = true
				break
			}
		}
		if !replaced {
			m.checkpoints[ckpt.SessionID] = append(m.checkpoints[ckpt.SessionID], cloneCheckpoint(ckpt))
		}
	}
	for _, ev := range events {
		exists := false
		for _, existing := range m.events[ev.SessionID] {
			if existing.Seq == ev.Seq {
				exists = true
				break
			}
		}
		if !exists {
			m.events[ev.SessionID] = append(m.events[ev.SessionID], cloneEvent(ev))
		}
	}
	for _, entry := range outbox {
		dup := false
		for _, existing := range m.outbox {
			if existing.IdempotencyKey == entry.IdempotencyKey ||
				(existing.SessionID == entry.SessionID && existing.ClientOrderID == entry.ClientOrderID) {
				dup = true
				break
			}
		}
		if !dup {
			m.outbox = append(m.outbox, cloneOutbox(entry))
		}
	}
	return nil
}

// CountOutbox implements SessionStore.
func (m *MemoryStore) CountOutbox(_ context.Context, ownerID, sessionID uuid.UUID) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownsSessionLocked(ownerID, sessionID) {
		return 0, ErrSessionNotFound
	}
	n := 0
	for _, o := range m.outbox {
		if o.SessionID == sessionID {
			n++
		}
	}
	return n, nil
}

// ListOutboxBySession implements SessionStore.
func (m *MemoryStore) ListOutboxBySession(_ context.Context, ownerID, sessionID uuid.UUID, limit int) ([]OutboxEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ownsSessionLocked(ownerID, sessionID) {
		return nil, ErrSessionNotFound
	}
	out := []OutboxEntry{}
	for _, o := range m.outbox {
		if o.SessionID == sessionID {
			out = append(out, cloneOutbox(o))
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// ListPendingOutbox implements SessionStore. ownerID/sessionID are optional
// filters (nil = all sessions, used by the background dispatcher).
func (m *MemoryStore) ListPendingOutbox(_ context.Context, ownerID *uuid.UUID, sessionID *uuid.UUID, limit int) ([]OutboxEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []OutboxEntry{}
	for _, o := range m.outbox {
		if o.Status != OutboxPending {
			continue
		}
		if sessionID != nil && o.SessionID != *sessionID {
			continue
		}
		if ownerID != nil {
			s, ok := m.sessions[o.SessionID]
			if !ok || s.OwnerID != *ownerID {
				continue
			}
		}
		out = append(out, cloneOutbox(o))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID.String() < out[j].ID.String()
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MarkOutboxSent implements SessionStore.
func (m *MemoryStore) MarkOutboxSent(_ context.Context, id uuid.UUID, sentAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailNextMarkSent != nil {
		err := m.FailNextMarkSent
		m.FailNextMarkSent = nil
		return err
	}
	for i := range m.outbox {
		if m.outbox[i].ID == id {
			t := sentAt
			m.outbox[i].Status = OutboxSent
			m.outbox[i].SentAt = &t
			return nil
		}
	}
	return errors.New("state: outbox entry not found")
}

// IncrementOutboxAttempts implements SessionStore.
func (m *MemoryStore) IncrementOutboxAttempts(_ context.Context, id uuid.UUID) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.outbox {
		if m.outbox[i].ID == id {
			m.outbox[i].Attempts++
			return m.outbox[i].Attempts, nil
		}
	}
	return 0, errors.New("state: outbox entry not found")
}

// MarkOutboxFailed implements SessionStore.
func (m *MemoryStore) MarkOutboxFailed(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.outbox {
		if m.outbox[i].ID == id {
			m.outbox[i].Status = OutboxFailed
			return nil
		}
	}
	return errors.New("state: outbox entry not found")
}
