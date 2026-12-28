package appsettings

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

type updateSettingsRequest struct {
	MaxWalletsPerUser   *int `json:"max_wallets_per_user"`
	DigestWindowSeconds *int `json:"digest_window_seconds"`
	HFTOrderThreshold   *int `json:"hft_order_threshold"`
	HFTHoldSeconds      *int `json:"hft_hold_seconds"`
}

type updatePerpDexesRequest struct {
	Dexes []string `json:"dexes"`
}

type updateAdminSettingsRequest struct {
	MaxWalletsPerUser                  *int      `json:"max_wallets_per_user"`
	PerpDexes                          *[]string `json:"perp_dexes"`
	CopyTradeEnabled                   *bool     `json:"copy_trade_enabled"`
	OverviewSnapshotIntervalSeconds    *int      `json:"overview_snapshot_interval_seconds"`
	TraderSyncHotIntervalSeconds       *int      `json:"trader_sync_hot_interval_seconds"`
	TraderPortfolioIntervalSeconds     *int      `json:"trader_portfolio_interval_seconds"`
	TraderPortfolioColdIntervalSeconds *int      `json:"trader_portfolio_cold_interval_seconds"`
	TraderSyncBatchSize                *int      `json:"trader_sync_batch_size"`
	TelegramDigestWindowSeconds        *int      `json:"telegram_digest_window_seconds"`
	TelegramHFTOrderThreshold          *int      `json:"telegram_hft_order_threshold"`
	TelegramHFTHoldSeconds             *int      `json:"telegram_hft_hold_seconds"`
	MaintenanceMode                    *bool     `json:"maintenance_mode"`
	MaintenanceMessage                 *string   `json:"maintenance_message"`
	DBMaxOpenConns                    *int      `json:"db_max_open_conns"`
	DBMaxIdleConns                    *int      `json:"db_max_idle_conns"`
	DBConnMaxIdleTimeSeconds          *int      `json:"db_conn_max_idle_time_seconds"`
	DBStatementTimeoutSeconds         *int      `json:"db_statement_timeout_seconds"`
	DBLockTimeoutSeconds              *int      `json:"db_lock_timeout_seconds"`
}

// GetSettings godoc
// @Summary      Get Telegram settings
// @Description  Get admin-configurable Telegram settings. Requires JWT + admin role.
// @Tags         admin-telegram
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  api.Response{data=TelegramSettings}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/admin/telegram/settings [get]
func (h *Handler) GetSettings(c *gin.Context) {
	settings, err := h.service.GetTelegramSettings()
	if err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{
		Success: true,
		Data:    settings,
	})
}

// UpdateSettings godoc
// @Summary      Update Telegram settings
// @Description  Update admin-configurable Telegram settings. Requires JWT + admin role.
// @Tags         admin-telegram
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body      updateSettingsRequest  true  "Settings to update"
// @Success      200      {object}  api.Response{data=TelegramSettings}
// @Failure      400      {object}  api.Response{error=api.ErrorBody}
// @Failure      401      {object}  api.Response{error=api.ErrorBody}
// @Failure      403      {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/admin/telegram/settings [patch]
func (h *Handler) UpdateSettings(c *gin.Context) {
	var req updateSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}

	raw, ok := c.Get("user_id")
	if !ok {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthForbidden, "authentication required"))
		return
	}
	userID, err := uuid.Parse(raw.(string))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthTokenInvalid, "invalid token identity"))
		return
	}

	if err := h.service.SetTelegramSettings(c.Request.Context(), req, userID); err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}

	settings, err := h.service.GetTelegramSettings()
	if err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{
		Success: true,
		Data:    settings,
	})
}

// GetPerpDexes godoc
// @Summary      Get perp dex list
// @Description  Get admin-configurable perp dex list. Requires JWT + admin role.
// @Tags         admin-perp-dexes
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  api.Response{data=PerpDexSettings}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/admin/perp-dexes [get]
func (h *Handler) GetPerpDexes(c *gin.Context) {
	dexes, err := h.service.GetPerpDexes(c.Request.Context())
	if err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{
		Success: true,
		Data:    PerpDexSettings{Dexes: dexes},
	})
}

// UpdatePerpDexes godoc
// @Summary      Update perp dex list
// @Description  Update admin-configurable perp dex list. Requires JWT + admin role.
// @Tags         admin-perp-dexes
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body      updatePerpDexesRequest  true  "Perp dexes to update"
// @Success      200      {object}  api.Response{data=PerpDexSettings}
// @Failure      400      {object}  api.Response{error=api.ErrorBody}
// @Failure      401      {object}  api.Response{error=api.ErrorBody}
// @Failure      403      {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/admin/perp-dexes [patch]
func (h *Handler) UpdatePerpDexes(c *gin.Context) {
	var req updatePerpDexesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}

	raw, ok := c.Get("user_id")
	if !ok {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthForbidden, "authentication required"))
		return
	}
	userID, err := uuid.Parse(raw.(string))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthTokenInvalid, "invalid token identity"))
		return
	}

	if err := h.service.SetPerpDexes(c.Request.Context(), req.Dexes, userID); err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}

	c.JSON(http.StatusOK, api.Response{
		Success: true,
		Data:    PerpDexSettings{Dexes: req.Dexes},
	})
}

// GetPublicFeatures godoc
// @Summary      Get public feature flags
// @Description  Public feature flags for clients (no auth).
// @Tags         public
// @Produce      json
// @Success      200  {object}  api.Response{data=FeatureFlags}
// @Router       /v1/public/features [get]
func (h *Handler) GetPublicFeatures(c *gin.Context) {
	api.RespondSuccess(c, h.service.GetFeatureFlags(c.Request.Context()))
}

// GetAdminSettings godoc
// @Summary      Get admin settings
// @Description  Get all admin-configurable settings. Requires JWT + admin role.
// @Tags         admin-settings
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  api.Response{data=appsettings.AdminSettings}
// @Failure      401  {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/admin/settings [get]
func (h *Handler) GetAdminSettings(c *gin.Context) {
	settings, err := h.service.GetAdminSettings(c.Request.Context())
	if err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{
		Success: true,
		Data:    settings,
	})
}

// UpdateAdminSettings godoc
// @Summary      Update admin settings
// @Description  Partial update of admin-configurable settings. Requires JWT + admin role.
// @Tags         admin-settings
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request  body      updateAdminSettingsRequest  true  "Settings to update"
// @Success      200      {object}  api.Response{data=appsettings.AdminSettings}
// @Failure      400      {object}  api.Response{error=api.ErrorBody}
// @Failure      401      {object}  api.Response{error=api.ErrorBody}
// @Failure      403  {object}  api.Response{error=api.ErrorBody}
// @Router       /v1/admin/settings [patch]
func (h *Handler) UpdateAdminSettings(c *gin.Context) {
	var req updateAdminSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeValidation, "invalid request body"))
		return
	}

	raw, ok := c.Get("user_id")
	if !ok {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthForbidden, "authentication required"))
		return
	}
	userID, err := uuid.Parse(raw.(string))
	if err != nil {
		api.RespondError(c, domain.NewError(domain.ErrCodeAuthTokenInvalid, "invalid token identity"))
		return
	}

	if err := h.service.SetAdminSettings(c.Request.Context(), req, userID); err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}

	settings, err := h.service.GetAdminSettings(c.Request.Context())
	if err != nil {
		api.RespondError(c, domain.GetAppError(err))
		return
	}
	c.JSON(http.StatusOK, api.Response{
		Success: true,
		Data:    settings,
	})
}
