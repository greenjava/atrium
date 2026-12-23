package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func loadHTTPExample(t *testing.T) *Runtime {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "plugins")
	copyExamplePlugin(t, "http-client", filepath.Join(dir, "http-client"))
	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	rt.http.resolver = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	return rt
}

func setFakeHTTPClient(rt *Runtime, transport http.RoundTripper) {
	rt.http.client = &http.Client{Transport: transport, CheckRedirect: rt.http.client.CheckRedirect}
}

func TestHTTPHostCapability(t *testing.T) {
	rt := loadHTTPExample(t)
	ctx := context.Background()
	var gotMethod, gotURL, gotAccept string
	setFakeHTTPClient(rt, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotMethod, gotURL, gotAccept = req.Method, req.URL.String(), req.Header.Get("Accept")
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"X-API": {"ok"}},
			Body:       io.NopCloser(strings.NewReader(`{"answer":42}`)),
		}, nil
	}))

	out, err := rt.InvokeAction(ctx, "http-client", "fetch", ActionRequest{
		Query: map[string]string{"url": "https://api.example.com/data"},
	})
	if err != nil {
		t.Fatalf("InvokeAction: %v", err)
	}
	var parsed struct {
		Plugin  string              `json:"plugin"`
		Status  int                 `json:"status"`
		Headers map[string][]string `json:"headers"`
		Body    string              `json:"body"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("output %s: %v", out, err)
	}
	if parsed.Plugin != "http-client" || parsed.Status != 200 || parsed.Body != `{"answer":42}` ||
		len(parsed.Headers["X-API"]) != 1 || parsed.Headers["X-API"][0] != "ok" {
		t.Fatalf("unexpected output: %s", out)
	}
	if gotMethod != http.MethodGet || gotURL != "https://api.example.com/data" || gotAccept != "application/json" {
		t.Fatalf("unexpected upstream request: %s %s accept=%q", gotMethod, gotURL, gotAccept)
	}

	// Wildcard allowlist matches subdomains but not the apex domain.
	if _, err := rt.InvokeAction(ctx, "http-client", "fetch", ActionRequest{
		Query: map[string]string{"url": "https://sub.example.org/data"},
	}); err != nil {
		t.Fatalf("wildcard host should be allowed: %v", err)
	}
	if _, err := rt.InvokeAction(ctx, "http-client", "fetch", ActionRequest{
		Query: map[string]string{"url": "https://example.org/data"},
	}); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("apex host should be denied, got %v", err)
	}
	if _, err := rt.InvokeAction(ctx, "http-client", "fetch", ActionRequest{
		Query: map[string]string{"url": "https://evil.example.com/data"},
	}); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("disallowed host should be denied, got %v", err)
	}

	// Private resolved addresses are rejected even for allowlisted hostnames.
	rt.http.resolver = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	}
	if _, err := rt.InvokeAction(ctx, "http-client", "fetch", ActionRequest{
		Query: map[string]string{"url": "https://api.example.com/data"},
	}); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("private address should be denied, got %v", err)
	}
	rt.http.resolver = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}

	setFakeHTTPClient(rt, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(strings.Repeat("x", maxHTTPResponseBody+10))),
		}, nil
	}))
	if _, err := rt.InvokeAction(ctx, "http-client", "fetch", ActionRequest{
		Query: map[string]string{"url": "https://api.example.com/large"},
	}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("large response should be rejected, got %v", err)
	}
}

func TestHTTPGatewayPerformValidation(t *testing.T) {
	gateway := newHTTPGateway()
	gateway.resolver = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	ctx := context.Background()
	allowlist := []string{"api.example.com", "*.example.org"}

	var calls int
	var captured *http.Request
	var capturedBody string
	gateway.client = &http.Client{
		CheckRedirect: gateway.client.CheckRedirect,
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			captured = req.Clone(ctx)
			raw, _ := io.ReadAll(req.Body)
			capturedBody = string(raw)
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://evil.example.net/"}, "Content-Type": {"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("moved")),
			}, nil
		}),
	}
	perform := func(body string) ([]byte, int32) {
		t.Helper()
		encoded, code := gateway.perform(ctx, allowlist, []byte(body))
		return encoded, code
	}

	for _, bad := range []string{
		``,
		`{"url":`,
		`{"url":"https://api.example.com","extra":1}`,
		`{"method":"TRACE","url":"https://api.example.com"}`,
		`{"url":"ftp://api.example.com/file"}`,
		`{"url":"https://user:pass@api.example.com/"}`,
		`{"url":"https://api.example.com/","headers":{"Host":"evil"}}`,
		`{"url":"https://api.example.com/","headers":{"Connection":"close"}}`,
		`{"url":"https://api.example.com/","headers":{"X-Bad":"a\r\nb"}}`,
	} {
		if _, code := perform(bad); code != httpErrBadRequest {
			t.Errorf("request %q: expected bad request (%d), got %d", bad, httpErrBadRequest, code)
		}
	}
	if _, code := perform(`{"url":"https://evil.example.com/"}`); code != httpErrDenied {
		t.Fatalf("disallowed host: expected denied, got %d", code)
	}
	if _, code := perform(`{"url":"https://api.example.com.evil.com/"}`); code != httpErrDenied {
		t.Fatalf("suffix spoof: expected denied, got %d", code)
	}

	encoded, code := perform(`{"method":"POST","url":"https://api.example.com./items","headers":{"X-Custom":"value"},"body":"payload"}`)
	if code != 0 {
		t.Fatalf("valid POST failed with code %d", code)
	}
	var response hostHTTPResponse
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Status != http.StatusFound || response.Body != "moved" ||
		len(response.Headers["Location"]) != 1 || response.Headers["Location"][0] != "https://evil.example.net/" {
		t.Fatalf("unexpected response: %+v", response)
	}
	if calls != 1 {
		t.Fatalf("redirects must not be followed, calls=%d", calls)
	}
	if captured.Method != http.MethodPost || captured.URL.String() != "https://api.example.com./items" ||
		captured.Header.Get("X-Custom") != "value" || captured.Header.Get("User-Agent") != "Atrium-Plugin/1.0" ||
		capturedBody != "payload" {
		t.Fatalf("unexpected upstream request: %s %s headers=%v body=%q", captured.Method, captured.URL, captured.Header, capturedBody)
	}

	// Resolver failures and non-public addresses.
	gateway.resolver = func(context.Context, string) ([]net.IP, error) {
		return nil, errors.New("dns down")
	}
	if _, code := perform(`{"url":"https://api.example.com/"}`); code != httpErrRequestFailed {
		t.Fatalf("resolver failure: expected request failed, got %d", code)
	}
	gateway.resolver = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("169.254.169.254")}, nil
	}
	if _, code := perform(`{"url":"https://api.example.com/"}`); code != httpErrDenied {
		t.Fatalf("metadata IP: expected denied, got %d", code)
	}
	gateway.resolver = func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}

	// Upstream failure and oversized response body.
	gateway.client = &http.Client{
		CheckRedirect: gateway.client.CheckRedirect,
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("upstream offline")
		}),
	}
	if _, code := perform(`{"url":"https://api.example.com/"}`); code != httpErrRequestFailed {
		t.Fatalf("upstream error: expected request failed, got %d", code)
	}
	gateway.client = &http.Client{
		CheckRedirect: gateway.client.CheckRedirect,
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 200, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(strings.Repeat("y", maxHTTPResponseBody+1))),
			}, nil
		}),
	}
	if _, code := perform(`{"url":"https://api.example.com/"}`); code != httpErrTooLarge {
		t.Fatalf("oversized response: expected too large, got %d", code)
	}
}

func TestHostAllowedAndPublicIP(t *testing.T) {
	cases := []struct {
		host     string
		patterns []string
		want     bool
	}{
		{"api.example.com", []string{"api.example.com"}, true},
		{"API.EXAMPLE.COM.", []string{"api.example.com"}, true},
		{"sub.example.org", []string{"*.example.org"}, true},
		{"a.b.example.org", []string{"*.example.org"}, true},
		{"example.org", []string{"*.example.org"}, false},
		{"evilexample.org", []string{"*.example.org"}, false},
		{"api.example.com.evil.com", []string{"api.example.com"}, false},
		{"other.com", []string{"api.example.com", "*.example.org"}, false},
	}
	for _, tc := range cases {
		if got := hostAllowed(tc.host, tc.patterns); got != tc.want {
			t.Errorf("hostAllowed(%q, %v) = %v, want %v", tc.host, tc.patterns, got, tc.want)
		}
	}

	public := []string{"93.184.216.34", "8.8.8.8", "2606:4700:4700::1111"}
	for _, raw := range public {
		if !isPublicIP(net.ParseIP(raw)) {
			t.Errorf("expected %s to be public", raw)
		}
	}
	blocked := []string{
		"127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "224.0.0.1", "255.255.255.255", "192.0.2.1",
		"198.51.100.1", "203.0.113.1", "2001:db8::1", "fc00::1", "fe80::1",
	}
	for _, raw := range blocked {
		if isPublicIP(net.ParseIP(raw)) {
			t.Errorf("expected %s to be blocked", raw)
		}
	}
	if isPublicIP(nil) {
		t.Error("nil IP must be blocked")
	}
}
