package assignments

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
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
	if _, err := db.ExecContext(context.Background(), `INSERT INTO courses (id) VALUES (?)`, "course1"); err != nil {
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
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc := NewService(db, checker, users, recorder)
	svc.now = func() time.Time { return now }
	return &env{
		svc:      svc,
		recorder: recorder,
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
	if _, err := e.svc.db.ExecContext(ctx, `DELETE FROM courses WHERE id = ?`, "course1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(ctx, e.teacher, second.ID); !errors.Is(err, ErrAssignmentNotFound) {
		t.Fatalf("assignment should be deleted with course, got %v", err)
	}
}
