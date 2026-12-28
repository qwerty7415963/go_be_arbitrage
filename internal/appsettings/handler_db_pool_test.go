package appsettings

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandler_GetAdminSettings_IncludesDBPoolFields(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{
		"db_max_open_conns":             "7",
		"db_max_idle_conns":             "3",
		"db_conn_max_idle_time_seconds": "120",
		"db_statement_timeout_seconds":  "45",
		"db_lock_timeout_seconds":       "20",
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
	if data["db_max_open_conns"].(float64) != 7 {
		t.Fatalf("db_max_open_conns = %v", data["db_max_open_conns"])
	}
	if data["db_max_idle_conns"].(float64) != 3 {
		t.Fatalf("db_max_idle_conns = %v", data["db_max_idle_conns"])
	}
	if data["db_conn_max_idle_time_seconds"].(float64) != 120 {
		t.Fatalf("db_conn_max_idle_time_seconds = %v", data["db_conn_max_idle_time_seconds"])
	}
	if data["db_statement_timeout_seconds"].(float64) != 45 {
		t.Fatalf("db_statement_timeout_seconds = %v", data["db_statement_timeout_seconds"])
	}
	if data["db_lock_timeout_seconds"].(float64) != 20 {
		t.Fatalf("db_lock_timeout_seconds = %v", data["db_lock_timeout_seconds"])
	}
	if _, ok := data["db_pool_restart_pending"]; !ok {
		t.Fatalf("missing db_pool_restart_pending: %v", data)
	}
	if data["db_pool_restart_pending"] != false {
		t.Fatalf("expected pending false, got %v", data["db_pool_restart_pending"])
	}
}

func TestHandler_UpdateAdminSettings_DBPool(t *testing.T) {
	repo := &mockRepo{vals: map[string]string{}}
	svc := NewService(repo)
	h := NewHandler(svc)
	router := setupAdminSettingsRouter(h)

	body, _ := json.Marshal(map[string]interface{}{
		"db_max_open_conns":             50,
		"db_max_idle_conns":             10,
		"db_conn_max_idle_time_seconds": 600,
		"db_statement_timeout_seconds":  60,
		"db_lock_timeout_seconds":       30,
	})
	req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if repo.vals["db_max_open_conns"] != "50" ||
		repo.vals["db_max_idle_conns"] != "10" ||
		repo.vals["db_conn_max_idle_time_seconds"] != "600" ||
		repo.vals["db_statement_timeout_seconds"] != "60" ||
		repo.vals["db_lock_timeout_seconds"] != "30" {
		t.Fatalf("persisted: %+v", repo.vals)
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	data := resp["data"].(map[string]interface{})
	if data["db_pool_restart_pending"] != true {
		t.Fatalf("expected pending true, got %v", data["db_pool_restart_pending"])
	}
}

func TestHandler_UpdateAdminSettings_DBPoolInvalid(t *testing.T) {
	for _, body := range []map[string]interface{}{
		{"db_max_open_conns": 0},
		{"db_max_open_conns": 101},
		{"db_max_idle_conns": -1},
		{"db_max_idle_conns": 101},
		{"db_conn_max_idle_time_seconds": -1},
		{"db_conn_max_idle_time_seconds": 3601},
		{"db_statement_timeout_seconds": -1},
		{"db_statement_timeout_seconds": 301},
		{"db_lock_timeout_seconds": -1},
		{"db_lock_timeout_seconds": 121},
	} {
		repo := &mockRepo{vals: map[string]string{}}
		svc := NewService(repo)
		h := NewHandler(svc)
		router := setupAdminSettingsRouter(h)

		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("PATCH", "/v1/admin/settings", bytes.NewBuffer(b))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %v: expected 400, got %d: %s", body, w.Code, w.Body.String())
		}
	}
}
