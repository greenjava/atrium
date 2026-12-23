// Package completion tracks course completion criteria and student completion.
package completion

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

// Sentinel errors.
var (
	ErrForbidden = errors.New("completion: forbidden")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "completion: validation failed" }

// Settings configures course completion criteria.
type Settings struct {
	Enabled            bool `json:"enabled"`
	RequireAssignments bool `json:"require_assignments"`
	RequireQuizzes     bool `json:"require_quizzes"`
	MinGradePercent    int  `json:"min_grade_percent"`
}

// StudentData is a student row supplied by the application adapter.
type StudentData struct {
	UserID          string
	Email           string
	DisplayName     string
	GradePercentage float64
}

// ProgressData is course progress supplied by the application adapter.
type ProgressData struct {
	CourseTitle          string
	Students             []StudentData
	AssignmentTotal      int
	AssignmentsSubmitted map[string]int
	QuizTotal            int
	QuizzesAttempted     map[string]int
	QuizzesPassed        map[string]int
}

// Source supplies cross-module completion data.
type Source interface {
	CourseProgress(ctx context.Context, p auth.Principal, courseID string) (ProgressData, error)
}

// StudentCompletion is one student's completion state.
type StudentCompletion struct {
	UserID               string  `json:"user_id"`
	Email                string  `json:"email"`
	DisplayName          string  `json:"display_name"`
	AssignmentsSubmitted int     `json:"assignments_submitted"`
	AssignmentTotal      int     `json:"assignment_total"`
	QuizzesAttempted     int     `json:"quizzes_attempted"`
	QuizzesPassed        int     `json:"quizzes_passed"`
	QuizTotal            int     `json:"quiz_total"`
	GradePercentage      float64 `json:"grade_percentage"`
	MeetsCriteria        bool    `json:"meets_criteria"`
	Complete             bool    `json:"complete"`
	CompletedAt          string  `json:"completed_at,omitempty"`
}

// Report is a course completion view.
type Report struct {
	CourseID       string              `json:"course_id"`
	CourseTitle    string              `json:"course_title"`
	Enabled        bool                `json:"enabled"`
	Settings       Settings            `json:"settings"`
	StudentCount   int                 `json:"student_count"`
	CompletedCount int                 `json:"completed_count"`
	Students       []StudentCompletion `json:"students"`
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "completion",
		Version:      "0.1.0",
		Description:  "Course completion criteria and student progress tracking",
		Dependencies: []string{"courses", "identity", "assignments", "quizzes", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	raw, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("completion: read migration 0001: %v", err))
	}
	return []database.Migration{{Module: "completion", Version: 1, Name: "init", SQL: string(raw)}}
}

// Service implements course completion operations.
type Service struct {
	db       *database.DB
	courses  courseaccess.Checker
	source   Source
	audit    audit.Recorder
	notifier notify.Notifier
	now      func() time.Time
}

// NewService returns a completion service.
func NewService(db *database.DB, courses courseaccess.Checker, source Source, recorder audit.Recorder, notifier notify.Notifier) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	if notifier == nil {
		notifier = notify.NopNotifier{}
	}
	return &Service{db: db, courses: courses, source: source, audit: recorder, notifier: notifier, now: time.Now}
}

// GetSettings returns completion settings (course manager only).
func (s *Service) GetSettings(ctx context.Context, p auth.Principal, courseID string) (Settings, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return Settings{}, ErrForbidden
		}
		return Settings{}, err
	}
	if !ref.CanManage {
		return Settings{}, ErrForbidden
	}
	return s.loadSettings(ctx, courseID)
}

// UpdateSettings updates completion criteria (course manager only).
func (s *Service) UpdateSettings(ctx context.Context, p auth.Principal, courseID string, in Settings) (Settings, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return Settings{}, ErrForbidden
		}
		return Settings{}, err
	}
	if !ref.CanManage {
		return Settings{}, ErrForbidden
	}
	fields := map[string]string{}
	if in.MinGradePercent < 0 || in.MinGradePercent > 100 {
		fields["min_grade_percent"] = "must be between 0 and 100"
	}
	if len(fields) > 0 {
		return Settings{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO course_completion_settings
		 (course_id, enabled, require_assignments, require_quizzes, min_grade_percent, updated_by, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (course_id) DO UPDATE SET
		   enabled = excluded.enabled,
		   require_assignments = excluded.require_assignments,
		   require_quizzes = excluded.require_quizzes,
		   min_grade_percent = excluded.min_grade_percent,
		   updated_by = excluded.updated_by,
		   updated_at = excluded.updated_at`),
		courseID, boolInt(in.Enabled), boolInt(in.RequireAssignments), boolInt(in.RequireQuizzes),
		in.MinGradePercent, p.UserID, now)
	if err != nil {
		return Settings{}, fmt.Errorf("completion: update settings: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "course.completion.settings.updated",
		TargetType: "course", TargetID: courseID,
		Metadata: map[string]any{
			"enabled": in.Enabled, "require_assignments": in.RequireAssignments,
			"require_quizzes": in.RequireQuizzes, "min_grade_percent": in.MinGradePercent,
		},
	})
	return in, nil
}

func (s *Service) loadSettings(ctx context.Context, courseID string) (Settings, error) {
	settings := Settings{Enabled: false, RequireAssignments: true, RequireQuizzes: true}
	var enabled, reqAssign, reqQuiz int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT enabled, require_assignments, require_quizzes, min_grade_percent
		 FROM course_completion_settings WHERE course_id = ?`), courseID).
		Scan(&enabled, &reqAssign, &reqQuiz, &settings.MinGradePercent)
	if database.IsNoRows(err) {
		return settings, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("completion: load settings: %w", err)
	}
	settings.Enabled = enabled != 0
	settings.RequireAssignments = reqAssign != 0
	settings.RequireQuizzes = reqQuiz != 0
	return settings, nil
}

