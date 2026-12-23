// Package assignments manages course assignments, student submissions and grading.
package assignments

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
)

// Sentinel errors.
var (
	ErrForbidden          = errors.New("assignments: forbidden")
	ErrAssignmentNotFound = errors.New("assignments: assignment not found")
	ErrSubmissionNotFound = errors.New("assignments: submission not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "assignments: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "assignments",
		Version:      "0.1.0",
		Description:  "Assignments, submissions and grading",
		Dependencies: []string{"courses", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	sql, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("assignments: read migration: %v", err))
	}
	return []database.Migration{{
		Module:  "assignments",
		Version: 1,
		Name:    "init",
		SQL:     string(sql),
	}}
}

// Assignment is a graded task in a course.
type Assignment struct {
	ID              string      `json:"id"`
	CourseID        string      `json:"course_id"`
	Title           string      `json:"title"`
	Description     string      `json:"description"`
	DueAt           string      `json:"due_at"`
	MaxScore        int         `json:"max_score"`
	CreatedBy       string      `json:"created_by"`
	CreatedAt       string      `json:"created_at"`
	UpdatedAt       string      `json:"updated_at"`
	CanManage       bool        `json:"can_manage"`
	MySubmission    *Submission `json:"my_submission,omitempty"`
	SubmissionCount int         `json:"submission_count"`
	GradedCount     int         `json:"graded_count"`
}

// Submission is a user's answer to an assignment.
type Submission struct {
	AssignmentID string `json:"assignment_id"`
	UserID       string `json:"user_id"`
	Content      string `json:"content"`
	SubmittedAt  string `json:"submitted_at"`
	UpdatedAt    string `json:"updated_at"`
	Grade        *int   `json:"grade"`
	Feedback     string `json:"feedback"`
	GradedAt     string `json:"graded_at"`
	GradedBy     string `json:"graded_by"`
	Email        string `json:"email,omitempty"`
	DisplayName  string `json:"display_name,omitempty"`
}

// Detail is an assignment with the caller's submission and, for managers, all
// submissions.
type Detail struct {
	Assignment
	Submissions []Submission `json:"submissions,omitempty"`
}

// CreateInput is the payload for creating an assignment.
type CreateInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	DueAt       string `json:"due_at"`
	MaxScore    int    `json:"max_score"`
}

// UpdateInput is the payload for updating an assignment.
type UpdateInput struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	DueAt       *string `json:"due_at"`
	MaxScore    *int    `json:"max_score"`
}

// SubmitInput is the payload for submitting an answer.
type SubmitInput struct {
	Content string `json:"content"`
}

// GradeInput is the payload for grading a submission.
type GradeInput struct {
	Grade    int    `json:"grade"`
	Feedback string `json:"feedback"`
}

type submissionCounts struct {
	total  int
	graded int
}

// Service implements assignment operations and authorization.
type Service struct {
	db      *database.DB
	repo    *repository
	courses courseaccess.Checker
	users   directory.Users
	audit   audit.Recorder
	now     func() time.Time
}

// NewService returns an assignments service.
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

// List returns assignments for a course with the caller's submission and
// manager-only counters.
func (s *Service) List(ctx context.Context, p auth.Principal, courseID string) ([]Assignment, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	assignments, err := s.repo.ListAssignmentsByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	mine, err := s.repo.ListSubmissionsByUserInCourse(ctx, courseID, p.UserID)
	if err != nil {
		return nil, err
	}
	counts := map[string]submissionCounts{}
	if ref.CanManage {
		counts, err = s.repo.CountSubmissionsByCourse(ctx, courseID)
		if err != nil {
			return nil, err
		}
	}
	out := make([]Assignment, 0, len(assignments))
	for _, a := range assignments {
		a.CanManage = ref.CanManage
		if sub, ok := mine[a.ID]; ok {
			copy := sub
			a.MySubmission = &copy
		}
		if c, ok := counts[a.ID]; ok {
			a.SubmissionCount = c.total
			a.GradedCount = c.graded
		}
		out = append(out, a)
	}
	return out, nil
}

