package copytrade

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// ServiceAPI is the handler-facing surface (implemented by *Service). It is an
// interface so HTTP tests can run without a database.
type ServiceAPI interface {
	Enabled() bool

	CreateAccount(ctx context.Context, userID uuid.UUID, req CreateAccountRequest) (*PaperAccountSummary, error)
	ListAccounts(ctx context.Context, userID uuid.UUID, page, pageSize int) ([]*PaperAccountSummary, int, error)
	GetAccountDetail(ctx context.Context, userID, accountID uuid.UUID) (*PaperAccountDetail, error)
	UpdateAccount(ctx context.Context, userID, accountID uuid.UUID, req UpdateAccountRequest) (*PaperAccountSummary, error)
	ResetAccount(ctx context.Context, userID, accountID uuid.UUID, req ResetAccountRequest) (*PaperAccountSummary, error)
	AccountPositions(ctx context.Context, userID, accountID uuid.UUID) ([]*PaperPosition, error)
	ClosePosition(ctx context.Context, userID, accountID, positionID uuid.UUID, req ClosePositionRequest) (*PaperPosition, error)
	AccountFills(ctx context.Context, userID, accountID uuid.UUID, page, pageSize int) ([]*PaperFill, int, error)
	AccountHistory(ctx context.Context, userID, accountID uuid.UUID) ([]*AccountEpochSummary, error)
	GetAccountRisk(ctx context.Context, userID, accountID uuid.UUID) (*AccountRisk, error)
	UpdateAccountRisk(ctx context.Context, userID, accountID uuid.UUID, req UpdateRiskRequest) (*AccountRisk, error)
	GetFeeSchedule(ctx context.Context, userID, accountID uuid.UUID) (*FeeSchedule, error)
	UpdateFeeSchedule(ctx context.Context, userID, accountID uuid.UUID, req UpdateFeeScheduleRequest) (*FeeSchedule, error)

	ListConfigs(ctx context.Context, userID uuid.UUID) ([]*CopyConfig, error)
	CreateConfig(ctx context.Context, userID uuid.UUID, req CreateConfigRequest) (*CopyConfig, error)
	UpdateConfig(ctx context.Context, userID, configID uuid.UUID, req UpdateConfigRequest) (*CopyConfig, error)
	DeleteConfig(ctx context.Context, userID, configID uuid.UUID) error
	ConfigSignals(ctx context.Context, userID, configID uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error)
	WatchSlotsReport(ctx context.Context) (*WatchSlotsReport, error)

	ListSignals(ctx context.Context, userID uuid.UUID, accountID *uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error)
	ExecuteSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error)
	ApproveSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error)
	RejectSignal(ctx context.Context, userID, signalID uuid.UUID) (*CopySignal, error)
	ExecuteByCallback(ctx context.Context, signalID uuid.UUID, token string) (*CopySignal, error)
}

// Handler exposes the copy-trade REST surface (contract §7).
type Handler struct {
	svc ServiceAPI
}

func NewHandler(svc ServiceAPI) *Handler {
	return &Handler{svc: svc}
}

// requireEnabled gates every copy-trade route on the runtime admin flag so the
// feature can be toggled without a restart. A disabled feature keeps the
// "route not mounted" contract by answering 404 with FEATURE_DISABLED.
func (h *Handler) requireEnabled(c *gin.Context) {
	if h == nil || h.svc == nil || !h.svc.Enabled() {
		api.RespondError(c, domain.NewError(domain.ErrCodeFeatureDisabled, "copy trade is disabled"))
		c.Abort()
		return
	}
	c.Next()
}