// CourseCompletion computes course completion progress. Managers see all
// students; students see only their own row.
func (s *Service) CourseCompletion(ctx context.Context, p auth.Principal, courseID string) (Report, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return Report{}, ErrForbidden
		}
		return Report{}, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return Report{}, ErrForbidden
	}
	settings, err := s.loadSettings(ctx, courseID)
	if err != nil {
		return Report{}, err
	}
	data, err := s.source.CourseProgress(ctx, p, courseID)
	if err != nil {
		return Report{}, err
	}
	existing, err := s.existingCompletions(ctx, courseID)
	if err != nil {
		return Report{}, err
	}
	report := Report{
		CourseID: courseID, CourseTitle: data.CourseTitle, Enabled: settings.Enabled,
		Settings: settings, Students: make([]StudentCompletion, 0),
	}
	for _, student := range data.Students {
		if !ref.CanManage && student.UserID != p.UserID {
			continue
		}
		submitted := data.AssignmentsSubmitted[student.UserID]
		attempted := data.QuizzesAttempted[student.UserID]
		passed := data.QuizzesPassed[student.UserID]
		meets := meetsCriteria(settings, submitted, data.AssignmentTotal, passed, data.QuizTotal, student.GradePercentage)
		completedAt := existing[student.UserID]
		if settings.Enabled && meets && completedAt == "" {
			inserted, err := s.recordCompletion(ctx, courseID, student.UserID)
			if err != nil {
				return Report{}, err
			}
			if inserted {
				completedAt = s.now().UTC().Format(time.RFC3339Nano)
				_ = s.notifier.Notify(ctx, notify.Notification{
					OrgID: p.OrgID, Type: "course.completed", Title: "Course completed: " + data.CourseTitle,
					Body: "You have completed all requirements for this course.",
					Link: "/courses/" + courseID + "/completion",
				}, student.UserID)
			}
		}
		complete := completedAt != "" || (settings.Enabled && meets)
		if completedAt == "" && complete {
			completedAt = s.now().UTC().Format(time.RFC3339Nano)
		}
		report.Students = append(report.Students, StudentCompletion{
			UserID: student.UserID, Email: student.Email, DisplayName: student.DisplayName,
			AssignmentsSubmitted: submitted, AssignmentTotal: data.AssignmentTotal,
			QuizzesAttempted: attempted, QuizzesPassed: passed, QuizTotal: data.QuizTotal,
			GradePercentage: round2(student.GradePercentage), MeetsCriteria: meets,
			Complete: complete, CompletedAt: completedAt,
		})
		if complete {
			report.CompletedCount++
		}
	}
	report.StudentCount = len(report.Students)
	return report, nil
}

func meetsCriteria(settings Settings, submitted, assignmentTotal, passed, quizTotal int, gradePct float64) bool {
	if !settings.Enabled {
		return false
	}
	if settings.RequireAssignments && assignmentTotal > 0 && submitted < assignmentTotal {
		return false
	}
	if settings.RequireQuizzes && quizTotal > 0 && passed < quizTotal {
		return false
	}
	if settings.MinGradePercent > 0 && gradePct < float64(settings.MinGradePercent) {
		return false
	}
	return true
}

func (s *Service) existingCompletions(ctx context.Context, courseID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT user_id, completed_at FROM course_completions WHERE course_id = ?`), courseID)
	if err != nil {
		return nil, fmt.Errorf("completion: list completions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var userID, completedAt string
		if err := rows.Scan(&userID, &completedAt); err != nil {
			return nil, fmt.Errorf("completion: scan completion: %w", err)
		}
		out[userID] = completedAt
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("completion: iterate completions: %w", err)
	}
	return out, nil
}

func (s *Service) recordCompletion(ctx context.Context, courseID, userID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO course_completions (course_id, user_id, completed_at) VALUES (?, ?, ?)
		 ON CONFLICT (course_id, user_id) DO NOTHING`),
		courseID, userID, s.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return false, fmt.Errorf("completion: record completion: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func round2(value float64) float64 {
	return math.Round(value*100) / 100
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
