// Command atrium runs the Atrium LMS server and administrative tasks.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jwaechter/atrium/internal/app"
	platformbackup "github.com/jwaechter/atrium/internal/platform/backup"
	"github.com/jwaechter/atrium/internal/platform/config"
	"github.com/jwaechter/atrium/internal/platform/plugin"
	"github.com/jwaechter/atrium/internal/platform/version"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	command := "serve"
	if len(args) > 0 {
		command = args[0]
		args = args[1:]
	}
	switch command {
	case "serve":
		return serve(args)
	case "migrate":
		return migrate(args)
	case "create-admin":
		return createAdmin(args)
	case "plugins":
		return pluginsCommand(args)
	case "backup":
		return backupCommand(args)
	case "jobs":
		return jobsCommand(args)
	case "version", "--version", "-v":
		fmt.Print(version.Info())
		return nil
	case "help", "--help", "-h":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("unknown command %q", command)
	}
}

func usage() {
	fmt.Printf(`Atrium LMS %s

Usage:
  atrium [serve]                 start the HTTP server
  atrium migrate                 apply database migrations and exit
  atrium create-admin [flags]    create or promote an organization owner
  atrium plugins list            list discovered WebAssembly plugins
  atrium plugins keygen -key-id ID -output FILE
                                 generate an Ed25519 plugin signing key
  atrium plugins sign -dir DIR -key FILE
                                 write plugin.sig for a plugin directory
  atrium backup create [-output FILE]
  atrium backup inspect FILE
  atrium backup restore FILE
  atrium jobs run-due            run due background jobs once
  atrium jobs list               list schedules and recent job runs
  atrium version                 print version, commit and build date

Environment:
  ATRIUM_ADDR                 listen address (default :8080)
  ATRIUM_DB_DRIVER            sqlite or postgres (default sqlite)
  ATRIUM_DB_DSN               database path or DSN (default atrium.db)
  ATRIUM_DB_MAX_OPEN_CONNS    database connection pool max open (default 25)
  ATRIUM_DB_MAX_IDLE_CONNS    database connection pool max idle (default 5)
  ATRIUM_DB_CONN_MAX_LIFETIME_MINUTES connection max lifetime (default 30)
  ATRIUM_DB_CONN_MAX_IDLE_TIME_MINUTES connection max idle time (default 5)
  ATRIUM_BCRYPT_COST          bcrypt cost (default 12)
  ATRIUM_SESSION_TTL_HOURS    session lifetime in hours (default 720)
  ATRIUM_COOKIE_SECURE        true to set Secure on session cookies
  ATRIUM_LOG_LEVEL            debug, info, warn or error
  ATRIUM_PLUGINS_DIR          plugin directory (default plugins)
  ATRIUM_PLUGIN_DATA_DIR      plugin storage root (default plugin-data)
  ATRIUM_PLUGIN_TIMEOUT_MS    timeout per plugin call (default 3000)
  ATRIUM_PLUGIN_TRUSTED_KEYS  comma-separated key_id=base64 Ed25519 public keys
  ATRIUM_PLUGIN_SIGNATURE_POLICY optional or require (default optional)
  ATRIUM_FILES_DIR            local upload directory (default data/files)
  ATRIUM_FILES_DRIVER         local or s3 (default local)
  ATRIUM_S3_BUCKET            S3 bucket (required when driver is s3)
  ATRIUM_S3_REGION            S3 region (default us-east-1)
  ATRIUM_S3_ENDPOINT          custom S3 endpoint (MinIO, R2, etc.)
  ATRIUM_S3_PREFIX            S3 object key prefix (default atrium)
  ATRIUM_S3_ACCESS_KEY_ID     S3 access key id (optional)
  ATRIUM_S3_SECRET_ACCESS_KEY S3 secret access key (optional)
  ATRIUM_S3_PATH_STYLE        true for path-style S3 endpoints
  ATRIUM_IMAGE_MAX_DIMENSION  resized image max dimension (default 1600)
  ATRIUM_IMAGE_THUMBNAIL_DIMENSION thumbnail max dimension (default 320)
  ATRIUM_SMTP_HOST            SMTP host (empty logs emails to stderr)
  ATRIUM_SMTP_PORT            SMTP port (default 587)
  ATRIUM_SMTP_USERNAME        SMTP username (optional)
  ATRIUM_SMTP_PASSWORD        SMTP password (optional)
  ATRIUM_SMTP_FROM            sender address (default no-reply@localhost)
  ATRIUM_PUBLIC_URL           public base URL for email links (default http://localhost:8080)
  ATRIUM_OIDC_ISSUER          OpenID Connect issuer URL (enables SSO)
  ATRIUM_OIDC_CLIENT_ID       OIDC client ID
  ATRIUM_OIDC_CLIENT_SECRET   OIDC client secret
  ATRIUM_OIDC_REDIRECT_URL    OIDC redirect URI (optional)
  ATRIUM_OIDC_LABEL           SSO button label (default SSO)
  ATRIUM_AUTH_RATE_LIMIT_PER_MINUTE per-IP auth mutation limit (default 60)
  ATRIUM_TRUST_PROXY          true to trust X-Forwarded-For for rate limiting
  ATRIUM_BACKUP_DIR           automatic backup directory (default backups; empty disables)
  ATRIUM_BACKUP_INTERVAL_HOURS backup interval in hours (default 24)
  ATRIUM_BACKUP_RETENTION     automatic backups to keep (default 7)
  ATRIUM_JOBS_POLL_SECONDS    background job poll interval (default 60; 0 disables)
  ATRIUM_SCIM_TOKEN           bearer token enabling SCIM 2.0 provisioning (empty disables)
  ATRIUM_SAML_IDP_METADATA    SAML IdP metadata URL or file path (enables SAML SSO)
  ATRIUM_SAML_SP_KEY_FILE     SAML SP private key PEM file (optional)
  ATRIUM_SAML_SP_CERT_FILE    SAML SP certificate PEM file (optional)
  ATRIUM_SAML_LABEL           SAML button label (default SAML)
`, version.Version)
}

