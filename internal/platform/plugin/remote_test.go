package plugin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
)

type remoteRequestLog struct {
	Kind      string
	Action    string
	Event     string
	Locale    string
	Auth      string
	Plugin    string
	UserID    string
	Query     map[string]string
	Config    map[string]any
	EventData map[string]any
}

func TestRemotePluginInvocationsEventsSettingsAndWidgets(t *testing.T) {
	var mu sync.Mutex
	var requests []remoteRequestLog
	var events []remoteRequestLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			Kind   string `json:"kind"`
			Action string `json:"action"`
			Event  string `json:"event"`
			Locale string `json:"locale"`
			User   struct {
				ID string `json:"id"`
			} `json:"user"`
			Request struct {
				Query map[string]string `json:"query"`
			} `json:"request"`
			Payload struct {
				OrgID      string         `json:"org_id"`
				ActorID    string         `json:"actor_id"`
				TargetType string         `json:"target_type"`
				TargetID   string         `json:"target_id"`
				Data       map[string]any `json:"data"`
			} `json:"payload"`
			Config map[string]any `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		entry := remoteRequestLog{
			Kind: in.Kind, Action: in.Action, Event: in.Event, Locale: in.Locale,
			Auth: r.Header.Get("Authorization"), Plugin: r.Header.Get("X-Atrium-Plugin"),
			UserID: in.User.ID, Query: in.Request.Query, Config: in.Config, EventData: in.Payload.Data,
		}
		mu.Lock()
		requests = append(requests, entry)
		if in.Kind == "event" {
			events = append(events, entry)
		}
		mu.Unlock()

		switch {
		case in.Kind == "event":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		case in.Action == "echo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugin": "remote-demo", "action": in.Action, "locale": in.Locale,
				"query": in.Request.Query, "user": in.User.ID, "config": in.Config,
			})
		case in.Action == "widget":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"kind":"atrium.widget","version":1,"title":"Remote widget","elements":[{"type":"text","text":"From a sidecar"}]}`))
		case in.Action == "slow":
			select {
			case <-time.After(500 * time.Millisecond):
				_, _ = w.Write([]byte(`{"slow":true}`))
			case <-r.Context().Done():
				return
			}
		case in.Action == "fail":
			http.Error(w, "boom", http.StatusInternalServerError)
		case in.Action == "large":
			_, _ = w.Write([]byte(strings.Repeat("x", maxOutputBytes+1)))
		default:
			http.Error(w, "unknown action", http.StatusNotFound)
		}
	}))
	defer server.Close()

	pluginDir := filepath.Join(t.TempDir(), "plugins")
	demoDir := filepath.Join(pluginDir, "remote-demo")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
	  "id": "remote-demo",
	  "name": "Remote Demo",
	  "version": "1.0.0",
	  "api_version": 1,
	  "runtime": "http",
	  "endpoint": "` + server.URL + `/invoke",
	  "auth_token_env": "REMOTE_DEMO_TOKEN",
	  "capabilities": ["events", "widgets"],
	  "events": ["course.created"],
	  "actions": [
	    {"name": "echo"}, {"name": "widget"}, {"name": "slow"}, {"name": "fail"}, {"name": "large"}
	  ],
	  "widgets": [{"id": "remote-widget", "slot": "dashboard", "title": "Remote", "action": "widget"}],
	  "settings": [{"key": "greeting", "label": "Greeting", "type": "string", "default": "hello"}],
	  "config": {"greeting": "hello", "mode": "remote"}
	}`
	if err := os.WriteFile(filepath.Join(demoDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REMOTE_DEMO_TOKEN", "secret-token")

	rt, err := Load(context.Background(), Options{Dir: pluginDir, DataDir: t.TempDir(), Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())
	list := rt.List()
	if len(list) != 1 || list[0].Status != StatusLoaded || list[0].Runtime != RuntimeHTTP || list[0].Endpoint == "" {
		t.Fatalf("unexpected remote plugin info: %+v", list)
	}

	ctx := context.Background()
	out, err := rt.InvokeAction(ctx, "remote-demo", "echo", ActionRequest{
		Method: http.MethodGet, Path: "/api/v1/plugins/remote-demo/actions/echo",
		Query: map[string]string{"slot": "dashboard"}, Locale: "fr",
		User: UserContext{ID: "user-1", Email: "u@example.org", Role: "student"},
	})
	if err != nil {
		t.Fatalf("InvokeAction echo: %v", err)
	}
	var parsed struct {
		Plugin string            `json:"plugin"`
		Action string            `json:"action"`
		Locale string            `json:"locale"`
		User   string            `json:"user"`
		Query  map[string]string `json:"query"`
		Config map[string]any    `json:"config"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Plugin != "remote-demo" || parsed.Action != "echo" || parsed.Locale != "fr" ||
		parsed.User != "user-1" || parsed.Query["slot"] != "dashboard" ||
		parsed.Config["greeting"] != "hello" || parsed.Config["mode"] != "remote" {
		t.Fatalf("unexpected echo output: %s", out)
	}
	mu.Lock()
	first := requests[0]
	mu.Unlock()
	if first.Auth != "Bearer secret-token" || first.Plugin != "remote-demo" || first.Kind != "action" {
		t.Fatalf("unexpected remote request headers/kind: %+v", first)
	}

	rt.SetSettings("remote-demo", map[string]any{"greeting": "bonjour"})
	out, err = rt.InvokeAction(ctx, "remote-demo", "echo", ActionRequest{User: UserContext{ID: "user-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Config["greeting"] != "bonjour" || parsed.Config["mode"] != "remote" {
		t.Fatalf("settings not passed to remote plugin: %s", out)
	}

	widgetOut, err := rt.InvokeAction(ctx, "remote-demo", "widget", ActionRequest{})
	if err != nil {
		t.Fatalf("InvokeAction widget: %v", err)
	}
	doc, err := ParseWidgetDocument(widgetOut)
	if err != nil || doc.Title != "Remote widget" || len(doc.Elements) != 1 {
		t.Fatalf("remote widget document: %+v err=%v", doc, err)
	}

	if err := rt.DispatchEvent(ctx, audit.Event{
		OrgID: "org1", ActorID: "actor1", Action: "course.created", TargetType: "course", TargetID: "c1",
		Metadata: map[string]any{"title": "Math"},
	}); err != nil {
		t.Fatalf("DispatchEvent: %v", err)
	}
	mu.Lock()
	if len(events) != 1 {
		mu.Unlock()
		t.Fatalf("expected one remote event, got %d", len(events))
	}
	eventReq := events[0]
	mu.Unlock()
	if eventReq.Event != "course.created" || eventReq.Config["greeting"] != "bonjour" ||
		eventReq.EventData["title"] != "Math" {
		t.Fatalf("unexpected remote event payload: %+v", eventReq)
	}

	if _, err := rt.InvokeAction(ctx, "remote-demo", "fail", ActionRequest{}); err == nil ||
		!strings.Contains(err.Error(), "HTTP 500") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected HTTP 500 error detail, got %v", err)
	}
	if _, err := rt.InvokeAction(ctx, "remote-demo", "large", ActionRequest{}); err == nil ||
		!strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected oversized response error, got %v", err)
	}

	// Timeout applies to remote invocations and leaves the plugin usable.
	timeoutRT, err := Load(ctx, Options{Dir: pluginDir, DataDir: t.TempDir(), Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer timeoutRT.Close(ctx)
	if _, err := timeoutRT.InvokeAction(ctx, "remote-demo", "slow", ActionRequest{}); err == nil ||
		!strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if _, err := timeoutRT.InvokeAction(ctx, "remote-demo", "echo", ActionRequest{}); err != nil {
		t.Fatalf("remote plugin should stay usable after timeout: %v", err)
	}
}

func TestRemotePluginMissingTokenEnvIsInvalid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	demoDir := filepath.Join(dir, "remote-missing-token")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"remote-missing-token","name":"Missing Token","version":"1.0.0","api_version":1,
	  "runtime":"http","endpoint":"http://127.0.0.1:1/invoke","auth_token_env":"ATRIUM_TEST_UNSET_REMOTE_TOKEN"}`
	if err := os.WriteFile(filepath.Join(demoDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: t.TempDir(), Timeout: time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())
	list := rt.List()
	if len(list) != 1 || list[0].Status != StatusInvalid || !strings.Contains(list[0].Error, "auth_token_env") {
		t.Fatalf("expected invalid remote plugin for missing token, got %+v", list)
	}
	if _, err := rt.InvokeAction(context.Background(), "remote-missing-token", "x", ActionRequest{}); err == nil {
		t.Fatal("invalid remote plugin must not run")
	}
}
