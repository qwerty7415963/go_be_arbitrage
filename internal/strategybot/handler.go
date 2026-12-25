package strategybot

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// ServiceAPI is the handler-facing surface (implemented by *Service) so HTTP
// tests can run without a database or compiler backend.
type ServiceAPI interface {
	CreateStrategy(ctx context.Context, ownerID, tenantID uuid.UUID, req CreateStrategyRequest) (*StrategyDetail, error)
	ListStrategies(ctx context.Context, ownerID uuid.UUID, page, pageSize int) ([]*StrategySummary, int, error)
	GetStrategy(ctx context.Context, ownerID, id uuid.UUID) (*StrategyDetail, error)
	UpdateStrategy(ctx context.Context, ownerID, id uuid.UUID, req UpdateStrategyRequest) (*StrategyDetail, error)
	DeleteStrategy(ctx context.Context, ownerID, id uuid.UUID) error
	CompileStrategy(ctx context.Context, ownerID, id uuid.UUID) (*ArtifactMeta, error)
	RunBacktest(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req BacktestRequest) (*BacktestResult, error)
	GetBacktest(ctx context.Context, ownerID, runID uuid.UUID) (*BacktestResult, error)

	StartSession(ctx context.Context, ownerID, tenantID, strategyID uuid.UUID, req StartSessionRequest) (*SessionDetail, error)
	StopSession(ctx context.Context, ownerID, strategyID uuid.UUID) (*SessionDetail, error)
	GetSession(ctx context.Context, ownerID, sessionID uuid.UUID) (*SessionDetail, error)
}

// Handler exposes the strategy-bot P1 REST surface (contract v1.2 §4.3).
type Handler struct {
	svc ServiceAPI
}

// NewHandler creates a strategy-bot handler.
func NewHandler(svc ServiceAPI) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes mounts /v1/bot behind JWT authentication.
func (h *Handler) RegisterRoutes(router *gin.RouterGroup, jwtMiddleware ...gin.HandlerFunc) {
	if h == nil || h.svc == nil {
		return
	}
	g := router.Group("/bot")
	if len(jwtMiddleware) > 0 {
		g.Use(jwtMiddleware[0])
	}
	g.POST("/strategies", h.CreateStrategy)
	g.GET("/strategies", h.ListStrategies)
	g.GET("/strategies/:id", h.GetStrategy)
	g.PUT("/strategies/:id", h.UpdateStrategy)
	g.DELETE("/strategies/:id", h.DeleteStrategy)
	g.POST("/strategies/:id/compile", h.CompileStrategy)
	g.POST("/strategies/:id/backtest", h.RunBacktest)
	g.POST("/strategies/:id/start", h.StartSession)
	g.POST("/strategies/:id/stop", h.StopSession)
	g.GET("/backtests/:id", h.GetBacktest)
	g.GET("/sessions/:id", h.GetSession)
}

func (h *Handler) getUserID(c *gin.Context) (uuid.UUID, bool) {
	raw, ok := c.Get("user_id")
	if !ok {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthForbidden, "authentication required"))
		return uuid.Nil, false
	}
	s, ok := raw.(string)
	if !ok {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthTokenInvalid, "invalid token identity"))
		return uuid.Nil, false
	}
	id, err := uuid.Parse(s)
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthTokenInvalid, "invalid token identity"))
		return uuid.Nil, false
	}
	return id, true
}

// optionalTenantID returns the JWT tenant claim when present/valid; self-
// registered users have no tenant and ownership is scoped by user_id instead.
func (h *Handler) optionalTenantID(c *gin.Context) uuid.UUID {
	raw, ok := c.Get("tenant_id")
	if !ok {
		return uuid.Nil
	}
	s, ok := raw.(string)
	if !ok || s == "" {
		return uuid.Nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil
	}
	return id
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
	return domain.NewError(domain.ErrCodeInternal, "internal error")
}

