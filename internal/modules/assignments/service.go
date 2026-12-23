// Package assignments manages course assignments, student submissions and grading.
package assignments

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/groupaccess"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

// Sentinel errors.
var (
	ErrForbidden              = errors.New("assignments: forbidden")
	ErrAssignmentNotFound     = errors.New("assignments: assignment not found")
	ErrSubmissionNotFound     = errors.New("assignments: submission not found")
	ErrSubmissionFileNotFound = errors.New("assignments: submission file not found")
)

const (
	maxSubmissionFileBytes = 10 << 20
	maxSubmissionFiles     = 5
)

var allowedSubmissionExt = map[string]bool{
	".pdf": true, ".txt": true, ".md": true, ".csv": true, ".rtf": true,
	".doc": true, ".docx": true, ".odt": true,
	".ppt": true, ".pptx": true, ".odp": true,
	".xls": true, ".xlsx": true, ".ods": true,
	".zip": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

// FileStore stores submission attachments.
type FileStore interface {
	Save(ctx context.Context, key string, data []byte) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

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
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("assignments: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_files.sql")
	if err != nil {
		panic(fmt.Sprintf("assignments: read migration 0002: %v", err))
	}
	return []database.Migration{
		{Module: "assignments", Version: 1, Name: "init", SQL: string(first)},
		{Module: "assignments", Version: 2, Name: "files", SQL: string(second)},
	}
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
	AssignmentID string           `json:"assignment_id"`
	UserID       string           `json:"user_id"`
	Content      string           `json:"content"`
	SubmittedAt  string           `json:"submitted_at"`
	UpdatedAt    string           `json:"updated_at"`
	Grade        *int             `json:"grade"`
	Feedback     string           `json:"feedback"`
	GradedAt     string           `json:"graded_at"`
	GradedBy     string           `json:"graded_by"`
	Email        string           `json:"email,omitempty"`
	DisplayName  string           `json:"display_name,omitempty"`
	Files        []SubmissionFile `json:"files,omitempty"`
}

// SubmissionFile is a file attached to a submission.
type SubmissionFile struct {
	ID           string `json:"id"`
	AssignmentID string `json:"assignment_id"`
	UserID       string `json:"user_id"`
	FileName     string `json:"file_name"`
	MimeType     string `json:"mime_type"`
	FileSize     int    `json:"file_size"`
	CreatedAt    string `json:"created_at"`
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

// SetNotifier configures optional user notifications.
func (s *Service) SetNotifier(notifier notify.Notifier) {
	if notifier != nil {
		s.notifier = notifier
	}
}

// SetGroupAccess configures group-based access restrictions.
func (s *Service) SetGroupAccess(checker groupaccess.Checker) {
	if checker != nil {
		s.groupAccess = checker
	}
}

// Service implements assignment operations and authorization.
type Service struct {
	db          *database.DB
	repo        *repository
	courses     courseaccess.Checker
	users       directory.Users
	audit       audit.Recorder
	files       FileStore
	notifier    notify.Notifier
	groupAccess groupaccess.Checker
	now         func() time.Time
}

// NewService returns an assignments service.
func NewService(db *database.DB, courses courseaccess.Checker, users directory.Users, recorder audit.Recorder, files FileStore) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{
		db:      db,
		repo:    newRepository(db),
		courses: courses,
		users:   users,
		audit:   recorder,
		files:   files,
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
		if !ref.CanManage && s.groupAccess != nil {
			allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, courseID, "assignment", a.ID)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
		}
		a.CanManage = ref.CanManage
		if sub, ok := mine[a.ID]; ok {
			files, err := s.repo.ListSubmissionFiles(ctx, a.ID, p.UserID)
			if err != nil {
				return nil, err
			}
			copy := sub
			copy.Files = files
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
		files, err := s.repo.ListSubmissionFiles(ctx, assignmentID, p.UserID)
		if err != nil {
			return Detail{}, err
		}
		sub.Files = files
		detail.MySubmission = &sub
	}
	if ref.CanManage {
		subs, err := s.repo.ListSubmissionsByAssignment(ctx, assignmentID)
		if err != nil {
			return Detail{}, err
		}
		detail.Submissions, err = s.attachFiles(ctx, s.enrichSubmissions(ctx, subs))
		if err != nil {
			return Detail{}, err
		}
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
	if s.notifier != nil {
		body := "New assignment posted."
		if a.DueAt != "" {
			body = "New assignment posted. Due: " + a.DueAt
		}
		_ = s.notifier.NotifyCourse(ctx, notify.Notification{
			OrgID: p.OrgID, Type: "assignment.created", Title: "New assignment: " + a.Title,
			Body: body, Link: "/courses/" + courseID,
		}, courseID, p.UserID)
	}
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
	fileIDs, err := s.fileIDsForAssignment(ctx, assignmentID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteAssignment(ctx, assignmentID); err != nil {
		return err
	}
	if s.files != nil {
		for _, id := range fileIDs {
			_ = s.files.Delete(ctx, id)
		}
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "assignment.deleted",
		TargetType: "assignment", TargetID: assignmentID,
		Metadata: map[string]any{"course_id": a.CourseID, "title": a.Title},
	})
	return nil
}

// BackupFileKeys returns the storage keys of all assignment submission files.
func (s *Service) BackupFileKeys(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(`SELECT id FROM assignment_files ORDER BY id`))
	if err != nil {
		return nil, fmt.Errorf("assignments: list backup file keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("assignments: scan backup file key: %w", err)
		}
		keys = append(keys, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("assignments: iterate backup file keys: %w", err)
	}
	return keys, nil
}

// CleanupCourseFiles removes stored files for all assignments of a course.
func (s *Service) CleanupCourseFiles(ctx context.Context, courseID string) error {
	if s.files == nil {
		return nil
	}
	assignments, err := s.repo.ListAssignmentsByCourse(ctx, courseID)
	if err != nil {
		return err
	}
	for _, a := range assignments {
		ids, err := s.fileIDsForAssignment(ctx, a.ID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			_ = s.files.Delete(ctx, id)
		}
	}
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
	fileCount, err := s.repo.CountSubmissionFiles(ctx, assignmentID, p.UserID)
	if err != nil {
		return Submission{}, err
	}
	if n := utf8.RuneCountInString(content); n > 50000 {
		fields["content"] = "must be at most 50000 characters"
	} else if n == 0 && fileCount == 0 {
		fields["content"] = "is required when no file is attached"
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
	files, err := s.repo.ListSubmissionFiles(ctx, assignmentID, p.UserID)
	if err != nil {
		return Submission{}, err
	}
	saved = s.enrichSubmissions(ctx, []Submission{saved})[0]
	saved.Files = files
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
	files, err := s.repo.ListSubmissionFiles(ctx, assignmentID, userID)
	if err != nil {
		return Submission{}, err
	}
	saved.Files = files
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "submission.graded",
		TargetType: "submission", TargetID: assignmentID + ":" + userID,
		Metadata: map[string]any{"course_id": a.CourseID, "assignment_id": assignmentID, "grade": in.Grade},
	})
	if s.notifier != nil {
		_ = s.notifier.Notify(ctx, notify.Notification{
			OrgID: p.OrgID, Type: "assignment.graded", Title: "Assignment graded: " + a.Title,
			Body: fmt.Sprintf("Score: %d/%d", in.Grade, a.MaxScore), Link: "/courses/" + a.CourseID,
		}, userID)
	}
	return saved, nil
}

// UploadSubmissionFile attaches a file to the caller's submission.
func (s *Service) UploadSubmissionFile(ctx context.Context, p auth.Principal, assignmentID, rawName string, data []byte) (SubmissionFile, error) {
	a, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return SubmissionFile{}, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return SubmissionFile{}, ErrForbidden
	}
	if s.files == nil {
		return SubmissionFile{}, fmt.Errorf("assignments: file storage is not configured")
	}
	fields := map[string]string{}
	if len(data) == 0 {
		fields["file"] = "is required"
	} else if len(data) > maxSubmissionFileBytes {
		fields["file"] = "must be at most 10 MiB"
	}
	name := sanitizeUploadName(rawName)
	ext := strings.ToLower(filepath.Ext(name))
	if !allowedSubmissionExt[ext] {
		fields["file"] = "file type is not allowed"
	}
	count, err := s.repo.CountSubmissionFiles(ctx, assignmentID, p.UserID)
	if err != nil {
		return SubmissionFile{}, err
	}
	if count >= maxSubmissionFiles {
		fields["file"] = "at most 5 files per submission"
	}
	if len(fields) > 0 {
		return SubmissionFile{}, &ValidationError{Fields: fields}
	}
	mimeType := mime.TypeByExtension(ext)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	file := SubmissionFile{
		ID:           idgen.New(),
		AssignmentID: assignmentID,
		UserID:       p.UserID,
		FileName:     name,
		MimeType:     mimeType,
		FileSize:     len(data),
		CreatedAt:    now,
	}
	if err := s.files.Save(ctx, file.ID, data); err != nil {
		return SubmissionFile{}, fmt.Errorf("assignments: save file: %w", err)
	}
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.repo.TouchSubmission(ctx, tx, assignmentID, p.UserID, now); err != nil {
			return err
		}
		return s.repo.InsertSubmissionFile(ctx, tx, file)
	})
	if err != nil {
		_ = s.files.Delete(ctx, file.ID)
		return SubmissionFile{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "submission.file.uploaded",
		TargetType: "submission_file", TargetID: file.ID,
		Metadata: map[string]any{
			"course_id": a.CourseID, "assignment_id": assignmentID, "file_name": file.FileName,
		},
	})
	return file, nil
}

