package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerServesSPA(t *testing.T) {
	handler := Handler()

	t.Run("index", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("unexpected body: %s", rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("cache-control = %q", rec.Header().Get("Cache-Control"))
		}
	})

	t.Run("history fallback", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/courses/123", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("fallback failed: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing asset", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("method not allowed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("index includes pwa metadata", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		body := rec.Body.String()
		for _, marker := range []string{
			`rel="manifest" href="/manifest.webmanifest"`,
			`name="theme-color"`,
			`rel="apple-touch-icon"`,
		} {
			if !strings.Contains(body, marker) {
				t.Fatalf("index missing %q: %s", marker, body)
			}
		}
	})

	t.Run("manifest and icons", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("manifest status = %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/manifest+json; charset=utf-8" {
			t.Fatalf("manifest content-type = %q", ct)
		}
		var manifest struct {
			Name       string `json:"name"`
			StartURL   string `json:"start_url"`
			Display    string `json:"display"`
			ThemeColor string `json:"theme_color"`
			Icons      []struct {
				Src   string `json:"src"`
				Sizes string `json:"sizes"`
				Type  string `json:"type"`
			} `json:"icons"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
			t.Fatalf("manifest json: %v", err)
		}
		if manifest.Name != "Atrium LMS" || manifest.StartURL != "/" || manifest.Display != "standalone" ||
			manifest.ThemeColor == "" || len(manifest.Icons) < 3 {
			t.Fatalf("unexpected manifest: %+v", manifest)
		}
		for _, icon := range manifest.Icons {
			if icon.Type != "image/png" || !strings.HasPrefix(icon.Src, "/icons/") {
				t.Fatalf("invalid icon entry: %+v", icon)
			}
			iconRec := httptest.NewRecorder()
			handler.ServeHTTP(iconRec, httptest.NewRequest(http.MethodGet, icon.Src, nil))
			if iconRec.Code != http.StatusOK || iconRec.Header().Get("Content-Type") != "image/png" ||
				iconRec.Body.Len() < 500 {
				t.Fatalf("icon %s invalid: status=%d ct=%q bytes=%d", icon.Src, iconRec.Code,
					iconRec.Header().Get("Content-Type"), iconRec.Body.Len())
			}
			if iconRec.Header().Get("Cache-Control") != "public, max-age=604800" {
				t.Fatalf("icon cache-control = %q", iconRec.Header().Get("Cache-Control"))
			}
			png := iconRec.Body.Bytes()
			if len(png) < 8 || string(png[:8]) != "\x89PNG\r\n\x1a\n" {
				t.Fatalf("icon %s is not a PNG", icon.Src)
			}
		}
	})

	t.Run("service worker", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("sw status = %d", rec.Code)
		}
		if rec.Header().Get("Cache-Control") != "no-cache" ||
			rec.Header().Get("Service-Worker-Allowed") != "/" ||
			rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Fatalf("unexpected service worker headers: %v", rec.Header())
		}
		body := rec.Body.String()
		for _, marker := range []string{"skipWaiting", "clients.claim", "atrium-shell-", "/api/"} {
			if !strings.Contains(body, marker) {
				t.Fatalf("service worker missing %q", marker)
			}
		}
	})

	t.Run("head", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/", nil))
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Fatalf("head response invalid: %d length=%d", rec.Code, rec.Body.Len())
		}
	})
}
