package copytrade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/qwerty7415963/go_be_arbitrage/internal/api"
	"github.com/qwerty7415963/go_be_arbitrage/internal/domain"
)

const testUserID = "11111111-1111-1111-1111-111111111111"

type mockService struct {
	enabled bool

	createAccountFn func(ctx context.Context, userID uuid.UUID, req CreateAccountRequest) (*PaperAccountSummary, error)
	listAccountsFn  func(ctx context.Context, userID uuid.UUID, page, pageSize int) ([]*PaperAccountSummary, int, error)
	getAccountFn    func(ctx context.Context, userID, id uuid.UUID) (*PaperAccountDetail, error)
	updateAccountFn func(ctx context.Context, userID, id uuid.UUID, req UpdateAccountRequest) (*PaperAccountSummary, error)
	resetAccountFn  func(ctx context.Context, userID, id uuid.UUID, req ResetAccountRequest) (*PaperAccountSummary, error)
	positionsFn     func(ctx context.Context, userID, id uuid.UUID) ([]*PaperPosition, error)
	closePosFn      func(ctx context.Context, userID, accountID, positionID uuid.UUID, req ClosePositionRequest) (*PaperPosition, error)
	fillsFn         func(ctx context.Context, userID, id uuid.UUID, page, pageSize int) ([]*PaperFill, int, error)
	historyFn       func(ctx context.Context, userID, id uuid.UUID) ([]*AccountEpochSummary, error)
	getRiskFn       func(ctx context.Context, userID, id uuid.UUID) (*AccountRisk, error)
	updateRiskFn    func(ctx context.Context, userID, id uuid.UUID, req UpdateRiskRequest) (*AccountRisk, error)
	getFeesFn       func(ctx context.Context, userID, id uuid.UUID) (*FeeSchedule, error)
	updateFeesFn    func(ctx context.Context, userID, id uuid.UUID, req UpdateFeeScheduleRequest) (*FeeSchedule, error)

	listConfigsFn  func(ctx context.Context, userID uuid.UUID) ([]*CopyConfig, error)
	createConfigFn func(ctx context.Context, userID uuid.UUID, req CreateConfigRequest) (*CopyConfig, error)
	updateConfigFn func(ctx context.Context, userID, id uuid.UUID, req UpdateConfigRequest) (*CopyConfig, error)
	deleteConfigFn func(ctx context.Context, userID, id uuid.UUID) error
	configSigFn    func(ctx context.Context, userID, id uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error)
	watchSlotsFn   func(ctx context.Context) (*WatchSlotsReport, error)

	listSignalsFn func(ctx context.Context, userID uuid.UUID, accountID *uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error)
	executeFn     func(ctx context.Context, userID, id uuid.UUID) (*CopySignal, error)
	approveFn     func(ctx context.Context, userID, id uuid.UUID) (*CopySignal, error)
	rejectFn      func(ctx context.Context, userID, id uuid.UUID) (*CopySignal, error)
	callbackFn    func(ctx context.Context, id uuid.UUID, token string) (*CopySignal, error)
}

func (m *mockService) Enabled() bool { return m.enabled }

