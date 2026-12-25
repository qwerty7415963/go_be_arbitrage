package realtime

import (
	"time"

	"github.com/gin-gonic/gin"
)

// Status is the admin realtime status response.
type Status struct {
	Enabled                     bool     `json:"enabled"`
	CoinSubscriptions           int      `json:"coin_subscriptions"`
	PriorityWallets             int      `json:"priority_wallets"`
	PrioritySubscriptions       int      `json:"priority_subscriptions"`
	TotalSubscriptions          int      `json:"total_subscriptions"`
	SubscriptionWarn            int      `json:"subscription_warn"`
	SubscriptionLimit           int      `json:"subscription_limit"`
	NotifyWatchedWallets        int      `json:"notify_watched_wallets"`
	PriorityUniqueUsers         int      `json:"priority_unique_users"`
	LastTradeAt                 *string  `json:"last_trade_at"`
	LastFillProcessedAt         *string  `json:"last_fill_processed_at"`
	FillsMatchedTotal           int64    `json:"fills_matched_total"`
	FillsEnrichedTotal          int64    `json:"fills_enriched_total"`
	FillsEnrichmentDroppedTotal int64    `json:"fills_enrichment_dropped_total"`
	FillsDedupedTotal           int64    `json:"fills_deduped_total"`
	RestQueueDepth              int      `json:"rest_queue_depth"`
	RestWeightUsed1m            int      `json:"rest_weight_used_1m"`
	Rest429Total                int64    `json:"rest_429_total"`
	FailedCoinSubscriptions     []string `json:"failed_coin_subscriptions"`
	FailedPriorityWallets       []string `json:"failed_priority_wallets"`
}

// StatusProvider supplies realtime status.
type StatusProvider interface {
	RealtimeStatus() Status
}

// Handler serves admin realtime status.
type Handler struct {
	provider StatusProvider
}

func NewHandler(provider StatusProvider) *Handler {
	return &Handler{provider: provider}
}

// Status godoc
// @Summary      Realtime status
// @Tags         admin
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  Status
// @Failure      401
// @Router       /v1/admin/realtime/status [get]
func (h *Handler) Status(c *gin.Context) {
	if h == nil || h.provider == nil {
		c.JSON(200, Status{FailedCoinSubscriptions: []string{}, FailedPriorityWallets: []string{}})
		return
	}
	st := h.provider.RealtimeStatus()
	if st.FailedCoinSubscriptions == nil {
		st.FailedCoinSubscriptions = []string{}
	}
	if st.FailedPriorityWallets == nil {
		st.FailedPriorityWallets = []string{}
	}
	c.JSON(200, st)
}

// helper to format time pointer
func TimePtrRFC3339(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}
