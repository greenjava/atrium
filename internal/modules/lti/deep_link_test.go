package lti

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDeepLinkStartAndValidation(t *testing.T) {
	svc, owner, teacher, student, _ := newTestService(t)
	ctx := context.Background()
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc.now = func() time.Time { return fixed }

	tool, err := svc.CreateTool(ctx, owner, ToolInput{
		Name: "Content Tool", ClientID: "deep-client", DeploymentID: "deploy-1",
		InitiateLoginURL: "https://tool.example.com/lti/login",
		LaunchURL:        "https://tool.example.com/lti/launch",
		JWKSURL:          "https://tool.example.com/jwks",
	})
	if err != nil {
		t.Fatalf("CreateTool: %v", err)
	}
	if _, err := svc.StartDeepLink(ctx, student, tool.ID, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student start deep link: expected forbidden, got %v", err)
	}
	startURL, err := svc.StartDeepLink(ctx, teacher, tool.ID, "course1")
	if err != nil {
		t.Fatalf("StartDeepLink: %v", err)
	}
	parsed, err := url.Parse(startURL)
	if err != nil {
		t.Fatal(err)
	}
	hint := parsed.Query().Get("lti_message_hint")
	if !strings.HasPrefix(hint, "deep:") || parsed.Query().Get("target_link_uri") != tool.LaunchURL {
		t.Fatalf("unexpected deep link start URL: %s", startURL)
	}
	token := strings.TrimPrefix(hint, "deep:")
	pending, err := svc.loadDeepLinkRequest(ctx, token)
	if err != nil {
		t.Fatalf("loadDeepLinkRequest: %v", err)
	}
	if pending.toolID != tool.ID || pending.courseID != "course1" || pending.userID != "teacher" {
		t.Fatalf("unexpected pending request: %+v", pending)
	}
	svc.now = func() time.Time { return fixed.Add(deepLinkTimeout + time.Minute) }
	if _, err := svc.loadDeepLinkRequest(ctx, token); !errors.Is(err, ErrInvalidDeepLink) {
		t.Fatalf("expected expired request error, got %v", err)
	}

	if _, err := parseDeepLinkItems([]any{map[string]any{"type": "file", "title": "x", "url": "https://x.test"}}); err == nil {
		t.Fatal("expected unsupported content item validation error")
	}
	if _, err := parseDeepLinkItems([]any{map[string]any{"type": "ltiResourceLink", "title": "x", "url": "ftp://x.test"}}); err == nil {
		t.Fatal("expected invalid url validation error")
	}
	items, err := parseDeepLinkItems([]any{map[string]any{
		"type": "ltiResourceLink", "title": "Interactive", "url": "https://tool.example.com/item",
		"custom": map[string]any{"section": "1"},
	}})
	if err != nil || len(items) != 1 || items[0].Title != "Interactive" || items[0].Custom["section"] != "1" {
		t.Fatalf("unexpected parsed items: %+v err=%v", items, err)
	}

	svc.now = func() time.Time { return fixed }
	valid := map[string]any{
		"iss": "deep-client", "aud": "https://lms.example.com",
		"exp":                            fixed.Add(5 * time.Minute).Unix(),
		ltiClaimPrefix + "message_type":  "LtiDeepLinkingResponse",
		ltiClaimPrefix + "version":       "1.3.0",
		ltiClaimPrefix + "deployment_id": "deploy-1",
	}
	if err := svc.validateDeepLinkClaims(tool, valid); err != nil {
		t.Fatalf("valid claims rejected: %v", err)
	}
	expired := map[string]any{}
	for key, value := range valid {
		expired[key] = value
	}
	expired["exp"] = fixed.Add(-5 * time.Minute).Unix()
	if err := svc.validateDeepLinkClaims(tool, expired); !errors.Is(err, ErrInvalidDeepLink) {
		t.Fatalf("expected expired claims error, got %v", err)
	}
	badAud := map[string]any{}
	for key, value := range valid {
		badAud[key] = value
	}
	badAud["aud"] = "https://other.example.com/"
	if err := svc.validateDeepLinkClaims(tool, badAud); !errors.Is(err, ErrInvalidDeepLink) {
		t.Fatalf("expected audience error, got %v", err)
	}
}
