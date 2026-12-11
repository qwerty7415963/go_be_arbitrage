package copytrade

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// Notifier delivers the manual-copy Telegram message with its inline button.
// *telegram.Sender implements it.
type Notifier interface {
	SendInlineButton(ctx context.Context, chatID int64, html, label, callbackData string) error
}

// Service is the copy-trade orchestrator: CRUD validation/authz, signal ingest
// and transactional execution.
type Service struct {
	repo      *Repository
	enabled   atomic.Bool
	feeRate   float64
	mmr       float64
	signalTTL time.Duration
	secret    []byte
	marks     MarkPriceProvider
	notifier  Notifier

	groupMu  sync.Mutex
	groups   map[groupKey]*pendingGroup
	groupCtx context.Context
}

// NewService builds the copy-trade service. jwtSecret seeds the HMAC used to
// sign Telegram callback data (contract §7.3).
func NewService(repo *Repository, enabled bool, jwtSecret string, signalTTL time.Duration) *Service {
	if signalTTL <= 0 {
		signalTTL = 60 * time.Second
	}
	s := &Service{
		repo:      repo,
		feeRate:   DefaultFeeRate,
		mmr:       DefaultMaintenanceMarginRatio,
		signalTTL: signalTTL,
		secret:    []byte("copy-trade:callback:v1:" + jwtSecret),
		groups:    make(map[groupKey]*pendingGroup),
		groupCtx:  context.Background(),
	}
	s.enabled.Store(enabled)
	return s
}

// Start binds the grouping worker to the application lifecycle. Without it
// grouped fills still flush using a background context.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.groupMu.Lock()
	s.groupCtx = ctx
	s.groupMu.Unlock()
}

// Enabled reports whether the feature flag is on.
func (s *Service) Enabled() bool { return s != nil && s.enabled.Load() }

// SetEnabled updates the runtime feature flag (admin-controlled).
func (s *Service) SetEnabled(enabled bool) {
	if s == nil {
		return
	}
	s.enabled.Store(enabled)
}

// WithNotifier attaches the Telegram sender.
func (s *Service) WithNotifier(n Notifier) *Service {
	s.notifier = n
	return s
}

// WithMarkProvider attaches an optional live mark source for unrealized PnL
// and lazy liquidation.
func (s *Service) WithMarkProvider(p MarkPriceProvider) *Service {
	s.marks = p
	return s
}

