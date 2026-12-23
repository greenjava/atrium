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
	Addr                  string
	DBDriver              string
	DBDSN                 string
	DBMaxOpenConns        int
	DBMaxIdleConns        int
	DBConnMaxLifetime     time.Duration
	DBConnMaxIdleTime     time.Duration
	BcryptCost            int
	SessionTTL            time.Duration
	CookieSecure          bool
	LogLevel              slog.Level
	PluginsDir            string
	PluginDataDir         string
	PluginTimeout         time.Duration
	PluginTrustedKeys     string
	PluginSignaturePolicy string
	FilesDir              string
	FilesDriver           string
	S3Bucket              string
	S3Region              string
	S3Endpoint            string
	S3Prefix              string
	S3AccessKeyID         string
	S3SecretKey           string
	S3PathStyle           bool
	ImageMaxDim           int
	ImageThumbDim         int
	SMTPHost              string
	SMTPPort              int
	SMTPUsername          string
	SMTPPassword          string
	SMTPFrom              string
	PublicURL             string
	OIDCIssuer            string
	OIDCClientID          string
	OIDCClientSecret      string
	OIDCRedirectURL       string
	OIDCLabel             string
	AuthRateLimit         int
	TrustProxy            bool
	BackupDir             string
	BackupInterval        time.Duration
	BackupRetention       int
	JobsPollInterval      time.Duration
	ScimToken             string
	SAMLIDPMetadata       string
	SAMLKeyFile           string
	SAMLCertFile          string
	SAMLLabel             string
}

