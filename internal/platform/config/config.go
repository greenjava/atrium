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
	FilesDriver   string
	S3Bucket      string
	S3Region      string
	S3Endpoint    string
	S3Prefix      string
	S3AccessKeyID string
	S3SecretKey   string
	S3PathStyle   bool
	ImageMaxDim   int
	ImageThumbDim int
	SMTPHost      string
	SMTPPort      int
	SMTPUsername  string
	SMTPPassword  string
	SMTPFrom      string
	PublicURL     string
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
		FilesDriver:   strings.ToLower(env("ATRIUM_FILES_DRIVER", "local")),
		S3Bucket:      os.Getenv("ATRIUM_S3_BUCKET"),
		S3Region:      env("ATRIUM_S3_REGION", "us-east-1"),
		S3Endpoint:    os.Getenv("ATRIUM_S3_ENDPOINT"),
		S3Prefix:      env("ATRIUM_S3_PREFIX", "atrium"),
		S3AccessKeyID: os.Getenv("ATRIUM_S3_ACCESS_KEY_ID"),
		S3SecretKey:   os.Getenv("ATRIUM_S3_SECRET_ACCESS_KEY"),
		ImageMaxDim:   1600,
		ImageThumbDim: 320,
		SMTPHost:      os.Getenv("ATRIUM_SMTP_HOST"),
		SMTPPort:      587,
		SMTPUsername:  os.Getenv("ATRIUM_SMTP_USERNAME"),
		SMTPPassword:  os.Getenv("ATRIUM_SMTP_PASSWORD"),
		SMTPFrom:      env("ATRIUM_SMTP_FROM", "no-reply@localhost"),
		PublicURL:     env("ATRIUM_PUBLIC_URL", "http://localhost:8080"),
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

	if raw := os.Getenv("ATRIUM_S3_PATH_STYLE"); raw != "" {
		pathStyle, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_S3_PATH_STYLE: %w", err)
		}
		cfg.S3PathStyle = pathStyle
	}

	if raw := os.Getenv("ATRIUM_IMAGE_MAX_DIMENSION"); raw != "" {
		dim, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_IMAGE_MAX_DIMENSION: %w", err)
		}
		cfg.ImageMaxDim = dim
	}
	if raw := os.Getenv("ATRIUM_IMAGE_THUMBNAIL_DIMENSION"); raw != "" {
		dim, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_IMAGE_THUMBNAIL_DIMENSION: %w", err)
		}
		cfg.ImageThumbDim = dim
	}
	if raw := os.Getenv("ATRIUM_SMTP_PORT"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_SMTP_PORT: %w", err)
		}
		cfg.SMTPPort = port
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks that the configuration is usable.
func (c Config) Validate() error {
	if err := c.validateCore(); err != nil {
		return err
	}
	if err := c.validateStorage(); err != nil {
		return err
	}
	if err := c.validateImages(); err != nil {
		return err
	}
	return c.validateMail()
}

func (c Config) validateCore() error {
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
	return nil
}

func (c Config) validateStorage() error {
	if strings.TrimSpace(c.FilesDir) == "" {
		return fmt.Errorf("files directory must not be empty")
	}
	switch c.FilesDriver {
	case "local":
	case "s3":
		if strings.TrimSpace(c.S3Bucket) == "" {
			return fmt.Errorf("S3 bucket must not be empty when files driver is s3")
		}
		if strings.TrimSpace(c.S3Region) == "" {
			return fmt.Errorf("S3 region must not be empty when files driver is s3")
		}
		if (c.S3AccessKeyID == "") != (c.S3SecretKey == "") {
			return fmt.Errorf("S3 access key id and secret access key must both be set")
		}
	default:
		return fmt.Errorf("unsupported files driver %q (want local or s3)", c.FilesDriver)
	}
	return nil
}

func (c Config) validateImages() error {
	if c.ImageMaxDim < 100 || c.ImageMaxDim > 8000 {
		return fmt.Errorf("image max dimension must be between 100 and 8000")
	}
	if c.ImageThumbDim < 32 || c.ImageThumbDim > 2000 {
		return fmt.Errorf("image thumbnail dimension must be between 32 and 2000")
	}
	return nil
}

func (c Config) validateMail() error {
	if c.SMTPPort < 1 || c.SMTPPort > 65535 {
		return fmt.Errorf("SMTP port must be between 1 and 65535")
	}
	if c.SMTPHost != "" && strings.TrimSpace(c.SMTPFrom) == "" {
		return fmt.Errorf("SMTP from address must not be empty when SMTP host is set")
	}
	if !strings.HasPrefix(c.PublicURL, "http://") && !strings.HasPrefix(c.PublicURL, "https://") {
		return fmt.Errorf("public URL must start with http:// or https://")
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
