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
	t.Setenv("ATRIUM_DB_MAX_OPEN_CONNS", "")
	t.Setenv("ATRIUM_DB_MAX_IDLE_CONNS", "")
	t.Setenv("ATRIUM_DB_CONN_MAX_LIFETIME_MINUTES", "")
	t.Setenv("ATRIUM_DB_CONN_MAX_IDLE_TIME_MINUTES", "")
	t.Setenv("ATRIUM_BCRYPT_COST", "")
	t.Setenv("ATRIUM_SESSION_TTL_HOURS", "")
	t.Setenv("ATRIUM_COOKIE_SECURE", "")
	t.Setenv("ATRIUM_LOG_LEVEL", "")
	t.Setenv("ATRIUM_PLUGINS_DIR", "")
	t.Setenv("ATRIUM_PLUGIN_DATA_DIR", "")
	t.Setenv("ATRIUM_PLUGIN_TIMEOUT_MS", "")
	t.Setenv("ATRIUM_PLUGIN_TRUSTED_KEYS", "")
	t.Setenv("ATRIUM_PLUGIN_SIGNATURE_POLICY", "")
	t.Setenv("ATRIUM_FILES_DIR", "")
	t.Setenv("ATRIUM_AUTH_RATE_LIMIT_PER_MINUTE", "")
	t.Setenv("ATRIUM_TRUST_PROXY", "")
	t.Setenv("ATRIUM_OIDC_ISSUER", "")
	t.Setenv("ATRIUM_OIDC_CLIENT_ID", "")
	t.Setenv("ATRIUM_OIDC_CLIENT_SECRET", "")
	t.Setenv("ATRIUM_OIDC_REDIRECT_URL", "")
	t.Setenv("ATRIUM_OIDC_LABEL", "")
	t.Setenv("ATRIUM_BACKUP_DIR", "")
	t.Setenv("ATRIUM_BACKUP_INTERVAL_HOURS", "")
	t.Setenv("ATRIUM_BACKUP_RETENTION", "")
	t.Setenv("ATRIUM_JOBS_POLL_SECONDS", "")
	t.Setenv("ATRIUM_SCIM_TOKEN", "")
	t.Setenv("ATRIUM_SAML_IDP_METADATA", "")
	t.Setenv("ATRIUM_SAML_SP_KEY_FILE", "")
	t.Setenv("ATRIUM_SAML_SP_CERT_FILE", "")
	t.Setenv("ATRIUM_SAML_LABEL", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Addr != ":8080" || cfg.DBDriver != "sqlite" || cfg.DBDSN != "atrium.db" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.DBMaxOpenConns != 25 || cfg.DBMaxIdleConns != 5 ||
		cfg.DBConnMaxLifetime != 30*time.Minute || cfg.DBConnMaxIdleTime != 5*time.Minute {
		t.Fatalf("unexpected database pool defaults: %+v", cfg)
	}
	if cfg.BcryptCost != 12 || cfg.SessionTTL != 30*24*time.Hour || cfg.CookieSecure {
		t.Fatalf("unexpected security defaults: %+v", cfg)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("unexpected log level: %v", cfg.LogLevel)
	}
	if cfg.PluginsDir != "plugins" || cfg.PluginDataDir != "plugin-data" || cfg.PluginTimeout != 3*time.Second ||
		cfg.PluginTrustedKeys != "" || cfg.PluginSignaturePolicy != "optional" {
		t.Fatalf("unexpected plugin defaults: %+v", cfg)
	}
	if cfg.FilesDir != "data/files" {
		t.Fatalf("unexpected files default: %q", cfg.FilesDir)
	}
	if cfg.FilesDriver != "local" || cfg.ImageMaxDim != 1600 || cfg.ImageThumbDim != 320 {
		t.Fatalf("unexpected storage/image defaults: %+v", cfg)
	}
	if cfg.SMTPHost != "" || cfg.SMTPPort != 587 || cfg.SMTPFrom != "no-reply@localhost" ||
		cfg.PublicURL != "http://localhost:8080" {
		t.Fatalf("unexpected mail defaults: %+v", cfg)
	}
	if cfg.AuthRateLimit != 60 || cfg.TrustProxy || cfg.OIDCLabel != "SSO" || cfg.OIDCIssuer != "" {
		t.Fatalf("unexpected auth defaults: %+v", cfg)
	}
	if cfg.BackupDir != "backups" || cfg.BackupInterval != 24*time.Hour || cfg.BackupRetention != 7 ||
		cfg.JobsPollInterval != time.Minute || cfg.ScimToken != "" || cfg.SAMLIDPMetadata != "" ||
		cfg.SAMLLabel != "SAML" {
		t.Fatalf("unexpected jobs/backup defaults: %+v", cfg)
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("ATRIUM_ADDR", "127.0.0.1:9000")
	t.Setenv("ATRIUM_DB_DRIVER", "POSTGRES")
	t.Setenv("ATRIUM_DB_DSN", "postgres://localhost/atrium")
	t.Setenv("ATRIUM_DB_MAX_OPEN_CONNS", "12")
	t.Setenv("ATRIUM_DB_MAX_IDLE_CONNS", "3")
	t.Setenv("ATRIUM_DB_CONN_MAX_LIFETIME_MINUTES", "60")
	t.Setenv("ATRIUM_DB_CONN_MAX_IDLE_TIME_MINUTES", "10")
	t.Setenv("ATRIUM_BCRYPT_COST", "10")
	t.Setenv("ATRIUM_SESSION_TTL_HOURS", "12")
	t.Setenv("ATRIUM_COOKIE_SECURE", "true")
	t.Setenv("ATRIUM_LOG_LEVEL", "debug")
	t.Setenv("ATRIUM_PLUGINS_DIR", "/srv/atrium/plugins")
	t.Setenv("ATRIUM_PLUGIN_DATA_DIR", "/var/lib/atrium/plugin-data")
	t.Setenv("ATRIUM_PLUGIN_TIMEOUT_MS", "1500")
	t.Setenv("ATRIUM_PLUGIN_TRUSTED_KEYS", "release=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("ATRIUM_PLUGIN_SIGNATURE_POLICY", "require")
	t.Setenv("ATRIUM_FILES_DIR", "/var/lib/atrium/files")
	t.Setenv("ATRIUM_FILES_DRIVER", "s3")
	t.Setenv("ATRIUM_S3_BUCKET", "atrium-bucket")
	t.Setenv("ATRIUM_S3_REGION", "eu-west-3")
	t.Setenv("ATRIUM_S3_ENDPOINT", "http://minio:9000")
	t.Setenv("ATRIUM_S3_PREFIX", "lms")
	t.Setenv("ATRIUM_S3_ACCESS_KEY_ID", "key")
	t.Setenv("ATRIUM_S3_SECRET_ACCESS_KEY", "secret")
	t.Setenv("ATRIUM_S3_PATH_STYLE", "true")
	t.Setenv("ATRIUM_IMAGE_MAX_DIMENSION", "1200")
	t.Setenv("ATRIUM_IMAGE_THUMBNAIL_DIMENSION", "240")
	t.Setenv("ATRIUM_SMTP_HOST", "smtp.example.com")
	t.Setenv("ATRIUM_SMTP_PORT", "2525")
	t.Setenv("ATRIUM_SMTP_USERNAME", "mailer")
	t.Setenv("ATRIUM_SMTP_PASSWORD", "secret")
	t.Setenv("ATRIUM_SMTP_FROM", "atrium@example.com")
	t.Setenv("ATRIUM_PUBLIC_URL", "https://lms.example.com")
	t.Setenv("ATRIUM_AUTH_RATE_LIMIT_PER_MINUTE", "120")
	t.Setenv("ATRIUM_TRUST_PROXY", "true")
	t.Setenv("ATRIUM_OIDC_ISSUER", "https://idp.example.com")
	t.Setenv("ATRIUM_OIDC_CLIENT_ID", "atrium")
	t.Setenv("ATRIUM_OIDC_CLIENT_SECRET", "oidc-secret")
	t.Setenv("ATRIUM_OIDC_REDIRECT_URL", "https://lms.example.com/api/v1/auth/oidc/callback")
	t.Setenv("ATRIUM_OIDC_LABEL", "ENT")
	t.Setenv("ATRIUM_BACKUP_DIR", "/var/backups/atrium")
	t.Setenv("ATRIUM_BACKUP_INTERVAL_HOURS", "12")
	t.Setenv("ATRIUM_BACKUP_RETENTION", "14")
	t.Setenv("ATRIUM_JOBS_POLL_SECONDS", "30")
	t.Setenv("ATRIUM_SCIM_TOKEN", "scim-secret-token")
	t.Setenv("ATRIUM_SAML_IDP_METADATA", "https://idp.example.com/saml/metadata")
	t.Setenv("ATRIUM_SAML_SP_KEY_FILE", "/etc/atrium/saml.key")
	t.Setenv("ATRIUM_SAML_SP_CERT_FILE", "/etc/atrium/saml.crt")
	t.Setenv("ATRIUM_SAML_LABEL", "ENT SAML")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Addr != "127.0.0.1:9000" || cfg.DBDriver != "postgres" || cfg.DBDSN != "postgres://localhost/atrium" {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.DBMaxOpenConns != 12 || cfg.DBMaxIdleConns != 3 ||
		cfg.DBConnMaxLifetime != 60*time.Minute || cfg.DBConnMaxIdleTime != 10*time.Minute {
		t.Fatalf("unexpected database pool overrides: %+v", cfg)
	}
	if cfg.BcryptCost != 10 || cfg.SessionTTL != 12*time.Hour || !cfg.CookieSecure || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	if cfg.PluginsDir != "/srv/atrium/plugins" || cfg.PluginDataDir != "/var/lib/atrium/plugin-data" ||
		cfg.PluginTimeout != 1500*time.Millisecond ||
		cfg.PluginTrustedKeys != "release=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" ||
		cfg.PluginSignaturePolicy != "require" {
		t.Fatalf("unexpected plugin overrides: %+v", cfg)
	}
	if cfg.FilesDir != "/var/lib/atrium/files" {
		t.Fatalf("unexpected files override: %q", cfg.FilesDir)
	}
	if cfg.FilesDriver != "s3" || cfg.S3Bucket != "atrium-bucket" || cfg.S3Region != "eu-west-3" ||
		cfg.S3Endpoint != "http://minio:9000" || cfg.S3Prefix != "lms" || cfg.S3AccessKeyID != "key" ||
		cfg.S3SecretKey != "secret" || !cfg.S3PathStyle || cfg.ImageMaxDim != 1200 || cfg.ImageThumbDim != 240 {
		t.Fatalf("unexpected storage overrides: %+v", cfg)
	}
	if cfg.SMTPHost != "smtp.example.com" || cfg.SMTPPort != 2525 || cfg.SMTPUsername != "mailer" ||
		cfg.SMTPPassword != "secret" || cfg.SMTPFrom != "atrium@example.com" ||
		cfg.PublicURL != "https://lms.example.com" {
		t.Fatalf("unexpected mail overrides: %+v", cfg)
	}
	if cfg.AuthRateLimit != 120 || !cfg.TrustProxy || cfg.OIDCIssuer != "https://idp.example.com" ||
		cfg.OIDCClientID != "atrium" || cfg.OIDCClientSecret != "oidc-secret" ||
		cfg.OIDCRedirectURL != "https://lms.example.com/api/v1/auth/oidc/callback" || cfg.OIDCLabel != "ENT" {
		t.Fatalf("unexpected auth overrides: %+v", cfg)
	}
	if cfg.BackupDir != "/var/backups/atrium" || cfg.BackupInterval != 12*time.Hour ||
		cfg.BackupRetention != 14 || cfg.JobsPollInterval != 30*time.Second ||
		cfg.ScimToken != "scim-secret-token" {
		t.Fatalf("unexpected jobs/backup overrides: %+v", cfg)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name string
		key  string
		val  string
	}{
		{"bad cost", "ATRIUM_BCRYPT_COST", "abc"},
		{"bad max open conns", "ATRIUM_DB_MAX_OPEN_CONNS", "abc"},
		{"zero max open conns", "ATRIUM_DB_MAX_OPEN_CONNS", "0"},
		{"bad max idle conns", "ATRIUM_DB_MAX_IDLE_CONNS", "abc"},
		{"zero max idle conns", "ATRIUM_DB_MAX_IDLE_CONNS", "0"},
		{"idle exceeds open", "ATRIUM_DB_MAX_IDLE_CONNS", "26"},
		{"bad conn lifetime", "ATRIUM_DB_CONN_MAX_LIFETIME_MINUTES", "0"},
		{"bad conn idle time", "ATRIUM_DB_CONN_MAX_IDLE_TIME_MINUTES", "abc"},
		{"bad ttl", "ATRIUM_SESSION_TTL_HOURS", "abc"},
		{"bad secure", "ATRIUM_COOKIE_SECURE", "maybe"},
		{"bad level", "ATRIUM_LOG_LEVEL", "verbose"},
		{"bad driver", "ATRIUM_DB_DRIVER", "mysql"},
		{"low cost", "ATRIUM_BCRYPT_COST", "2"},
		{"bad plugin timeout", "ATRIUM_PLUGIN_TIMEOUT_MS", "abc"},
		{"zero plugin timeout", "ATRIUM_PLUGIN_TIMEOUT_MS", "0"},
		{"bad plugin signature policy", "ATRIUM_PLUGIN_SIGNATURE_POLICY", "strict"},
		{"require signatures without keys", "ATRIUM_PLUGIN_SIGNATURE_POLICY", "require"},
		{"bad files driver", "ATRIUM_FILES_DRIVER", "ftp"},
		{"s3 without bucket", "ATRIUM_FILES_DRIVER", "s3"},
		{"bad s3 path style", "ATRIUM_S3_PATH_STYLE", "maybe"},
		{"bad image max", "ATRIUM_IMAGE_MAX_DIMENSION", "10"},
		{"bad image thumb", "ATRIUM_IMAGE_THUMBNAIL_DIMENSION", "abc"},
		{"bad smtp port", "ATRIUM_SMTP_PORT", "0"},
		{"bad public url", "ATRIUM_PUBLIC_URL", "ftp://example.com"},
		{"bad rate limit", "ATRIUM_AUTH_RATE_LIMIT_PER_MINUTE", "abc"},
		{"negative rate limit", "ATRIUM_AUTH_RATE_LIMIT_PER_MINUTE", "-1"},
		{"bad trust proxy", "ATRIUM_TRUST_PROXY", "maybe"},
		{"bad oidc issuer", "ATRIUM_OIDC_ISSUER", "idp.example.com"},
		{"bad backup hours", "ATRIUM_BACKUP_INTERVAL_HOURS", "0"},
		{"bad backup retention", "ATRIUM_BACKUP_RETENTION", "0"},
		{"bad jobs poll", "ATRIUM_JOBS_POLL_SECONDS", "-1"},
		{"short scim token", "ATRIUM_SCIM_TOKEN", "short"},
		{"saml key without cert", "ATRIUM_SAML_SP_KEY_FILE", "/tmp/key.pem"},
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
		FilesDriver: "local", ImageMaxDim: 1600, ImageThumbDim: 320,
		SMTPPort: 587, SMTPFrom: "no-reply@localhost", PublicURL: "http://localhost:8080",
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
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, AuthRateLimit: -1},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, OIDCIssuer: "idp.example.com", OIDCClientID: "c"},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, OIDCIssuer: "https://idp.example.com"},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, OIDCRedirectURL: "ftp://callback"},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, JobsPollInterval: -time.Second},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, BackupDir: "backups", BackupInterval: 0, BackupRetention: 1},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, BackupDir: "backups", BackupInterval: time.Hour, BackupRetention: 0},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, ScimToken: "short"},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, SAMLKeyFile: "key.pem"},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, PluginSignaturePolicy: "strict"},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, PluginSignaturePolicy: "require"},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, DBMaxOpenConns: -1},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, DBMaxOpenConns: 5, DBMaxIdleConns: 6},
		{Addr: ":8080", DBDriver: "sqlite", DBDSN: "x.db", BcryptCost: 10, SessionTTL: time.Hour, PluginsDir: "p", PluginDataDir: "d", PluginTimeout: time.Second, DBConnMaxLifetime: time.Minute, DBConnMaxIdleTime: 2 * time.Minute},
	}
	for i, cfg := range invalid {
		if err := cfg.Validate(); err == nil {
			t.Errorf("case %d: expected validation error", i)
		}
	}
}