func (m *mockService) CreateAccount(ctx context.Context, userID uuid.UUID, req CreateAccountRequest) (*PaperAccountSummary, error) {
	if m.createAccountFn != nil {
		return m.createAccountFn(ctx, userID, req)
	}
	return &PaperAccountSummary{ID: uuid.New()}, nil
}
func (m *mockService) ListAccounts(ctx context.Context, userID uuid.UUID, page, pageSize int) ([]*PaperAccountSummary, int, error) {
	if m.listAccountsFn != nil {
		return m.listAccountsFn(ctx, userID, page, pageSize)
	}
	return []*PaperAccountSummary{}, 0, nil
}
func (m *mockService) GetAccountDetail(ctx context.Context, userID, id uuid.UUID) (*PaperAccountDetail, error) {
	if m.getAccountFn != nil {
		return m.getAccountFn(ctx, userID, id)
	}
	return &PaperAccountDetail{}, nil
}
func (m *mockService) UpdateAccount(ctx context.Context, userID, id uuid.UUID, req UpdateAccountRequest) (*PaperAccountSummary, error) {
	if m.updateAccountFn != nil {
		return m.updateAccountFn(ctx, userID, id, req)
	}
	return &PaperAccountSummary{}, nil
}
func (m *mockService) ResetAccount(ctx context.Context, userID, id uuid.UUID, req ResetAccountRequest) (*PaperAccountSummary, error) {
	if m.resetAccountFn != nil {
		return m.resetAccountFn(ctx, userID, id, req)
	}
	return &PaperAccountSummary{}, nil
}
func (m *mockService) AccountPositions(ctx context.Context, userID, id uuid.UUID) ([]*PaperPosition, error) {
	if m.positionsFn != nil {
		return m.positionsFn(ctx, userID, id)
	}
	return []*PaperPosition{}, nil
}
func (m *mockService) ClosePosition(ctx context.Context, userID, accountID, positionID uuid.UUID, req ClosePositionRequest) (*PaperPosition, error) {
	if m.closePosFn != nil {
		return m.closePosFn(ctx, userID, accountID, positionID, req)
	}
	return &PaperPosition{}, nil
}
func (m *mockService) AccountFills(ctx context.Context, userID, id uuid.UUID, page, pageSize int) ([]*PaperFill, int, error) {
	if m.fillsFn != nil {
		return m.fillsFn(ctx, userID, id, page, pageSize)
	}
	return []*PaperFill{}, 0, nil
}
func (m *mockService) AccountHistory(ctx context.Context, userID, id uuid.UUID) ([]*AccountEpochSummary, error) {
	if m.historyFn != nil {
		return m.historyFn(ctx, userID, id)
	}
	return []*AccountEpochSummary{}, nil
}
func (m *mockService) GetAccountRisk(ctx context.Context, userID, id uuid.UUID) (*AccountRisk, error) {
	if m.getRiskFn != nil {
		return m.getRiskFn(ctx, userID, id)
	}
	return &AccountRisk{}, nil
}
func (m *mockService) UpdateAccountRisk(ctx context.Context, userID, id uuid.UUID, req UpdateRiskRequest) (*AccountRisk, error) {
	if m.updateRiskFn != nil {
		return m.updateRiskFn(ctx, userID, id, req)
	}
	return &AccountRisk{}, nil
}
func (m *mockService) GetFeeSchedule(ctx context.Context, userID, id uuid.UUID) (*FeeSchedule, error) {
	if m.getFeesFn != nil {
		return m.getFeesFn(ctx, userID, id)
	}
	return &FeeSchedule{TakerBps: 5, MakerBps: 2}, nil
}
func (m *mockService) UpdateFeeSchedule(ctx context.Context, userID, id uuid.UUID, req UpdateFeeScheduleRequest) (*FeeSchedule, error) {
	if m.updateFeesFn != nil {
		return m.updateFeesFn(ctx, userID, id, req)
	}
	return &FeeSchedule{TakerBps: 5, MakerBps: 2}, nil
}
func (m *mockService) ListConfigs(ctx context.Context, userID uuid.UUID) ([]*CopyConfig, error) {
	if m.listConfigsFn != nil {
		return m.listConfigsFn(ctx, userID)
	}
	return []*CopyConfig{}, nil
}
func (m *mockService) CreateConfig(ctx context.Context, userID uuid.UUID, req CreateConfigRequest) (*CopyConfig, error) {
	if m.createConfigFn != nil {
		return m.createConfigFn(ctx, userID, req)
	}
	return &CopyConfig{}, nil
}
func (m *mockService) UpdateConfig(ctx context.Context, userID, id uuid.UUID, req UpdateConfigRequest) (*CopyConfig, error) {
	if m.updateConfigFn != nil {
		return m.updateConfigFn(ctx, userID, id, req)
	}
	return &CopyConfig{}, nil
}
func (m *mockService) DeleteConfig(ctx context.Context, userID, id uuid.UUID) error {
	if m.deleteConfigFn != nil {
		return m.deleteConfigFn(ctx, userID, id)
	}
	return nil
}
func (m *mockService) ConfigSignals(ctx context.Context, userID, id uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error) {
	if m.configSigFn != nil {
		return m.configSigFn(ctx, userID, id, status, page, pageSize)
	}
	return []*CopySignal{}, 0, nil
}
func (m *mockService) WatchSlotsReport(ctx context.Context) (*WatchSlotsReport, error) {
	if m.watchSlotsFn != nil {
		return m.watchSlotsFn(ctx)
	}
	return &WatchSlotsReport{}, nil
}
func (m *mockService) ListSignals(ctx context.Context, userID uuid.UUID, accountID *uuid.UUID, status string, page, pageSize int) ([]*CopySignal, int, error) {
	if m.listSignalsFn != nil {
		return m.listSignalsFn(ctx, userID, accountID, status, page, pageSize)
	}
	return []*CopySignal{}, 0, nil
}
func (m *mockService) ExecuteSignal(ctx context.Context, userID, id uuid.UUID) (*CopySignal, error) {
	if m.executeFn != nil {
		return m.executeFn(ctx, userID, id)
	}
	return &CopySignal{}, nil
}
func (m *mockService) ApproveSignal(ctx context.Context, userID, id uuid.UUID) (*CopySignal, error) {
	if m.approveFn != nil {
		return m.approveFn(ctx, userID, id)
	}
	return &CopySignal{}, nil
}
func (m *mockService) RejectSignal(ctx context.Context, userID, id uuid.UUID) (*CopySignal, error) {
	if m.rejectFn != nil {
		return m.rejectFn(ctx, userID, id)
	}
	return &CopySignal{}, nil
}
func (m *mockService) ExecuteByCallback(ctx context.Context, id uuid.UUID, token string) (*CopySignal, error) {
	if m.callbackFn != nil {
		return m.callbackFn(ctx, id, token)
	}
	return &CopySignal{}, nil
}

