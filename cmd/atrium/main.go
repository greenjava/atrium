// Command atrium runs the Atrium LMS server and administrative tasks.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jwaechter/atrium/internal/app"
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
	case "version", "--version", "-v":
		fmt.Println("atrium", version.Version)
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
  atrium version                 print the version

Environment:
  ATRIUM_ADDR                 listen address (default :8080)
  ATRIUM_DB_DRIVER            sqlite or postgres (default sqlite)
  ATRIUM_DB_DSN               database path or DSN (default atrium.db)
  ATRIUM_BCRYPT_COST          bcrypt cost (default 12)
  ATRIUM_SESSION_TTL_HOURS    session lifetime in hours (default 720)
  ATRIUM_COOKIE_SECURE        true to set Secure on session cookies
  ATRIUM_LOG_LEVEL            debug, info, warn or error
  ATRIUM_PLUGINS_DIR          plugin directory (default plugins)
  ATRIUM_PLUGIN_DATA_DIR      plugin storage root (default plugin-data)
  ATRIUM_PLUGIN_TIMEOUT_MS    timeout per plugin call (default 3000)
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

func pluginsCommand(args []string) error {
	if len(args) == 0 || args[0] != "list" {
		return fmt.Errorf("usage: atrium plugins list")
	}
	cfg, logger, err := loadConfig()
	if err != nil {
		return err
	}
	runtime, err := plugin.Load(context.Background(), plugin.Options{
		Dir:     cfg.PluginsDir,
		DataDir: cfg.PluginDataDir,
		Timeout: cfg.PluginTimeout,
		Logger:  logger,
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
