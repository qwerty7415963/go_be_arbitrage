package telegram

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSender_ClassifyErrors(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Forbidden: bot was blocked by the user"}`))
	}))
	defer ts.Close()
	s := NewSender("token", ts.URL)
	err := s.SendMessage(context.Background(), 1, "hi")
	if err == nil || !IsPermanent(err) {
		t.Fatalf("expected permanent 403, got %v", err)
	}

	ts2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	defer ts2.Close()
	s2 := NewSender("token", ts2.URL)
	err2 := s2.SendMessage(2, "hi")
	if err2 == nil || !IsPermanent(err2) {
		t.Fatalf("expected permanent chat not found, got %v", err2)
	}

	ts3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"description":"server error"}`))
	}))
	defer ts3.Close()
	s3 := NewSender("token", ts3.URL)
	err3 := s3.SendMessage(3, "hi")
	if err3 == nil || IsPermanent(err3) {
		t.Fatalf("expected retryable, got %v", err3)
	}
}

func TestSender_ParsesRetryAfter(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 7","parameters":{"retry_after":7}}`))
	}))
	defer ts.Close()
	s := NewSender("token", ts.URL)
	err := s.SendMessage(context.Background(), 1, "hi")
	if err == nil || !IsRetryable(err) {
		t.Fatalf("expected retryable 429, got %v", err)
	}
	if got := RetryAfterOf(err); got != 7*time.Second {
		t.Fatalf("retry after=%v want 7s", got)
	}

	ts2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Too Many Requests: retry after 12"}`))
	}))
	defer ts2.Close()
	s2 := NewSender("token", ts2.URL)
	err2 := s2.SendMessage(1, "hi")
	if got := RetryAfterOf(err2); got != 12*time.Second {
		t.Fatalf("description retry after=%v want 12s", got)
	}
}