// DeleteSubmissionFile removes a file from a submission.
func (s *Service) DeleteSubmissionFile(ctx context.Context, p auth.Principal, assignmentID, fileID string) error {
	a, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return err
	}
	file, err := s.repo.GetSubmissionFile(ctx, assignmentID, fileID)
	if err != nil {
		return err
	}
	if file.UserID != p.UserID && !ref.CanManage {
		return ErrForbidden
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		deleted, err := s.repo.DeleteSubmissionFile(ctx, tx, assignmentID, fileID)
		if err != nil {
			return err
		}
		if !deleted {
			return ErrSubmissionFileNotFound
		}
		return s.repo.TouchSubmission(ctx, tx, assignmentID, file.UserID, now)
	})
	if err != nil {
		return err
	}
	if s.files != nil {
		_ = s.files.Delete(ctx, file.ID)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "submission.file.deleted",
		TargetType: "submission_file", TargetID: fileID,
		Metadata: map[string]any{"course_id": a.CourseID, "assignment_id": assignmentID},
	})
	return nil
}

// GetSubmissionFile opens an attached file for its owner or a course manager.
func (s *Service) GetSubmissionFile(ctx context.Context, p auth.Principal, assignmentID, fileID string) (SubmissionFile, io.ReadCloser, error) {
	_, ref, err := s.assignmentAccess(ctx, p, assignmentID)
	if err != nil {
		return SubmissionFile{}, nil, err
	}
	file, err := s.repo.GetSubmissionFile(ctx, assignmentID, fileID)
	if err != nil {
		return SubmissionFile{}, nil, err
	}
	if file.UserID != p.UserID && !ref.CanManage {
		return SubmissionFile{}, nil, ErrForbidden
	}
	if s.files == nil {
		return SubmissionFile{}, nil, fmt.Errorf("assignments: file storage is not configured")
	}
	reader, err := s.files.Open(ctx, file.ID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return SubmissionFile{}, nil, ErrSubmissionFileNotFound
		}
		return SubmissionFile{}, nil, fmt.Errorf("assignments: open file: %w", err)
	}
	return file, reader, nil
}

