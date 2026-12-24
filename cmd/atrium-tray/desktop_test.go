package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func clearDesktopEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ATRIUM_ADDR",
		"ATRIUM_DB_DSN",
		"ATRIUM_FILES_DIR",
		"ATRIUM_PLUGINS_DIR",
		"ATRIUM_PLUGIN_DATA_DIR",
		"ATRIUM_BACKUP_DIR",
		"ATRIUM_PUBLIC_URL",
		"ATRIUM_DESKTOP_DATA_DIR",
	} {
		t.Setenv(key, "")
	}
}

func TestDesktopEnvironmentDefaults(t *testing.T) {
	dataDir := filepath.Join("/tmp", "atrium")
	env := desktopEnvironment(dataDir)
	want := map[string]string{
		"ATRIUM_ADDR":            defaultDesktopAddr,
		"ATRIUM_DB_DSN":          filepath.Join(dataDir, "atrium.db"),
		"ATRIUM_FILES_DIR":       filepath.Join(dataDir, "data", "files"),
		"ATRIUM_PLUGINS_DIR":     filepath.Join(dataDir, "plugins"),
		"ATRIUM_PLUGIN_DATA_DIR": filepath.Join(dataDir, "plugin-data"),
		"ATRIUM_BACKUP_DIR":      filepath.Join(dataDir, "backups"),
	}
	for key, expected := range want {
		if env[key] != expected {
			t.Fatalf("%s = %q, want %q", key, env[key], expected)
		}
	}
}

func TestApplyDesktopEnvironmentPreservesOverrides(t *testing.T) {
	clearDesktopEnv(t)
	t.Setenv("ATRIUM_ADDR", "127.0.0.1:9999")
	dataDir := t.TempDir()
	applyDesktopEnvironment(dataDir)
	if got := os.Getenv("ATRIUM_ADDR"); got != "127.0.0.1:9999" {
		t.Fatalf("ATRIUM_ADDR override lost: %q", got)
	}
	if got := os.Getenv("ATRIUM_DB_DSN"); got != filepath.Join(dataDir, "atrium.db") {
		t.Fatalf("ATRIUM_DB_DSN = %q", got)
	}
}

func TestDesktopDataDirOverride(t *testing.T) {
	clearDesktopEnv(t)
	override := filepath.Join(t.TempDir(), "custom-atrium")
	t.Setenv("ATRIUM_DESKTOP_DATA_DIR", override)
	dir, err := desktopDataDir()
	if err != nil {
		t.Fatalf("desktopDataDir: %v", err)
	}
	if dir != override {
		t.Fatalf("desktopDataDir = %q, want %q", dir, override)
	}
}

func TestServerURL(t *testing.T) {
	cases := map[string]string{
		":8080":           "http://127.0.0.1:8080",
		"0.0.0.0:9000":    "http://127.0.0.1:9000",
		"[::]:9000":       "http://127.0.0.1:9000",
		"127.0.0.1:18080": "http://127.0.0.1:18080",
		"localhost:8080":  "http://localhost:8080",
		"[::1]:8080":      "http://[::1]:8080",
	}
	for addr, expected := range cases {
		if got := serverURL(addr); got != expected {
			t.Errorf("serverURL(%q) = %q, want %q", addr, got, expected)
		}
	}
}

func TestPrepareDesktopDataDir(t *testing.T) {
	dataDir := t.TempDir()
	if err := prepareDesktopDataDir(dataDir); err != nil {
		t.Fatalf("prepareDesktopDataDir: %v", err)
	}
	for _, dir := range []string{
		dataDir,
		filepath.Join(dataDir, "data", "files"),
		filepath.Join(dataDir, "plugins"),
		filepath.Join(dataDir, "plugin-data"),
		filepath.Join(dataDir, "backups"),
	} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("missing desktop directory %s: %v", dir, err)
		}
	}
}

func TestDesktopLifecycle(t *testing.T) {
	clearDesktopEnv(t)
	dataDir := t.TempDir()
	t.Setenv("ATRIUM_DESKTOP_DATA_DIR", dataDir)
	t.Setenv("ATRIUM_ADDR", "127.0.0.1:0")
	t.Setenv("ATRIUM_DB_DRIVER", "sqlite")
	t.Setenv("ATRIUM_BCRYPT_COST", "4")
	t.Setenv("ATRIUM_JOBS_POLL_SECONDS", "0")

	d := newDesktop(false)
	if d.startErr != nil {
		d.stop()
		t.Fatalf("start desktop: %v", d.startErr)
	}
	if !strings.HasPrefix(d.url, "http://127.0.0.1:") || strings.HasSuffix(d.url, ":0") {
		d.stop()
		t.Fatalf("unexpected desktop URL: %q", d.url)
	}
	if d.publicURL != d.url {
		d.stop()
		t.Fatalf("public URL %q does not use bound listener URL %q", d.publicURL, d.url)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(d.url + "/healthz")
	if err != nil {
		d.stop()
		t.Fatalf("GET healthz: %v", err)
	}
	_, _ = io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		d.stop()
		t.Fatalf("healthz status = %d", response.StatusCode)
	}

	d.stop()
	select {
	case <-d.done:
	default:
		t.Fatal("desktop done channel was not closed")
	}
	logContents, err := os.ReadFile(d.logPath)
	if err != nil {
		t.Fatalf("read desktop log: %v", err)
	}
	if !strings.Contains(string(logContents), "atrium desktop stopped") {
		t.Fatalf("desktop log missing stop message:\n%s", logContents)
	}
}
