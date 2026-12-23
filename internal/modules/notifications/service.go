// Package notifications stores user notifications and delivers optional emails.
package notifications

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/mailer"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

// ErrNotFound is returned when a notification is missing for the caller.
var ErrNotFound = errors.New("notifications: not found")

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "notifications: validation failed" }

// Notification is a user notification.
type Notification struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	UserID    string `json:"user_id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Link      string `json:"link"`
	ReadAt    string `json:"read_at,omitempty"`
	CreatedAt string `json:"created_at"`
}

// Preferences are per-user notification settings.
type Preferences struct {
	EmailEnabled bool `json:"email_enabled"`
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "notifications",
		Version:      "0.1.0",
		Description:  "In-app notifications, email delivery and digests",
		Dependencies: []string{"identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	raw, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("notifications: read migration 0001: %v", err))
	}
	return []database.Migration{{Module: "notifications", Version: 1, Name: "init", SQL: string(raw)}}
}

// Service manages user notifications.
type Service struct {
	db     *database.DB
	users  directory.Users
	mail   mailer.Mailer
	audit  audit.Recorder
	logger *slog.Logger
	now    func() time.Time
}

// NewService returns a notifications service.
func NewService(db *database.DB, users directory.Users, mail mailer.Mailer, recorder audit.Recorder, logger *slog.Logger) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{db: db, users: users, mail: mail, audit: recorder, logger: logger, now: time.Now}
}

// Notify creates notifications for explicit recipients and sends emails when
// enabled. Duplicate dedupe keys per user are ignored.
func (s *Service) Notify(ctx context.Context, n notify.Notification, userIDs ...string) error {
	orgID := strings.TrimSpace(n.OrgID)
	if orgID == "" {
		orgID = "org_default"
	}
	kind := strings.TrimSpace(n.Type)
	title := strings.TrimSpace(n.Title)
	if kind == "" || title == "" {
		return errors.New("notifications: type and title are required")
	}
	kind = truncate(kind, 64)
	title = truncate(title, 200)
	body := truncate(strings.TrimSpace(n.Body), 2000)
	link := truncate(strings.TrimSpace(n.Link), 500)
	dedupe := truncate(strings.TrimSpace(n.DedupeKey), 200)
	now := s.now().UTC().Format(time.RFC3339Nano)

	seen := map[string]bool{}
	var created []string
	for _, userID := range userIDs {
		userID = strings.TrimSpace(userID)
		if userID == "" || seen[userID] {
			continue
		}
		seen[userID] = true
		res, err := s.db.ExecContext(ctx, s.db.Rebind(
			`INSERT INTO notifications (id, org_id, user_id, type, title, body, link, dedupe_key, read_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?) ON CONFLICT DO NOTHING`),
			idgen.New(), orgID, userID, kind, title, body, link, dedupe, now)
		if err != nil {
			return fmt.Errorf("notifications: insert: %w", err)
		}
		if count, _ := res.RowsAffected(); count > 0 {
			created = append(created, userID)
		}
	}
	if len(created) == 0 {
		return nil
	}
	s.sendEmails(ctx, created, title, body, link)
	return nil
}

func (s *Service) sendEmails(ctx context.Context, userIDs []string, title, body, link string) {
	if s.mail == nil {
		return
	}
	users, err := s.users.ByIDs(ctx, userIDs)
	if err != nil {
		s.logger.Warn("notification recipient lookup failed", "error", err)
		return
	}
	for _, userID := range userIDs {
		enabled, err := s.emailEnabled(ctx, userID)
		if err != nil {
			s.logger.Warn("notification preference lookup failed", "user_id", userID, "error", err)
			continue
		}
		if !enabled {
			continue
		}
		ref, ok := users[userID]
		if !ok || ref.Email == "" {
			continue
		}
		text := body
		if link != "" {
			text += "\n\nOpen Atrium: " + link
		}
		if err := s.mail.Send(ctx, mailer.Message{To: ref.Email, Subject: title, Text: text + "\n"}); err != nil {
			s.logger.Warn("notification email failed", "user_id", userID, "error", err)
		}
	}
}

func (s *Service) emailEnabled(ctx context.Context, userID string) (bool, error) {
	var enabled int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT email_enabled FROM notification_preferences WHERE user_id = ?`), userID).Scan(&enabled)
	if database.IsNoRows(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return enabled != 0, nil
}

// List returns recent notifications and the unread count for the caller.
func (s *Service) List(ctx context.Context, p auth.Principal, limit int) ([]Notification, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, org_id, user_id, type, title, body, link, read_at, created_at
		 FROM notifications WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`), p.UserID, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("notifications: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Notification, 0)
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.OrgID, &n.UserID, &n.Type, &n.Title, &n.Body, &n.Link, &n.ReadAt, &n.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("notifications: scan: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("notifications: iterate: %w", err)
	}
	unread, err := s.UnreadCount(ctx, p)
	if err != nil {
		return nil, 0, err
	}
	return out, unread, nil
}

// UnreadCount returns the caller's unread notification count.
func (s *Service) UnreadCount(ctx context.Context, p auth.Principal) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND read_at = ''`), p.UserID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("notifications: count unread: %w", err)
	}
	return count, nil
}

// MarkRead marks one notification as read.
func (s *Service) MarkRead(ctx context.Context, p auth.Principal, id string) error {
	now := s.now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, s.db.Rebind(
		`UPDATE notifications SET read_at = CASE WHEN read_at = '' THEN ? ELSE read_at END WHERE id = ? AND user_id = ?`),
		now, id, p.UserID)
	if err != nil {
		return fmt.Errorf("notifications: mark read: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkAllRead marks all notifications of the caller as read.
func (s *Service) MarkAllRead(ctx context.Context, p auth.Principal) (int64, error) {
	now := s.now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, s.db.Rebind(
		`UPDATE notifications SET read_at = ? WHERE user_id = ? AND read_at = ''`), now, p.UserID)
	if err != nil {
		return 0, fmt.Errorf("notifications: mark all read: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Delete removes one notification belonging to the caller.
func (s *Service) Delete(ctx context.Context, p auth.Principal, id string) error {
	res, err := s.db.ExecContext(ctx, s.db.Rebind(
		`DELETE FROM notifications WHERE id = ? AND user_id = ?`), id, p.UserID)
	if err != nil {
		return fmt.Errorf("notifications: delete: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetPreferences returns notification preferences for the caller.
func (s *Service) GetPreferences(ctx context.Context, p auth.Principal) (Preferences, error) {
	enabled, err := s.emailEnabled(ctx, p.UserID)
	if err != nil {
		return Preferences{}, fmt.Errorf("notifications: get preferences: %w", err)
	}
	return Preferences{EmailEnabled: enabled}, nil
}

// UpdatePreferences updates notification preferences for the caller.
func (s *Service) UpdatePreferences(ctx context.Context, p auth.Principal, prefs Preferences) (Preferences, error) {
	now := s.now().UTC().Format(time.RFC3339Nano)
	enabled := 0
	if prefs.EmailEnabled {
		enabled = 1
	}
	_, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO notification_preferences (user_id, email_enabled, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT (user_id) DO UPDATE SET email_enabled = excluded.email_enabled, updated_at = excluded.updated_at`),
		p.UserID, enabled, now)
	if err != nil {
		return Preferences{}, fmt.Errorf("notifications: update preferences: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "notification.preferences.updated",
		TargetType: "user", TargetID: p.UserID,
		Metadata: map[string]any{"email_enabled": prefs.EmailEnabled},
	})
	return prefs, nil
}

func truncate(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max])
}
