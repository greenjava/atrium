package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRateLimiterFixedWindow(t *testing.T) {
	l := NewRateLimiter(2, time.Minute)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	if !l.Allow("a") {
		t.Fatal("first request should pass")
	}
	if !l.Allow("a") {
		t.Fatal("second request should pass")
	}
	if l.Allow("a") {
		t.Fatal("third request should be limited")
	}
	if !l.Allow("b") {
		t.Fatal("other keys must not be limited")
	}
	now = now.Add(time.Minute)
	if !l.Allow("a") {
		t.Fatal("new window should reset quota")
	}
	disabled := NewRateLimiter(0, time.Minute)
	for i := 0; i < 10; i++ {
		if !disabled.Allow("a") {
			t.Fatal("zero limit should disable limiting")
		}
	}
}

func TestRateLimitMiddleware(t *testing.T) {
	l := NewRateLimiter(1, time.Minute)
	handler := RateLimitMiddleware(l, false, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		JSON(w, http.StatusOK, map[string]string{"ok": "yes"})
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.RemoteAddr = "192.0.2.1:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first request status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "rate_limited") ||
		rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected rate limited, got %d %s", rec.Code, rec.Body.String())
	}
	// Session lookups are not limited.
	reqMe := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqMe.RemoteAddr = "192.0.2.1:1234"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, reqMe)
	if rec.Code != http.StatusOK {
		t.Fatalf("/auth/me should not be limited, got %d", rec.Code)
	}
	// Non-auth path is not limited.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/courses", nil)
	req2.RemoteAddr = "192.0.2.1:1234"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req2)
	if rec.Code != http.StatusOK {
		t.Fatalf("non-auth request status = %d", rec.Code)
	}
}
