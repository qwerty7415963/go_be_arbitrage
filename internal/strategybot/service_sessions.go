package strategybot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/abi"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/compile"
	"github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/state"
	strategywasm "github.com/qwerty7415963/go_be_arbitrage/internal/strategybot/wasm"
)

func (s *Service) loadStrategyWasm(ctx context.Context, b *StrategyBot) ([]byte, error) {
	if b.ArtifactID == nil {
		return nil, domain.NewError(domain.ErrCodeBotArtifactMissing, "strategy has no compiled artifact; compile the strategy first")
	}
	art, err := s.store.GetArtifactByID(ctx, *b.ArtifactID)
	if err != nil {
		return nil, err
	}
	if _, err := compile.Load(art.Wasm, art.SHA256); err != nil {
		return nil, domain.NewError(domain.ErrCodeBotArtifactIntegrity, "artifact integrity check failed: "+err.Error()).WithErr(err)
	}
	return art.Wasm, nil
}

func (s *Service) markSessionFailed(ctx context.Context, sess *state.Session) {
	ended := s.now()
	sess.Status = state.StatusFailed
	sess.EndedAt = &ended
	_ = s.sessions.UpdateSession(ctx, sess)
}

// StartSession creates and starts a PAPER/LIVE session for a compiled
// strategy (contract v1.3 §6). Live sessions must pass reconciliation before
// entering RUNNING; a mismatch marks the session FAILED.
func (s *Service) StartSession(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req StartSessionRequest) (*SessionDetail, error) {
	mode := strings.ToUpper(strings.TrimSpace(req.Mode))
	switch mode {
	case state.ModePaper, state.ModeLiveManual, state.ModeLiveAuto:
	default:
		return nil, validationErr("mode must be PAPER, LIVE_MANUAL or LIVE_AUTO")
	}
	if req.VenueID == uuid.Nil || req.InstrumentID == uuid.Nil {
		return nil, validationErr("venue_id and instrument_id are required")
	}
	if mode != state.ModePaper && req.VenueAccountID == nil {
		return nil, validationErr("venue_account_id is required for live sessions")
	}
	if s.sessions == nil {
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "session store is not configured")
	}
	if mode != state.ModePaper && (s.reconciler == nil || s.executionGateway == nil) {
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "live trading requires reconciliation and an execution gateway")
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()

	b, err := s.store.GetStrategy(ctx, ownerID, strategyID)
	if err != nil {
		return nil, err
	}
	wasmBytes, err := s.loadStrategyWasm(ctx, b)
	if err != nil {
		return nil, err
	}
	now := s.now()
	sess := &state.Session{
		ID:             uuid.New(),
		StrategyID:     b.ID,
		TenantID:       tenantID,
		OwnerID:        ownerID,
		Mode:           mode,
		Status:         state.StatusStarting,
		VenueID:        req.VenueID,
		InstrumentID:   req.InstrumentID,
		VenueAccountID: req.VenueAccountID,
		StartedAt:      &now,
	}
	if err := s.sessions.CreateSession(ctx, sess); err != nil {
		return nil, err
	}

	if mode != state.ModePaper {
		internal := state.InternalAccount{
			Symbol: b.Symbol, PositionQty: 0,
			Balance: DefaultSessionBalance, Equity: DefaultSessionBalance,
		}
		if rerr := s.reconciler.Reconcile(ctx, sess, internal); rerr != nil {
			s.markSessionFailed(ctx, sess)
			return nil, domain.NewError(domain.ErrCodeBotReconciliationFailed, "reconciliation failed: "+rerr.Error()).WithErr(rerr)
		}
	}

	rt, err := newSessionRuntime(ctx, s, sess, b, wasmBytes, nil, nil, nil)
	if err != nil {
		s.markSessionFailed(ctx, sess)
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "start session runtime: "+err.Error()).WithErr(err)
	}
	if err := rt.commit(ctx, s.sessions, nil); err != nil {
		rt.close()
		s.markSessionFailed(ctx, sess)
		return nil, err
	}
	sess.Status = state.StatusRunning
	if err := s.sessions.UpdateSession(ctx, sess); err != nil {
		rt.close()
		s.markSessionFailed(ctx, sess)
		return nil, err
	}
	s.runtimes[sess.ID] = rt
	return s.sessionDetail(ctx, sess)
}

