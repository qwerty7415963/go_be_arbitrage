package appsettings

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func setupHandlerRouter(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	v1 := router.Group("/v1")
	{
		admin := v1.Group("/admin/telegram/settings")
		admin.GET("", h.GetSettings)
		admin.PATCH("", h.UpdateSettings)
	}
	return router
}

func TestHandler_GetSettings(t *testing.T) {
	repo := &mockRepo{val: "50"}
	svc := NewService(repo)
	h := NewHandler(svc)
	router := setupHandlerRouter(h)

	req, _ := http.NewRequest("GET", "/v1/admin/telegram/settings", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	data := resp["data"].(map[string]interface{})
	if data["max_wallets_per_user"].(float64) != 50 {
		t.Fatalf("unexpected data: %v", data)
	}
}

func TestHandler_UpdateSettings_Valid(t *testing.T) {
	repo := &mockRepo{val: "50"}
	svc := NewService(repo)
	h := NewHandler(svc)

	body := map[string]int{"max_wallets_per_user": 100}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("PATCH", "/v1/admin/telegram/settings", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	// provide user_id in context via middleware? handler reads c.Get; set via custom middleware
	router2 := gin.New()
	router2.Use(gin.Recovery())
	router2.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	v1 := router2.Group("/v1")
	{
		admin := v1.Group("/admin/telegram/settings")
		admin.PATCH("", h.UpdateSettings)
	}
	w := httptest.NewRecorder()
	req2, _ := http.NewRequest("PATCH", "/v1/admin/telegram/settings", bytes.NewBuffer(b))
	req2.Header.Set("Content-Type", "application/json")
	router2.ServeHTTP(w, req2)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandler_UpdateSettings_Invalid(t *testing.T) {
	repo := &mockRepo{val: "50"}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	v1 := router.Group("/v1")
	{
		admin := v1.Group("/admin/telegram/settings")
		admin.PATCH("", h.UpdateSettings)
	}

	body := map[string]int{"max_wallets_per_user": 0}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("PATCH", "/v1/admin/telegram/settings", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func setupPerpHandlerRouter(h *Handler, withUser bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	if withUser {
		router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	}
	v1 := router.Group("/v1")
	{
		admin := v1.Group("/admin/perp-dexes")
		admin.GET("", h.GetPerpDexes)
		admin.PATCH("", h.UpdatePerpDexes)
	}
	return router
}

func TestHandler_GetPerpDexes(t *testing.T) {
	repo := &mockRepo{val: "xyz,abc"}
	svc := NewService(repo)
	h := NewHandler(svc)
	router := setupPerpHandlerRouter(h, false)

	req, _ := http.NewRequest("GET", "/v1/admin/perp-dexes", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	data := resp["data"].(map[string]interface{})
	dexes := data["dexes"].([]interface{})
	if len(dexes) != 2 {
		t.Fatalf("unexpected dexes: %v", dexes)
	}
}

func TestHandler_UpdatePerpDexes_Valid(t *testing.T) {
	repo := &mockRepo{val: "xyz"}
	fetcher := &mockPerpFetcher{dexes: []string{"xyz", "abc"}}
	svc := NewService(repo).WithPerpDexFetcher(fetcher)
	h := NewHandler(svc)

	body := map[string][]string{"dexes": {"abc"}}
	b, _ := json.Marshal(body)
	router := setupPerpHandlerRouter(h, true)
	req, _ := http.NewRequest("PATCH", "/v1/admin/perp-dexes", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandler_UpdatePerpDexes_Invalid(t *testing.T) {
	repo := &mockRepo{val: "xyz"}
	fetcher := &mockPerpFetcher{dexes: []string{"xyz"}}
	svc := NewService(repo).WithPerpDexFetcher(fetcher)
	h := NewHandler(svc)

	body := map[string][]string{"dexes": {"nope"}}
	b, _ := json.Marshal(body)
	router := setupPerpHandlerRouter(h, true)
	req, _ := http.NewRequest("PATCH", "/v1/admin/perp-dexes", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandler_UpdatePerpDexes_NoUser(t *testing.T) {
	repo := &mockRepo{val: "xyz"}
	svc := NewService(repo)
	h := NewHandler(svc)

	body := map[string][]string{"dexes": {}}
	b, _ := json.Marshal(body)
	router := setupPerpHandlerRouter(h, false)
	req, _ := http.NewRequest("PATCH", "/v1/admin/perp-dexes", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandler_UpdateSettings_TraderIntervals(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	admin := router.Group("/v1/admin/settings")
	admin.PATCH("", h.UpdateAdminSettings)

	body := map[string]int{
		"trader_sync_hot_interval_seconds":       3600,
		"trader_portfolio_interval_seconds":      7200,
		"trader_portfolio_cold_interval_seconds": 43200,
		"trader_sync_batch_size":                 250,
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if repo.vals[SettingKeyTraderSyncHotInterval] != "3600" {
		t.Fatalf("hot persisted = %q", repo.vals[SettingKeyTraderSyncHotInterval])
	}
	if repo.vals[SettingKeyTraderPortfolioColdInterval] != "43200" {
		t.Fatalf("cold persisted = %q", repo.vals[SettingKeyTraderPortfolioColdInterval])
	}
	if repo.vals[SettingKeyTraderSyncBatchSize] != "250" {
		t.Fatalf("batch persisted = %q", repo.vals[SettingKeyTraderSyncBatchSize])
	}
}

func TestHandler_GetAdminSettings_IncludesTraderIntervals(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		SettingKeyTraderSyncHotInterval:       "3600",
		SettingKeyTraderPortfolioInterval:     "7200",
		SettingKeyTraderPortfolioColdInterval: "43200",
		SettingKeyTraderSyncBatchSize:         "250",
	}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	admin := router.Group("/v1/admin/settings")
	admin.GET("", h.GetAdminSettings)

	req, _ := http.NewRequest("GET", "/v1/admin/settings", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	data := resp["data"].(map[string]interface{})
	if data["trader_sync_hot_interval_seconds"].(float64) != 3600 {
		t.Fatalf("hot = %v", data["trader_sync_hot_interval_seconds"])
	}
	if data["trader_portfolio_interval_seconds"].(float64) != 7200 {
		t.Fatalf("portfolio = %v", data["trader_portfolio_interval_seconds"])
	}
	if data["trader_portfolio_cold_interval_seconds"].(float64) != 43200 {
		t.Fatalf("cold = %v", data["trader_portfolio_cold_interval_seconds"])
	}
	if data["trader_sync_batch_size"].(float64) != 250 {
		t.Fatalf("batch = %v", data["trader_sync_batch_size"])
	}
}

func TestHandler_UpdateAdminSettings_InvalidBatchSize(t *testing.T) {
	for _, value := range []int{9, 501} {
		repo := &mockRepo{vals: map[string]string{}}
		svc := NewService(repo)
		h := NewHandler(svc)

		router := gin.New()
		router.Use(gin.Recovery())
		router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
		router.PATCH("/v1/admin/settings", h.UpdateAdminSettings)

		b, _ := json.Marshal(map[string]int{"trader_sync_batch_size": value})
		req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(b))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("batch %d: expected 400, got %d: %s", value, w.Code, w.Body.String())
		}
	}
}

func TestHandler_UpdateSettings_DigestFields(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	router.PATCH("/v1/admin/telegram/settings", h.UpdateSettings)

	body := map[string]int{
		"digest_window_seconds": 30,
		"hft_order_threshold":   5,
		"hft_hold_seconds":      600,
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("PATCH", "/v1/admin/telegram/settings", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if repo.vals[SettingKeyTelegramDigestWindow] != "30" ||
		repo.vals[SettingKeyTelegramHFTOrderThreshold] != "5" ||
		repo.vals[SettingKeyTelegramHFTHold] != "600" {
		t.Fatalf("persisted: %+v", repo.vals)
	}
}

func TestHandler_UpdateSettings_DigestInvalid(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	router.PATCH("/v1/admin/telegram/settings", h.UpdateSettings)

	b, _ := json.Marshal(map[string]int{"hft_order_threshold": 0})
	req, _ := http.NewRequest("PATCH", "/v1/admin/telegram/settings", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandler_GetPublicFeatures(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{SettingKeyCopyTradeEnabled: "true"}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.GET("/v1/public/features", h.GetPublicFeatures)

	req, _ := http.NewRequest("GET", "/v1/public/features", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	data := resp["data"].(map[string]interface{})
	if data["copy_trade_enabled"] != true {
		t.Fatalf("unexpected data: %v", data)
	}
}

func TestHandler_UpdateAdminSettings_CopyTradeFlag(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	router.PATCH("/v1/admin/settings", h.UpdateAdminSettings)

	b, _ := json.Marshal(map[string]bool{"copy_trade_enabled": true})
	req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if repo.vals[SettingKeyCopyTradeEnabled] != "true" {
		t.Fatalf("persisted: %+v", repo.vals)
	}
}

func setupAdminSettingsRouter(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) { c.Set("user_id", "00000000-0000-0000-0000-000000000001"); c.Next() })
	admin := router.Group("/v1/admin/settings")
	admin.GET("", h.GetAdminSettings)
	admin.PATCH("", h.UpdateAdminSettings)
	return router
}

func TestHandler_GetAdminSettings_IncludesMaintenanceFields(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		SettingKeyMaintenanceMode:    "true",
		SettingKeyMaintenanceMessage: "Back at 10:00",
	}}
	svc := NewService(repo)
	h := NewHandler(svc)
	router := setupAdminSettingsRouter(h)

	req, _ := http.NewRequest("GET", "/v1/admin/settings", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	data := resp["data"].(map[string]interface{})
	if data["maintenance_mode"] != true {
		t.Fatalf("maintenance_mode = %v", data["maintenance_mode"])
	}
	if data["maintenance_message"] != "Back at 10:00" {
		t.Fatalf("maintenance_message = %v", data["maintenance_message"])
	}
}

func TestHandler_UpdateAdminSettings_Maintenance(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)
	router := setupAdminSettingsRouter(h)

	body, _ := json.Marshal(map[string]interface{}{
		"maintenance_mode":    true,
		"maintenance_message": "  Back at 10:00  ",
	})
	req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if repo.vals[SettingKeyMaintenanceMode] != "true" {
		t.Fatalf("mode persisted = %q", repo.vals[SettingKeyMaintenanceMode])
	}
	if repo.vals[SettingKeyMaintenanceMessage] != "Back at 10:00" {
		t.Fatalf("message persisted = %q", repo.vals[SettingKeyMaintenanceMessage])
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	data := resp["data"].(map[string]interface{})
	if data["maintenance_mode"] != true || data["maintenance_message"] != "Back at 10:00" {
		t.Fatalf("response data = %v", data)
	}
	for _, field := range []string{"copy_trade_enabled", "max_wallets_per_user", "perp_dexes"} {
		if _, ok := data[field]; !ok {
			t.Fatalf("response missing existing field %s: %v", field, data)
		}
	}
}

func TestHandler_UpdateAdminSettings_MaintenancePartial(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		SettingKeyMaintenanceMode:    "false",
		SettingKeyMaintenanceMessage: "Existing",
	}}
	svc := NewService(repo)
	h := NewHandler(svc)
	router := setupAdminSettingsRouter(h)

	body, _ := json.Marshal(map[string]interface{}{"maintenance_mode": true})
	req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if repo.vals[SettingKeyMaintenanceMessage] != "Existing" {
		t.Fatalf("message changed on partial update: %q", repo.vals[SettingKeyMaintenanceMessage])
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	data := resp["data"].(map[string]interface{})
	if data["maintenance_mode"] != true || data["maintenance_message"] != "Existing" {
		t.Fatalf("response data = %v", data)
	}
}

func TestHandler_UpdateAdminSettings_MaintenanceMessageTooLong(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)
	router := setupAdminSettingsRouter(h)

	body, _ := json.Marshal(map[string]interface{}{"maintenance_message": strings.Repeat("界", 501)})
	req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	errBody, ok := resp["error"].(map[string]interface{})
	if !ok || errBody["code"] != "COMMON-902" {
		t.Fatalf("expected COMMON-902, got %v", resp)
	}
	if _, exists := repo.vals[SettingKeyMaintenanceMessage]; exists {
		t.Fatalf("invalid message must not be persisted: %+v", repo.vals)
	}
}

func TestHandler_GetPublicFeatures_MaintenanceDefaults(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.GET("/v1/public/features", h.GetPublicFeatures)

	req, _ := http.NewRequest("GET", "/v1/public/features", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	data := resp["data"].(map[string]interface{})
	if data["maintenance_mode"] != false {
		t.Fatalf("maintenance_mode = %v", data["maintenance_mode"])
	}
	if msg, ok := data["maintenance_message"]; !ok || msg != "" {
		t.Fatalf("maintenance_message = %v (present=%v)", msg, ok)
	}
	if data["copy_trade_enabled"] != false {
		t.Fatalf("copy_trade_enabled = %v", data["copy_trade_enabled"])
	}
}

func TestHandler_GetPublicFeatures_MaintenanceSet(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		SettingKeyMaintenanceMode:    "true",
		SettingKeyMaintenanceMessage: "Scheduled upgrade",
	}}
	svc := NewService(repo)
	h := NewHandler(svc)

	router := gin.New()
	router.GET("/v1/public/features", h.GetPublicFeatures)

	req, _ := http.NewRequest("GET", "/v1/public/features", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	data := resp["data"].(map[string]interface{})
	if data["maintenance_mode"] != true {
		t.Fatalf("maintenance_mode = %v", data["maintenance_mode"])
	}
	if data["maintenance_message"] != "Scheduled upgrade" {
		t.Fatalf("maintenance_message = %v", data["maintenance_message"])
	}
}
