// Package announcements manages course announcements.
package announcements

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

// Sentinel errors.
var (
	ErrForbidden = errors.New("announcements: forbidden")
	ErrNotFound  = errors.New("announcements: not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "announcements: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "announcements",
		Version:      "0.1.0",
		Description:  "Course announcements",
		Dependencies: []string{"courses", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	sql, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("announcements: read migration: %v", err))
	}
	return []database.Migration{{
		Module:  "announcements",
		Version: 1,
		Name:    "init",
		SQL:     string(sql),
	}}
}

// Announcement is a course announcement.
type Announcement struct {
	ID         string `json:"id"`
	CourseID   string `json:"course_id"`
	AuthorID   string `json:"author_id"`
	AuthorName string `json:"author_name"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// CreateInput is the payload for creating an announcement.
type CreateInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// UpdateInput is the payload for updating an announcement.
type UpdateInput struct {
	Title *string `json:"title"`
	Body  *string `json:"body"`
}

// Service implements announcement operations and authorization.
type Service struct {
	db       *database.DB
	repo     *repository
	courses  courseaccess.Checker
	users    directory.Users
	audit    audit.Recorder
	notifier notify.Notifier
	now      func() time.Time
}

// SetNotifier configures optional user notifications.
func (s *Service) SetNotifier(notifier notify.Notifier) {
	if notifier != nil {
		s.notifier = notifier
	}
}

// NewService returns an announcements service.
func NewService(db *database.DB, courses courseaccess.Checker, users directory.Users, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{
		db:      db,
		repo:    newRepository(db),
		courses: courses,
		users:   users,
		audit:   recorder,
		now:     time.Now,
	}
}

// List returns announcements for a course, newest first.
func (s *Service) List(ctx context.Context, p auth.Principal, courseID string) ([]Announcement, error) {
	if _, err := s.courses.CheckAccess(ctx, p, courseID); err != nil {
		return nil, err
	}
	items, err := s.repo.ListByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	return s.enrichAuthors(ctx, items), nil
}

// Create creates a course announcement.
func (s *Service) Create(ctx context.Context, p auth.Principal, courseID string, in CreateInput) (Announcement, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Announcement{}, err
	}
	if !ref.CanManage {
		return Announcement{}, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	body := strings.TrimSpace(in.Body)
	fields := map[string]string{}
	validate(title, body, fields)
	if len(fields) > 0 {
		return Announcement{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	a := Announcement{
		ID:         idgen.New(),
		CourseID:   courseID,
		AuthorID:   p.UserID,
		AuthorName: p.DisplayName,
		Title:      title,
		Body:       body,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.repo.Insert(ctx, a); err != nil {
		return Announcement{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "announcement.created",
		TargetType: "announcement", TargetID: a.ID,
		Metadata: map[string]any{"course_id": courseID, "title": a.Title},
	})
	if s.notifier != nil {
		_ = s.notifier.NotifyCourse(ctx, notify.Notification{
			OrgID: p.OrgID, Type: "announcement.created", Title: "New announcement: " + a.Title,
			Body: a.Body, Link: "/courses/" + courseID,
		}, courseID, p.UserID)
	}
	return a, nil
}

// Update updates an announcement.
func (s *Service) Update(ctx context.Context, p auth.Principal, announcementID string, in UpdateInput) (Announcement, error) {
	a, ref, err := s.announcementAccess(ctx, p, announcementID)
	if err != nil {
		return Announcement{}, err
	}
	if !ref.CanManage {
		return Announcement{}, ErrForbidden
	}
	title := a.Title
	body := a.Body
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Body != nil {
		body = strings.TrimSpace(*in.Body)
	}
	fields := map[string]string{}
	validate(title, body, fields)
	if len(fields) > 0 {
		return Announcement{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.Update(ctx, announcementID, title, body, now); err != nil {
		return Announcement{}, err
	}
	a.Title = title
	a.Body = body
	a.UpdatedAt = now
	a = s.enrichAuthors(ctx, []Announcement{a})[0]
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "announcement.updated",
		TargetType: "announcement", TargetID: announcementID,
		Metadata: map[string]any{"course_id": a.CourseID, "title": a.Title},
	})
	return a, nil
}

// Delete deletes an announcement.
func (s *Service) Delete(ctx context.Context, p auth.Principal, announcementID string) error {
	a, ref, err := s.announcementAccess(ctx, p, announcementID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if err := s.repo.Delete(ctx, announcementID); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "announcement.deleted",
		TargetType: "announcement", TargetID: announcementID,
		Metadata: map[string]any{"course_id": a.CourseID, "title": a.Title},
	})
	return nil
}

func (s *Service) announcementAccess(ctx context.Context, p auth.Principal, announcementID string) (Announcement, courseaccess.CourseRef, error) {
	a, err := s.repo.Get(ctx, announcementID)
	if err != nil {
		return Announcement{}, courseaccess.CourseRef{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, a.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Announcement{}, courseaccess.CourseRef{}, ErrNotFound
		}
		return Announcement{}, courseaccess.CourseRef{}, err
	}
	return a, ref, nil
}

func (s *Service) enrichAuthors(ctx context.Context, items []Announcement) []Announcement {
	ids := make([]string, 0, len(items))
	for _, a := range items {
		ids = append(ids, a.AuthorID)
	}
	users, err := s.users.ByIDs(ctx, ids)
	if err == nil {
		for i := range items {
			if u, ok := users[items[i].AuthorID]; ok {
				items[i].AuthorName = u.DisplayName
			}
		}
	}
	return items
}

func validate(title, body string, fields map[string]string) {
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if n := utf8.RuneCountInString(body); n < 1 || n > 20000 {
		fields["body"] = "must be between 1 and 20000 characters"
	}
}
