package traderfollow

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type Store interface {
	Follow(ctx context.Context, userID uuid.UUID, items []MemberInput, groupID uuid.UUID) (int64, int64, error)
	Unfollow(ctx context.Context, userID uuid.UUID, items []MemberInput) (int64, error)
	UpdateFollow(ctx context.Context, userID uuid.UUID, venue, addr string, req UpdateFollowRequest) error
	Status(ctx context.Context, userID uuid.UUID, venue, addr string) (*FollowStatus, error)
	Keys(ctx context.Context, userID uuid.UUID) ([]FollowKey, error)
	List(ctx context.Context, userID uuid.UUID, params ListFollowsParams) ([]*FollowListItem, int, error)
	Overview(ctx context.Context, userID uuid.UUID, period string) (*FollowOverview, error)
}

type Handler struct {
	store Store
}

func NewHandler(store Store) *Handler { return &Handler{store: store} }

func (h *Handler) RegisterRoutes(router *gin.RouterGroup, jwtMiddleware ...gin.HandlerFunc) {
	g := router.Group("/trader-follows")
	if len(jwtMiddleware) > 0 {
		g.Use(jwtMiddleware[0])
	}
	g.GET("", h.List)
	g.GET("/keys", h.Keys)
	g.GET("/overview", h.Overview)
	g.POST("", h.Follow)
	g.DELETE("", h.Unfollow)
	g.GET("/:venue/:address", h.Status)
	g.PUT("/:venue/:address", h.FollowOne)
	g.DELETE("/:venue/:address", h.UnfollowOne)
	g.PATCH("/:venue/:address/preferences", h.UpdatePreferences)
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

// List godoc
// @Summary      List followed wallets
// @Description  The caller's follows with period metrics, group membership and live summary data. Requires JWT.
// @Tags         trader-follows
// @Produce      json
// @Security     BearerAuth
// @Param        page       query     int     false  "Page number" default(1)
// @Param        page_size  query     int     false  "Page size (1..100)" default(20)
// @Param        period     query     string  false  "Metrics period" default(30D)
// @Param        search     query     string  false  "Wallet/display-name search"
// @Param        sort       query     string  false  "Sort field" default(followed_at)
// @Param        dir        query     string  false  "Sort direction" Enums(asc, desc) default(desc)
// @Param        filter     query     string  false  "Filter" default(all)
// @Success      200  {object}  api.Response{data=[]FollowListItem}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows [get]
func (h *Handler) List(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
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
	params := ListFollowsParams{
		Period:   c.DefaultQuery("period", "30D"),
		Search:   c.Query("search"),
		Sort:     c.DefaultQuery("sort", "followed_at"),
		Dir:      c.DefaultQuery("dir", "desc"),
		Page:     page,
		PageSize: pageSize,
		Filter:   c.DefaultQuery("filter", "all"),
	}
	items, total, err := h.store.List(c.Request.Context(), userID, params)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	if items == nil {
		items = []*FollowListItem{}
	}
	totalPages := 0
	if pageSize > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	hasMore := page*pageSize < total
	api.RespondList(c, items, &api.Meta{
		Page:       page,
		TotalPages: totalPages,
		Total:      int64(total),
		Limit:      pageSize,
		HasMore:    hasMore,
	})
}

// Keys godoc
// @Summary      List follow keys
// @Description  Compact (venue, wallet_address, alias) follow keys for the caller. Requires JWT.
// @Tags         trader-follows
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  api.Response{data=[]FollowKey}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows/keys [get]
func (h *Handler) Keys(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	keys, err := h.store.Keys(c.Request.Context(), userID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	if keys == nil {
		keys = []FollowKey{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": keys})
}

// Overview godoc
// @Summary      Follow overview
// @Description  Follow/group counts plus aggregated account value and unrealized PnL. Requires JWT.
// @Tags         trader-follows
// @Produce      json
// @Security     BearerAuth
// @Param        period  query     string  false  "Metrics period" default(30D)
// @Success      200  {object}  api.Response{data=FollowOverview}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows/overview [get]
func (h *Handler) Overview(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	period := c.DefaultQuery("period", "30D")
	ov, err := h.store.Overview(c.Request.Context(), userID, period)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": ov})
}

// Follow godoc
// @Summary      Bulk follow wallets
// @Description  Upserts follows and atomically adds each wallet to the selected group. Optional top-level group_id selects the group; omitted uses the caller's default (earliest) group, lazily creating "Main" when none exists. group_id must be owned by the caller (GROUP-001/GROUP-003). Requires JWT.
// @Tags         trader-follows
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body      FollowRequest  true  "Wallets to follow and optional group_id"
// @Success      200  {object}  api.Response{data=map[string]int64}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Failure      404  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows [post]
func (h *Handler) Follow(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	var req FollowRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	if req.NotifyEnabled != nil {
		for i := range req.Wallets {
			if req.Wallets[i].NotifyEnabled == nil {
				v := *req.NotifyEnabled
				req.Wallets[i].NotifyEnabled = &v
			}
		}
	}
	groupID := uuid.Nil
	if req.GroupID != nil {
		groupID = *req.GroupID
	}
	added, skipped, err := h.store.Follow(c.Request.Context(), userID, req.Wallets, groupID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"followed": added, "skipped": skipped}})
}

type UnfollowRequest struct {
	Wallets []MemberInput `json:"wallets" binding:"required"`
}

// Unfollow godoc
// @Summary      Bulk unfollow wallets
// @Description  Stops following entirely: removes the caller's follows and the wallets' memberships in all of the caller's groups. Requires JWT.
// @Tags         trader-follows
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body      UnfollowRequest  true  "Wallets to unfollow"
// @Success      200  {object}  api.Response{data=map[string]int64}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows [delete]
func (h *Handler) Unfollow(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	var req UnfollowRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	n, err := h.store.Unfollow(c.Request.Context(), userID, req.Wallets)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"unfollowed": n}})
}

