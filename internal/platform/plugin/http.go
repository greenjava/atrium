package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/tetratelabs/wazero/api"
)

const (
	maxHTTPRequestJSON    = 64 << 10
	maxHTTPRequestBody    = 64 << 10
	maxHTTPResponseBody   = 256 << 10
	maxHTTPResponseBuffer = 1 << 20
	maxHTTPURLBytes       = 2000
	maxHTTPRequestHeaders = 20
	maxHTTPHeaderBytes    = 8 << 10
	maxHTTPHeaderValue    = 2048
	maxHTTPResponseHeader = 50
	httpRequestTimeout    = 10 * time.Second
	httpDialTimeout       = 5 * time.Second

	httpErrInvalidArgs   int32 = -1
	httpErrBadRequest    int32 = -2
	httpErrDenied        int32 = -3
	httpErrRequestFailed int32 = -4
	httpErrTooLarge      int32 = -5
)

var errHTTPDenied = errors.New("plugin: outbound address is not allowed")

type httpPolicyKey struct{}

var forbiddenHTTPHeaders = map[string]bool{
	"host": true, "connection": true, "content-length": true,
	"transfer-encoding": true, "upgrade": true, "trailer": true,
	"te": true, "proxy-connection": true, "proxy-authorization": true,
	"keep-alive": true,
}

type httpGateway struct {
	client   *http.Client
	resolver func(ctx context.Context, host string) ([]net.IP, error)
}

