package notificationpref

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const testUserID = "11111111-1111-1111-1111-111111111111"

type fakeStore struct {
	getFn    func(ctx context.Context, userID uuid.UUID) (*Preferences, error)
	updateFn func(ctx context.Context, userID uuid.UUID, patch Patch) (*Preferences, error)
}

func (f *fakeStore) Get(ctx context.Context, userID uuid.UUID) (*Preferences, error) {
	return f.getFn(ctx, userID)
}
func (f *fakeStore) Update(ctx context.Context, userID uuid.UUID, patch Patch) (*Preferences, error) {
	return f.updateFn(ctx, userID, patch)
}

func testRouter(h *Handler, authed bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/v1")
	if authed {
		v1.Use(func(c *gin.Context) {
			c.Set("user_id", testUserID)
			c.Next()
		})
	}
	h.RegisterRoutes(v1)
	return r
}

func doRequest(t *testing.T, r *gin.Engine, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	req, _ := http.NewRequest(method, "/v1/notification-preferences", strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestHandler_Get_Defaults(t *testing.T) {
	now := time.Now().UTC()
	h := NewHandler(&fakeStore{getFn: func(_ context.Context, _ uuid.UUID) (*Preferences, error) {
		return &Preferences{LiquidationWarnings: true, OrderAlgoFills: true, DepositsWithdrawals: true, UpdatedAt: now}, nil
	}})
	w := doRequest(t, testRouter(h, true), "GET", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Success bool        `json:"success"`
		Data    Preferences `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Success || !resp.Data.LiquidationWarnings || !resp.Data.OrderAlgoFills || !resp.Data.DepositsWithdrawals {
		t.Fatalf("unexpected defaults: %+v", resp)
	}
}

func TestHandler_Patch_Partial(t *testing.T) {
	var got Patch
	h := NewHandler(&fakeStore{updateFn: func(_ context.Context, _ uuid.UUID, patch Patch) (*Preferences, error) {
		got = patch
		return &Preferences{LiquidationWarnings: false, OrderAlgoFills: true, DepositsWithdrawals: true, UpdatedAt: time.Now()}, nil
	}})
	w := doRequest(t, testRouter(h, true), "PATCH", `{"liquidation_warnings":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if got.LiquidationWarnings == nil || *got.LiquidationWarnings {
		t.Fatalf("patch=%+v", got)
	}
	if got.OrderAlgoFills != nil || got.DepositsWithdrawals != nil {
		t.Fatalf("unexpected fields set: %+v", got)
	}
}

func TestHandler_Patch_EmptyAndInvalid(t *testing.T) {
	h := NewHandler(&fakeStore{updateFn: func(_ context.Context, _ uuid.UUID, patch Patch) (*Preferences, error) {
		t.Fatalf("store must not be called for invalid body")
		return nil, nil
	}})
	if w := doRequest(t, testRouter(h, true), "PATCH", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("empty patch: got %d", w.Code)
	}
	if w := doRequest(t, testRouter(h, true), "PATCH", `{"liquidation_warnings":"nope"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid boolean: got %d", w.Code)
	}
}

func TestHandler_Anonymous(t *testing.T) {
	h := NewHandler(&fakeStore{})
	if w := doRequest(t, testRouter(h, false), "GET", ""); w.Code != http.StatusForbidden {
		t.Fatalf("got %d", w.Code)
	}
}