// Load builds a Config from the process environment.
func Load() (Config, error) {
	cfg := Config{
		Addr:                  env("ATRIUM_ADDR", ":8080"),
		DBDriver:              strings.ToLower(env("ATRIUM_DB_DRIVER", "sqlite")),
		DBDSN:                 env("ATRIUM_DB_DSN", "atrium.db"),
		DBMaxOpenConns:        25,
		DBMaxIdleConns:        5,
		DBConnMaxLifetime:     30 * time.Minute,
		DBConnMaxIdleTime:     5 * time.Minute,
		BcryptCost:            12,
		SessionTTL:            30 * 24 * time.Hour,
		CookieSecure:          false,
		LogLevel:              slog.LevelInfo,
		PluginsDir:            env("ATRIUM_PLUGINS_DIR", "plugins"),
		PluginDataDir:         env("ATRIUM_PLUGIN_DATA_DIR", "plugin-data"),
		PluginTimeout:         3 * time.Second,
		PluginTrustedKeys:     env("ATRIUM_PLUGIN_TRUSTED_KEYS", ""),
		PluginSignaturePolicy: strings.ToLower(env("ATRIUM_PLUGIN_SIGNATURE_POLICY", "optional")),
		FilesDir:              env("ATRIUM_FILES_DIR", "data/files"),
		FilesDriver:           strings.ToLower(env("ATRIUM_FILES_DRIVER", "local")),
		S3Bucket:              os.Getenv("ATRIUM_S3_BUCKET"),
		S3Region:              env("ATRIUM_S3_REGION", "us-east-1"),
		S3Endpoint:            os.Getenv("ATRIUM_S3_ENDPOINT"),
		S3Prefix:              env("ATRIUM_S3_PREFIX", "atrium"),
		S3AccessKeyID:         os.Getenv("ATRIUM_S3_ACCESS_KEY_ID"),
		S3SecretKey:           os.Getenv("ATRIUM_S3_SECRET_ACCESS_KEY"),
		ImageMaxDim:           1600,
		ImageThumbDim:         320,
		SMTPHost:              os.Getenv("ATRIUM_SMTP_HOST"),
		SMTPPort:              587,
		SMTPUsername:          os.Getenv("ATRIUM_SMTP_USERNAME"),
		SMTPPassword:          os.Getenv("ATRIUM_SMTP_PASSWORD"),
		SMTPFrom:              env("ATRIUM_SMTP_FROM", "no-reply@localhost"),
		PublicURL:             env("ATRIUM_PUBLIC_URL", "http://localhost:8080"),
		OIDCIssuer:            os.Getenv("ATRIUM_OIDC_ISSUER"),
		OIDCClientID:          os.Getenv("ATRIUM_OIDC_CLIENT_ID"),
		OIDCClientSecret:      os.Getenv("ATRIUM_OIDC_CLIENT_SECRET"),
		OIDCRedirectURL:       os.Getenv("ATRIUM_OIDC_REDIRECT_URL"),
		OIDCLabel:             env("ATRIUM_OIDC_LABEL", "SSO"),
		AuthRateLimit:         60,
		BackupDir:             env("ATRIUM_BACKUP_DIR", "backups"),
		BackupInterval:        24 * time.Hour,
		BackupRetention:       7,
		JobsPollInterval:      time.Minute,
		ScimToken:             os.Getenv("ATRIUM_SCIM_TOKEN"),
		SAMLIDPMetadata:       os.Getenv("ATRIUM_SAML_IDP_METADATA"),
		SAMLKeyFile:           os.Getenv("ATRIUM_SAML_SP_KEY_FILE"),
		SAMLCertFile:          os.Getenv("ATRIUM_SAML_SP_CERT_FILE"),
		SAMLLabel:             env("ATRIUM_SAML_LABEL", "SAML"),
	}

	if err := envInt("ATRIUM_BCRYPT_COST", &cfg.BcryptCost); err != nil {
		return Config{}, err
	}
	if err := applyDBPoolEnv(&cfg); err != nil {
		return Config{}, err
	}

	if raw := os.Getenv("ATRIUM_SESSION_TTL_HOURS"); raw != "" {
		hours, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid ATRIUM_SESSION_TTL_HOURS: %w", err)
		}
		cfg.SessionTTL = time.Duration(hours) * time.Hour
	}

	if err := envBool("ATRIUM_COOKIE_SECURE", &cfg.CookieSecure); err != nil {
		return Config{}, err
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

	if err := envBool("ATRIUM_S3_PATH_STYLE", &cfg.S3PathStyle); err != nil {
		return Config{}, err
	}
	if err := envInt("ATRIUM_IMAGE_MAX_DIMENSION", &cfg.ImageMaxDim); err != nil {
		return Config{}, err
	}
	if err := envInt("ATRIUM_IMAGE_THUMBNAIL_DIMENSION", &cfg.ImageThumbDim); err != nil {
		return Config{}, err
	}
	if err := envInt("ATRIUM_SMTP_PORT", &cfg.SMTPPort); err != nil {
		return Config{}, err
	}
	if err := envInt("ATRIUM_AUTH_RATE_LIMIT_PER_MINUTE", &cfg.AuthRateLimit); err != nil {
		return Config{}, err
	}
	if err := envBool("ATRIUM_TRUST_PROXY", &cfg.TrustProxy); err != nil {
		return Config{}, err
	}
	backupHours := 24
	if err := envInt("ATRIUM_BACKUP_INTERVAL_HOURS", &backupHours); err != nil {
		return Config{}, err
	}
	cfg.BackupInterval = time.Duration(backupHours) * time.Hour
	if err := envInt("ATRIUM_BACKUP_RETENTION", &cfg.BackupRetention); err != nil {
		return Config{}, err
	}
	pollSeconds := 60
	if err := envInt("ATRIUM_JOBS_POLL_SECONDS", &pollSeconds); err != nil {
		return Config{}, err
	}
	cfg.JobsPollInterval = time.Duration(pollSeconds) * time.Second

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func envInt(name string, dst *int) error {
	raw := os.Getenv(name)
	if raw == "" {
		return nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", name, err)
	}
	*dst = value
	return nil
}

func applyDBPoolEnv(cfg *Config) error {
	if err := envInt("ATRIUM_DB_MAX_OPEN_CONNS", &cfg.DBMaxOpenConns); err != nil {
		return err
	}
	if err := envInt("ATRIUM_DB_MAX_IDLE_CONNS", &cfg.DBMaxIdleConns); err != nil {
		return err
	}
	if cfg.DBMaxOpenConns < 1 {
		return fmt.Errorf("ATRIUM_DB_MAX_OPEN_CONNS must be at least 1")
	}
	if cfg.DBMaxIdleConns < 1 || cfg.DBMaxIdleConns > cfg.DBMaxOpenConns {
		return fmt.Errorf("ATRIUM_DB_MAX_IDLE_CONNS must be between 1 and ATRIUM_DB_MAX_OPEN_CONNS")
	}
	if err := envMinutes("ATRIUM_DB_CONN_MAX_LIFETIME_MINUTES", &cfg.DBConnMaxLifetime); err != nil {
		return err
	}
	return envMinutes("ATRIUM_DB_CONN_MAX_IDLE_TIME_MINUTES", &cfg.DBConnMaxIdleTime)
}

func envMinutes(name string, dst *time.Duration) error {
	raw := os.Getenv(name)
	if raw == "" {
		return nil
	}
	minutes, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", name, err)
	}
	if minutes < 1 {
		return fmt.Errorf("%s must be at least 1", name)
	}
	*dst = time.Duration(minutes) * time.Minute
	return nil
}