// RegisterRoutes mounts /v1/copy. Everything is JWT-scoped except the
// HMAC-signed Telegram callback (contract §7.3). The routes stay mounted and
// are gated by the runtime admin flag (app_settings.copy_trade_enabled).
func (h *Handler) RegisterRoutes(router *gin.RouterGroup, jwtMiddleware ...gin.HandlerFunc) {
	if h == nil || h.svc == nil {
		return
	}
	g := router.Group("/copy")
	g.Use(h.requireEnabled)
	// HMAC callback (no JWT).
	g.POST("/telegram/callback", h.TelegramCallback)

	protected := g.Group("")
	if len(jwtMiddleware) > 0 {
		protected.Use(jwtMiddleware[0])
	}
	protected.GET("/accounts", h.ListAccounts)
	protected.POST("/accounts", h.CreateAccount)
	protected.GET("/accounts/:id", h.GetAccount)
	protected.PATCH("/accounts/:id", h.UpdateAccount)
	protected.POST("/accounts/:id/reset", h.ResetAccount)
	protected.GET("/accounts/:id/positions", h.AccountPositions)
	protected.POST("/accounts/:id/positions/:positionId/close", h.ClosePosition)
	protected.GET("/accounts/:id/fills", h.AccountFills)
	protected.GET("/accounts/:id/history", h.AccountHistory)
	protected.GET("/accounts/:id/risk", h.GetAccountRisk)
	protected.PATCH("/accounts/:id/risk", h.UpdateAccountRisk)
	protected.GET("/accounts/:id/fees", h.GetFeeSchedule)
	protected.PATCH("/accounts/:id/fees", h.UpdateFeeSchedule)

	protected.GET("/configs", h.ListConfigs)
	protected.POST("/configs", h.CreateConfig)
	protected.PATCH("/configs/:id", h.UpdateConfig)
	protected.DELETE("/configs/:id", h.DeleteConfig)
	protected.GET("/configs/:id/signals", h.ConfigSignals)

	protected.GET("/signals", h.ListSignals)
	protected.POST("/signals/:id/execute", h.ExecuteSignal)
	protected.POST("/signals/:id/approve", h.ApproveSignal)
	protected.POST("/signals/:id/reject", h.RejectSignal)
}

// RegisterAdminRoutes mounts admin-only copy-trade observability.
func (h *Handler) RegisterAdminRoutes(g *gin.RouterGroup) {
	if h == nil || h.svc == nil {
		return
	}
	g.GET("/watch-slots", h.WatchSlots)
}

func (h *Handler) getUserID(c *gin.Context) (uuid.UUID, bool) {
	raw, ok := c.Get("user_id")
	if !ok {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthForbidden, "authentication required"))
		return uuid.Nil, false
	}
	id, err := uuid.Parse(raw.(string))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthTokenInvalid, "invalid token identity"))
		return uuid.Nil, false
	}
	return id, true
}

func pathUUID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid id"))
		return uuid.Nil, false
	}
	return id, true
}

func pageParams(c *gin.Context) (int, int) {
	page := 1
	pageSize := 20
	if raw := c.Query("page"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			page = n
		}
	}
	if raw := c.Query("page_size"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			pageSize = n
		}
	}
	return page, pageSize
}

func listMeta(page, pageSize, total int) *api.Meta {
	totalPages := 0
	if pageSize > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	return &api.Meta{Page: page, TotalPages: totalPages, Total: int64(total), Limit: pageSize, HasMore: page*pageSize < total}
}

func appErr(err error) *domain.AppError {
	var ae *domain.AppError
	if errors.As(err, &ae) {
		return ae
	}
	return domain.NewError(domain.ErrCodeInternal, err.Error())
}

// ListAccounts godoc
// @Summary      List paper accounts
// @Description  The caller's paper accounts with live equity/unrealized PnL. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        page       query  int  false  "Page (1-based)" default(1)
// @Param        page_size  query  int  false  "Page size (1..100)" default(20)
// @Success      200  {object}  api.Response{data=object}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/copy/accounts [get]
func (h *Handler) ListAccounts(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	page, pageSize := pageParams(c)
	items, total, err := h.svc.ListAccounts(c.Request.Context(), userID, page, pageSize)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondList(c, gin.H{"accounts": items}, listMeta(page, pageSize, total))
}

