package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/plugin"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

const demoSettingsManifest = `{
  "id": "demo",
  "name": "Demo",
  "version": "1.0.0",
  "api_version": 1,
  "settings": [
    {"key": "greeting", "label": "Greeting", "type": "string", "required": true, "max_length": 20, "default": "hello"},
    {"key": "api_key", "label": "API key", "type": "secret"},
    {"key": "enabled", "label": "Enabled", "type": "boolean", "default": false},
    {"key": "retries", "label": "Retries", "type": "number", "default": 3},
    {"key": "mode", "label": "Mode", "type": "select", "default": "fast",
     "options": [{"value": "fast", "label": "Fast"}, {"value": "safe", "label": "Safe"}]}
  ]
}`

func writePluginWasm(t *testing.T, pluginDir string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "examples", "plugins", "study-tips", "plugin.wasm"))
	if err != nil {
		t.Fatalf("read example wasm: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.wasm"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsServiceLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	demoDir := filepath.Join(dir, "demo")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoDir, "plugin.json"), []byte(demoSettingsManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	writePluginWasm(t, demoDir)
	rt, err := plugin.Load(context.Background(), plugin.Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("plugin.Load: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	db := testutil.DB(t, Migrations()...)
	recorder := &captureAudit{}
	svc := NewService(db, rt, recorder)
	fixed := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixed }
	ctx := context.Background()
	owner := testutil.Principal("owner", "org1", authz.RoleOwner)
	student := testutil.Principal("student", "org1", authz.RoleStudent)

	if _, err := svc.Settings(ctx, student, "demo"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student settings: expected forbidden, got %v", err)
	}
	if _, err := svc.Settings(ctx, owner, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing plugin: expected not found, got %v", err)
	}
	view, err := svc.Settings(ctx, owner, "demo")
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}
	if len(view.Schema) != 5 || view.Values["greeting"] != "hello" || view.Values["enabled"] != false ||
		view.Values["retries"] != float64(3) || view.Values["mode"] != "fast" || len(view.SecretsSet) != 0 {
		t.Fatalf("unexpected default view: %+v", view)
	}

	if _, err := svc.UpdateSettings(ctx, student, "demo", map[string]any{"greeting": "hi"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student update: expected forbidden, got %v", err)
	}
	_, err = svc.UpdateSettings(ctx, owner, "demo", map[string]any{
		"greeting": "", "retries": "many", "mode": "slow", "enabled": "yes", "bogus": "x",
	})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected validation error, got %v", err)
	}
	for _, key := range []string{"greeting", "retries", "mode", "enabled", "bogus"} {
		if validation.Fields[key] == "" {
			t.Errorf("missing field error for %s: %+v", key, validation.Fields)
		}
	}

	view, err = svc.UpdateSettings(ctx, owner, "demo", map[string]any{
		"greeting": "bonjour", "api_key": "s3cret", "enabled": true, "retries": 5, "mode": "safe",
	})
	if err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if view.Values["greeting"] != "bonjour" || view.Values["enabled"] != true ||
		view.Values["retries"] != float64(5) || view.Values["mode"] != "safe" ||
		!view.SecretsSet["api_key"] {
		t.Fatalf("unexpected updated view: %+v", view)
	}
	if _, leaked := view.Values["api_key"]; leaked {
		t.Fatalf("secret leaked in values: %+v", view.Values)
	}

	// Omitted secret keeps the stored value; omitted non-secret fields reset to defaults.
	view, err = svc.UpdateSettings(ctx, owner, "demo", map[string]any{"greeting": "salut"})
	if err != nil {
		t.Fatalf("partial UpdateSettings: %v", err)
	}
	if view.Values["greeting"] != "salut" || view.Values["retries"] != float64(3) ||
		view.Values["mode"] != "fast" || view.Values["enabled"] != false || !view.SecretsSet["api_key"] {
		t.Fatalf("unexpected reset view: %+v", view)
	}
	// Empty string clears the stored secret; required setting cannot be cleared.
	if _, err := svc.UpdateSettings(ctx, owner, "demo", map[string]any{"greeting": "", "api_key": "s3cret"}); err == nil {
		t.Fatal("expected required greeting validation error")
	}
	view, err = svc.UpdateSettings(ctx, owner, "demo", map[string]any{"greeting": "hello", "api_key": ""})
	if err != nil {
		t.Fatalf("clear secret: %v", err)
	}
	if len(view.SecretsSet) != 0 {
		t.Fatalf("expected secret cleared: %+v", view.SecretsSet)
	}

	// Persistence: a fresh runtime + service reloads stored overrides from the DB.
	view, err = svc.UpdateSettings(ctx, owner, "demo", map[string]any{"greeting": "persisted", "mode": "safe"})
	if err != nil {
		t.Fatal(err)
	}
	rt2, err := plugin.Load(context.Background(), plugin.Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt2.Close(context.Background()) })
	svc2 := NewService(db, rt2, recorder)
	if err := svc2.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}
	reloaded, err := svc2.Settings(ctx, owner, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Values["greeting"] != "persisted" || reloaded.Values["mode"] != "safe" {
		t.Fatalf("settings not persisted: %+v", reloaded)
	}

	// Reload picks up new plugin directories and is owner-only.
	otherDir := filepath.Join(dir, "other")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	otherManifest := strings.Replace(demoSettingsManifest, `"id": "demo"`, `"id": "other"`, 1)
	if err := os.WriteFile(filepath.Join(otherDir, "plugin.json"), []byte(otherManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	writePluginWasm(t, otherDir)
	if _, err := svc2.Reload(ctx, student); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student reload: expected forbidden, got %v", err)
	}
	list, err := svc2.Reload(ctx, owner)
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 plugins after reload: %+v", list)
	}

	actions := map[string]bool{}
	for _, event := range recorder.events {
		actions[event.Action] = true
		raw, _ := json.Marshal(event.Metadata)
		if strings.Contains(string(raw), "s3cret") {
			t.Fatalf("secret leaked into audit metadata: %s", raw)
		}
		if event.Action == "plugin.settings.updated" && event.ActorID != "owner" {
			t.Fatalf("unexpected audit actor: %+v", event)
		}
	}
	if !actions["plugin.settings.updated"] || !actions["plugin.runtime.reloaded"] {
		t.Fatalf("missing audit events: %+v", actions)
	}
}