// CreateStrategy godoc
// @Summary      Create strategy
// @Description  Creates a DRAFT/PAPER strategy for the caller's tenant. Requires JWT.
// @Tags         strategy-bot
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body      CreateStrategyRequest  true  "Strategy definition"
// @Success      201  {object}  api.Response{data=StrategyDetail}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      500  {object}  api.Response{error=api.ErrorBody}  "COMMON-901"
// @Router       /v1/bot/strategies [post]
func (h *Handler) CreateStrategy(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	tenantID := h.optionalTenantID(c)
	var req CreateStrategyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	detail, err := h.svc.CreateStrategy(c.Request.Context(), ownerID, tenantID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondCreated(c, detail)
}

// ListStrategies godoc
// @Summary      List strategies
// @Description  Lists the caller tenant's strategies (newest first). Requires JWT.
// @Tags         strategy-bot
// @Produce      json
// @Security     BearerAuth
// @Param        page       query  int  false  "Page (1-based)" default(1)
// @Param        page_size  query  int  false  "Page size (1..100)" default(20)
// @Success      200  {object}  api.Response{data=[]StrategySummary}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      500  {object}  api.Response{error=api.ErrorBody}  "COMMON-901"
// @Router       /v1/bot/strategies [get]
func (h *Handler) ListStrategies(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	page, pageSize := pageParams(c)
	items, total, err := h.svc.ListStrategies(c.Request.Context(), ownerID, page, pageSize)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	if items == nil {
		items = []*StrategySummary{}
	}
	api.RespondList(c, items, listMeta(page, pageSize, total))
}

// GetStrategy godoc
// @Summary      Get strategy detail
// @Description  Strategy detail plus compiled artifact metadata. Requires JWT and tenant ownership.
// @Tags         strategy-bot
// @Produce      json
// @Security     BearerAuth
// @Param        id   path      string  true  "Strategy ID"
// @Success      200  {object}  api.Response{data=StrategyDetail}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Router       /v1/bot/strategies/{id} [get]
func (h *Handler) GetStrategy(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid strategy ID"))
		return
	}
	detail, err := h.svc.GetStrategy(c.Request.Context(), ownerID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, detail)
}

// UpdateStrategy godoc
// @Summary      Update strategy
// @Description  Updates name/symbol/source/params. Editing source clears the linked artifact and resets status to DRAFT. Requires JWT.
// @Tags         strategy-bot
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path      string                  true  "Strategy ID"
// @Param        request  body      UpdateStrategyRequest   true  "Fields to update"
// @Success      200  {object}  api.Response{data=StrategyDetail}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Router       /v1/bot/strategies/{id} [put]
func (h *Handler) UpdateStrategy(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid strategy ID"))
		return
	}
	var req UpdateStrategyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	detail, err := h.svc.UpdateStrategy(c.Request.Context(), ownerID, id, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, detail)
}

// DeleteStrategy godoc
// @Summary      Delete strategy
// @Description  Deletes a strategy (artifacts and backtest runs cascade). Requires JWT.
// @Tags         strategy-bot
// @Produce      json
// @Security     BearerAuth
// @Param        id   path      string  true  "Strategy ID"
// @Success      200  {object}  api.Response{data=map[string]string}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Router       /v1/bot/strategies/{id} [delete]
func (h *Handler) DeleteStrategy(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid strategy ID"))
		return
	}
	if err := h.svc.DeleteStrategy(c.Request.Context(), ownerID, id); err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, gin.H{"message": "strategy deleted"})
}

// CompileStrategy godoc
// @Summary      Compile strategy
// @Description  Compiles the strategy source with the pinned AssemblyScript backend and stores/links the wasm artifact (SHA-256). Requires JWT.
// @Tags         strategy-bot
// @Produce      json
// @Security     BearerAuth
// @Param        id   path      string  true  "Strategy ID"
// @Success      200  {object}  api.Response{data=ArtifactMeta}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Failure      422  {object}  api.Response{error=api.ErrorBody}  "BOT-002 compile failed (source line info in message)"
// @Failure      503  {object}  api.Response{error=api.ErrorBody}  "BOT-003 compile_backend_unavailable"
// @Router       /v1/bot/strategies/{id}/compile [post]
func (h *Handler) CompileStrategy(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid strategy ID"))
		return
	}
	meta, err := h.svc.CompileStrategy(c.Request.Context(), ownerID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, meta)
}