// CreateAccount godoc
// @Summary      Create a paper account
// @Description  Creates a virtual paper trading account. Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body  CreateAccountRequest  true  "Account"
// @Success      201  {object}  api.Response{data=PaperAccountSummary}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/copy/accounts [post]
func (h *Handler) CreateAccount(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	var req CreateAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	resp, err := h.svc.CreateAccount(c.Request.Context(), userID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondCreated(c, resp)
}

// GetAccount godoc
// @Summary      Get a paper account
// @Description  Account summary plus positions. Requires JWT and ownership.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Account ID"
// @Success      200  {object}  api.Response{data=PaperAccountDetail}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Failure      404  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/copy/accounts/{id} [get]
func (h *Handler) GetAccount(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	resp, err := h.svc.GetAccountDetail(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, resp)
}

// UpdateAccount godoc
// @Summary      Update a paper account
// @Description  Partial update of name/leverage/hedge_mode/status. Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path  string                true  "Account ID"
// @Param        request  body  UpdateAccountRequest  true  "Patch"
// @Success      200  {object}  api.Response{data=PaperAccountSummary}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/copy/accounts/{id} [patch]
func (h *Handler) UpdateAccount(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var req UpdateAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	resp, err := h.svc.UpdateAccount(c.Request.Context(), userID, id, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, resp)
}

// ResetAccount godoc
// @Summary      Reset a paper account
// @Description  Closes open positions at mark into the old epoch, advances the epoch and resets capital. Optional body: idempotency_key, keep_configs, keep_history, starting_equity, confirm_name. Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path  string              true   "Account ID"
// @Param        request  body  ResetAccountRequest  false  "Reset options"
// @Success      200  {object}  api.Response{data=PaperAccountSummary}
// @Router       /v1/copy/accounts/{id}/reset [post]
func (h *Handler) ResetAccount(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var req ResetAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	resp, err := h.svc.ResetAccount(c.Request.Context(), userID, id, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, resp)
}

// AccountPositions godoc
// @Summary      List account positions
// @Description  Open and closed paper positions for one account. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Account ID"
// @Success      200  {object}  api.Response{data=object}
// @Router       /v1/copy/accounts/{id}/positions [get]
func (h *Handler) AccountPositions(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	positions, err := h.svc.AccountPositions(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{Success: true, Data: gin.H{"positions": positions}})
}

// ClosePosition godoc
// @Summary      Manually close a paper position
// @Description  Closes or reduces an OPEN position at the adverse mark with taker fee. Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id          path  string                true   "Account ID"
// @Param        positionId  path  string                true   "Position ID"
// @Param        request     body  ClosePositionRequest  false  "Optional size (full close when absent)"
// @Success      200  {object}  api.Response{data=PaperPosition}
// @Router       /v1/copy/accounts/{id}/positions/{positionId}/close [post]
func (h *Handler) ClosePosition(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	accountID, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	positionID, ok := pathUUID(c, "positionId")
	if !ok {
		return
	}
	var req ClosePositionRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	position, err := h.svc.ClosePosition(c.Request.Context(), userID, accountID, positionID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, position)
}

// AccountFills godoc
// @Summary      List account fills
// @Description  Paginated paper fills for one account, newest first. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id         path   string  true   "Account ID"
// @Param        page       query  int     false  "Page" default(1)
// @Param        page_size  query  int     false  "Page size" default(20)
// @Success      200  {object}  api.Response{data=object}
// @Router       /v1/copy/accounts/{id}/fills [get]
func (h *Handler) AccountFills(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	page, pageSize := pageParams(c)
	fills, total, err := h.svc.AccountFills(c.Request.Context(), userID, id, page, pageSize)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondList(c, gin.H{"fills": fills}, listMeta(page, pageSize, total))
}

// AccountHistory godoc
// @Summary      Account epoch history
// @Description  Reset epochs plus the current epoch with ledger totals. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Account ID"
// @Success      200  {object}  api.Response{data=object}
// @Router       /v1/copy/accounts/{id}/history [get]
func (h *Handler) AccountHistory(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	history, err := h.svc.AccountHistory(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, gin.H{"epochs": history})
}

// GetAccountRisk godoc
// @Summary      Get account risk limits
// @Description  D8 limits plus pause/day/peak state. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Account ID"
// @Success      200  {object}  api.Response{data=AccountRisk}
// @Router       /v1/copy/accounts/{id}/risk [get]
func (h *Handler) GetAccountRisk(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	risk, err := h.svc.GetAccountRisk(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, risk)
}

// UpdateAccountRisk godoc
// @Summary      Update account risk limits
// @Description  Partial D8 patch; 0 clears a limit, paused_by="" resumes. Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path  string             true  "Account ID"
// @Param        request  body  UpdateRiskRequest  true  "Risk patch"
// @Success      200  {object}  api.Response{data=AccountRisk}
// @Router       /v1/copy/accounts/{id}/risk [patch]
func (h *Handler) UpdateAccountRisk(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var req UpdateRiskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	risk, err := h.svc.UpdateAccountRisk(c.Request.Context(), userID, id, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, risk)
}

// GetFeeSchedule godoc
// @Summary      Get account fee schedule
// @Description  Copy taker/maker fee in bps (defaults 5/2). Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Account ID"
// @Success      200  {object}  api.Response{data=FeeSchedule}
// @Router       /v1/copy/accounts/{id}/fees [get]
func (h *Handler) GetFeeSchedule(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	fees, err := h.svc.GetFeeSchedule(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, fees)
}

// UpdateFeeSchedule godoc
// @Summary      Update account fee schedule
// @Description  Partial fee patch in bps, validated 0..1000. Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path  string                   true  "Account ID"
// @Param        request  body  UpdateFeeScheduleRequest  true  "Fee patch"
// @Success      200  {object}  api.Response{data=FeeSchedule}
// @Router       /v1/copy/accounts/{id}/fees [patch]
func (h *Handler) UpdateFeeSchedule(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var req UpdateFeeScheduleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	fees, err := h.svc.UpdateFeeSchedule(c.Request.Context(), userID, id, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, fees)
}

// ListConfigs godoc
// @Summary      List copy configs
// @Description  The caller's copy configs. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  api.Response{data=object}
// @Router       /v1/copy/configs [get]
func (h *Handler) ListConfigs(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	configs, err := h.svc.ListConfigs(c.Request.Context(), userID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{Success: true, Data: gin.H{"configs": configs}})
}

// CreateConfig godoc
// @Summary      Create a copy config
// @Description  One config per followed wallet per user (409 on duplicate). Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body  CreateConfigRequest  true  "Config"
// @Success      201  {object}  api.Response{data=CopyConfig}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      409  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/copy/configs [post]
func (h *Handler) CreateConfig(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	var req CreateConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	req.WalletAddress = strings.ToLower(strings.TrimSpace(req.WalletAddress))
	resp, err := h.svc.CreateConfig(c.Request.Context(), userID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondCreated(c, resp)
}

// UpdateConfig godoc
// @Summary      Update a copy config
// @Description  Partial update of trigger/sizing/limits/enabled. Requires JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path  string               true  "Config ID"
// @Param        request  body  UpdateConfigRequest  true  "Patch"
// @Success      200  {object}  api.Response{data=CopyConfig}
// @Router       /v1/copy/configs/{id} [patch]
func (h *Handler) UpdateConfig(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var req UpdateConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	resp, err := h.svc.UpdateConfig(c.Request.Context(), userID, id, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, resp)
}

// DeleteConfig godoc
// @Summary      Delete a copy config
// @Description  Stops future copies for this trader; open positions stay. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Config ID"
// @Success      200  {object}  api.Response{data=object}
// @Router       /v1/copy/configs/{id} [delete]
func (h *Handler) DeleteConfig(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	if err := h.svc.DeleteConfig(c.Request.Context(), userID, id); err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{Success: true, Data: gin.H{"removed": true}})
}

// ConfigSignals godoc
// @Summary      List config signals
// @Description  Paginated signals for one config, optionally filtered by status. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id         path   string  true   "Config ID"
// @Param        status     query  string  false  "Signal status"
// @Param        page       query  int     false  "Page" default(1)
// @Param        page_size  query  int     false  "Page size" default(20)
// @Success      200  {object}  api.Response{data=object}
// @Router       /v1/copy/configs/{id}/signals [get]
func (h *Handler) ConfigSignals(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	page, pageSize := pageParams(c)
	signals, total, err := h.svc.ConfigSignals(c.Request.Context(), userID, id, c.Query("status"), page, pageSize)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondList(c, gin.H{"signals": signals}, listMeta(page, pageSize, total))
}

// ListSignals godoc
// @Summary      List signals
// @Description  The caller's signals with optional account/status filters, newest first. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        account_id  query  string  false  "Account ID"
// @Param        status      query  string  false  "Signal status"
// @Param        page        query  int     false  "Page" default(1)
// @Param        page_size   query  int     false  "Page size" default(20)
// @Success      200  {object}  api.Response{data=object}
// @Router       /v1/copy/signals [get]
func (h *Handler) ListSignals(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	var accountID *uuid.UUID
	if raw := c.Query("account_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid account_id"))
			return
		}
		accountID = &id
	}
	page, pageSize := pageParams(c)
	signals, total, err := h.svc.ListSignals(c.Request.Context(), userID, accountID, c.Query("status"), page, pageSize)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondList(c, gin.H{"signals": signals}, listMeta(page, pageSize, total))
}