// Status godoc
// @Summary      Follow status for a wallet
// @Description  Whether the caller follows the wallet, notify/alias settings, group memberships and Telegram connection state. Requires JWT.
// @Tags         trader-follows
// @Produce      json
// @Security     BearerAuth
// @Param        venue    path      string  true  "Venue code"
// @Param        address  path      string  true  "Wallet address"
// @Success      200  {object}  api.Response{data=FollowStatus}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows/{venue}/{address} [get]
func (h *Handler) Status(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	st, err := h.store.Status(c.Request.Context(), userID, c.Param("venue"), c.Param("address"))
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": st})
}

type FollowOneRequest struct {
	NotifyEnabled *bool      `json:"notify_enabled"`
	GroupID       *uuid.UUID `json:"group_id"`
}

// FollowOne godoc
// @Summary      Follow one wallet
// @Description  Upserts one follow and atomically adds the wallet to the selected group. Optional body group_id selects the group; omitted uses the default (earliest) group, lazily creating "Main" when none exists. Requires JWT.
// @Tags         trader-follows
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        venue    path      string            true   "Venue code"
// @Param        address  path      string            true   "Wallet address"
// @Param        request  body      FollowOneRequest  false  "Optional notify_enabled and group_id"
// @Success      200  {object}  api.Response{data=map[string]int64}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Failure      404  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows/{venue}/{address} [put]
func (h *Handler) FollowOne(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	var req FollowOneRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	groupID := uuid.Nil
	if req.GroupID != nil {
		groupID = *req.GroupID
	}
	item := MemberInput{
		Venue:         c.Param("venue"),
		WalletAddress: c.Param("address"),
		NotifyEnabled: req.NotifyEnabled,
	}
	added, skipped, err := h.store.Follow(c.Request.Context(), userID, []MemberInput{item}, groupID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"followed": added, "skipped": skipped}})
}

// UnfollowOne godoc
// @Summary      Unfollow one wallet
// @Description  Stops following one wallet entirely: removes the follow and the wallet's memberships in all of the caller's groups. Requires JWT.
// @Tags         trader-follows
// @Produce      json
// @Security     BearerAuth
// @Param        venue    path      string  true  "Venue code"
// @Param        address  path      string  true  "Wallet address"
// @Success      200  {object}  api.Response{data=map[string]int64}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows/{venue}/{address} [delete]
func (h *Handler) UnfollowOne(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	n, err := h.store.Unfollow(c.Request.Context(), userID, []MemberInput{{
		Venue:         c.Param("venue"),
		WalletAddress: c.Param("address"),
	}})
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"unfollowed": n}})
}

// UpdatePreferences godoc
// @Summary      Update follow preferences
// @Description  Updates notify_enabled and/or alias for one followed wallet. Requires JWT.
// @Tags         trader-follows
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        venue    path      string               true  "Venue code"
// @Param        address  path      string               true  "Wallet address"
// @Param        request  body      UpdateFollowRequest  true  "notify_enabled and/or alias"
// @Success      200  {object}  api.Response{data=map[string]bool}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Failure      404  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-follows/{venue}/{address}/preferences [patch]
func (h *Handler) UpdatePreferences(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	venue := c.Param("venue")
	addr := c.Param("address")
	var req UpdateFollowRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	if err := h.store.UpdateFollow(c.Request.Context(), userID, venue, addr, req); err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"updated": true}})
}

func appErr(err error) *domain.AppError {
	var appErr *domain.AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	return domain.NewError(domain.ErrCodeInternal, err.Error())
}