type hostHTTPRequest struct {
	Method  string            `json:"method,omitempty"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

type hostHTTPResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
}

func newHTTPGateway() *httpGateway {
	gateway := &httpGateway{resolver: defaultResolveHTTPHost}
	gateway.client = &http.Client{
		Transport: gateway.transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return gateway
}

func (g *httpGateway) transport() *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := g.resolver(ctx, host)
			if err != nil {
				return nil, err
			}
			dialer := &net.Dialer{Timeout: httpDialTimeout}
			var lastErr error
			for _, ip := range ips {
				if !isPublicIP(ip) {
					return nil, errHTTPDenied
				}
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = errors.New("plugin: host resolved to no addresses")
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   httpDialTimeout,
		ResponseHeaderTimeout: httpRequestTimeout,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          20,
		ForceAttemptHTTP2:     true,
	}
}

func (r *Runtime) registerHostFunctions(ctx context.Context) error {
	builder := r.wasm.NewHostModuleBuilder("atrium")
	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(r.hostHTTPRequest), []api.ValueType{
			api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32,
		}, []api.ValueType{api.ValueTypeI32}).
		Export("http_request")
	if _, err := builder.Instantiate(ctx); err != nil {
		return fmt.Errorf("plugin: register host module: %w", err)
	}
	return nil
}

func hostResult(code int32) uint64 {
	return uint64(uint32(code)) //nolint:gosec // lower 32 bits of the wasm i32 result
}

func wasmU32(value uint64) uint32 {
	return uint32(value) //nolint:gosec // wasm i32 values occupy the lower 32 bits
}

func (r *Runtime) hostHTTPRequest(ctx context.Context, mod api.Module, stack []uint64) {
	reqPtr := wasmU32(stack[0])
	reqLen := wasmU32(stack[1])
	respPtr := wasmU32(stack[2])
	respCap := wasmU32(stack[3])
	mem := mod.Memory()
	if mem == nil || reqLen == 0 || reqLen > maxHTTPRequestJSON || respCap == 0 || respCap > maxHTTPResponseBuffer {
		stack[0] = hostResult(httpErrInvalidArgs)
		return
	}
	raw, ok := mem.Read(reqPtr, reqLen)
	if !ok {
		stack[0] = hostResult(httpErrInvalidArgs)
		return
	}
	allowlist, ok := ctx.Value(httpPolicyKey{}).([]string)
	if !ok || len(allowlist) == 0 {
		stack[0] = hostResult(httpErrDenied)
		return
	}
	encoded, code := r.http.perform(ctx, allowlist, raw)
	if code != 0 {
		stack[0] = hostResult(code)
		return
	}
	if len(encoded) > int(respCap) {
		stack[0] = hostResult(httpErrTooLarge)
		return
	}
	if !mem.Write(respPtr, encoded) {
		stack[0] = hostResult(httpErrInvalidArgs)
		return
	}
	stack[0] = uint64(len(encoded))
}

type hostHTTPSpec struct {
	method  string
	url     *url.URL
	host    string
	headers map[string]string
	body    string
}

func (g *httpGateway) perform(ctx context.Context, allowlist []string, raw []byte) ([]byte, int32) {
	in, code := parseHostHTTPRequest(raw)
	if code != 0 {
		return nil, code
	}
	spec, code := newHostHTTPSpec(in, allowlist)
	if code != 0 {
		return nil, code
	}
	if code := g.validateHostAddress(ctx, spec.host); code != 0 {
		return nil, code
	}
	return g.executeHostHTTPSpec(ctx, spec)
}

func parseHostHTTPRequest(raw []byte) (hostHTTPRequest, int32) {
	if len(raw) == 0 || len(raw) > maxHTTPRequestJSON {
		return hostHTTPRequest{}, httpErrBadRequest
	}
	var in hostHTTPRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || ensureEOF(dec) != nil {
		return hostHTTPRequest{}, httpErrBadRequest
	}
	return in, 0
}

func newHostHTTPSpec(in hostHTTPRequest, allowlist []string) (hostHTTPSpec, int32) {
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}
	if !allowedHTTPMethod(method) || len(in.URL) == 0 || len(in.URL) > maxHTTPURLBytes || len(in.Body) > maxHTTPRequestBody {
		return hostHTTPSpec{}, httpErrBadRequest
	}
	parsed, err := url.Parse(in.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || parsed.Hostname() == "" {
		return hostHTTPSpec{}, httpErrBadRequest
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !hostAllowed(host, allowlist) {
		return hostHTTPSpec{}, httpErrDenied
	}
	headers, err := validateHTTPRequestHeaders(in.Headers)
	if err != nil {
		return hostHTTPSpec{}, httpErrBadRequest
	}
	return hostHTTPSpec{method: method, url: parsed, host: host, headers: headers, body: in.Body}, 0
}

func (g *httpGateway) validateHostAddress(ctx context.Context, host string) int32 {
	ips, err := g.resolver(ctx, host)
	if err != nil || len(ips) == 0 {
		return httpErrRequestFailed
	}
	for _, ip := range ips {
		if !isPublicIP(ip) {
			return httpErrDenied
		}
	}
	return 0
}

func (g *httpGateway) executeHostHTTPSpec(ctx context.Context, spec hostHTTPSpec) ([]byte, int32) {
	reqCtx, cancel := context.WithTimeout(ctx, httpRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, spec.method, spec.url.String(), strings.NewReader(spec.body))
	if err != nil {
		return nil, httpErrBadRequest
	}
	for name, value := range spec.headers {
		req.Header.Set(name, value)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Atrium-Plugin/1.0")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		if errors.Is(err, errHTTPDenied) {
			return nil, httpErrDenied
		}
		return nil, httpErrRequestFailed
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBody+1))
	if err != nil {
		return nil, httpErrRequestFailed
	}
	if len(payload) > maxHTTPResponseBody {
		return nil, httpErrTooLarge
	}
	encoded, err := json.Marshal(hostHTTPResponse{
		Status: resp.StatusCode, Headers: trimHTTPResponseHeaders(resp.Header), Body: string(payload),
	})
	if err != nil {
		return nil, httpErrRequestFailed
	}
	if len(encoded) > maxHTTPResponseBuffer {
		return nil, httpErrTooLarge
	}
	return encoded, 0
}

func allowedHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func hostAllowed(host string, patterns []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, pattern := range patterns {
		pattern = strings.ToLower(pattern)
		if pattern == host {
			return true
		}
		if strings.HasPrefix(pattern, "*.") {
			suffix := pattern[1:]
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		}
	}
	return false
}

func validateHTTPRequestHeaders(input map[string]string) (map[string]string, error) {
	if len(input) > maxHTTPRequestHeaders {
		return nil, errors.New("too many headers")
	}
	out := make(map[string]string, len(input))
	total := 0
	for name, value := range input {
		if name == "" || len(name) > 128 || strings.ContainsAny(value, "\r\n") || len(value) > maxHTTPHeaderValue {
			return nil, errors.New("invalid header")
		}
		for index := 0; index < len(name); index++ {
			if !tokenChar(name[index]) {
				return nil, errors.New("invalid header name")
			}
		}
		lower := strings.ToLower(name)
		if forbiddenHTTPHeaders[lower] {
			return nil, errors.New("forbidden header")
		}
		for index := 0; index < len(value); index++ {
			if value[index] < 0x20 && value[index] != '\t' || value[index] == 0x7f {
				return nil, errors.New("invalid header value")
			}
		}
		total += len(name) + len(value)
		if total > maxHTTPHeaderBytes {
			return nil, errors.New("headers too large")
		}
		canonical := http.CanonicalHeaderKey(name)
		if _, exists := out[canonical]; exists {
			return nil, errors.New("duplicate header")
		}
		out[canonical] = value
	}
	return out, nil
}

func tokenChar(char byte) bool {
	if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' {
		return true
	}
	switch char {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func trimHTTPResponseHeaders(header http.Header) map[string][]string {
	out := make(map[string][]string)
	count := 0
	for name, values := range header {
		if count >= maxHTTPResponseHeader || len(values) == 0 {
			continue
		}
		kept := make([]string, 0, min(len(values), 10))
		for _, value := range values {
			if len(value) > 1024 {
				value = value[:1024]
			}
			kept = append(kept, value)
			if len(kept) >= 10 {
				break
			}
		}
		out[name] = kept
		count++
	}
	return out
}

func defaultResolveHTTPHost(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		ips = append(ips, addr.IP)
	}
	if len(ips) == 0 {
		return nil, errors.New("no addresses")
	}
	return ips, nil
}

var blockedIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// isPublicIP rejects loopback, private, link-local, multicast, unspecified,
// carrier-grade NAT, documentation and reserved ranges to limit SSRF.
func isPublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() || addr.IsMulticast() {
		return false
	}
	for _, prefix := range blockedIPPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