// ExecuteSignal godoc
// @Summary      Execute a manual signal
// @Description  Executes a PENDING manual signal into its account. Idempotent. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Signal ID"
// @Success      200  {object}  api.Response{data=CopySignal}
// @Router       /v1/copy/signals/{id}/execute [post]
func (h *Handler) ExecuteSignal(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	sig, err := h.svc.ExecuteSignal(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, sig)
}

// ApproveSignal godoc
// @Summary      Approve a manual signal
// @Description  Re-evaluates and executes a PENDING manual signal, recording the actor. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Signal ID"
// @Success      200  {object}  api.Response{data=CopySignal}
// @Router       /v1/copy/signals/{id}/approve [post]
func (h *Handler) ApproveSignal(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	sig, err := h.svc.ApproveSignal(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, sig)
}

// RejectSignal godoc
// @Summary      Reject a manual signal
// @Description  Dismisses a PENDING signal and records the actor. Requires JWT.
// @Tags         copy-trade
// @Produce      json
// @Security     BearerAuth
// @Param        id  path  string  true  "Signal ID"
// @Success      200  {object}  api.Response{data=CopySignal}
// @Router       /v1/copy/signals/{id}/reject [post]
func (h *Handler) RejectSignal(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	sig, err := h.svc.RejectSignal(c.Request.Context(), userID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, sig)
}

// WatchSlots godoc
// @Summary      Copy watch-slot usage
// @Description  Used/total persistent, viewer and reserve slots for admin. Requires JWT + admin role.
// @Tags         admin-copy
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  api.Response{data=WatchSlotsReport}
// @Router       /v1/admin/copy/watch-slots [get]
func (h *Handler) WatchSlots(c *gin.Context) {
	report, err := h.svc.WatchSlotsReport(c.Request.Context())
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, report)
}

// TelegramCallback godoc
// @Summary      Telegram copy callback
// @Description  Executes a manual copy from an HMAC-signed inline button payload. No JWT.
// @Tags         copy-trade
// @Accept       json
// @Produce      json
// @Param        request  body  CallbackRequest  true  "signal_id + token"
// @Success      200  {object}  api.Response{data=object}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/copy/telegram/callback [post]
func (h *Handler) TelegramCallback(c *gin.Context) {
	var req CallbackRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	id, err := uuid.Parse(strings.TrimSpace(req.SignalID))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid signal_id"))
		return
	}
	if _, err := h.svc.ExecuteByCallback(c.Request.Context(), id, req.Token); err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{Success: true, Data: gin.H{"ok": true}})
}
