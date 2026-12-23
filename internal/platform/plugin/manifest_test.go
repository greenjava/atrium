package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestPlugin(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const validManifestJSON = `{
  "id": "my-plugin",
  "name": "My Plugin",
  "description": "Test plugin",
  "version": "0.1.0",
  "api_version": 1,
  "entrypoint": "plugin.wasm",
  "capabilities": ["events", "storage"],
  "events": ["course.created"],
  "actions": [{"name": "hello", "description": "Say hello"}],
  "config": {"greeting": "hi"}
}`

func TestLoadManifestValid(t *testing.T) {
	dir := writeTestPlugin(t, map[string]string{
		"plugin.json": validManifestJSON,
		"plugin.wasm": "wasm-bytes",
	})
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.ID != "my-plugin" || m.APIVersion != 1 || len(m.Events) != 1 || len(m.Actions) != 1 {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if m.Config["greeting"] != "hi" {
		t.Fatalf("config not preserved: %+v", m.Config)
	}
}

func TestLoadManifestDefaultsEntrypoint(t *testing.T) {
	dir := writeTestPlugin(t, map[string]string{
		"plugin.json": `{"id":"p","name":"P","version":"1","api_version":1}`,
		"plugin.wasm": "x",
	})
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Entrypoint != "plugin.wasm" {
		t.Fatalf("entrypoint = %q", m.Entrypoint)
	}
}

func TestLoadManifestRejectsInvalid(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
		wantErr  string
	}{
		{
			"unknown field",
			`{"id":"p","name":"P","version":"1","api_version":1,"surprise":true}`,
			"unknown field",
		},
		{
			"bad json",
			`{"id":`,
			"parse plugin.json",
		},
		{
			"trailing json",
			`{"id":"p","name":"P","version":"1","api_version":1} {}`,
			"single JSON object",
		},
		{
			"bad id",
			`{"id":"Bad_ID","name":"P","version":"1","api_version":1}`,
			"invalid plugin id",
		},
		{
			"missing name",
			`{"id":"p","name":"","version":"1","api_version":1}`,
			"name must be",
		},
		{
			"missing version",
			`{"id":"p","name":"P","version":"","api_version":1}`,
			"version must be",
		},
		{
			"bad api version",
			`{"id":"p","name":"P","version":"1","api_version":2}`,
			"unsupported api_version",
		},
		{
			"unknown capability",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["network"]}`,
			"unsupported capability",
		},
		{
			"duplicate capability",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["storage","storage"]}`,
			"duplicate capability",
		},
		{
			"events without capability",
			`{"id":"p","name":"P","version":"1","api_version":1,"events":["course.created"]}`,
			"without the \"events\" capability",
		},
		{
			"bad event",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["events"],"events":["Course.Created"]}`,
			"invalid event name",
		},
		{
			"duplicate event",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["events"],"events":["course.created","course.created"]}`,
			"duplicate event",
		},
		{
			"bad action",
			`{"id":"p","name":"P","version":"1","api_version":1,"actions":[{"name":"Bad Action"}]}`,
			"invalid action name",
		},
		{
			"duplicate action",
			`{"id":"p","name":"P","version":"1","api_version":1,"actions":[{"name":"a"},{"name":"a"}]}`,
			"duplicate action",
		},
		{
			"traversal entrypoint",
			`{"id":"p","name":"P","version":"1","api_version":1,"entrypoint":"../outside.wasm"}`,
			"inside the plugin directory",
		},
		{
			"absolute entrypoint",
			`{"id":"p","name":"P","version":"1","api_version":1,"entrypoint":"/etc/passwd"}`,
			"inside the plugin directory",
		},
		{
			"backslash entrypoint",
			`{"id":"p","name":"P","version":"1","api_version":1,"entrypoint":"dir\\plugin.wasm"}`,
			"forward slashes",
		},
		{
			"missing entrypoint",
			`{"id":"p","name":"P","version":"1","api_version":1,"entrypoint":"missing.wasm"}`,
			"not found",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTestPlugin(t, map[string]string{
				"plugin.json": tc.manifest,
				"plugin.wasm": "x",
			})
			_, err := LoadManifest(dir)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadManifestRejectsSymlinkAndEmptyEntrypoint(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(validManifestJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.wasm")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "plugin.wasm")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := LoadManifest(dir); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}

	emptyDir := writeTestPlugin(t, map[string]string{
		"plugin.json": `{"id":"p","name":"P","version":"1","api_version":1}`,
		"plugin.wasm": "",
	})
	if _, err := LoadManifest(emptyDir); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("expected empty entrypoint rejection, got %v", err)
	}
}

func TestLoadManifestMissingFile(t *testing.T) {
	if _, err := LoadManifest(t.TempDir()); err == nil {
		t.Fatal("expected missing plugin.json error")
	}
}
