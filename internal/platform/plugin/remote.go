package plugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

func newRemotePluginClient() *http.Client {
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		IdleConnTimeout:     30 * time.Second,
		MaxIdleConns:        20,
		ForceAttemptHTTP2:   true,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (r *Runtime) invokeHTTP(ctx context.Context, e *entry, input []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(input))
	if err != nil {
		return nil, fmt.Errorf("plugin: build remote request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Atrium-Plugin/1.0")
	req.Header.Set("X-Atrium-Plugin", e.info.ID)
	if e.token != "" {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	resp, err := r.remote.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("plugin execution timed out after %s", r.timeout)
		}
		return nil, fmt.Errorf("plugin remote request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxStderrBytes))
		if text := strings.TrimSpace(string(detail)); text != "" {
			return nil, fmt.Errorf("plugin remote endpoint returned HTTP %d: %s", resp.StatusCode, text)
		}
		return nil, fmt.Errorf("plugin remote endpoint returned HTTP %d", resp.StatusCode)
	}
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxOutputBytes+1))
	if err != nil {
		return nil, fmt.Errorf("plugin remote response could not be read: %w", err)
	}
	if len(out) > maxOutputBytes {
		return nil, fmt.Errorf("plugin output exceeds %d bytes", maxOutputBytes)
	}
	return out, nil
}