// StopSession stops the active session of strategyID for the caller tenant.
func (s *Service) StopSession(ctx context.Context, ownerID, strategyID uuid.UUID) (*SessionDetail, error) {
	if s.sessions == nil {
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "session store is not configured")
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	sess, err := s.sessions.GetActiveSessionByStrategy(ctx, ownerID, strategyID)
	if err != nil {
		if errors.Is(err, state.ErrSessionNotFound) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "no active session for strategy")
		}
		return nil, err
	}
	return s.stopSessionLocked(ctx, sess)
}

func (s *Service) stopSessionLocked(ctx context.Context, sess *state.Session) (*SessionDetail, error) {
	if sess.Status != state.StatusRunning {
		return nil, domain.NewError(domain.ErrCodeConflict, "session is not running")
	}
	if rt := s.runtimes[sess.ID]; rt != nil {
		accEv, aerr := state.NewAccountEvent(sess.ID, rt.nextSeq(), rt.ledger.snapshot(rt.mark))
		if aerr != nil {
			return nil, aerr
		}
		rt.pendingEvents = append(rt.pendingEvents, accEv)
		if err := rt.commit(ctx, s.sessions, nil); err != nil {
			return nil, err
		}
		if rt.asyncErr != nil {
			err := rt.asyncErr
			rt.asyncErr = nil
			rt.close()
			delete(s.runtimes, sess.ID)
			s.markSessionFailed(ctx, sess)
			return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "session runtime error: "+err.Error()).WithErr(err)
		}
		rt.close()
		delete(s.runtimes, sess.ID)
	}
	ended := s.now()
	sess.Status = state.StatusStopped
	sess.EndedAt = &ended
	if err := s.sessions.UpdateSession(ctx, sess); err != nil {
		return nil, err
	}
	return s.sessionDetail(ctx, sess)
}

// GetSession returns tenant-scoped session status plus checkpoint/account info.
func (s *Service) GetSession(ctx context.Context, ownerID, sessionID uuid.UUID) (*SessionDetail, error) {
	if s.sessions == nil {
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "session store is not configured")
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	sess, err := s.sessions.GetSession(ctx, ownerID, sessionID)
	if err != nil {
		if errors.Is(err, state.ErrSessionNotFound) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "session not found")
		}
		return nil, err
	}
	return s.sessionDetail(ctx, sess)
}