func loadConfig() (config.Config, *slog.Logger, error) {
	cfg, err := config.Load()
	if err != nil {
		return config.Config{}, nil, err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	return cfg, logger, nil
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "", "listen address (overrides ATRIUM_ADDR)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	if *addr != "" {
		cfg.Addr = *addr
		if err := cfg.Validate(); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application, err := app.New(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer func() { _ = application.Close() }()

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           application.Handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("atrium listening", "addr", cfg.Addr, "driver", cfg.DBDriver, "version", version.Version)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	}
}

func migrate(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("migrate takes no arguments")
	}
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	application, err := app.New(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	if err := application.Close(); err != nil {
		return err
	}
	fmt.Println("migrations applied")
	return nil
}

func createAdmin(args []string) error {
	fs := flag.NewFlagSet("create-admin", flag.ContinueOnError)
	email := fs.String("email", "", "admin email")
	password := fs.String("password", "", "admin password (minimum 8 characters)")
	name := fs.String("name", "", "display name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *email == "" || *password == "" || *name == "" {
		return fmt.Errorf("create-admin requires -email, -password and -name")
	}
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	application, err := app.New(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer func() { _ = application.Close() }()
	if err := application.CreateAdmin(context.Background(), *email, *password, *name); err != nil {
		return err
	}
	fmt.Printf("admin ready: %s\n", *email)
	return nil
}

func backupCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: atrium backup <create|inspect|restore>")
	}
	switch args[0] {
	case "create":
		return backupCreate(args[1:])
	case "inspect":
		return backupInspect(args[1:])
	case "restore":
		return backupRestore(args[1:])
	default:
		return fmt.Errorf("unknown backup subcommand %q", args[0])
	}
}

func backupCreate(args []string) error {
	fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
	output := fs.String("output", "", "output archive path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	cfg.JobsPollInterval = 0
	application, err := app.New(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer func() { _ = application.Close() }()
	if *output == "" {
		*output = "atrium-backup-" + time.Now().UTC().Format("20060102-150405") + ".atrium-backup"
	}
	file, err := os.OpenFile(*output, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create backup file: %w", err)
	}
	manifest, backupErr := application.Backup(context.Background(), file)
	closeErr := file.Close()
	if backupErr != nil {
		_ = os.Remove(*output)
		return backupErr
	}
	if closeErr != nil {
		return fmt.Errorf("close backup file: %w", closeErr)
	}
	fmt.Printf("backup written: %s (%d tables, %d files)\n", *output, len(manifest.Tables), len(manifest.Files))
	return nil
}

func backupInspect(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: atrium backup inspect FILE")
	}
	file, err := os.Open(args[0]) //nolint:gosec // path is supplied on the command line
	if err != nil {
		return fmt.Errorf("open backup: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat backup: %w", err)
	}
	manifest, err := platformbackup.Inspect(file, info.Size())
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(out))
	return nil
}