func envBool(name string, dst *bool) error {
	raw := os.Getenv(name)
	if raw == "" {
		return nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", name, err)
	}
	*dst = value
	return nil
}

// Validate checks that the configuration is usable.
func (c Config) Validate() error {
	if err := c.validateCore(); err != nil {
		return err
	}
	if err := c.validateDatabase(); err != nil {
		return err
	}
	if err := c.validateStorage(); err != nil {
		return err
	}
	if err := c.validateImages(); err != nil {
		return err
	}
	if err := c.validateMail(); err != nil {
		return err
	}
	if err := c.validateAuth(); err != nil {
		return err
	}
	return c.validateJobsAndBackups()
}

func (c Config) validateJobsAndBackups() error {
	if c.JobsPollInterval < 0 {
		return fmt.Errorf("jobs poll interval must not be negative")
	}
	if c.ScimToken != "" && len(c.ScimToken) < 8 {
		return fmt.Errorf("SCIM token must be at least 8 characters")
	}
	if c.BackupDir == "" {
		return nil
	}
	if c.BackupInterval <= 0 {
		return fmt.Errorf("backup interval must be positive")
	}
	if c.BackupRetention < 1 {
		return fmt.Errorf("backup retention must be at least 1")
	}
	return nil
}

func (c Config) validateAuth() error {
	if c.AuthRateLimit < 0 {
		return fmt.Errorf("auth rate limit must not be negative")
	}
	if c.OIDCIssuer != "" {
		if !strings.HasPrefix(c.OIDCIssuer, "http://") && !strings.HasPrefix(c.OIDCIssuer, "https://") {
			return fmt.Errorf("OIDC issuer must start with http:// or https://")
		}
		if strings.TrimSpace(c.OIDCClientID) == "" {
			return fmt.Errorf("OIDC client id must not be empty when issuer is set")
		}
	}
	if c.OIDCRedirectURL != "" &&
		!strings.HasPrefix(c.OIDCRedirectURL, "http://") && !strings.HasPrefix(c.OIDCRedirectURL, "https://") {
		return fmt.Errorf("OIDC redirect URL must start with http:// or https://")
	}
	if (c.SAMLKeyFile == "") != (c.SAMLCertFile == "") {
		return fmt.Errorf("SAML SP key file and certificate file must both be set")
	}
	return nil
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
	switch c.PluginSignaturePolicy {
	case "", "optional":
	case "require":
		if strings.TrimSpace(c.PluginTrustedKeys) == "" {
			return fmt.Errorf("plugin trusted keys must be set when signature policy is require")
		}
	default:
		return fmt.Errorf("unsupported plugin signature policy %q (want optional or require)", c.PluginSignaturePolicy)
	}
	return nil
}

func (c Config) validateDatabase() error {
	if c.DBMaxOpenConns < 0 || c.DBMaxIdleConns < 0 || c.DBConnMaxLifetime < 0 || c.DBConnMaxIdleTime < 0 {
		return fmt.Errorf("database pool options must not be negative")
	}
	if c.DBMaxOpenConns > 0 && c.DBMaxIdleConns > c.DBMaxOpenConns {
		return fmt.Errorf("database max idle connections must not exceed max open connections")
	}
	if c.DBConnMaxIdleTime > 0 && c.DBConnMaxLifetime > 0 && c.DBConnMaxIdleTime > c.DBConnMaxLifetime {
		return fmt.Errorf("database connection max idle time must not exceed max lifetime")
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
