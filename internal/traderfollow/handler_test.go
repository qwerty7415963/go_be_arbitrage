package traderfollow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const testUserID = "11111111-1111-1111-1111-111111111111"

type mockStore struct {
	followFn func(ctx context.Context, userID uuid.UUID, items []MemberInput, groupID uuid.UUID) (int64, int64, error)
}

func (m *mockStore) Follow(ctx context.Context, userID uuid.UUID, items []MemberInput, groupID uuid.UUID) (int64, int64, error) {
	if m.followFn == nil {
		return 0, 0, nil
	}
	return m.followFn(ctx, userID, items, groupID)
}
func (m *mockStore) Unfollow(context.Context, uuid.UUID, []MemberInput) (int64, error) {
	return 0, nil
}
func (m *mockStore) UpdateFollow(context.Context, uuid.UUID, string, string, UpdateFollowRequest) error {
	return nil
}
func (m *mockStore) Status(context.Context, uuid.UUID, string, string) (*FollowStatus, error) {
	return &FollowStatus{}, nil
}
func (m *mockStore) Keys(context.Context, uuid.UUID) ([]FollowKey, error) { return nil, nil }
func (m *mockStore) List(context.Context, uuid.UUID, ListFollowsParams) ([]*FollowListItem, int, error) {
	return nil, 0, nil
}
func (m *mockStore) Overview(context.Context, uuid.UUID, string) (*FollowOverview, error) {
	return &FollowOverview{}, nil
}

func newTestRouter(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Set("user_id", testUserID)
		c.Next()
	})
	h.RegisterRoutes(v1)
	return r
}

func doRequest(t *testing.T, r *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req, _ := http.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestHandler_Follow_ForwardsGroupID(t *testing.T) {
	groupID := uuid.New()
	var gotGroup uuid.UUID
	h := NewHandler(&mockStore{followFn: func(_ context.Context, _ uuid.UUID, items []MemberInput, gid uuid.UUID) (int64, int64, error) {
		gotGroup = gid
		if len(items) != 1 || items[0].WalletAddress != "0xabc" {
			t.Errorf("items: %+v", items)
		}
		if items[0].NotifyEnabled == nil || !*items[0].NotifyEnabled {
			t.Errorf("notify override not applied: %+v", items[0])
		}
		return 1, 0, nil
	}})
	body := `{"wallets":[{"venue":"hyperliquid","wallet_address":"0xabc"}],"notify_enabled":true,"group_id":"` + groupID.String() + `"}`
	w := doRequest(t, newTestRouter(h), "POST", "/v1/trader-follows", body)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotGroup != groupID {
		t.Fatalf("group_id forwarded=%s want %s", gotGroup, groupID)
	}
}

func TestHandler_Follow_NoGroupIDUsesNil(t *testing.T) {
	var gotGroup uuid.UUID
	h := NewHandler(&mockStore{followFn: func(_ context.Context, _ uuid.UUID, _ []MemberInput, gid uuid.UUID) (int64, int64, error) {
		gotGroup = gid
		return 1, 0, nil
	}})
	w := doRequest(t, newTestRouter(h), "POST", "/v1/trader-follows", `{"wallets":[{"venue":"hyperliquid","wallet_address":"0xabc"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotGroup != uuid.Nil {
		t.Fatalf("group_id=%s want zero", gotGroup)
	}
}

func TestHandler_FollowOne_BodyGroupAndNotify(t *testing.T) {
	groupID := uuid.New()
	var gotGroup uuid.UUID
	var gotItems []MemberInput
	h := NewHandler(&mockStore{followFn: func(_ context.Context, _ uuid.UUID, items []MemberInput, gid uuid.UUID) (int64, int64, error) {
		gotGroup = gid
		gotItems = items
		return 1, 0, nil
	}})
	body := `{"notify_enabled":false,"group_id":"` + groupID.String() + `"}`
	w := doRequest(t, newTestRouter(h), "PUT", "/v1/trader-follows/hyperliquid/0xabc", body)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotGroup != groupID {
		t.Fatalf("group_id=%s want %s", gotGroup, groupID)
	}
	if len(gotItems) != 1 || gotItems[0].NotifyEnabled == nil || *gotItems[0].NotifyEnabled {
		t.Fatalf("items=%+v", gotItems)
	}
}

func TestHandler_FollowOne_EmptyBodyAllowed(t *testing.T) {
	var gotGroup uuid.UUID
	h := NewHandler(&mockStore{followFn: func(_ context.Context, _ uuid.UUID, _ []MemberInput, gid uuid.UUID) (int64, int64, error) {
		gotGroup = gid
		return 1, 0, nil
	}})
	w := doRequest(t, newTestRouter(h), "PUT", "/v1/trader-follows/hyperliquid/0xabc", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if gotGroup != uuid.Nil {
		t.Fatalf("group_id=%s want zero", gotGroup)
	}
}

func TestHandler_Follow_InvalidBody(t *testing.T) {
	h := NewHandler(&mockStore{})
	w := doRequest(t, newTestRouter(h), "POST", "/v1/trader-follows", `{"wallets":`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
}