// RunBacktest godoc
// @Summary      Run backtest
// @Description  Runs a synchronous P1 backtest over OHLCV data (bounded range), persists run/trades/equity and returns the result. Requires JWT.
// @Tags         strategy-bot
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path      string           true  "Strategy ID"
// @Param        request  body      BacktestRequest  true  "Backtest parameters"
// @Success      201  {object}  api.Response{data=BacktestResult}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Failure      422  {object}  api.Response{error=api.ErrorBody}  "BOT-001/BOT-004/BOT-005/BOT-006/BOT-007"
// @Router       /v1/bot/strategies/{id}/backtest [post]
func (h *Handler) RunBacktest(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	tenantID := h.optionalTenantID(c)
	strategyID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid strategy ID"))
		return
	}
	var req BacktestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	result, err := h.svc.RunBacktest(c.Request.Context(), ownerID, tenantID, strategyID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusCreated, api.Response{Success: true, Data: result})
}

// GetBacktest godoc
// @Summary      Get backtest result
// @Description  Returns persisted metrics, equity curve and trades for one run (tenant scoped). Requires JWT.
// @Tags         strategy-bot
// @Produce      json
// @Security     BearerAuth
// @Param        id   path      string  true  "Backtest run ID"
// @Success      200  {object}  api.Response{data=BacktestResult}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Router       /v1/bot/backtests/{id} [get]
func (h *Handler) GetBacktest(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid backtest ID"))
		return
	}
	result, err := h.svc.GetBacktest(c.Request.Context(), ownerID, id)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, result)
}

// StartSession godoc
// @Summary      Start strategy session
// @Description  Starts a PAPER or LIVE (LIVE_MANUAL/LIVE_AUTO) session for a compiled strategy. Live sessions must pass reconciliation before becoming RUNNING; mismatch marks the session FAILED. Requires JWT.
// @Tags         strategy-bot
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path      string                true  "Strategy ID"
// @Param        request  body      StartSessionRequest   true  "Session binding/mode"
// @Success      201  {object}  api.Response{data=SessionDetail}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Failure      422  {object}  api.Response{error=api.ErrorBody}  "BOT-001/BOT-005/BOT-008/BOT-010"
// @Router       /v1/bot/strategies/{id}/start [post]
func (h *Handler) StartSession(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	tenantID := h.optionalTenantID(c)
	strategyID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid strategy ID"))
		return
	}
	var req StartSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	detail, err := h.svc.StartSession(c.Request.Context(), ownerID, tenantID, strategyID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondCreated(c, detail)
}

// StopSession godoc
// @Summary      Stop strategy session
// @Description  Stops the active session of the strategy (RUNNING -> STOPPED), persisting the final checkpoint. Requires JWT.
// @Tags         strategy-bot
// @Produce      json
// @Security     BearerAuth
// @Param        id   path      string  true  "Strategy ID"
// @Success      200  {object}  api.Response{data=SessionDetail}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Failure      409  {object}  api.Response{error=api.ErrorBody}  "COMMON-904 invalid transition"
// @Router       /v1/bot/strategies/{id}/stop [post]
func (h *Handler) StopSession(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	strategyID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid strategy ID"))
		return
	}
	detail, err := h.svc.StopSession(c.Request.Context(), ownerID, strategyID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, detail)
}

// GetSession godoc
// @Summary      Get session status
// @Description  Returns one tenant-scoped session with status, checkpoint metadata and latest account snapshot. Requires JWT.
// @Tags         strategy-bot
// @Produce      json
// @Security     BearerAuth
// @Param        id   path      string  true  "Session ID"
// @Success      200  {object}  api.Response{data=SessionDetail}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}  "COMMON-902"
// @Failure      401  {object}  api.Response{error=api.ErrorBody}  "AUTH-003"
// @Failure      404  {object}  api.Response{error=api.ErrorBody}  "COMMON-903"
// @Router       /v1/bot/sessions/{id} [get]
func (h *Handler) GetSession(c *gin.Context) {
	ownerID, ok := h.getUserID(c)
	if !ok {
		return
	}
	sessionID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid session ID"))
		return
	}
	detail, err := h.svc.GetSession(c.Request.Context(), ownerID, sessionID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, detail)
}
