package announcements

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
	checker  checkerFunc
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
		if p.UserID == "student" {
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", Enrolled: true}, nil
		}
		if p.UserID == "teacher" {
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", CanManage: true}, nil
		}
		return courseaccess.CourseRef{}, courseaccess.ErrForbidden
	})
	users := fakeUsers{users: map[string]directory.UserRef{
		"teacher": {ID: "teacher", Email: "teacher@example.com", DisplayName: "Teacher"},
		"student": {ID: "student", Email: "student@example.com", DisplayName: "Student"},
	}}
	recorder := &captureAudit{}
	svc := NewService(db, checker, users, recorder)
	svc.now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	return &env{
		svc:      svc,
		recorder: recorder,
		teacher:  testutil.Principal("teacher", "org1", authz.RoleTeacher),
		student:  testutil.Principal("student", "org1", authz.RoleStudent),
		checker:  checker,
	}
}

func TestAnnouncementValidationAndPermissions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Create(ctx, e.student, "course1", CreateInput{Title: "Hi", Body: "Body"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	_, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{Title: " ", Body: strings.Repeat("x", 20001)})
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields["title"] == "" || validation.Fields["body"] == "" {
		t.Fatalf("expected validation errors, got %v", err)
	}
	if _, err := e.svc.Create(ctx, e.teacher, "missing", CreateInput{Title: "T", Body: "B"}); !errors.Is(err, courseaccess.ErrNotFound) {
		t.Fatalf("expected course not found, got %v", err)
	}
	if _, err := e.svc.List(ctx, testutil.Principal("outsider", "org1", authz.RoleStudent), "course1"); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
}

func TestAnnouncementLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	created, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{Title: " Welcome ", Body: "  Hello class  "})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Title != "Welcome" || created.Body != "Hello class" || created.AuthorName != "teacher" || created.ID == "" {
		t.Fatalf("unexpected announcement: %+v", created)
	}
	if len(e.recorder.events) != 1 || e.recorder.events[0].Action != "announcement.created" {
		t.Fatalf("audit events: %+v", e.recorder.events)
	}

	list, err := e.svc.List(ctx, e.student, "course1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].AuthorName != "Teacher" {
		t.Fatalf("unexpected list: %+v", list)
	}

	title := "Updated"
	updated, err := e.svc.Update(ctx, e.teacher, created.ID, UpdateInput{Title: &title})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Title != "Updated" || updated.Body != "Hello class" {
		t.Fatalf("unexpected update: %+v", updated)
	}
	if _, err := e.svc.Update(ctx, e.student, created.ID, UpdateInput{Title: &title}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden update, got %v", err)
	}
	empty := ""
	if _, err := e.svc.Update(ctx, e.teacher, created.ID, UpdateInput{Title: &empty}); err == nil {
		t.Fatal("expected validation error")
	}
	if err := e.svc.Delete(ctx, e.student, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete, got %v", err)
	}
	if err := e.svc.Delete(ctx, e.teacher, created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := e.svc.Delete(ctx, e.teacher, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	list, err = e.svc.List(ctx, e.teacher, "course1")
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty list: %+v err=%v", list, err)
	}
	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"announcement.created", "announcement.updated", "announcement.deleted"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}

func TestAnnouncementCascadesOnCourseDelete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	created, err := e.svc.Create(ctx, e.teacher, "course1", CreateInput{Title: "T", Body: "B"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.db.ExecContext(ctx, e.svc.db.Rebind(`DELETE FROM courses WHERE id = ?`), "course1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(ctx, e.teacher, created.ID, UpdateInput{Title: &created.Title}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("announcement should be deleted with course, got %v", err)
	}
}
