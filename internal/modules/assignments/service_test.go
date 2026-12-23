package assignments

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/filestore"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type fakeUsers struct {
	users map[string]directory.UserRef
}

func (f fakeUsers) FindByEmail(_ context.Context, email string) (directory.UserRef, error) {
	for _, u := range f.users {
		if u.Email == email {
			return u, nil
		}
	}
	return directory.UserRef{}, directory.ErrUserNotFound
}

func (f fakeUsers) ByIDs(_ context.Context, ids []string) (map[string]directory.UserRef, error) {
	out := map[string]directory.UserRef{}
	for _, id := range ids {
		if u, ok := f.users[id]; ok {
			out[id] = u
		}
	}
	return out, nil
}

type captureAudit struct {
	events []audit.Event
}

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

type env struct {
	svc      *Service
	recorder *captureAudit
	store    *filestore.Store
	teacher  auth.Principal
	student  auth.Principal
	student2 auth.Principal
	outsider auth.Principal
	now      *time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db := testutil.DB(t, append([]database.Migration{
		{Module: "courses", Version: 1, Name: "stub", SQL: `CREATE TABLE courses (id TEXT PRIMARY KEY);`},
	}, Migrations()...)...)
	if _, err := db.ExecContext(context.Background(), db.Rebind(`INSERT INTO courses (id) VALUES (?)`), "course1"); err != nil {
		t.Fatal(err)
	}
	checker := checkerFunc(func(_ context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
		if courseID != "course1" {
			return courseaccess.CourseRef{}, courseaccess.ErrNotFound
		}
		switch p.UserID {
		case "teacher":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", CanManage: true}, nil
		case "student":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", Enrolled: true}, nil
		case "student2":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", Enrolled: true}, nil
		default:
			return courseaccess.CourseRef{}, courseaccess.ErrForbidden
		}
	})
	users := fakeUsers{users: map[string]directory.UserRef{
		"teacher":  {ID: "teacher", Email: "teacher@example.com", DisplayName: "Teacher"},
		"student":  {ID: "student", Email: "student@example.com", DisplayName: "Student"},
		"student2": {ID: "student2", Email: "student2@example.com", DisplayName: "Student Two"},
	}}
	recorder := &captureAudit{}
	store, err := filestore.New(filepath.Join(t.TempDir(), "files"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc := NewService(db, checker, users, recorder, store)
	svc.now = func() time.Time { return now }
	return &env{
		svc:      svc,
		recorder: recorder,
		store:    store,
		teacher:  testutil.Principal("teacher", "org1", authz.RoleTeacher),
		student:  testutil.Principal("student", "org1", authz.RoleStudent),
		student2: testutil.Principal("student2", "org1", authz.RoleStudent),
		outsider: testutil.Principal("outsider", "org1", authz.RoleStudent),
		now:      &now,
	}
}

func TestCreateAssignmentAuthorizationAndValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	if _, err := e.svc.Create(ctx, e.student, "course1", CreateInput{Title: "Nope"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	_, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{
		Title: " ", Description: strings.Repeat("d", 10001), DueAt: "tomorrow", MaxScore: 2000,
	})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	for _, field := range []string{"title", "description", "due_at", "max_score"} {
		if validation.Fields[field] == "" {
			t.Errorf("missing field error %q: %+v", field, validation.Fields)
		}
	}

	created, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{
		Title: " Essay ", Description: " Write a page ", DueAt: "2026-12-31T12:00:00+01:00",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Title != "Essay" || created.Description != "Write a page" || created.MaxScore != 100 {
		t.Fatalf("unexpected assignment: %+v", created)
	}
	if created.DueAt != "2026-12-31T11:00:00Z" {
		t.Fatalf("due_at not normalized: %q", created.DueAt)
	}
	if !created.CanManage || created.ID == "" {
		t.Fatalf("unexpected flags: %+v", created)
	}
	if len(e.recorder.events) != 1 || e.recorder.events[0].Action != "assignment.created" {
		t.Fatalf("audit events: %+v", e.recorder.events)
	}
	if _, err := e.svc.Create(ctx, e.teacher, "missing", CreateInput{Title: "T"}); !errors.Is(err, courseaccess.ErrNotFound) {
		t.Fatalf("expected courseaccess.ErrNotFound, got %v", err)
	}
}

func TestAssignmentListGetSubmitAndGrade(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	created, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{Title: "Essay", MaxScore: 20})
	if err != nil {
		t.Fatal(err)
	}

	list, err := e.svc.List(ctx, e.student, "course1")
	if err != nil {
		t.Fatalf("List student: %v", err)
	}
	if len(list) != 1 || list[0].CanManage || list[0].MySubmission != nil || list[0].SubmissionCount != 0 {
		t.Fatalf("unexpected student list: %+v", list)
	}
	if _, err := e.svc.List(ctx, e.outsider, "course1"); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	if _, err := e.svc.Get(ctx, e.outsider, created.ID); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	if _, err := e.svc.Get(ctx, e.student, "missing"); !errors.Is(err, ErrAssignmentNotFound) {
		t.Fatalf("expected ErrAssignmentNotFound, got %v", err)
	}

	if _, err := e.svc.Submit(ctx, e.student, created.ID, SubmitInput{Content: "   "}); err == nil {
		t.Fatal("expected content validation error")
	}
	submitted, err := e.svc.Submit(ctx, e.student, created.ID, SubmitInput{Content: " My answer "})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if submitted.Content != "My answer" || submitted.Grade != nil || submitted.DisplayName != "Student" ||
		submitted.Email != "student@example.com" {
		t.Fatalf("unexpected submission: %+v", submitted)
	}

	// Resubmission preserves submitted_at and resets a grade.
	time.Sleep(2 * time.Millisecond)
	*e.now = e.now.Add(time.Hour)
	resubmitted, err := e.svc.Submit(ctx, e.student, created.ID, SubmitInput{Content: "Better answer"})
	if err != nil {
		t.Fatalf("resubmit: %v", err)
	}
	if resubmitted.SubmittedAt != submitted.SubmittedAt || resubmitted.UpdatedAt == submitted.UpdatedAt {
		t.Fatalf("resubmission timestamps: first=%+v second=%+v", submitted, resubmitted)
	}

	list, err = e.svc.List(ctx, e.student, "course1")
	if err != nil {
		t.Fatal(err)
	}
	if list[0].MySubmission == nil || list[0].MySubmission.Content != "Better answer" {
		t.Fatalf("student list missing own submission: %+v", list[0])
	}

	detail, err := e.svc.Get(ctx, e.student, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.MySubmission == nil || detail.Submissions != nil || detail.CanManage {
		t.Fatalf("unexpected student detail: %+v", detail)
	}

	if _, err := e.svc.Grade(ctx, e.student, created.ID, "student", GradeInput{Grade: 10}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student grade should be forbidden: %v", err)
	}
	if _, err := e.svc.Grade(ctx, e.teacher, created.ID, "nobody", GradeInput{Grade: 10}); !errors.Is(err, ErrSubmissionNotFound) {
		t.Fatalf("expected ErrSubmissionNotFound, got %v", err)
	}
	if _, err := e.svc.Grade(ctx, e.teacher, created.ID, "student", GradeInput{Grade: 25}); err == nil {
		t.Fatal("expected grade range validation error")
	}
	graded, err := e.svc.Grade(ctx, e.teacher, created.ID, "student", GradeInput{Grade: 17, Feedback: " Good job "})
	if err != nil {
		t.Fatalf("Grade: %v", err)
	}
	if graded.Grade == nil || *graded.Grade != 17 || graded.Feedback != "Good job" ||
		graded.GradedBy != "teacher" || graded.GradedAt == "" {
		t.Fatalf("unexpected graded submission: %+v", graded)
	}

	// Manager sees all submissions with user info and counters.
	if _, err := e.svc.Submit(ctx, e.student2, created.ID, SubmitInput{Content: "Other"}); err != nil {
		t.Fatal(err)
	}
	managerDetail, err := e.svc.Get(ctx, e.teacher, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !managerDetail.CanManage || len(managerDetail.Submissions) != 2 ||
		managerDetail.SubmissionCount != 2 || managerDetail.GradedCount != 1 {
		t.Fatalf("unexpected manager detail: %+v", managerDetail)
	}
	names := map[string]string{}
	for _, sub := range managerDetail.Submissions {
		names[sub.UserID] = sub.DisplayName
	}
	if names["student"] != "Student" || names["student2"] != "Student Two" {
		t.Fatalf("submission user info missing: %+v", managerDetail.Submissions)
	}

	// Resubmission after grading clears the grade.
	resubmitted, err = e.svc.Submit(ctx, e.student, created.ID, SubmitInput{Content: "Again"})
	if err != nil {
		t.Fatal(err)
	}
	if resubmitted.Grade != nil || resubmitted.Feedback != "" || resubmitted.GradedAt != "" {
		t.Fatalf("resubmission should clear grade: %+v", resubmitted)
	}

	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"assignment.created", "submission.submitted", "submission.graded"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}

func TestAssignmentUpdateDeleteAndCascade(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	created, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{Title: "Old", MaxScore: 10})
	if err != nil {
		t.Fatal(err)
	}
	title := "New"
	score := 50
	updated, err := e.svc.Update(ctx, e.teacher, created.ID, UpdateInput{Title: &title, MaxScore: &score})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Title != "New" || updated.MaxScore != 50 {
		t.Fatalf("unexpected update: %+v", updated)
	}
	if _, err := e.svc.Update(ctx, e.student, created.ID, UpdateInput{Title: &title}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	badDue := "bad"
	if _, err := e.svc.Update(ctx, e.teacher, created.ID, UpdateInput{DueAt: &badDue}); err == nil {
		t.Fatal("expected due_at validation error")
	}
	zero := 0
	if _, err := e.svc.Update(ctx, e.teacher, created.ID, UpdateInput{MaxScore: &zero}); err == nil {
		t.Fatal("expected max_score validation error")
	}

	if _, err := e.svc.Submit(ctx, e.student, created.ID, SubmitInput{Content: "Answer"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Delete(ctx, e.student, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete, got %v", err)
	}
	if err := e.svc.Delete(ctx, e.teacher, created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	var count int
	if err := e.svc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM assignment_submissions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("submissions not deleted with assignment: %d", count)
	}
	if _, err := e.svc.Get(ctx, e.teacher, created.ID); !errors.Is(err, ErrAssignmentNotFound) {
		t.Fatalf("expected ErrAssignmentNotFound, got %v", err)
	}

	// Deleting the course cascades assignments.
	second, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{Title: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.db.ExecContext(ctx, e.svc.db.Rebind(`DELETE FROM courses WHERE id = ?`), "course1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(ctx, e.teacher, second.ID); !errors.Is(err, ErrAssignmentNotFound) {
		t.Fatalf("assignment should be deleted with course, got %v", err)
	}
}

func TestSubmissionFiles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	created, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{Title: "Essay", MaxScore: 20})
	if err != nil {
		t.Fatal(err)
	}

	// Validation.
	if _, err := e.svc.UploadSubmissionFile(ctx, e.student, created.ID, "bad.exe", []byte("x")); err == nil {
		t.Fatal("expected extension validation error")
	}
	if _, err := e.svc.UploadSubmissionFile(ctx, e.student, created.ID, "empty.pdf", nil); err == nil {
		t.Fatal("expected empty file validation error")
	}
	if _, err := e.svc.UploadSubmissionFile(ctx, e.student, created.ID, "big.pdf", bytes.Repeat([]byte("a"), maxSubmissionFileBytes+1)); err == nil {
		t.Fatal("expected size validation error")
	}
	if _, err := e.svc.UploadSubmissionFile(ctx, e.outsider, created.ID, "file.pdf", []byte("%PDF")); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}

	file, err := e.svc.UploadSubmissionFile(ctx, e.student, created.ID, "../folder/answer.pdf", []byte("%PDF-1.4 content"))
	if err != nil {
		t.Fatalf("UploadSubmissionFile: %v", err)
	}
	if file.FileName != "answer.pdf" || file.FileSize != 16 || file.UserID != "student" || file.MimeType == "" {
		t.Fatalf("unexpected file metadata: %+v", file)
	}

	// File-only submission is valid.
	saved, err := e.svc.Submit(ctx, e.student, created.ID, SubmitInput{Content: "  "})
	if err != nil {
		t.Fatalf("file-only submission should work: %v", err)
	}
	if saved.Content != "" || len(saved.Files) != 1 {
		t.Fatalf("unexpected submission: %+v", saved)
	}

	detail, err := e.svc.Get(ctx, e.student, created.ID)
	if err != nil || detail.MySubmission == nil || len(detail.MySubmission.Files) != 1 {
		t.Fatalf("detail missing file: %+v err=%v", detail, err)
	}
	managerDetail, err := e.svc.Get(ctx, e.teacher, created.ID)
	if err != nil || len(managerDetail.Submissions) != 1 || len(managerDetail.Submissions[0].Files) != 1 {
		t.Fatalf("manager detail missing file: %+v err=%v", managerDetail, err)
	}

	// Download permissions.
	_, reader, err := e.svc.GetSubmissionFile(ctx, e.student, created.ID, file.ID)
	if err != nil {
		t.Fatalf("GetSubmissionFile owner: %v", err)
	}
	data, _ := io.ReadAll(reader)
	_ = reader.Close()
	if string(data) != "%PDF-1.4 content" {
		t.Fatalf("unexpected file content: %q", data)
	}
	if _, _, err := e.svc.GetSubmissionFile(ctx, e.student2, created.ID, file.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other student should be forbidden, got %v", err)
	}
	if _, reader, err := e.svc.GetSubmissionFile(ctx, e.teacher, created.ID, file.ID); err != nil {
		t.Fatalf("manager download: %v", err)
	} else {
		_ = reader.Close()
	}
	if _, _, err := e.svc.GetSubmissionFile(ctx, e.teacher, created.ID, "missing"); !errors.Is(err, ErrSubmissionFileNotFound) {
		t.Fatalf("expected ErrSubmissionFileNotFound, got %v", err)
	}

	// Grading then file upload resets the grade.
	if _, err := e.svc.Grade(ctx, e.teacher, created.ID, "student", GradeInput{Grade: 15}); err != nil {
		t.Fatal(err)
	}
	*e.now = e.now.Add(time.Minute)
	second, err := e.svc.UploadSubmissionFile(ctx, e.student, created.ID, "notes.txt", []byte("notes"))
	if err != nil {
		t.Fatal(err)
	}
	sub, found, err := e.svc.repo.GetSubmission(ctx, created.ID, "student")
	if err != nil || !found || sub.Grade != nil {
		t.Fatalf("upload should reset grade: %+v err=%v", sub, err)
	}

	// Max files limit.
	for i := 0; i < maxSubmissionFiles-2; i++ {
		if _, err := e.svc.UploadSubmissionFile(ctx, e.student, created.ID, "extra.txt", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.UploadSubmissionFile(ctx, e.student, created.ID, "extra.txt", []byte("x")); err == nil {
		t.Fatal("expected max files validation error")
	}

	// Delete and manager permissions.
	if err := e.svc.DeleteSubmissionFile(ctx, e.student2, created.ID, second.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete, got %v", err)
	}
	if err := e.svc.DeleteSubmissionFile(ctx, e.student, created.ID, second.ID); err != nil {
		t.Fatalf("DeleteSubmissionFile: %v", err)
	}
	if _, err := e.store.Open(ctx, second.ID); err == nil {
		t.Fatal("deleted file should be removed from storage")
	}

	// Deleting assignment removes remaining files.
	ids, err := e.svc.fileIDsForAssignment(ctx, created.ID)
	if err != nil || len(ids) == 0 {
		t.Fatalf("expected files before delete: %v %v", ids, err)
	}
	if err := e.svc.Delete(ctx, e.teacher, created.ID); err != nil {
		t.Fatalf("Delete assignment: %v", err)
	}
	for _, id := range ids {
		if _, err := e.store.Open(ctx, id); err == nil {
			t.Errorf("file %s should be deleted with assignment", id)
		}
	}
	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"submission.file.uploaded", "submission.file.deleted"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}