// ResumeSession restores the latest checkpoint, replays events after its
// cursor and (for live modes) runs the mandatory reconciliation gate before
// marking the session RUNNING again (SBOT-U-51..U-53, U-56).
func (s *Service) ResumeSession(ctx context.Context, ownerID, sessionID uuid.UUID) (*SessionDetail, error) {
	if s.sessions == nil {
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "session store is not configured")
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()

	sess, err := s.sessions.GetSession(ctx, ownerID, sessionID)
	if err != nil {
		if errors.Is(err, state.ErrSessionNotFound) {
			return nil, domain.NewError(domain.ErrCodeNotFound, "session not found")
		}
		return nil, err
	}
	if sess.Status == state.StatusStopped {
		return nil, domain.NewError(domain.ErrCodeConflict, "stopped sessions cannot be resumed")
	}
	b, err := s.store.GetStrategy(ctx, ownerID, sess.StrategyID)
	if err != nil {
		return nil, err
	}
	wasmBytes, err := s.loadStrategyWasm(ctx, b)
	if err != nil {
		return nil, err
	}
	ckpt, err := s.sessions.LatestCheckpoint(ctx, ownerID, sess.ID)
	if err != nil {
		return nil, err
	}
	allEvents, err := s.sessions.ListEventsAfter(ctx, ownerID, sess.ID, 0, 0)
	if err != nil {
		return nil, err
	}
	cursor := int64(0)
	if ckpt != nil {
		cursor = ckpt.EventCursor
	}
	var prefix, replay []state.Event
	for _, ev := range allEvents {
		if ev.Seq <= cursor {
			prefix = append(prefix, ev)
		} else {
			replay = append(replay, ev)
		}
	}
	var snapPtr *state.AccountSnapshot
	if snap, ok, serr := state.LatestAccountSnapshot(prefix); serr != nil {
		return nil, serr
	} else if ok {
		snapPtr = &snap
	}

	rt, err := newSessionRuntime(ctx, s, sess, b, wasmBytes, ckpt, replay, snapPtr)
	if err != nil {
		s.markSessionFailed(ctx, sess)
		if errors.Is(err, state.ErrSchemaVersionMismatch) {
			return nil, domain.NewError(domain.ErrCodeBotStateSchemaMismatch, "state schema version mismatch: "+err.Error()).WithErr(err)
		}
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "resume session failed: "+err.Error()).WithErr(err)
	}

	if sess.Mode != state.ModePaper {
		if s.reconciler == nil {
			rt.close()
			s.markSessionFailed(ctx, sess)
			return nil, domain.NewError(domain.ErrCodeBotReconciliationFailed, "reconciliation failed: reconciler is not configured")
		}
		if rerr := s.reconciler.Reconcile(ctx, sess, rt.internalAccount()); rerr != nil {
			rt.close()
			s.markSessionFailed(ctx, sess)
			return nil, domain.NewError(domain.ErrCodeBotReconciliationFailed, "reconciliation failed: "+rerr.Error()).WithErr(rerr)
		}
	}

	if err := rt.commit(ctx, s.sessions, nil); err != nil {
		rt.close()
		s.markSessionFailed(ctx, sess)
		return nil, err
	}
	now := s.now()
	if sess.StartedAt == nil {
		sess.StartedAt = &now
	}
	sess.Status = state.StatusRunning
	sess.EndedAt = nil
	if err := s.sessions.UpdateSession(ctx, sess); err != nil {
		rt.close()
		return nil, err
	}
	if old := s.runtimes[sess.ID]; old != nil {
		old.close()
	}
	s.runtimes[sess.ID] = rt
	return s.sessionDetail(ctx, sess)
}

