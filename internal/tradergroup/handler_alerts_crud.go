package tradergroup

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

// ListAlerts godoc
// @Summary      List group alerts
// @Tags         trader-groups
// @Produce      json
// @Security     BearerAuth
// @Param        id   path  string  true  "Group ID"
// @Success      200  {object}  api.Response
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-groups/{id}/alerts [get]
func (h *Handler) ListAlerts(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeInvalidFilter, "invalid group ID"))
		return
	}
	alerts, err := h.store.ListAlerts(c.Request.Context(), id, userID)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	if alerts == nil {
		alerts = []*GroupAlert{}
	}
	api.RespondSuccess(c, alerts)
}

// CreateAlert godoc
// @Summary      Create group alert
// @Tags         trader-groups
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id   path  string  true  "Group ID"
// @Success      201  {object}  api.Response
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-groups/{id}/alerts [post]
func (h *Handler) CreateAlert(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeInvalidFilter, "invalid group ID"))
		return
	}
	var req CreateAlertRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	name := strings.TrimSpace(req.Name)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 100 {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "name must be 1..100 characters"))
		return
	}
	if !validAlertTypes[req.Type] {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid alert type"))
		return
	}
	a, err := h.store.CreateAlert(c.Request.Context(), id, userID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondCreated(c, a)
}

// UpdateAlert godoc
// @Summary      Update alert
// @Tags         trader-groups
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        alertId  path  string  true  "Alert ID"
// @Success      200  {object}  api.Response
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-groups/alerts/{alertId} [patch]
func (h *Handler) UpdateAlert(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	alertID, err := uuid.Parse(c.Param("alertId"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeInvalidFilter, "invalid alert ID"))
		return
	}
	var req UpdateAlertRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if utf8.RuneCountInString(trimmed) < 1 || utf8.RuneCountInString(trimmed) > 100 {
			api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "name must be 1..100 characters"))
			return
		}
	}
	if req.CooldownSeconds != nil {
		if *req.CooldownSeconds < 0 || *req.CooldownSeconds > 86400 {
			api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "cooldown_seconds must be 0..86400"))
			return
		}
	}
	a, err := h.store.UpdateAlert(c.Request.Context(), alertID, userID, req)
	if err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	api.RespondSuccess(c, a)
}

// DeleteAlert godoc
// @Summary      Delete alert
// @Tags         trader-groups
// @Produce      json
// @Security     BearerAuth
// @Param        alertId  path  string  true  "Alert ID"
// @Success      204
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/trader-groups/alerts/{alertId} [delete]
func (h *Handler) DeleteAlert(c *gin.Context) {
	userID, ok := h.getUserID(c)
	if !ok {
		return
	}
	alertID, err := uuid.Parse(c.Param("alertId"))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeInvalidFilter, "invalid alert ID"))
		return
	}
	if err := h.store.DeleteAlert(c.Request.Context(), alertID, userID); err != nil {
		api.RespondError(c, appErr(err))
		return
	}
	c.Status(http.StatusNoContent)
}