func (s *Service) marksFor(ctx context.Context, positions []*PaperPosition) map[string]float64 {
	if s.marks == nil {
		return nil
	}
	out := map[string]float64{}
	for _, p := range positions {
		if p == nil {
			continue
		}
		if m, ok := s.marks.MarkPrice(ctx, p.Coin); ok && m > 0 {
			out[p.Coin] = m
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Accounts
// ---------------------------------------------------------------------------

func riskDTO(a *accountRecord) AccountRisk {
	if a == nil {
		return AccountRisk{}
	}
	return AccountRisk{
		Enabled:            a.RiskEnabled,
		MaxExposurePct:     a.MaxExposurePct,
		MaxCoinNotionalPct: a.MaxCoinNotionalPct,
		MaxOpenPositions:   a.MaxOpenPositions,
		DailyLossPct:       a.DailyLossPct,
		DrawdownPct:        a.DrawdownPct,
		PausedBy:           a.PausedBy,
		PausedAt:           a.PausedAt,
		DayStartEquity:     a.DayStartEquity,
		DayKey:             a.DayKey,
		PeakEquity:         a.PeakEquity,
	}
}

func (s *Service) accountSummary(ctx context.Context, a *accountRecord, positions []*PaperPosition) *PaperAccountSummary {
	marks := s.marksFor(ctx, positions)
	var realized float64
	open := 0
	for _, p := range positions {
		realized += p.RealizedPnL
		if p.Status == PositionOpen {
			open++
		}
	}
	return &PaperAccountSummary{
		ID:            a.ID,
		Name:          a.Name,
		Equity:        Equity(a.CashBalance, positions, marks),
		CashBalance:   a.CashBalance,
		UnrealizedPnL: Equity(a.CashBalance, positions, marks) - a.CashBalance,
		RealizedPnL:   realized,
		Leverage:      a.Leverage,
		HedgeMode:     a.HedgeMode,
		Status:        a.Status,
		OpenPositions: open,
		CreatedAt:     a.CreatedAt,
		ResetAt:       a.ResetAt,
		Risk:          riskDTO(a),
	}
}

func (s *Service) decoratePositions(ctx context.Context, positions []*PaperPosition) []*PaperPosition {
	marks := s.marksFor(ctx, positions)
	for _, p := range positions {
		if p == nil || p.Status != PositionOpen {
			continue
		}
		mark := p.EntryPrice
		if m, ok := marks[p.Coin]; ok {
			mark = m
		}
		p.UnrealizedPnL = UnrealizedPnL(p.Side, p.EntryPrice, mark, p.Size)
	}
	return positions
}

func (s *Service) CreateAccount(ctx context.Context, userID uuid.UUID, req CreateAccountRequest) (*PaperAccountSummary, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	a, err := s.repo.CreateAccount(ctx, userID, req)
	if err != nil {
		return nil, err
	}
	if s.Enabled() {
		if withRisk, err := s.repo.SetDefaultRisk(ctx, userID, a.ID); err == nil {
			a = withRisk
		}
	}
	return s.accountSummary(ctx, a, nil), nil
}

func (s *Service) GetAccountRisk(ctx context.Context, userID, accountID uuid.UUID) (*AccountRisk, error) {
	a, err := s.repo.GetAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	risk := riskDTO(a)
	return &risk, nil
}

func (s *Service) UpdateAccountRisk(ctx context.Context, userID, accountID uuid.UUID, req UpdateRiskRequest) (*AccountRisk, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	a, err := s.repo.UpdateAccountRisk(ctx, userID, accountID, req)
	if err != nil {
		return nil, err
	}
	risk := riskDTO(a)
	return &risk, nil
}

func (s *Service) GetFeeSchedule(ctx context.Context, userID, accountID uuid.UUID) (*FeeSchedule, error) {
	return s.repo.GetFeeSchedule(ctx, userID, accountID)
}

func (s *Service) UpdateFeeSchedule(ctx context.Context, userID, accountID uuid.UUID, req UpdateFeeScheduleRequest) (*FeeSchedule, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return s.repo.UpdateFeeSchedule(ctx, userID, accountID, req)
}

func (s *Service) ListAccounts(ctx context.Context, userID uuid.UUID, page, pageSize int) ([]*PaperAccountSummary, int, error) {
	page, pageSize = normalizePaging(page, pageSize)
	recs, total, err := s.repo.ListAccounts(ctx, userID, page, pageSize)
	if err != nil {
		return nil, 0, err
	}
	out := make([]*PaperAccountSummary, 0, len(recs))
	for _, a := range recs {
		positions, err := s.repo.AccountPositions(ctx, a.ID)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, s.accountSummary(ctx, a, positions))
	}
	return out, total, nil
}

func (s *Service) GetAccountDetail(ctx context.Context, userID, accountID uuid.UUID) (*PaperAccountDetail, error) {
	a, err := s.repo.GetAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	positions, err := s.repo.AccountPositions(ctx, accountID)
	if err != nil {
		return nil, err
	}
	positions = s.decoratePositions(ctx, positions)
	return &PaperAccountDetail{
		PaperAccountSummary: *s.accountSummary(ctx, a, positions),
		Positions:           positions,
	}, nil
}

func (s *Service) UpdateAccount(ctx context.Context, userID, accountID uuid.UUID, req UpdateAccountRequest) (*PaperAccountSummary, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	a, err := s.repo.UpdateAccount(ctx, userID, accountID, req)
	if err != nil {
		return nil, err
	}
	positions, err := s.repo.AccountPositions(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	return s.accountSummary(ctx, a, positions), nil
}

func (s *Service) ResetAccount(ctx context.Context, userID, accountID uuid.UUID, req ResetAccountRequest) (*PaperAccountSummary, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	current, err := s.repo.GetAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if req.KeepHistory != nil && !*req.KeepHistory && strings.TrimSpace(req.ConfirmName) != current.Name {
		return nil, domain.NewError(domain.ErrCodeValidation, "confirm_name must match the account name")
	}
	var a *accountRecord
	if current.CurrentEpoch >= 2 {
		a, err = s.repo.ResetAccountV2(ctx, userID, accountID, req, s.marks)
	} else {
		a, err = s.repo.ResetAccount(ctx, userID, accountID)
	}
	if err != nil {
		return nil, err
	}
	positions, err := s.repo.AccountPositions(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	return s.accountSummary(ctx, a, positions), nil
}

func (s *Service) AccountPositions(ctx context.Context, userID, accountID uuid.UUID) ([]*PaperPosition, error) {
	if _, err := s.repo.GetAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	positions, err := s.repo.AccountPositions(ctx, accountID)
	if err != nil {
		return nil, err
	}
	return s.decoratePositions(ctx, positions), nil
}

func (s *Service) AccountFills(ctx context.Context, userID, accountID uuid.UUID, page, pageSize int) ([]*PaperFill, int, error) {
	if _, err := s.repo.GetAccount(ctx, userID, accountID); err != nil {
		return nil, 0, err
	}
	page, pageSize = normalizePaging(page, pageSize)
	return s.repo.AccountFills(ctx, accountID, page, pageSize)
}

// ---------------------------------------------------------------------------
// Configs
// ---------------------------------------------------------------------------

func (s *Service) configDTO(c *configRecord) *CopyConfig {
	return &CopyConfig{
		ID:                     c.ID,
		PaperAccountID:         c.PaperAccountID,
		Venue:                  c.Venue,
		WalletAddress:          c.WalletAddress,
		TriggerMode:            c.TriggerMode,
		SizingMode:             c.SizingMode,
		SizingValue:            c.SizingValue,
		MaxNotionalUSD:         c.MaxNotionalUSD,
		MaxNotionalPerSignal:   c.MaxNotionalPerSignal,
		MaxNotionalPerPosition: c.MaxNotionalPerPosition,
		LeverageOverride:       c.LeverageOverride,
		Enabled:                c.Enabled,
		EntryGuard:             c.EntryGuard,
		ExistingPositionsMode:  c.ExistingPositionsMode,
		GroupWindowMS:          c.GroupWindowMS,
		OverCapacity:           c.OverCapacity,
		WindingDown:            c.WindingDown,
		SourceState:            c.SourceState,
		CreatedAt:              c.CreatedAt,
		UpdatedAt:              c.UpdatedAt,
	}
}

func (s *Service) CreateConfig(ctx context.Context, userID uuid.UUID, req CreateConfigRequest) (*CopyConfig, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	c, err := s.repo.CreateConfig(ctx, userID, req)
	if err != nil {
		return nil, err
	}
	if err := s.repo.ReservePersistentSlot(ctx, c.WalletAddress); err != nil {
		_ = s.repo.DeleteConfig(ctx, userID, c.ID)
		return nil, err
	}
	return s.configDTO(c), nil
}

func (s *Service) ListConfigs(ctx context.Context, userID uuid.UUID) ([]*CopyConfig, error) {
	recs, err := s.repo.ListConfigs(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]*CopyConfig, 0, len(recs))
	for _, c := range recs {
		out = append(out, s.configDTO(c))
	}
	return out, nil
}

func (s *Service) UpdateConfig(ctx context.Context, userID, configID uuid.UUID, req UpdateConfigRequest) (*CopyConfig, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	cur, err := s.repo.GetConfig(ctx, userID, configID)
	if err != nil {
		return nil, err
	}
	merged := *cur
	if req.PaperAccountID != nil {
		merged.PaperAccountID = *req.PaperAccountID
	}
	if req.TriggerMode != nil {
		merged.TriggerMode = *req.TriggerMode
	}
	if req.SizingMode != nil {
		merged.SizingMode = *req.SizingMode
	}
	if req.SizingValue != nil {
		merged.SizingValue = *req.SizingValue
	}
	if req.MaxNotionalUSD != nil {
		merged.MaxNotionalUSD = *req.MaxNotionalUSD
	}
	if req.MaxNotionalPerSignal != nil {
		merged.MaxNotionalPerSignal = *req.MaxNotionalPerSignal
	}
	if req.MaxNotionalPerPosition != nil {
		merged.MaxNotionalPerPosition = *req.MaxNotionalPerPosition
	}
	if req.EntryGuard != nil {
		merged.EntryGuard = *req.EntryGuard
	}
	if req.ExistingPositionsMode != nil {
		merged.ExistingPositionsMode = *req.ExistingPositionsMode
	}
	if req.GroupWindowMS != nil {
		merged.GroupWindowMS = *req.GroupWindowMS
	}
	if req.LeverageOverride != nil {
		merged.LeverageOverride = req.LeverageOverride
	}
	if req.Enabled != nil {
		merged.Enabled = *req.Enabled
	}
	if err := validateSizingValue(merged.SizingMode, merged.SizingValue); err != nil {
		return nil, err
	}
	if !cur.Enabled && merged.Enabled {
		if err := s.repo.ReservePersistentSlot(ctx, cur.WalletAddress); err != nil {
			return nil, err
		}
	}
	updated, err := s.repo.UpdateConfig(ctx, userID, configID, &merged)
	if err != nil {
		return nil, err
	}
	if err := s.repo.ReconcileWalletSlots(ctx, cur.WalletAddress); err != nil {
		slog.Warn("copytrade: slot reconcile failed", "wallet", cur.WalletAddress, "err", err)
	}
	return s.configDTO(updated), nil
}

func (s *Service) ClosePosition(ctx context.Context, userID, accountID, positionID uuid.UUID, req ClosePositionRequest) (*PaperPosition, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	return s.repo.ClosePaperPosition(ctx, userID, accountID, positionID, req.Size, s.marks)
}

func (s *Service) AccountHistory(ctx context.Context, userID, accountID uuid.UUID) ([]*AccountEpochSummary, error) {
	if _, err := s.repo.GetAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	return s.repo.AccountHistory(ctx, accountID)
}

func (s *Service) WatchSlotsReport(ctx context.Context) (*WatchSlotsReport, error) {
	return s.repo.WatchSlotsReport(ctx)
}

func (s *Service) DeleteConfig(ctx context.Context, userID, configID uuid.UUID) error {
	cfg, err := s.repo.GetConfig(ctx, userID, configID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteConfig(ctx, userID, configID); err != nil {
		return err
	}
	if err := s.repo.ReconcileWalletSlots(ctx, cfg.WalletAddress); err != nil {
		slog.Warn("copytrade: slot reconcile failed", "wallet", cfg.WalletAddress, "err", err)
	}
	return nil
}

func (s *Service) ConfigSignals(ctx context.Context, userID, configID uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error) {
	page, pageSize = normalizePaging(page, pageSize)
	signals, total, err := s.repo.ConfigSignals(ctx, userID, configID, status, page, pageSize)
	if err != nil {
		return nil, 0, err
	}
	if err := s.attachSignalFills(ctx, signals); err != nil {
		return nil, 0, err
	}
	return signals, total, nil
}

func (s *Service) attachSignalFills(ctx context.Context, signals []*CopySignal) error {
	ids := make([]uuid.UUID, 0, len(signals))
	for _, sig := range signals {
		ids = append(ids, sig.ID)
	}
	fills, err := s.repo.SignalFills(ctx, ids)
	if err != nil {
		return err
	}
	for _, sig := range signals {
		if rows := fills[sig.ID]; len(rows) > 0 {
			sig.Fills = rows
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Signals
// ---------------------------------------------------------------------------

func (s *Service) ListSignals(ctx context.Context, userID uuid.UUID, accountID *uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error) {
	page, pageSize = normalizePaging(page, pageSize)
	signals, total, err := s.repo.ListSignals(ctx, userID, accountID, status, page, pageSize)
	if err != nil {
		return nil, 0, err
	}
	if err := s.attachSignalFills(ctx, signals); err != nil {
		return nil, 0, err
	}
	return signals, total, nil
}

// ExecuteSignal is the JWT-authenticated manual execute path.
func (s *Service) ExecuteSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error) {
	sig, err := s.repo.GetSignal(ctx, userID, signalID)
	if err != nil {
		return nil, err
	}
	if sig.Status != SignalPending {
		return sig, nil
	}
	sig, err = s.repo.ExecuteSignal(ctx, signalID, s.feeRate, s.mmr, s.marks)
	if err != nil {
		return nil, err
	}
	if err := s.repo.RecordSignalAction(ctx, userID, signalID); err != nil {
		slog.Warn("copytrade: signal audit failed", "signal_id", signalID, "err", err)
	}
	return sig, nil
}

// ApproveSignal is the explicit manual-queue approval (same engine path as
// ExecuteSignal, with the actor recorded).
func (s *Service) ApproveSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error) {
	return s.ExecuteSignal(ctx, userID, signalID)
}

// RejectSignal dismisses a pending manual signal and records the actor.
func (s *Service) RejectSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error) {
	if _, err := s.repo.GetSignal(ctx, userID, signalID); err != nil {
		return nil, err
	}
	return s.repo.RejectSignal(ctx, userID, signalID)
}

// ExecuteByCallback is the HMAC-authenticated Telegram path.
func (s *Service) ExecuteByCallback(ctx context.Context, signalID uuid.UUID, token string) (*CopySignal, error) {
	if !s.Enabled() {
		return nil, domain.NewError(domain.ErrCodeFeatureDisabled, "copy trade is disabled")
	}
	if !s.verifyToken(signalID, token) {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "invalid callback token")
	}
	return s.repo.ExecuteSignal(ctx, signalID, s.feeRate, s.mmr, s.marks)
}

// ExpirePendingSignals moves stale PENDING signals to EXPIRED (contract §4.3).
func (s *Service) ExpirePendingSignals(ctx context.Context) (int64, error) {
	return s.repo.ExpirePendingSignals(ctx, time.Now().Add(-s.signalTTL))
}

// ---------------------------------------------------------------------------
// Signal callback HMAC
// ---------------------------------------------------------------------------

func (s *Service) sign(signalID uuid.UUID) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("copy-signal:" + signalID.String()))
	return hex.EncodeToString(mac.Sum(nil))[:16]
}

func (s *Service) verifyToken(signalID uuid.UUID, token string) bool {
	want := s.sign(signalID)
	return hmac.Equal([]byte(want), []byte(strings.TrimSpace(token)))
}

// CallbackData returns the inline-button payload "ct:<uuid>:<token>".
func (s *Service) CallbackData(signalID uuid.UUID) string {
	return "ct:" + signalID.String() + ":" + s.sign(signalID)
}

// ParseCallbackData splits a Telegram callback payload into its signal id and
// token.
func ParseCallbackData(data string) (uuid.UUID, string, bool) {
	parts := strings.Split(strings.TrimSpace(data), ":")
	if len(parts) != 3 || parts[0] != "ct" {
		return uuid.Nil, "", false
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return uuid.Nil, "", false
	}
	return id, parts[2], true
}

// HandleCallbackData is used by the Telegram bot poller.
func (s *Service) HandleCallbackData(ctx context.Context, data string) error {
	id, token, ok := ParseCallbackData(data)
	if !ok {
		return domain.NewError(domain.ErrCodeValidation, "invalid callback data")
	}
	_, err := s.ExecuteByCallback(ctx, id, token)
	return err
}

// ---------------------------------------------------------------------------
// Ingest
// ---------------------------------------------------------------------------

const groupMaxWait = time.Second

type groupKey struct {
	configID uuid.UUID
	wallet   string
	coin     string
	side     string
	oid      int64
}

type pendingGroup struct {
	key      groupKey
	cfg      *configRecord
	firstAt  time.Time
	deadline time.Time
	timer    *time.Timer
	dirs     map[string][]FillIntent
}

// groupFlushDeadline applies the debounce tail with the 1000ms maximum wait.
func groupFlushDeadline(first, now time.Time, tail time.Duration) time.Time {
	deadline := now.Add(tail)
	if max := first.Add(groupMaxWait); deadline.After(max) {
		deadline = max
	}
	if deadline.Before(now) {
		deadline = now
	}
	return deadline
}

func (s *Service) groupContext() context.Context {
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	if s.groupCtx == nil {
		return context.Background()
	}
	return s.groupCtx
}

// enqueueGroup buffers one fill in its D9 order group. The first fill arms the
// debounce timer; each later fill may extend it up to groupMaxWait.
func (s *Service) enqueueGroup(cfg *configRecord, wallet string, intent FillIntent, dir string) {
	tail := time.Duration(cfg.GroupWindowMS) * time.Millisecond
	if tail <= 0 {
		return
	}
	now := time.Now()
	key := groupKey{
		configID: cfg.ID,
		wallet:   wallet,
		coin:     strings.ToUpper(strings.TrimSpace(intent.Coin)),
		side:     strings.ToUpper(strings.TrimSpace(intent.Side)),
		oid:      intent.Oid,
	}
	s.groupMu.Lock()
	g := s.groups[key]
	if g == nil {
		g = &pendingGroup{
			key:     key,
			cfg:     cfg,
			firstAt: now,
			dirs:    make(map[string][]FillIntent),
		}
		s.groups[key] = g
	}
	g.dirs[dir] = append(g.dirs[dir], intent)
	deadline := groupFlushDeadline(g.firstAt, now, tail)
	if g.deadline.IsZero() || deadline.After(g.deadline) {
		g.deadline = deadline
		if g.timer != nil {
			g.timer.Stop()
		}
		g.timer = time.AfterFunc(time.Until(deadline), func() {
			s.flushGroup(key)
		})
	}
	s.groupMu.Unlock()
}

func (s *Service) flushGroup(key groupKey) {
	ctx := s.groupContext()
	if ctx.Err() != nil {
		s.groupMu.Lock()
		delete(s.groups, key)
		s.groupMu.Unlock()
		return
	}
	now := time.Now()
	s.groupMu.Lock()
	g := s.groups[key]
	if g == nil {
		s.groupMu.Unlock()
		return
	}
	if now.Before(g.deadline) {
		g.timer = time.AfterFunc(time.Until(g.deadline), func() {
			s.flushGroup(key)
		})
		s.groupMu.Unlock()
		return
	}
	delete(s.groups, key)
	s.groupMu.Unlock()

	if !s.Enabled() || s.repo == nil {
		return
	}
	// D9 dir protection: a reversal order emits close before open.
	for _, dir := range []string{DirClose, DirOpen} {
		fills := g.dirs[dir]
		if len(fills) == 0 {
			continue
		}
		s.persistGroup(ctx, g, dir, fills)
	}
}

func (s *Service) persistGroup(ctx context.Context, g *pendingGroup, dir string, fills []FillIntent) {
	sig, created, err := s.repo.CreateGroupedSignal(ctx, g.cfg, g.key.wallet,
		g.key.coin, g.key.side, dir, g.key.oid, fills)
	if err != nil {
		slog.Warn("copytrade: create grouped signal failed", "config_id", g.cfg.ID, "err", err)
		return
	}
	if !created {
		return
	}
	if g.cfg.TriggerMode == TriggerAuto {
		if _, err := s.repo.ExecuteSignal(ctx, sig.ID, s.feeRate, s.mmr, s.marks); err != nil {
			slog.Warn("copytrade: auto execute failed", "signal_id", sig.ID, "err", err)
		}
		return
	}
	s.sendManualMessage(ctx, g.cfg, sig)
}

func (s *Service) emitSignal(ctx context.Context, cfg *configRecord, intent FillIntent, dir string) {
	sig, created, err := s.repo.CreateSignalIfAbsent(ctx, cfg, intent, dir)
	if err != nil {
		slog.Warn("copytrade: create signal failed", "config_id", cfg.ID, "err", err)
		return
	}
	if !created {
		return
	}
	if cfg.TriggerMode == TriggerAuto {
		if _, err := s.repo.ExecuteSignal(ctx, sig.ID, s.feeRate, s.mmr, s.marks); err != nil {
			slog.Warn("copytrade: auto execute failed", "signal_id", sig.ID, "err", err)
		}
		return
	}
	s.sendManualMessage(ctx, cfg, sig)
}

// OnFillIntent is the notify fan-out hook. It resolves enabled configs for
// (venue, wallet), groups fills by order when configured, and either
// auto-executes or sends the manual button.
func (s *Service) OnFillIntent(ctx context.Context, venueID uuid.UUID, intent FillIntent) {
	if !s.Enabled() || venueID == uuid.Nil || s.repo == nil {
		return
	}
	dir, ok := NormalizeDir(intent.Dir)
	if !ok {
		return
	}
	if intent.Size <= 0 || intent.Price <= 0 {
		return
	}
	wallet := strings.ToLower(strings.TrimSpace(intent.Wallet))
	if wallet == "" {
		return
	}
	cfgs, err := s.repo.EnabledConfigsForWallet(ctx, venueID, wallet)
	if err != nil {
		slog.Warn("copytrade: config lookup failed", "wallet", wallet, "err", err)
		return
	}
	for _, cfg := range cfgs {
		if cfg.GroupWindowMS > 0 && intent.Oid > 0 && intent.Tid > 0 {
			s.enqueueGroup(cfg, wallet, intent, dir)
			continue
		}
		s.emitSignal(ctx, cfg, intent, dir)
	}
}

func (s *Service) sendManualMessage(ctx context.Context, cfg *configRecord, sig *CopySignal) {
	if s.notifier == nil {
		return
	}
	chatID, _, ok, err := s.repo.TelegramChatForUser(ctx, cfg.UserID)
	if err != nil || !ok {
		return
	}
	text := fmt.Sprintf("📋 <b>Copy signal</b> — %s %s\nWallet: %s\nSize: %g @ %g\nDir: %s",
		sig.Coin, sig.Side, cfg.WalletAddress, sig.Size, sig.Price, sig.Dir)
	if err := s.notifier.SendInlineButton(ctx, chatID, text, "Copy", s.CallbackData(sig.ID)); err != nil {
		slog.Warn("copytrade: telegram send failed", "signal_id", sig.ID, "err", err)
	}
}

func normalizePaging(page, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}
