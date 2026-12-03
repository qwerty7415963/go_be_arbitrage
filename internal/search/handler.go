package search

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

const suggestTimeout = 5 * time.Second

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Suggest godoc
// @Summary      Global search suggestions
// @Description  Search wallets and markets by address, display name, or symbol. Returns up to limit items per group.
// @Tags         search
// @Produce      json
// @Param        q      query     string  false  "Search query (2-100 characters)"
// @Param        limit  query     int     false  "Results per group (default 5, clamped 1-10)"
// @Success      200    {object}  api.Response{data=SuggestResponse}
// @Failure      400    {object}  api.Response{error=api.ErrorBody}
// @Failure      429    {object}  api.Response{error=api.ErrorBody}
// @Failure      500    {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/search/suggest [get]
func (h *Handler) Suggest(c *gin.Context) {
	q := c.Query("q")
	limit := ParseLimit(c.Query("limit"))

	ctx, cancel := context.WithTimeout(c.Request.Context(), suggestTimeout)
	defer cancel()

	resp, err := h.service.Suggest(ctx, q, limit)
	if err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}
	api.RespondSuccess(c, resp)
}