func (s *Service) attachFiles(ctx context.Context, subs []Submission) ([]Submission, error) {
	for i := range subs {
		files, err := s.repo.ListSubmissionFiles(ctx, subs[i].AssignmentID, subs[i].UserID)
		if err != nil {
			return nil, err
		}
		subs[i].Files = files
	}
	return subs, nil
}

func (s *Service) fileIDsForAssignment(ctx context.Context, assignmentID string) ([]string, error) {
	files, err := s.repo.ListFilesByAssignment(ctx, assignmentID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, f.ID)
	}
	return ids, nil
}

// DeadlineItem is an assignment deadline for the calendar.
type DeadlineItem struct {
	ID    string
	Title string
	DueAt string
}

// Deadlines returns assignment deadlines for a course.
func (s *Service) Deadlines(ctx context.Context, courseID string) ([]DeadlineItem, error) {
	assignments, err := s.repo.ListAssignmentsByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]DeadlineItem, 0, len(assignments))
	for _, a := range assignments {
		out = append(out, DeadlineItem{ID: a.ID, Title: a.Title, DueAt: a.DueAt})
	}
	return out, nil
}

// GradebookItem is an assignment with its graded submissions.
type GradebookItem struct {
	AssignmentID string
	Title        string
	MaxScore     int
	Grades       map[string]int
}