// Get returns an assignment detail.
func (s *Service) Get(ctx context.Context, p auth.Principal, assignmentID string) (Detail, error) {
	a, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return Detail{}, err
	}
	a.CanManage = ref.CanManage
	detail := Detail{Assignment: a}
	if sub, found, err := s.repo.GetSubmission(ctx, assignmentID, p.UserID); err != nil {
		return Detail{}, err
	} else if found {
		detail.MySubmission = &sub
	}
	if ref.CanManage {
		subs, err := s.repo.ListSubmissionsByAssignment(ctx, assignmentID)
		if err != nil {
			return Detail{}, err
		}
		detail.Submissions = s.enrichSubmissions(ctx, subs)
		detail.SubmissionCount = len(detail.Submissions)
		graded := 0
		for _, sub := range detail.Submissions {
			if sub.Grade != nil {
				graded++
			}
		}
		detail.GradedCount = graded
	}
	return detail, nil
}

// Create creates an assignment in a course.
func (s *Service) Create(ctx context.Context, p auth.Principal, courseID string, in CreateInput) (Assignment, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Assignment{}, err
	}
	if !ref.CanManage {
		return Assignment{}, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	description := strings.TrimSpace(in.Description)
	maxScore := in.MaxScore
	if maxScore == 0 {
		maxScore = 100
	}
	fields := map[string]string{}
	validateTitle(title, fields)
	validateDescription(description, fields)
	validateMaxScore(maxScore, fields)
	dueAt, dueErr := normalizeDueAt(in.DueAt)
	if dueErr != nil {
		fields["due_at"] = dueErr.Error()
	}
	if len(fields) > 0 {
		return Assignment{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	a := Assignment{
		ID:          idgen.New(),
		CourseID:    courseID,
		Title:       title,
		Description: description,
		DueAt:       dueAt,
		MaxScore:    maxScore,
		CreatedBy:   p.UserID,
		CreatedAt:   now,
		UpdatedAt:   now,
		CanManage:   true,
	}
	if err := s.repo.InsertAssignment(ctx, a); err != nil {
		return Assignment{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "assignment.created",
		TargetType: "assignment", TargetID: a.ID,
		Metadata: map[string]any{"course_id": courseID, "title": a.Title},
	})
	return a, nil
}

// Update updates an assignment.
func (s *Service) Update(ctx context.Context, p auth.Principal, assignmentID string, in UpdateInput) (Assignment, error) {
	a, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return Assignment{}, err
	}
	if !ref.CanManage {
		return Assignment{}, ErrForbidden
	}
	title := a.Title
	description := a.Description
	maxScore := a.MaxScore
	dueAt := a.DueAt
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Description != nil {
		description = strings.TrimSpace(*in.Description)
	}
	if in.MaxScore != nil {
		maxScore = *in.MaxScore
	}
	if in.DueAt != nil {
		normalized, dueErr := normalizeDueAt(*in.DueAt)
		fields := map[string]string{}
		if dueErr != nil {
			fields["due_at"] = dueErr.Error()
		}
		if len(fields) > 0 {
			return Assignment{}, &ValidationError{Fields: fields}
		}
		dueAt = normalized
	}
	fields := map[string]string{}
	validateTitle(title, fields)
	validateDescription(description, fields)
	validateMaxScore(maxScore, fields)
	if len(fields) > 0 {
		return Assignment{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.UpdateAssignment(ctx, assignmentID, title, description, dueAt, maxScore, now); err != nil {
		return Assignment{}, err
	}
	a.Title = title
	a.Description = description
	a.DueAt = dueAt
	a.MaxScore = maxScore
	a.UpdatedAt = now
	a.CanManage = true
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "assignment.updated",
		TargetType: "assignment", TargetID: a.ID,
		Metadata: map[string]any{"course_id": a.CourseID, "title": a.Title},
	})
	return a, nil
}

// Delete deletes an assignment and its submissions.
func (s *Service) Delete(ctx context.Context, p auth.Principal, assignmentID string) error {
	a, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if err := s.repo.DeleteAssignment(ctx, assignmentID); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "assignment.deleted",
		TargetType: "assignment", TargetID: assignmentID,
		Metadata: map[string]any{"course_id": a.CourseID, "title": a.Title},
	})
	return nil
}