func backupRestore(args []string) error {
	fs := flag.NewFlagSet("backup restore", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: atrium backup restore FILE")
	}
	archivePath := fs.Arg(0)
	archive, err := os.Open(archivePath) //nolint:gosec // path is supplied on the command line
	if err != nil {
		return fmt.Errorf("open backup: %w", err)
	}
	defer func() { _ = archive.Close() }()
	info, err := archive.Stat()
	if err != nil {
		return fmt.Errorf("stat backup: %w", err)
	}
	if _, err := platformbackup.Inspect(archive, info.Size()); err != nil {
		return err
	}
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	cfg.JobsPollInterval = 0
	application, err := app.New(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer func() { _ = application.Close() }()

	prePath := archivePath + ".pre-restore-" + time.Now().UTC().Format("20060102-150405") + ".atrium-backup"
	preFile, err := os.OpenFile(prePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // path is derived from the operator-supplied archive path
	if err != nil {
		return fmt.Errorf("create pre-restore backup: %w", err)
	}
	preManifest, backupErr := application.Backup(context.Background(), preFile)
	closeErr := preFile.Close()
	if backupErr != nil {
		_ = os.Remove(prePath)
		return fmt.Errorf("pre-restore backup: %w", backupErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close pre-restore backup: %w", closeErr)
	}
	fmt.Printf("pre-restore backup written: %s (%d tables, %d files)\n", prePath, len(preManifest.Tables), len(preManifest.Files))
	manifest, err := application.RestoreBackup(context.Background(), archive, info.Size())
	if err != nil {
		return err
	}
	fmt.Printf("backup restored: %s (%d tables, %d files)\n", archivePath, len(manifest.Tables), len(manifest.Files))
	return nil
}

func jobsCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: atrium jobs <run-due|list>")
	}
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	cfg.JobsPollInterval = 0
	application, err := app.New(context.Background(), cfg, logger)
	if err != nil {
		return err
	}
	defer func() { _ = application.Close() }()
	switch args[0] {
	case "run-due":
		processed, err := application.Jobs.RunDue(context.Background())
		if err != nil {
			return err
		}
		fmt.Printf("jobs processed: %d\n", processed)
		return nil
	case "list":
		schedules, err := application.Jobs.ListSchedules(context.Background())
		if err != nil {
			return err
		}
		runs, err := application.Jobs.ListRuns(context.Background(), 50)
		if err != nil {
			return err
		}
		out, err := json.MarshalIndent(map[string]any{"schedules": schedules, "runs": runs}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	default:
		return fmt.Errorf("unknown jobs subcommand %q", args[0])
	}
}

func pluginsCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: atrium plugins <list|keygen|sign>")
	}
	switch args[0] {
	case "list":
		if len(args) > 1 {
			return fmt.Errorf("plugins list takes no arguments")
		}
		return pluginsList()
	case "keygen":
		return pluginsKeygen(args[1:])
	case "sign":
		return pluginsSign(args[1:])
	default:
		return fmt.Errorf("unknown plugins subcommand %q", args[0])
	}
}

func pluginsList() error {
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	runtime, err := plugin.Load(context.Background(), plugin.Options{
		Dir:              cfg.PluginsDir,
		DataDir:          cfg.PluginDataDir,
		Timeout:          cfg.PluginTimeout,
		Logger:           logger,
		TrustedKeys:      cfg.PluginTrustedKeys,
		RequireSignature: cfg.PluginSignaturePolicy == "require",
	})
	if err != nil {
		return err
	}
	defer func() { _ = runtime.Close(context.Background()) }()
	out, err := json.MarshalIndent(runtime.List(), "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(out))
	return nil
}

func pluginsKeygen(args []string) error {
	fs := flag.NewFlagSet("plugins keygen", flag.ContinueOnError)
	keyID := fs.String("key-id", "", "signing key id")
	output := fs.String("output", "", "private key output file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *keyID == "" || *output == "" {
		return fmt.Errorf("plugins keygen requires -key-id and -output")
	}
	if err := plugin.ValidateKeyID(*keyID); err != nil {
		return err
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate Ed25519 key: %w", err)
	}
	if err := plugin.WritePrivateKeyFile(*output, *keyID, privateKey); err != nil {
		return err
	}
	fmt.Printf("private key saved to %s (keep it secret; file mode 0600)\n", *output)
	fmt.Printf("ATRIUM_PLUGIN_TRUSTED_KEYS=%s=%s\n", *keyID, plugin.PublicKeyString(publicKey))
	return nil
}

func pluginsSign(args []string) error {
	fs := flag.NewFlagSet("plugins sign", flag.ContinueOnError)
	dir := fs.String("dir", "", "plugin directory")
	keyPath := fs.String("key", "", "private key file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *keyPath == "" {
		return fmt.Errorf("plugins sign requires -dir and -key")
	}
	keyID, privateKey, err := plugin.ReadPrivateKeyFile(*keyPath)
	if err != nil {
		return err
	}
	if _, err := plugin.LoadManifest(*dir); err != nil {
		return fmt.Errorf("validate plugin manifest: %w", err)
	}
	sig, err := plugin.SignBundle(*dir, keyID, privateKey)
	if err != nil {
		return err
	}
	fmt.Printf("signed %s with key %s (%d files -> %s)\n", *dir, sig.KeyID, len(sig.Files),
		filepath.Join(*dir, plugin.SignatureFileName))
	return nil
}
