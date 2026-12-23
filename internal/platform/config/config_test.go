package config

import (
	"log/slog"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("ATRIUM_ADDR", "")
	t.Setenv("ATRIUM_DB_DRIVER", "")
	t.Setenv("ATRIUM_DB_DSN", "")
	t.Setenv("ATRIUM_BCRYPT_COST", "")
	t.Setenv("ATRIUM_SESSION_TTL_HOURS", "")
	t.Setenv("ATRIUM_COOKIE_SECURE", "")
	t.Setenv("ATRIUM_LOG_LEVEL", "")
	t.Setenv("ATRIUM_PLUGINS_DIR", "")
	t.Setenv("ATRIUM_PLUGIN_DATA_DIR", "")
	t.Setenv("ATRIUM_PLUGIN_TIMEOUT_MS", "")
	t.Setenv("ATRIUM_FILES_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Addr != ":8080" || cfg.DBDriver != "sqlite" || cfg.DBDSN != "atrium.db" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.BcryptCost != 12 || cfg.SessionTTL != 30*24*time.Hour || cfg.CookieSecure {
		t.Fatalf("unexpected security defaults: %+v", cfg)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("unexpected log level: %v", cfg.LogLevel)
	}
	if cfg.PluginsDir != "plugins" || cfg.PluginDataDir != "plugin-data" || cfg.PluginTimeout != 3*time.Second {
		t.Fatalf("unexpected plugin defaults: %+v", cfg)
	}
	if cfg.FilesDir != "data/files" {
		t.Fatalf("unexpected files default: %q", cfg.FilesDir)
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("ATRIUM_ADDR", "127.0.0.1:9000")
	t.Setenv("ATRIUM_DB_DRIVER", "POSTGRES")
	t.Setenv("ATRIUM_DB_DSN", "postgres://localhost/atrium")
	t.Setenv("ATRIUM_BCRYPT_COST", "10")
	t.Setenv("ATRIUM_SESSION_TTL_HOURS", "12")
	t.Setenv("ATRIUM_COOKIE_SECURE", "true")
	t.Setenv("ATRIUM_LOG_LEVEL", "debug")
	t.Setenv("ATRIUM_PLUGINS_DIR", "/srv/atrium/plugins")
	t.Setenv("ATRIUM_PLUGIN_DATA_DIR", "/var/lib/atrium/plugin-data")
	t.Setenv("ATRIUM_PLUGIN_TIMEOUT_MS", "1500")
	t.Setenv("ATRIUM_FILES_DIR", "/var/lib/atrium/files")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Addr != "127.0.0.1:9000" || cfg.DBDriver != "postgres" || cfg.DBDSN != "postgres://localhost/atrium" {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.BcryptCost != 10 || cfg.SessionTTL != 12*time.Hour || !cfg.CookieSecure || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.PluginsDir != "/srv/atrium/plugins" || cfg.PluginDataDir != "/var/lib/atrium/plugin-data" || cfg.PluginTimeout != 1500*time.Millisecond {
		t.Fatalf("unexpected plugin overrides: %+v", cfg)
	}
	if cfg.FilesDir != "/var/lib/atrium/files" {
		t.Fatalf("unexpected files override: %q", cfg.FilesDir)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name string
		key  string
		val  string
	}{
		{"bad cost", "ATRIUM_BCRYPT_COST", "abc"},
		{"bad ttl", "ATRIUM_SESSION_TTL_HOURS", "abc"},
		{"bad secure", "ATRIUM_COOKIE_SECURE", "maybe"},
		{"bad level", "ATRIUM_LOG_LEVEL", "verbose"},
		{"bad driver", "ATRIUM_DB_DRIVER", "mysql"},
		{"low cost", "ATRIUM_BCRYPT_COST", "2"},
		{"bad plugin timeout", "ATRIUM_PLUGIN_TIMEOUT_MS", "abc"},
		{"zero plugin timeout", "ATRIUM_PLUGIN_TIMEOUT_MS", "0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.key, tc.val)
			if _, err := Load(); err == nil {
				t.Fatalf("expected error for %s=%s", tc.key, tc.val)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	valid := Config{
		Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour,
		PluginsDir: "plugins", PluginDataDir: "plugin-data", PluginTimeout: time.Second, FilesDir: "data/files",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	invalid := []Config{
		{Addr: "", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: 0, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 32, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "", PluginDataDir: "d", PluginTimeout: time.Second},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "", PluginTimeout: time.Second},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: 0},
	}
	for i, cfg := range invalid {
		if err := cfg.Validate(); err == nil {
			t.Errorf("case %d: expected validation error", i)
		}
	}
}