// Submit creates or replaces the caller's submission for an assignment.
func (s *Service) Submit(ctx context.Context, p auth.Principal, assignmentID string, in SubmitInput) (Submission, error) {
	a, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return Submission{}, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return Submission{}, ErrForbidden
	}
	content := strings.TrimSpace(in.Content)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(content); n < 1 || n > 50000 {
		fields["content"] = "must be between 1 and 50000 characters"
	}
	if len(fields) > 0 {
		return Submission{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	sub := Submission{
		AssignmentID: assignmentID,
		UserID:       p.UserID,
		Content:      content,
		SubmittedAt:  now,
		UpdatedAt:    now,
	}
	if err := s.repo.UpsertSubmission(ctx, sub); err != nil {
		return Submission{}, err
	}
	saved, found, err := s.repo.GetSubmission(ctx, assignmentID, p.UserID)
	if err != nil {
		return Submission{}, err
	}
	if !found {
		return Submission{}, fmt.Errorf("assignments: submission disappeared after upsert")
	}
	saved = s.enrichSubmissions(ctx, []Submission{saved})[0]
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "submission.submitted",
		TargetType: "submission", TargetID: assignmentID + ":" + p.UserID,
		Metadata: map[string]any{"course_id": a.CourseID, "assignment_id": assignmentID},
	})
	return saved, nil
}

// Grade grades a user's submission.
func (s *Service) Grade(ctx context.Context, p auth.Principal, assignmentID, userID string, in GradeInput) (Submission, error) {
	a, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return Submission{}, err
	}
	if !ref.CanManage {
		return Submission{}, ErrForbidden
	}
	feedback := strings.TrimSpace(in.Feedback)
	fields := map[string]string{}
	if in.Grade < 0 || in.Grade > a.MaxScore {
		fields["grade"] = fmt.Sprintf("must be between 0 and %d", a.MaxScore)
	}
	if utf8.RuneCountInString(feedback) > 5000 {
		fields["feedback"] = "must be at most 5000 characters"
	}
	if len(fields) > 0 {
		return Submission{}, &ValidationError{Fields: fields}
	}
	if _, found, err := s.repo.GetSubmission(ctx, assignmentID, userID); err != nil {
		return Submission{}, err
	} else if !found {
		return Submission{}, ErrSubmissionNotFound
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.GradeSubmission(ctx, assignmentID, userID, in.Grade, feedback, now, p.UserID); err != nil {
		return Submission{}, err
	}
	saved, found, err := s.repo.GetSubmission(ctx, assignmentID, userID)
	if err != nil {
		return Submission{}, err
	}
	if !found {
		return Submission{}, ErrSubmissionNotFound
	}
	saved = s.enrichSubmissions(ctx, []Submission{saved})[0]
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "submission.graded",
		TargetType: "submission", TargetID: assignmentID + ":" + userID,
		Metadata: map[string]any{"course_id": a.CourseID, "assignment_id": assignmentID, "grade": in.Grade},
	})
	return saved, nil
}

func (s *Service) assignmentAccess(ctx context.Context, p auth.Principal, assignmentID string) (Assignment, courseaccess.CourseRef, error) {
	a, err := s.repo.GetAssignment(ctx, assignmentID)
	if err != nil {
		return Assignment{}, courseaccess.CourseRef{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, a.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Assignment{}, courseaccess.CourseRef{}, ErrAssignmentNotFound
		}
		return Assignment{}, courseaccess.CourseRef{}, err
	}
	return a, ref, nil
}

func (s *Service) enrichSubmissions(ctx context.Context, subs []Submission) []Submission {
	ids := make([]string, 0, len(subs))
	for _, sub := range subs {
		ids = append(ids, sub.UserID)
	}
	users, err := s.users.ByIDs(ctx, ids)
	if err == nil {
		for i := range subs {
			if u, ok := users[subs[i].UserID]; ok {
				subs[i].Email = u.Email
				subs[i].DisplayName = u.DisplayName
			}
		}
	}
	return subs
}

func validateTitle(title string, fields map[string]string) {
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
}

func validateDescription(description string, fields map[string]string) {
	if utf8.RuneCountInString(description) > 10000 {
		fields["description"] = "must be at most 10000 characters"
	}
}

func validateMaxScore(maxScore int, fields map[string]string) {
	if maxScore < 1 || maxScore > 1000 {
		fields["max_score"] = "must be between 1 and 1000"
	}
}

func normalizeDueAt(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return "", errors.New("must be an RFC3339 date or empty")
	}
	return parsed.UTC().Format(time.RFC3339), nil
}
