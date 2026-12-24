package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jwaechter/atrium/internal/app"
	"github.com/jwaechter/atrium/internal/platform/config"
	"github.com/jwaechter/atrium/internal/platform/version"
)

const defaultDesktopAddr = "127.0.0.1:8080"

type desktop struct {
	dataDir            string
	logPath            string
	url                string
	publicURL          string
	openBrowserOnStart bool

	logger      *slog.Logger
	logFile     *os.File
	application *app.App
	server      *http.Server
	listener    net.Listener
	cancel      context.CancelFunc
	startErr    error
	stopOnce    sync.Once
	done        chan struct{}
}

func newDesktop(openBrowserOnStart bool) *desktop {
	d := &desktop{
		openBrowserOnStart: openBrowserOnStart,
		done:               make(chan struct{}),
	}
	if err := d.start(); err != nil {
		d.startErr = err
		if d.logger != nil {
			d.logger.Error("desktop failed to start", "error", err)
		}
		if d.logFile != nil {
			_, _ = fmt.Fprintln(d.logFile, "desktop failed to start:", err)
		}
	}
	return d
}

func (d *desktop) start() error {
	dataDir, err := desktopDataDir()
	if err != nil {
		return fmt.Errorf("resolve desktop data directory: %w", err)
	}
	d.dataDir = dataDir
	d.logPath = filepath.Join(dataDir, "atrium.log")
	if err := prepareDesktopDataDir(dataDir); err != nil {
		return fmt.Errorf("prepare desktop data directory: %w", err)
	}
	logFile, err := os.OpenFile(d.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	d.logFile = logFile

	applyDesktopEnvironment(dataDir)
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: cfg.LogLevel}))
	d.logger = logger

	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		cancel()
		return fmt.Errorf("listen on %s: %w", cfg.Addr, err)
	}
	d.listener = listener
	d.url = serverURL(listener.Addr().String())
	if strings.TrimSpace(os.Getenv("ATRIUM_PUBLIC_URL")) == "" {
		cfg.PublicURL = d.url
	}
	d.publicURL = cfg.PublicURL
	logger.Info("starting Atrium desktop", "version", version.Version, "data_dir", dataDir, "url", d.url)

	application, err := app.New(ctx, cfg, logger)
	if err != nil {
		cancel()
		if closeErr := listener.Close(); closeErr != nil {
			logger.Warn("close listener after application failure", "error", closeErr)
		}
		return fmt.Errorf("start application: %w", err)
	}
	d.application = application
	d.server = app.NewHTTPServer(listener.Addr().String(), application.Handler)
	go func() {
		if err := d.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server stopped", "error", err)
		}
	}()
	logger.Info("atrium listening", "url", d.url, "driver", cfg.DBDriver, "version", version.Version)
	return nil
}

func (d *desktop) stop() {
	d.stopOnce.Do(func() {
		if d.cancel != nil {
			d.cancel()
		}
		if d.server != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := d.server.Shutdown(ctx); err != nil {
				d.logError("shutdown http server", err)
			}
			cancel()
		}
		if d.application != nil {
			if err := d.application.Close(); err != nil {
				d.logError("close application", err)
			}
		}
		if d.logger != nil {
			d.logger.Info("atrium desktop stopped")
		}
		if d.logFile != nil {
			_ = d.logFile.Close()
			d.logFile = nil
		}
		close(d.done)
	})
}

func (d *desktop) logError(message string, err error) {
	if d.logger != nil {
		d.logger.Error(message, "error", err)
	}
}

func (d *desktop) openTarget(target string) {
	if target == "" {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// #nosec G204 -- fixed OS opener with a local URL/path chosen by the tray.
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		// #nosec G204 -- fixed OS opener with a local URL/path chosen by the tray.
		cmd = exec.Command("open", target)
	case "linux", "freebsd", "openbsd", "netbsd":
		// #nosec G204 -- fixed OS opener with a local URL/path chosen by the tray.
		cmd = exec.Command("xdg-open", target)
	default:
		d.logError("open target", fmt.Errorf("no URL opener for %s", runtime.GOOS))
		return
	}
	if err := cmd.Start(); err != nil {
		d.logError("open target", fmt.Errorf("%s: %w", target, err))
		return
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			d.logError("open target", fmt.Errorf("%s: %w", target, err))
		}
	}()
}

func desktopDataDir() (string, error) {
	if override := strings.TrimSpace(os.Getenv("ATRIUM_DESKTOP_DATA_DIR")); override != "" {
		return filepath.Abs(override)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "windows":
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "Atrium"), nil
		}
		return filepath.Join(home, "AppData", "Local", "Atrium"), nil
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Atrium"), nil
	default:
		if dataHome := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dataHome != "" {
			return filepath.Join(dataHome, "atrium"), nil
		}
		return filepath.Join(home, ".local", "share", "atrium"), nil
	}
}

func desktopEnvironment(dataDir string) map[string]string {
	return map[string]string{
		"ATRIUM_ADDR":            defaultDesktopAddr,
		"ATRIUM_DB_DSN":          filepath.Join(dataDir, "atrium.db"),
		"ATRIUM_FILES_DIR":       filepath.Join(dataDir, "data", "files"),
		"ATRIUM_PLUGINS_DIR":     filepath.Join(dataDir, "plugins"),
		"ATRIUM_PLUGIN_DATA_DIR": filepath.Join(dataDir, "plugin-data"),
		"ATRIUM_BACKUP_DIR":      filepath.Join(dataDir, "backups"),
	}
}

func applyDesktopEnvironment(dataDir string) {
	for key, value := range desktopEnvironment(dataDir) {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			_ = os.Setenv(key, value)
		}
	}
}

func prepareDesktopDataDir(dataDir string) error {
	for _, dir := range []string{
		dataDir,
		filepath.Join(dataDir, "data", "files"),
		filepath.Join(dataDir, "plugins"),
		filepath.Join(dataDir, "plugin-data"),
		filepath.Join(dataDir, "backups"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func serverURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
