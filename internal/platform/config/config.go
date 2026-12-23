// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings for the Atrium server.
type Config struct {
	Addr          string
	DBDriver      string
	DBDSN         string
	BcryptCost    int
	SessionTTL    time.Duration
	CookieSecure  bool
	LogLevel      slog.Level
	PluginsDir    string
	PluginDataDir string
	PluginTimeout time.Duration
	FilesDir      string
}

// Load builds a Config from the process environment.
func Load() (Config, error) {
	cfg := Config{
		Addr:          env("ATRIUM_ADDR", ":8080"),
		DBDriver:      strings.ToLower(env("ATRIUM_DB_DRIVER", "sqlite")),
		DBDSN:         env("ATRIUM_DB_DSN", "atrium.db"),
		BcryptCost:    12,
		SessionTTL:    30 * 24 * time.Hour,
		CookieSecure:  false,
		LogLevel:      slog.LevelInfo,
		PluginsDir:    env("ATRIUM_PLUGINS_DIR", "plugins"),
		PluginDataDir: env("ATRIUM_PLUGIN_DATA_DIR", "plugin-data"),
		PluginTimeout: 3 * time.Second,
		FilesDir:      env("ATRIUM_FILES_DIR", "data/files"),
	}

	if raw := os.Getenv("ATRIUM_BCRYPT_COST"); raw != "" {
		cost, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_BCRYPT_COST: %w", err)
		}
		cfg.BcryptCost = cost
	}

	if raw := os.Getenv("ATRIUM_SESSION_TTL_HOURS"); raw != "" {
		hours, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_SESSION_TTL_HOURS: %w", err)
		}
		cfg.SessionTTL = time.Duration(hours) * time.Hour
	}

	if raw := os.Getenv("ATRIUM_COOKIE_SECURE"); raw != "" {
		secure, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_COOKIE_SECURE: %w", err)
		}
		cfg.CookieSecure = secure
	}

	if raw := os.Getenv("ATRIUM_LOG_LEVEL"); raw != "" {
		level, err := parseLevel(raw)
		if err != nil {
			return Config{}, err
		}
		cfg.LogLevel = level
	}

	if raw := os.Getenv("ATRIUM_PLUGIN_TIMEOUT_MS"); raw != "" {
		ms, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_PLUGIN_TIMEOUT_MS: %w", err)
		}
		cfg.PluginTimeout = time.Duration(ms) * time.Millisecond
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks that the configuration is usable.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Addr) == "" {
		return fmt.Errorf("addr must not be empty")
	}
	switch c.DBDriver {
	case "sqlite", "postgres":
	default:
		return fmt.Errorf("unsupported database driver %q (want sqlite or postgres)", c.DBDriver)
	}
	if strings.TrimSpace(c.DBDSN) == "" {
		return fmt.Errorf("database DSN must not be empty")
	}
	if c.BcryptCost < 4 || c.BcryptCost > 31 {
		return fmt.Errorf("bcrypt cost must be between 4 and 31")
	}
	if c.SessionTTL <= 0 {
		return fmt.Errorf("session TTL must be positive")
	}
	if strings.TrimSpace(c.PluginsDir) == "" {
		return fmt.Errorf("plugins directory must not be empty")
	}
	if strings.TrimSpace(c.PluginDataDir) == "" {
		return fmt.Errorf("plugin data directory must not be empty")
	}
	if c.PluginTimeout <= 0 {
		return fmt.Errorf("plugin timeout must be positive")
	}
	if strings.TrimSpace(c.FilesDir) == "" {
		return fmt.Errorf("files directory must not be empty")
	}
	return nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func parseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(raw) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("invalid log level %q", raw)
	}
}