// ProcessSessionBar drives one bar through an active session runtime: paper
// fills at bar open, on_bar, durable checkpoint + events + outbox commit in one
// transaction, then paper queueing / live outbox dispatch. It is the engine
// seam used by session workers and integration/unit tests (not an HTTP route).
func (s *Service) ProcessSessionBar(ctx context.Context, sessionID uuid.UUID, symbol, timeframe string, bar abi.Candle, provider strategywasm.CandleProvider) (*SessionStepResult, error) {
	if s.sessions == nil {
		return nil, domain.NewError(domain.ErrCodeBotSessionFailed, "session store is not configured")
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	rt := s.runtimes[sessionID]
	if rt == nil || rt.session.Status != state.StatusRunning {
		return nil, domain.NewError(domain.ErrCodeConflict, "session is not running")
	}
	if provider != nil {
		rt.provider.explicit = provider
	}
	rt.clock = bar.TS

	if err := rt.applyPaperFills(ctx, bar); err != nil {
		return nil, fmt.Errorf("session: paper fill: %w", err)
	}
	rt.mark = bar.Close

	barEv, err := state.NewBarEvent(sessionID, rt.nextSeq(), symbol, timeframe, bar.TS)
	if err != nil {
		return nil, err
	}
	rt.pendingEvents = append(rt.pendingEvents, barEv)

	rt.collector.take()
	if err := rt.wasm.OnBar(ctx, symbol, timeframe, bar.TS); err != nil {
		return nil, fmt.Errorf("session: on_bar: %w", err)
	}
	intents := rt.collector.take()
	outbox := make([]state.OutboxEntry, 0, len(intents))
	for _, intent := range intents {
		rt.outboxSeq++
		clientOrderID := fmt.Sprintf("sbot-%s-%06d", sessionID.String()[:8], rt.outboxSeq)
		entry, berr := state.BuildOutboxEntry(sessionID, clientOrderID, intent)
		if berr != nil {
			return nil, berr
		}
		outbox = append(outbox, *entry)
	}

	snap := rt.ledger.snapshot(rt.mark)
	accEv, err := state.NewAccountEvent(sessionID, rt.nextSeq(), snap)
	if err != nil {
		return nil, err
	}
	rt.pendingEvents = append(rt.pendingEvents, accEv)

	if err := rt.commit(ctx, s.sessions, outbox); err != nil {
		return nil, err
	}

	if rt.paper != nil {
		for _, entry := range outbox {
			intent, perr := abi.ParseIntent(entry.Payload)
			if perr != nil {
				continue
			}
			intent.ClientRef = entry.ClientOrderID
			res, serr := rt.paper.SubmitIntent(ctx, intent)
			if serr == nil && res.Accepted {
				_ = s.sessions.MarkOutboxSent(ctx, entry.ID, s.now())
			} else {
				_, _ = s.sessions.IncrementOutboxAttempts(ctx, entry.ID)
			}
		}
	} else if rt.exchange != nil {
		dispatcher := &state.Dispatcher{Store: s.sessions, Broker: rt.exchange, MaxAttempts: 5, Now: s.now, OwnerID: &rt.session.OwnerID}
		if _, derr := dispatcher.DispatchOnce(ctx, &sessionID, 100); derr != nil {
			return nil, derr
		}
		if rt.asyncErr != nil {
			aerr := rt.asyncErr
			rt.asyncErr = nil
			return nil, aerr
		}
	}

	return &SessionStepResult{
		SessionID:        sessionID,
		CheckpointCursor: rt.eventSeq,
		Account:          rt.accountInfo(),
		Outbox:           outbox,
	}, nil
}

func (s *Service) sessionDetail(ctx context.Context, sess *state.Session) (*SessionDetail, error) {
	d := &SessionDetail{
		ID:             sess.ID,
		StrategyID:     sess.StrategyID,
		TenantID:       sess.TenantID,
		Mode:           sess.Mode,
		Status:         sess.Status,
		VenueID:        sess.VenueID,
		InstrumentID:   sess.InstrumentID,
		VenueAccountID: sess.VenueAccountID,
		StartedAt:      sess.StartedAt,
		EndedAt:        sess.EndedAt,
	}
	ckpt, err := s.sessions.LatestCheckpoint(ctx, sess.OwnerID, sess.ID)
	if err != nil {
		return nil, err
	}
	if ckpt != nil {
		d.Checkpoint = &SessionCheckpointInfo{
			SchemaVersion: ckpt.SchemaVersion,
			EventCursor:   ckpt.EventCursor,
			CreatedAt:     ckpt.CreatedAt,
		}
	}
	if rt := s.runtimes[sess.ID]; rt != nil {
		acct := rt.accountInfo()
		d.Account = &acct
	} else if events, eerr := s.sessions.ListEventsAfter(ctx, sess.OwnerID, sess.ID, 0, 0); eerr == nil {
		if snap, ok, serr := state.LatestAccountSnapshot(events); serr == nil && ok {
			d.Account = &SessionAccountInfo{
				PositionQty: snap.PositionQty,
				AvgEntry:    snap.AvgEntry,
				RealizedPnL: snap.RealizedPnL,
				Equity:      snap.Equity,
				Balance:     snap.Cash,
				MarkPrice:   snap.MarkPrice,
			}
		}
	}
	return d, nil
}
