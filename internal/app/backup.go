package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jwaechter/atrium/internal/modules/jobs"
	"github.com/jwaechter/atrium/internal/modules/orgs"
	platformaudit "github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/backup"
)

const backupFilePrefix = "atrium-backup-"
const backupFileSuffix = ".atrium-backup"

// Backup writes a complete instance backup archive to w.
func (a *App) Backup(ctx context.Context, w io.Writer) (backup.Manifest, error) {
	fileKeys, err := a.backupFileKeys(ctx)
	if err != nil {
		return backup.Manifest{}, err
	}
	return backup.Create(ctx, w, backup.CreateOptions{
		DB:       a.DB,
		Store:    a.fileStore,
		FileKeys: fileKeys,
	})
}

func (a *App) backupFileKeys(ctx context.Context) ([]string, error) {
	courseKeys, err := a.coursesSvc.BackupFileKeys(ctx)
	if err != nil {
		return nil, err
	}
	assignmentKeys, err := a.assignmentsSvc.BackupFileKeys(ctx)
	if err != nil {
		return nil, err
	}
	scormKeys, err := a.scormSvc.BackupFileKeys(ctx)
	if err != nil {
		return nil, err
	}
	fileKeys, err := a.filesSvc.BackupFileKeys(ctx)
	if err != nil {
		return nil, err
	}
	questionKeys, err := a.quizzesSvc.BackupFileKeys(ctx)
	if err != nil {
		return nil, err
	}
	return append(append(append(append(courseKeys, assignmentKeys...), scormKeys...), fileKeys...), questionKeys...), nil
}

// CreateBackup implements the backup module Creator contract and records an
// audit event for the download.
func (a *App) CreateBackup(ctx context.Context, orgID, actorID string, w io.Writer) error {
	manifest, err := a.Backup(ctx, w)
	if err != nil {
		return err
	}
	_ = a.auditSvc.Record(ctx, platformaudit.Event{
		OrgID: orgID, ActorID: actorID, Action: "backup.created",
		TargetType: "backup", TargetID: manifest.CreatedAt,
		Metadata: map[string]any{"files": len(manifest.Files), "tables": len(manifest.Tables)},
	})
	return nil
}

// RestoreBackup validates and applies a backup archive to the running
// database and file store. Callers should create a pre-restore backup first.
func (a *App) RestoreBackup(ctx context.Context, r io.ReaderAt, size int64) (backup.Manifest, error) {
	manifest, err := backup.Restore(ctx, r, size, backup.RestoreOptions{DB: a.DB, Store: a.fileStore})
	if err != nil {
		return backup.Manifest{}, err
	}
	_ = a.auditSvc.Record(ctx, platformaudit.Event{
		OrgID: orgs.DefaultOrgID, Action: "backup.restored",
		TargetType: "backup", TargetID: manifest.CreatedAt,
		Metadata: map[string]any{
			"files": len(manifest.Files), "tables": len(manifest.Tables), "source_version": manifest.AppVersion,
		},
	})
	return manifest, nil
}

func (a *App) configureJobs(ctx context.Context, jobsSvc *jobs.Service) error {
	handlers := []struct {
		jobType string
		handler jobs.JobHandler
	}{
		{"cleanup.identity", func(ctx context.Context, _ json.RawMessage) error {
			counts, err := a.identitySvc.CleanupExpired(ctx)
			if err != nil {
				return err
			}
			a.logger.Debug("expired identity records cleaned",
				"sessions", counts.Sessions, "password_resets", counts.PasswordResets, "mfa_challenges", counts.MFAChallenges)
			return nil
		}},
		{"cleanup.invitations", func(ctx context.Context, _ json.RawMessage) error {
			count, err := a.orgsSvc.CleanupExpiredInvitations(ctx)
			if err != nil {
				return err
			}
			if count > 0 {
				a.logger.Debug("expired invitations cleaned", "count", count)
			}
			return nil
		}},
		{"cleanup.jobs", func(ctx context.Context, _ json.RawMessage) error {
			_, err := jobsSvc.PruneRuns(ctx, 90*24*time.Hour)
			return err
		}},
		{"backup.auto", a.runAutoBackup},
		{"notifications.reminders", func(ctx context.Context, _ json.RawMessage) error {
			return a.sendDueReminders(ctx)
		}},
		{"webhooks.deliver", func(ctx context.Context, _ json.RawMessage) error {
			_, err := a.webhooksSvc.ProcessDue(ctx)
			return err
		}},
	}
	for _, entry := range handlers {
		if err := jobsSvc.Register(entry.jobType, entry.handler); err != nil {
			return fmt.Errorf("app: register job %q: %w", entry.jobType, err)
		}
	}
	schedules := []struct {
		jobType  string
		interval time.Duration
	}{
		{"cleanup.identity", time.Hour},
		{"cleanup.invitations", 24 * time.Hour},
		{"cleanup.jobs", 24 * time.Hour},
		{"notifications.reminders", time.Hour},
		{"webhooks.deliver", time.Minute},
	}
	if a.cfg.BackupDir != "" {
		schedules = append(schedules, struct {
			jobType  string
			interval time.Duration
		}{"backup.auto", a.cfg.BackupInterval})
	}
	for _, schedule := range schedules {
		if err := jobsSvc.EnsureSchedule(ctx, schedule.jobType, schedule.interval, true); err != nil {
			return fmt.Errorf("app: schedule job %q: %w", schedule.jobType, err)
		}
	}
	return nil
}

func (a *App) runAutoBackup(ctx context.Context, _ json.RawMessage) error {
	if a.cfg.BackupDir == "" {
		return nil
	}
	if err := os.MkdirAll(a.cfg.BackupDir, 0o750); err != nil {
		return fmt.Errorf("app: create backup directory: %w", err)
	}
	finalName := backupFilePrefix + time.Now().UTC().Format("20060102-150405") + backupFileSuffix
	finalPath := filepath.Join(a.cfg.BackupDir, finalName)
	tmp, err := os.CreateTemp(a.cfg.BackupDir, ".backup-*.tmp")
	if err != nil {
		return fmt.Errorf("app: create temporary backup: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("app: secure temporary backup: %w", err)
	}
	manifest, err := a.Backup(ctx, tmp)
	if err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("app: close temporary backup: %w", err)
	}
	if err := os.Rename(tmpName, finalPath); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("app: commit backup file: %w", err)
	}
	if err := pruneBackups(a.cfg.BackupDir, a.cfg.BackupRetention); err != nil {
		a.logger.Warn("prune old backups failed", "error", err)
	}
	_ = a.auditSvc.Record(ctx, platformaudit.Event{
		OrgID: orgs.DefaultOrgID, ActorID: "system", Action: "backup.created",
		TargetType: "backup", TargetID: finalName,
		Metadata: map[string]any{"files": len(manifest.Files), "tables": len(manifest.Tables)},
	})
	return nil
}

func pruneBackups(dir string, retention int) error {
	if retention < 1 {
		return errors.New("backup retention must be at least 1")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read backup directory: %w", err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, backupFilePrefix) && strings.HasSuffix(name, backupFileSuffix) {
			names = append(names, name)
		}
	}
	if len(names) <= retention {
		return nil
	}
	sort.Strings(names)
	for _, name := range names[:len(names)-retention] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove old backup %s: %w", name, err)
		}
	}
	return nil
}