func newRouter(h *Handler) *gin.Engine {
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

func newRouterNoAuth(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h.RegisterRoutes(r.Group("/v1"))
	return r
}

func do(t *testing.T, r *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req, _ := http.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestHandler_CreateAccount_Success(t *testing.T) {
	h := NewHandler(&mockService{enabled: true})
	w := do(t, newRouter(h), "POST", "/v1/copy/accounts", `{"name":"main","starting_balance":1000,"leverage":3,"hedge_mode":false}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_CreateAccount_ValidationError(t *testing.T) {
	h := NewHandler(&mockService{enabled: true, createAccountFn: func(context.Context, uuid.UUID, CreateAccountRequest) (*PaperAccountSummary, error) {
		return nil, domain.NewError(domain.ErrCodeValidation, "bad")
	}})
	w := do(t, newRouter(h), "POST", "/v1/copy/accounts", `{"name":"main","starting_balance":0,"leverage":3}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_CreateAccount_InvalidBody(t *testing.T) {
	h := NewHandler(&mockService{enabled: true})
	w := do(t, newRouter(h), "POST", "/v1/copy/accounts", `{"name":`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d", w.Code)
	}
}

func TestHandler_NoAuth(t *testing.T) {
	h := NewHandler(&mockService{enabled: true})
	w := do(t, newRouterNoAuth(h), "GET", "/v1/copy/accounts", "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_ListAccounts_Pagination(t *testing.T) {
	h := NewHandler(&mockService{enabled: true, listAccountsFn: func(_ context.Context, _ uuid.UUID, page, pageSize int) ([]*PaperAccountSummary, int, error) {
		if page != 2 || pageSize != 5 {
			t.Fatalf("page=%d size=%d", page, pageSize)
		}
		return []*PaperAccountSummary{{Name: "a"}}, 11, nil
	}})
	w := do(t, newRouter(h), "GET", "/v1/copy/accounts?page=2&page_size=5", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Accounts []PaperAccountSummary `json:"accounts"`
		} `json:"data"`
		Meta api.Meta `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Data.Accounts) != 1 || resp.Meta.Total != 11 || resp.Meta.Page != 2 {
		t.Fatalf("resp=%+v", resp)
	}
}

func TestHandler_GetAccount_Forbidden(t *testing.T) {
	h := NewHandler(&mockService{enabled: true, getAccountFn: func(context.Context, uuid.UUID, uuid.UUID) (*PaperAccountDetail, error) {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "not yours")
	}})
	w := do(t, newRouter(h), "GET", "/v1/copy/accounts/"+uuid.NewString(), "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_GetAccount_InvalidID(t *testing.T) {
	h := NewHandler(&mockService{enabled: true})
	w := do(t, newRouter(h), "GET", "/v1/copy/accounts/not-a-uuid", "")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d", w.Code)
	}
}

func TestHandler_CreateConfig_Duplicate(t *testing.T) {
	h := NewHandler(&mockService{enabled: true, createConfigFn: func(context.Context, uuid.UUID, CreateConfigRequest) (*CopyConfig, error) {
		return nil, domain.NewError(domain.ErrCodeConflict, "dup")
	}})
	body := `{"paper_account_id":"` + uuid.NewString() + `","venue":"hyperliquid","wallet_address":"0xabc","trigger_mode":"AUTO","sizing_mode":"FIXED","sizing_value":100}`
	w := do(t, newRouter(h), "POST", "/v1/copy/configs", body)
	if w.Code != http.StatusConflict {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_DeleteConfig(t *testing.T) {
	h := NewHandler(&mockService{enabled: true})
	w := do(t, newRouter(h), "DELETE", "/v1/copy/configs/"+uuid.NewString(), "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Removed bool `json:"removed"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if !resp.Data.Removed {
		t.Fatalf("removed not true: %s", w.Body.String())
	}
}

func TestHandler_ExecuteSignal(t *testing.T) {
	id := uuid.New()
	h := NewHandler(&mockService{enabled: true, executeFn: func(_ context.Context, _ uuid.UUID, got uuid.UUID) (*CopySignal, error) {
		if got != id {
			t.Fatalf("id=%s want %s", got, id)
		}
		return &CopySignal{ID: id, Status: SignalExecuted}, nil
	}})
	w := do(t, newRouter(h), "POST", "/v1/copy/signals/"+id.String()+"/execute", "")
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_ApproveRejectSignal(t *testing.T) {
	id := uuid.New()
	approved := false
	h := NewHandler(&mockService{enabled: true,
		approveFn: func(_ context.Context, _ uuid.UUID, got uuid.UUID) (*CopySignal, error) {
			approved = got == id
			return &CopySignal{ID: id, Status: SignalExecuted}, nil
		},
		rejectFn: func(_ context.Context, _ uuid.UUID, got uuid.UUID) (*CopySignal, error) {
			if got != id {
				t.Fatalf("reject id=%s want %s", got, id)
			}
			return &CopySignal{ID: id, Status: SignalSkipped}, nil
		},
	})
	if w := do(t, newRouter(h), "POST", "/v1/copy/signals/"+id.String()+"/approve", ""); w.Code != http.StatusOK || !approved {
		t.Fatalf("approve got %d %s approved=%v", w.Code, w.Body.String(), approved)
	}
	if w := do(t, newRouter(h), "POST", "/v1/copy/signals/"+id.String()+"/reject", ""); w.Code != http.StatusOK {
		t.Fatalf("reject got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_TelegramCallback_BadToken(t *testing.T) {
	h := NewHandler(&mockService{enabled: true, callbackFn: func(context.Context, uuid.UUID, string) (*CopySignal, error) {
		return nil, domain.NewError(domain.ErrCodeAuthForbidden, "bad token")
	}})
	body := `{"signal_id":"` + uuid.NewString() + `","token":"nope"}`
	w := do(t, newRouter(h), "POST", "/v1/copy/telegram/callback", body)
	if w.Code != http.StatusForbidden {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_TelegramCallback_OK(t *testing.T) {
	h := NewHandler(&mockService{enabled: true})
	body := `{"signal_id":"` + uuid.NewString() + `","token":"ok"}`
	w := do(t, newRouter(h), "POST", "/v1/copy/telegram/callback", body)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_Disabled_NoRoutes(t *testing.T) {
	h := NewHandler(&mockService{enabled: false})
	w := do(t, newRouter(h), "GET", "/v1/copy/accounts", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
}

func TestHandler_FeatureFlag_TogglesAtRuntime(t *testing.T) {
	svc := &mockService{enabled: false}
	h := NewHandler(svc)
	r := newRouter(h)

	w := do(t, r, "GET", "/v1/copy/accounts", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled: got %d %s", w.Code, w.Body.String())
	}

	svc.enabled = true
	w = do(t, r, "GET", "/v1/copy/accounts", "")
	if w.Code != http.StatusOK {
		t.Fatalf("enabled: got %d %s", w.Code, w.Body.String())
	}

	svc.enabled = false
	w = do(t, r, "GET", "/v1/copy/accounts", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled again: got %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_ListSignals_InvalidAccountID(t *testing.T) {
	h := NewHandler(&mockService{enabled: true})
	w := do(t, newRouter(h), "GET", "/v1/copy/signals?account_id=nope", "")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d", w.Code)
	}
}
