package plugin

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
)

func copyExamplePlugin(t *testing.T, name, dst string) {
	t.Helper()
	src := filepath.Join("..", "..", "..", "examples", "plugins", name)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"plugin.json", "plugin.wasm"} {
		raw, err := os.ReadFile(filepath.Join(src, file))
		if err != nil {
			t.Fatalf("read example plugin %s/%s: %v", name, file, err)
		}
		if err := os.WriteFile(filepath.Join(dst, file), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInvokeExampleAction(t *testing.T) {
	dir := t.TempDir()
	copyExamplePlugin(t, "study-tips", filepath.Join(dir, "study-tips"))
	copyExamplePlugin(t, "course-journal", filepath.Join(dir, "course-journal"))
	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())

	list := rt.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 plugins, got %+v", list)
	}
	if list[0].ID != "course-journal" || list[1].ID != "study-tips" {
		t.Fatalf("unexpected plugin order: %+v", list)
	}
	for _, info := range list {
		if info.Status != StatusLoaded || info.Error != "" {
			t.Fatalf("plugin should be loaded: %+v", info)
		}
	}

	user := UserContext{ID: "u1", Email: "u1@example.com", DisplayName: "User", OrgID: "org_default", Role: "student"}
	fr, err := rt.InvokeAction(context.Background(), "study-tips", "tip", ActionRequest{
		Method: "GET", Path: "/api/v1/plugins/study-tips/actions/tip",
		Query: map[string]string{"lang": "fr"}, User: user,
	})
	if err != nil {
		t.Fatalf("InvokeAction fr: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(fr, &parsed); err != nil {
		t.Fatalf("invalid plugin output %s: %v", fr, err)
	}
	if parsed["plugin"] != "study-tips" || parsed["locale"] != "fr" || parsed["text"] == "" {
		t.Fatalf("unexpected fr output: %s", fr)
	}

	en, err := rt.InvokeAction(context.Background(), "study-tips", "tip", ActionRequest{
		Method: "GET", Locale: "en-US", User: user,
	})
	if err != nil {
		t.Fatalf("InvokeAction en: %v", err)
	}
	parsed = nil
	if err := json.Unmarshal(en, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["locale"] != "en" {
		t.Fatalf("expected en fallback locale: %s", en)
	}

	if _, err := rt.InvokeAction(context.Background(), "missing", "tip", ActionRequest{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := rt.InvokeAction(context.Background(), "study-tips", "missing", ActionRequest{}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("expected ErrActionNotFound, got %v", err)
	}
}

func TestEventDispatchStorageAndPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	copyExamplePlugin(t, "course-journal", filepath.Join(dir, "course-journal"))
	dataDir := t.TempDir()
	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: dataDir, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	ctx := context.Background()
	if err := rt.DispatchEvent(ctx, audit.Event{
		OrgID: "org_default", ActorID: "u1", Action: "course.created", TargetType: "course", TargetID: "c1",
		Metadata: map[string]any{"title": "Math"},
	}); err != nil {
		t.Fatalf("DispatchEvent course.created: %v", err)
	}
	if err := rt.DispatchEvent(ctx, audit.Event{
		OrgID: "org_default", ActorID: "u2", Action: "user.registered", TargetType: "user", TargetID: "u2",
	}); err != nil {
		t.Fatalf("DispatchEvent user.registered: %v", err)
	}
	// Not subscribed by the example plugin: must be ignored silently.
	if err := rt.DispatchEvent(ctx, audit.Event{
		OrgID: "org_default", ActorID: "u1", Action: "course.updated", TargetType: "course", TargetID: "c1",
	}); err != nil {
		t.Fatalf("DispatchEvent unsubscribed: %v", err)
	}

	out, err := rt.InvokeAction(ctx, "course-journal", "summary", ActionRequest{User: UserContext{ID: "u1"}})
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	var summary struct {
		Count   int `json:"count"`
		Entries []struct {
			Event    string         `json:"event"`
			TargetID string         `json:"target_id"`
			Data     map[string]any `json:"data"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(out, &summary); err != nil {
		t.Fatalf("parse summary %s: %v", out, err)
	}
	if summary.Count != 2 || len(summary.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %s", out)
	}
	if summary.Entries[0].Event != "course.created" || summary.Entries[0].TargetID != "c1" ||
		summary.Entries[0].Data["title"] != "Math" {
		t.Fatalf("unexpected first entry: %+v", summary.Entries[0])
	}
	if summary.Entries[1].Event != "user.registered" || summary.Entries[1].TargetID != "u2" {
		t.Fatalf("unexpected second entry: %+v", summary.Entries[1])
	}

	journalFile := filepath.Join(dataDir, "course-journal", "journal.json")
	if _, err := os.Stat(journalFile); err != nil {
		t.Fatalf("plugin storage file missing: %v", err)
	}

	if err := rt.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	rt2, err := Load(ctx, Options{Dir: dir, DataDir: dataDir, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	defer rt2.Close(ctx)
	out2, err := rt2.InvokeAction(ctx, "course-journal", "summary", ActionRequest{})
	if err != nil {
		t.Fatalf("summary after reload: %v", err)
	}
	if err := json.Unmarshal(out2, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Count != 2 {
		t.Fatalf("storage not persistent: %s", out2)
	}
}

func TestSettingsConfigAndReload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	copyExamplePlugin(t, "study-tips", filepath.Join(dir, "study-tips"))
	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())
	ctx := context.Background()

	tipLocale := func() string {
		t.Helper()
		out, err := rt.InvokeAction(ctx, "study-tips", "tip", ActionRequest{})
		if err != nil {
			t.Fatalf("tip: %v", err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Fatal(err)
		}
		locale, _ := parsed["locale"].(string)
		return locale
	}
	if got := tipLocale(); got != "en" {
		t.Fatalf("default locale = %q", got)
	}
	rt.SetSettings("study-tips", map[string]any{"default_locale": "fr"})
	if got := tipLocale(); got != "fr" {
		t.Fatalf("configured locale = %q", got)
	}

	copyExamplePlugin(t, "course-journal", filepath.Join(dir, "course-journal"))
	if err := rt.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	list := rt.List()
	if len(list) != 2 || list[0].ID != "course-journal" || list[1].ID != "study-tips" {
		t.Fatalf("unexpected plugins after reload: %+v", list)
	}
	if _, err := rt.InvokeAction(ctx, "course-journal", "summary", ActionRequest{}); err != nil {
		t.Fatalf("newly loaded plugin action: %v", err)
	}
	if got := tipLocale(); got != "fr" {
		t.Fatalf("settings lost after reload: %q", got)
	}
	if info, ok := rt.Get("study-tips"); !ok || info.Status != StatusLoaded {
		t.Fatalf("Get study-tips: %+v ok=%v", info, ok)
	}
	if _, ok := rt.Get("missing"); ok {
		t.Fatal("expected missing plugin not found")
	}

	if err := os.RemoveAll(filepath.Join(dir, "study-tips")); err != nil {
		t.Fatal(err)
	}
	if err := rt.Reload(ctx); err != nil {
		t.Fatalf("Reload after removal: %v", err)
	}
	if len(rt.List()) != 1 {
		t.Fatalf("expected 1 plugin after removal: %+v", rt.List())
	}
	if _, err := rt.InvokeAction(ctx, "study-tips", "tip", ActionRequest{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after unload, got %v", err)
	}
	if _, err := rt.InvokeAction(ctx, "course-journal", "summary", ActionRequest{}); err != nil {
		t.Fatalf("remaining plugin action: %v", err)
	}
}

func TestAuthorizedInvocationHoldsRuntimeLockDuringReload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	copyExamplePlugin(t, "study-tips", filepath.Join(dir, "study-tips"))
	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())
	ctx := context.Background()

	entered := make(chan struct{})
	release := make(chan struct{})
	invokeDone := make(chan error, 1)
	go func() {
		_, err := rt.InvokeActionAuthorized(ctx, "study-tips", "tip", ActionRequest{}, func(info Info) error {
			if info.ID != "study-tips" {
				t.Errorf("unexpected authorized plugin: %+v", info)
			}
			close(entered)
			<-release
			return nil
		})
		invokeDone <- err
	}()
	<-entered
	reloadDone := make(chan error, 1)
	go func() { reloadDone <- rt.Reload(ctx) }()
	select {
	case err := <-reloadDone:
		t.Fatalf("Reload completed while authorized invocation was in progress: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	if err := <-invokeDone; err != nil {
		t.Fatalf("authorized invocation: %v", err)
	}
	if err := <-reloadDone; err != nil {
		t.Fatalf("Reload after invocation: %v", err)
	}
}

func TestInvalidPluginsAreReported(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	copyExamplePlugin(t, "study-tips", filepath.Join(dir, "aa-study-tips"))
	copyExamplePlugin(t, "study-tips", filepath.Join(dir, "zz-duplicate"))

	badManifest := filepath.Join(dir, "badmanifest")
	if err := os.MkdirAll(badManifest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badManifest, "plugin.json"),
		[]byte(`{"id":"badmanifest","name":"Bad","version":"1","api_version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badManifest, "plugin.wasm"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	badWasm := filepath.Join(dir, "badwasm")
	if err := os.MkdirAll(badWasm, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badWasm, "plugin.json"),
		[]byte(`{"id":"badwasm","name":"Bad","version":"1","api_version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badWasm, "plugin.wasm"), []byte("not a wasm binary"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())

	list := rt.List()
	if len(list) != 4 {
		t.Fatalf("expected 4 entries, got %+v", list)
	}
	loaded, invalid := 0, 0
	for _, info := range list {
		switch info.Status {
		case StatusLoaded:
			loaded++
		case StatusInvalid:
			invalid++
			if info.Error == "" {
				t.Errorf("invalid plugin %s has empty error", info.ID)
			}
		default:
			t.Errorf("unexpected status %q", info.Status)
		}
	}
	if loaded != 1 || invalid != 3 {
		t.Fatalf("expected 1 loaded and 3 invalid, got %+v", list)
	}
	if _, err := rt.InvokeAction(context.Background(), "study-tips", "tip", ActionRequest{}); err != nil {
		t.Fatalf("valid plugin should still work: %v", err)
	}
}

func TestMissingPluginDirectoryIsEmpty(t *testing.T) {
	rt, err := Load(context.Background(), Options{
		Dir: filepath.Join(t.TempDir(), "absent"), DataDir: t.TempDir(), Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())
	if len(rt.List()) != 0 {
		t.Fatalf("expected no plugins: %+v", rt.List())
	}
	if _, err := rt.InvokeAction(context.Background(), "x", "y", ActionRequest{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestPluginTimeoutAndRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	loopDir := filepath.Join(dir, "loop")
	if err := os.MkdirAll(loopDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"loop","name":"Loop","version":"1","api_version":1,"actions":[{"name":"spin"}]}`
	if err := os.WriteFile(filepath.Join(loopDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	// Minimal WASM module exporting _start which loops forever.
	loopWasm := []byte{
		0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00,
		0x01, 0x04, 0x01, 0x60, 0x00, 0x00,
		0x03, 0x02, 0x01, 0x00,
		0x07, 0x0a, 0x01, 0x06, 0x5f, 0x73, 0x74, 0x61, 0x72, 0x74, 0x00, 0x00,
		0x0a, 0x09, 0x01, 0x07, 0x00, 0x03, 0x40, 0x0c, 0x00, 0x0b, 0x0b,
	}
	if err := os.WriteFile(filepath.Join(loopDir, "plugin.wasm"), loopWasm, 0o600); err != nil {
		t.Fatal(err)
	}
	copyExamplePlugin(t, "study-tips", filepath.Join(dir, "study-tips"))

	rt, err := Load(context.Background(), Options{Dir: dir, DataDir: t.TempDir(), Timeout: 150 * time.Millisecond})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer rt.Close(context.Background())

	start := time.Now()
	_, err = rt.InvokeAction(context.Background(), "loop", "spin", ActionRequest{})
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}

	if _, err := rt.InvokeAction(context.Background(), "study-tips", "tip", ActionRequest{}); err != nil {
		t.Fatalf("runtime should stay usable after timeout: %v", err)
	}
}

func TestValidateActionOutput(t *testing.T) {
	out, err := validateActionOutput(nil)
	if err != nil || string(out) != "{}" {
		t.Fatalf("empty output: %s %v", out, err)
	}
	out, err = validateActionOutput([]byte(`{"ok":true}`))
	if err != nil || string(out) != `{"ok":true}` {
		t.Fatalf("valid output: %s %v", out, err)
	}
	if _, err := validateActionOutput([]byte("plain text")); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("expected ErrInvalidOutput, got %v", err)
	}
}
