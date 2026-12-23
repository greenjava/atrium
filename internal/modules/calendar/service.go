// Package calendar manages course calendar events and deadline aggregation.
package calendar

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// Sentinel errors.
var (
	ErrForbidden     = errors.New("calendar: forbidden")
	ErrEventNotFound = errors.New("calendar: event not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct{ Fields map[string]string }

func (e *ValidationError) Error() string { return "calendar: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "calendar",
		Version:      "0.1.0",
		Description:  "Course calendar events and deadline aggregation",
		Dependencies: []string{"courses", "assignments", "quizzes", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	sql, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("calendar: read migration: %v", err))
	}
	return []database.Migration{{Module: "calendar", Version: 1, Name: "init", SQL: string(sql)}}
}

// Event is a calendar entry (manual event or read-only deadline source).
type Event struct {
	ID          string `json:"id"`
	Key         string `json:"key"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	StartsAt    string `json:"starts_at"`
	EndsAt      string `json:"ends_at"`
	Editable    bool   `json:"editable"`
}

// Input payloads.
type CreateInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	StartsAt    string `json:"starts_at"`
	EndsAt      string `json:"ends_at"`
}

type UpdateInput struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	StartsAt    *string `json:"starts_at"`
	EndsAt      *string `json:"ends_at"`
}

// SourceItem is an automatic deadline from assignments or quizzes.
type SourceItem struct {
	ID       string
	Type     string
	Title    string
	StartsAt string
}

// Source provides deadline items for a course.
type Source interface {
	CourseDeadlines(ctx context.Context, courseID string) ([]SourceItem, error)
}

// Service implements calendar operations.
type Service struct {
	db          *database.DB
	courses     courseaccess.Checker
	assignments Source
	quizzes     Source
	audit       audit.Recorder
	now         func() time.Time
}

// NewService returns a calendar service.
func NewService(db *database.DB, courses courseaccess.Checker, assignments, quizzes Source, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{db: db, courses: courses, assignments: assignments, quizzes: quizzes, audit: recorder, now: time.Now}
}

// ListEvents lists manual events and automatic deadlines of a course.
func (s *Service) ListEvents(ctx context.Context, p auth.Principal, courseID string) ([]Event, error) {
	if _, err := s.courses.CheckAccess(ctx, p, courseID); err != nil {
		return nil, err
	}
	manual, err := s.listManual(ctx, courseID)
	if err != nil {
		return nil, err
	}
	events := append([]Event{}, manual...)
	addSource := func(src Source, typ string) error {
		if src == nil {
			return nil
		}
		items, err := src.CourseDeadlines(ctx, courseID)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.StartsAt == "" {
				continue
			}
			events = append(events, Event{
				ID: item.ID, Key: typ + ":" + item.ID, Type: typ, Title: item.Title,
				StartsAt: item.StartsAt, Editable: false,
			})
		}
		return nil
	}
	if err := addSource(s.assignments, "assignment"); err != nil {
		return nil, err
	}
	if err := addSource(s.quizzes, "quiz"); err != nil {
		return nil, err
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].StartsAt != events[j].StartsAt {
			return events[i].StartsAt < events[j].StartsAt
		}
		return events[i].Key < events[j].Key
	})
	return events, nil
}

func (s *Service) listManual(ctx context.Context, courseID string) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, title, description, starts_at, ends_at FROM calendar_events WHERE course_id = ? ORDER BY starts_at, id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("calendar: list events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Event, 0)
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.Title, &e.Description, &e.StartsAt, &e.EndsAt); err != nil {
			return nil, fmt.Errorf("calendar: scan event: %w", err)
		}
		e.Type = "event"
		e.Key = "event:" + e.ID
		e.Editable = true
		out = append(out, e)
	}
	return out, rows.Err()
}

// CreateEvent creates a manual calendar event (manager only).
func (s *Service) CreateEvent(ctx context.Context, p auth.Principal, courseID string, in CreateInput) (Event, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Event{}, err
	}
	if !ref.CanManage {
		return Event{}, ErrForbidden
	}
	title, desc, starts, ends, fields := validateEvent(in.Title, in.Description, in.StartsAt, in.EndsAt, true)
	if len(fields) > 0 {
		return Event{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	id := idgen.New()
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO calendar_events (id, course_id, title, description, starts_at, ends_at, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		id, courseID, title, desc, starts, ends, p.UserID, now, now); err != nil {
		return Event{}, fmt.Errorf("calendar: insert event: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "calendar.event.created", TargetType: "calendar_event", TargetID: id, Metadata: map[string]any{"course_id": courseID, "title": title}})
	return Event{ID: id, Key: "event:" + id, Type: "event", Title: title, Description: desc, StartsAt: starts, EndsAt: ends, Editable: true}, nil
}

// UpdateEvent updates a manual calendar event (manager only).
func (s *Service) UpdateEvent(ctx context.Context, p auth.Principal, eventID string, in UpdateInput) (Event, error) {
	var courseID, title, desc, starts, ends string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT course_id, title, description, starts_at, ends_at FROM calendar_events WHERE id = ?`), eventID).
		Scan(&courseID, &title, &desc, &starts, &ends)
	if database.IsNoRows(err) {
		return Event{}, ErrEventNotFound
	}
	if err != nil {
		return Event{}, fmt.Errorf("calendar: get event: %w", err)
	}
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Event{}, ErrEventNotFound
		}
		return Event{}, err
	}
	if !ref.CanManage {
		return Event{}, ErrForbidden
	}
	if in.Title != nil {
		title = *in.Title
	}
	if in.Description != nil {
		desc = *in.Description
	}
	if in.StartsAt != nil {
		starts = *in.StartsAt
	}
	if in.EndsAt != nil {
		ends = *in.EndsAt
	}
	title, desc, starts, ends, fields := validateEvent(title, desc, starts, ends, false)
	if len(fields) > 0 {
		return Event{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`UPDATE calendar_events SET title = ?, description = ?, starts_at = ?, ends_at = ?, updated_at = ? WHERE id = ?`),
		title, desc, starts, ends, now, eventID); err != nil {
		return Event{}, fmt.Errorf("calendar: update event: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "calendar.event.updated", TargetType: "calendar_event", TargetID: eventID, Metadata: map[string]any{"course_id": courseID, "title": title}})
	return Event{ID: eventID, Key: "event:" + eventID, Type: "event", Title: title, Description: desc, StartsAt: starts, EndsAt: ends, Editable: true}, nil
}

// DeleteEvent deletes a manual calendar event (manager only).
func (s *Service) DeleteEvent(ctx context.Context, p auth.Principal, eventID string) error {
	var courseID, title string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT course_id, title FROM calendar_events WHERE id = ?`), eventID).Scan(&courseID, &title)
	if database.IsNoRows(err) {
		return ErrEventNotFound
	}
	if err != nil {
		return fmt.Errorf("calendar: get event: %w", err)
	}
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return ErrEventNotFound
		}
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM calendar_events WHERE id = ?`), eventID); err != nil {
		return fmt.Errorf("calendar: delete event: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "calendar.event.deleted", TargetType: "calendar_event", TargetID: eventID, Metadata: map[string]any{"course_id": courseID, "title": title}})
	return nil
}

func validateEvent(rawTitle, rawDesc, rawStart, rawEnd string, requireStart bool) (string, string, string, string, map[string]string) {
	title := strings.TrimSpace(rawTitle)
	desc := strings.TrimSpace(rawDesc)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if utf8.RuneCountInString(desc) > 5000 {
		fields["description"] = "must be at most 5000 characters"
	}
	starts, err := normalizeTime(rawStart, requireStart)
	if err != nil {
		fields["starts_at"] = err.Error()
	}
	ends, err := normalizeTime(rawEnd, false)
	if err != nil {
		fields["ends_at"] = err.Error()
	} else if starts != "" && ends != "" && ends < starts {
		fields["ends_at"] = "must be after starts_at"
	}
	return title, desc, starts, ends, fields
}

func normalizeTime(raw string, required bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if required {
			return "", errors.New("is required")
		}
		return "", nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return "", errors.New("must be an RFC3339 date")
	}
	return parsed.UTC().Format(time.RFC3339), nil
}
