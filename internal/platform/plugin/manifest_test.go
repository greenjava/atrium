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

func TestLoadManifestHTTPRuntime(t *testing.T) {
	dir := writeTestPlugin(t, map[string]string{
		"plugin.json": `{"id":"remote-demo","name":"Remote Demo","version":"1.0.0","api_version":1,
		  "runtime":"http","endpoint":"http://127.0.0.1:18099/invoke","auth_token_env":"REMOTE_DEMO_TOKEN",
		  "capabilities":["widgets"],"actions":[{"name":"ping"}],
		  "widgets":[{"id":"ping","slot":"dashboard","action":"ping"}]}`,
	})
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.Runtime != RuntimeHTTP || m.Endpoint != "http://127.0.0.1:18099/invoke" ||
		m.AuthTokenEnv != "REMOTE_DEMO_TOKEN" || m.Entrypoint != "" || len(m.Widgets) != 1 {
		t.Fatalf("unexpected remote manifest: %+v", m)
	}
}

func TestLoadManifestWidgets(t *testing.T) {
	dir := writeTestPlugin(t, map[string]string{
		"plugin.json": `{"id":"widgets-plugin","name":"Widgets","version":"1","api_version":1,
		  "capabilities":["widgets"],
		  "actions":[{"name":"dashboard"},{"name":"admin"}],
		  "widgets":[
		    {"id":"summary","slot":"dashboard","title":"Summary","action":"dashboard"},
		    {"id":"overview","slot":"admin","title":"Admin","action":"admin"}
		  ]}`,
		"plugin.wasm": "x",
	})
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if len(m.Widgets) != 2 || m.Widgets[0].ID != "summary" || m.Widgets[0].Slot != "dashboard" ||
		m.Widgets[1].ID != "overview" || m.Widgets[1].Slot != "admin" {
		t.Fatalf("unexpected widgets: %+v", m.Widgets)
	}
}

func TestLoadManifestHTTPAllowlist(t *testing.T) {
	dir := writeTestPlugin(t, map[string]string{
		"plugin.json": `{"id":"http-plugin","name":"HTTP","version":"1","api_version":1,"capabilities":["http"],"http_allowlist":["api.example.com","*.example.org"]}`,
		"plugin.wasm": "x",
	})
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if len(m.HTTPAllowlist) != 2 || m.HTTPAllowlist[0] != "api.example.com" || m.HTTPAllowlist[1] != "*.example.org" {
		t.Fatalf("unexpected allowlist: %+v", m.HTTPAllowlist)
	}
}

