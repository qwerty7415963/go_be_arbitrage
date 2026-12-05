package notificationpref

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type Store interface {
	Get(ctx context.Context, userID uuid.UUID) (*Preferences, error)
	Update(ctx context.Context, userID uuid.UUID, patch Patch) (*Preferences, error)
}

type Handler struct {
	store Store
}

func NewHandler(store Store) *Handler { return &Handler{store: store} }

func (h *Handler) RegisterRoutes(router *gin.RouterGroup, jwtMiddleware ...gin.HandlerFunc) {
	g := router.Group("/notification-preferences")
	if len(jwtMiddleware) > 0 {
		g.Use(jwtMiddleware[0])
	}
	g.GET("", h.Get)
	g.PATCH("", h.Patch)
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

// Get godoc
// @Summary      Get notification preferences
// @Description  Current per-type Telegram notification toggles; row created with all-true defaults on first access. Requires JWT.
// @Tags         notification-preferences
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  api.Response{data=Preferences}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/notification-preferences [get]
func (h *Handler) Get(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	p, err := h.store.Get(c.Request.Context(), userID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": p})
}

// Patch godoc
// @Summary      Update notification preferences
// @Description  Partial update of per-type Telegram notification toggles; upserts the row. Requires JWT.
// @Tags         notification-preferences
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body      Patch  true  "Partial preference patch"
// @Success      200  {object}  api.Response{data=Preferences}
// @Failure      400  {object}  api.Response{error=api.ErrorBody}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/notification-preferences [patch]
func (h *Handler) Patch(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	var patch Patch
	if err := c.ShouldBindJSON(&patch); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	if patch.Empty() {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "at least one preference field is required"))
		return
	}
	p, err := h.store.Update(c.Request.Context(), userID, patch)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": p})
}

func appErr(err error) *domain.AppError {
	var appErr *domain.AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	return domain.NewError(domain.ErrCodeInternal, err.Error())
}