// GradebookItems returns assignment gradebook entries for a course.
func (s *Service) GradebookItems(ctx context.Context, courseID string) ([]GradebookItem, error) {
	assignments, err := s.repo.ListAssignmentsByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	items := make([]GradebookItem, 0, len(assignments))
	for _, a := range assignments {
		grades, err := s.repo.ListGradedByAssignment(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		items = append(items, GradebookItem{
			AssignmentID: a.ID,
			Title:        a.Title,
			MaxScore:     a.MaxScore,
			Grades:       grades,
		})
	}
	return items, nil
}

func sanitizeUploadName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "." || base == string(filepath.Separator) || strings.TrimSpace(base) == "" {
		base = "file"
	}
	runes := []rune(base)
	if len(runes) > 200 {
		base = string(runes[:200])
	}
	return base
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
	if !ref.CanManage && s.groupAccess != nil {
		allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, a.CourseID, "assignment", a.ID)
		if err != nil {
			return Assignment{}, courseaccess.CourseRef{}, err
		}
		if !allowed {
			return Assignment{}, courseaccess.CourseRef{}, ErrAssignmentNotFound
		}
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

// UpcomingDeadline is a deadline exposed for reminder jobs.
type UpcomingDeadline struct {
	ID       string
	CourseID string
	Title    string
	DueAt    string
}

// UpcomingDeadlines returns assignments due between from and to.
func (s *Service) UpcomingDeadlines(ctx context.Context, from, to time.Time) ([]UpcomingDeadline, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, due_at FROM assignments WHERE due_at <> '' ORDER BY due_at`))
	if err != nil {
		return nil, fmt.Errorf("assignments: upcoming deadlines: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []UpcomingDeadline
	for rows.Next() {
		var item UpcomingDeadline
		if err := rows.Scan(&item.ID, &item.CourseID, &item.Title, &item.DueAt); err != nil {
			return nil, fmt.Errorf("assignments: scan deadline: %w", err)
		}
		due, err := time.Parse(time.RFC3339Nano, item.DueAt)
		if err != nil || due.Before(from) || due.After(to) {
			continue
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("assignments: iterate deadlines: %w", err)
	}
	return out, nil
}

// CourseProgress reports assignment submission counts per student.
type CourseProgress struct {
	Total     int
	Submitted map[string]int
}

// CourseProgress returns the number of assignments and submissions per user.
func (s *Service) CourseProgress(ctx context.Context, courseID string) (CourseProgress, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT COUNT(*) FROM assignments WHERE course_id = ?`), courseID).Scan(&total); err != nil {
		return CourseProgress{}, fmt.Errorf("assignments: count assignments: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT sub.user_id, COUNT(DISTINCT sub.assignment_id)
		 FROM assignment_submissions sub
		 JOIN assignments a ON a.id = sub.assignment_id
		 WHERE a.course_id = ?
		 GROUP BY sub.user_id`), courseID)
	if err != nil {
		return CourseProgress{}, fmt.Errorf("assignments: submission progress: %w", err)
	}
	defer func() { _ = rows.Close() }()
	progress := CourseProgress{Total: total, Submitted: map[string]int{}}
	for rows.Next() {
		var userID string
		var count int
		if err := rows.Scan(&userID, &count); err != nil {
			return CourseProgress{}, fmt.Errorf("assignments: scan submission progress: %w", err)
		}
		progress.Submitted[userID] = count
	}
	if err := rows.Err(); err != nil {
		return CourseProgress{}, fmt.Errorf("assignments: iterate submission progress: %w", err)
	}
	return progress, nil
}