func TestLoadManifestSettings(t *testing.T) {
	manifest := `{
  "id": "settings-plugin",
  "name": "Settings Plugin",
  "version": "1.0.0",
  "api_version": 1,
  "settings": [
    {"key": "greeting", "label": "Greeting", "type": "string", "required": true, "max_length": 40, "default": "hello"},
    {"key": "api_key", "label": "API key", "type": "secret"},
    {"key": "enabled", "label": "Enabled", "type": "boolean", "default": false},
    {"key": "retries", "label": "Retries", "type": "number", "default": 3},
    {"key": "mode", "label": "Mode", "type": "select", "default": "fast",
     "options": [{"value": "fast", "label": "Fast"}, {"value": "safe", "label": "Safe"}]}
  ]
}`
	dir := writeTestPlugin(t, map[string]string{"plugin.json": manifest, "plugin.wasm": "x"})
	m, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if len(m.Settings) != 5 || m.Settings[0].Key != "greeting" || m.Settings[4].Options[1].Value != "safe" {
		t.Fatalf("unexpected settings: %+v", m.Settings)
	}
	// NormalizeSettingValue canonicalizes and validates values.
	if normalized, err := NormalizeSettingValue(m.Settings[3], float64(5)); err != nil || normalized != float64(5) {
		t.Fatalf("number normalize: %v %v", normalized, err)
	}
	if _, err := NormalizeSettingValue(m.Settings[3], "5"); err == nil {
		t.Fatal("expected number type error")
	}
	if _, err := NormalizeSettingValue(m.Settings[0], strings.Repeat("a", 41)); err == nil {
		t.Fatal("expected max_length error")
	}
	if _, err := NormalizeSettingValue(m.Settings[4], "slow"); err == nil {
		t.Fatal("expected select option error")
	}
	if _, err := NormalizeSettingValue(m.Settings[2], "true"); err == nil {
		t.Fatal("expected boolean type error")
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
			"http capability without allowlist",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["http"]}`,
			"non-empty",
		},
		{
			"http allowlist without capability",
			`{"id":"p","name":"P","version":"1","api_version":1,"http_allowlist":["api.example.com"]}`,
			"without the \"http\" capability",
		},
		{
			"invalid http allowlist entry",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["http"],"http_allowlist":["https://api.example.com"]}`,
			"invalid http_allowlist entry",
		},
		{
			"uppercase http allowlist entry",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["http"],"http_allowlist":["API.example.com"]}`,
			"invalid http_allowlist entry",
		},
		{
			"duplicate http allowlist entry",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["http"],"http_allowlist":["api.example.com","api.example.com"]}`,
			"duplicate http_allowlist entry",
		},
		{
			"unsupported runtime",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"process"}`,
			"unsupported runtime",
		},
		{
			"http runtime without endpoint",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"http"}`,
			"requires an endpoint",
		},
		{
			"http runtime bad endpoint scheme",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"http","endpoint":"ftp://127.0.0.1/invoke"}`,
			"must be an http(s) URL",
		},
		{
			"http runtime endpoint credentials",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"http","endpoint":"https://user:pass@example.com/invoke"}`,
			"must be an http(s) URL",
		},
		{
			"http runtime entrypoint",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"http","endpoint":"http://127.0.0.1/invoke","entrypoint":"plugin.wasm"}`,
			"must not declare an entrypoint",
		},
		{
			"http runtime storage capability",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"http","endpoint":"http://127.0.0.1/invoke","capabilities":["storage"]}`,
			"storage capability is not supported",
		},
		{
			"http runtime outbound http capability",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"http","endpoint":"http://127.0.0.1/invoke","capabilities":["http"],"http_allowlist":["api.example.com"]}`,
			"http capability is not supported",
		},
		{
			"http runtime invalid token env",
			`{"id":"p","name":"P","version":"1","api_version":1,"runtime":"http","endpoint":"http://127.0.0.1/invoke","auth_token_env":"lowercase_token"}`,
			"invalid auth_token_env",
		},
		{
			"wasm runtime endpoint",
			`{"id":"p","name":"P","version":"1","api_version":1,"endpoint":"http://127.0.0.1/invoke"}`,
			"only allowed for the http runtime",
		},
		{
			"wasm runtime token env",
			`{"id":"p","name":"P","version":"1","api_version":1,"auth_token_env":"PLUGIN_TOKEN"}`,
			"only allowed for the http runtime",
		},
		{
			"widget without capability",
			`{"id":"p","name":"P","version":"1","api_version":1,"actions":[{"name":"a"}],"widgets":[{"id":"w","slot":"dashboard","action":"a"}]}`,
			"without the \"widgets\" capability",
		},
		{
			"widget capability without widgets",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["widgets"],"actions":[{"name":"a"}]}`,
			"requires at least one widget",
		},
		{
			"bad widget id",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["widgets"],"actions":[{"name":"a"}],"widgets":[{"id":"Bad_Widget","slot":"dashboard","action":"a"}]}`,
			"invalid widget id",
		},
		{
			"duplicate widget",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["widgets"],"actions":[{"name":"a"}],"widgets":[{"id":"w","slot":"dashboard","action":"a"},{"id":"w","slot":"course","action":"a"}]}`,
			"duplicate widget",
		},
		{
			"bad widget slot",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["widgets"],"actions":[{"name":"a"}],"widgets":[{"id":"w","slot":"sidebar","action":"a"}]}`,
			"unsupported slot",
		},
		{
			"widget action missing",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["widgets"],"actions":[{"name":"a"}],"widgets":[{"id":"w","slot":"dashboard"}]}`,
			"action is required",
		},
		{
			"widget action undeclared",
			`{"id":"p","name":"P","version":"1","api_version":1,"capabilities":["widgets"],"actions":[{"name":"a"}],"widgets":[{"id":"w","slot":"dashboard","action":"b"}]}`,
			"undeclared action",
		},
		{
			"duplicate setting",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"string"},{"key":"a","label":"B","type":"string"}]}`,
			"duplicate setting",
		},
		{
			"bad setting key",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"Bad-Key","label":"A","type":"string"}]}`,
			"invalid setting key",
		},
		{
			"missing setting label",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"","type":"string"}]}`,
			"label must be",
		},
		{
			"unsupported setting type",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"object"}]}`,
			"unsupported type",
		},
		{
			"options on string setting",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"string","options":[{"value":"x","label":"X"}]}]}`,
			"only allowed for select",
		},
		{
			"select without options",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"select"}]}`,
			"between 1 and 50",
		},
		{
			"select duplicate option",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"select","options":[{"value":"x","label":"X"},{"value":"x","label":"Y"}]}]}`,
			"duplicate option",
		},
		{
			"invalid select default",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"select","default":"y","options":[{"value":"x","label":"X"}]}]}`,
			"default must be one of",
		},
		{
			"invalid number default",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"number","default":"many"}]}`,
			"default must be a finite number",
		},
		{
			"string default over max length",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"string","max_length":3,"default":"long"}]}`,
			"at most 3 characters",
		},
		{
			"max_length on boolean",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"boolean","max_length":3}]}`,
			"only allowed for string",
		},
		{
			"blank required default",
			`{"id":"p","name":"P","version":"1","api_version":1,"settings":[{"key":"a","label":"A","type":"string","required":true,"default":"  "}]}`,
			"required default must not be empty",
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
