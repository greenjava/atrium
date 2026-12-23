package calendar

import (
	"context"
	"errors"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type fakeSource struct{ items []SourceItem }

func (f fakeSource) CourseDeadlines(context.Context, string) ([]SourceItem, error) {
	return f.items, nil
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func newEnv(t *testing.T) (*Service, auth.Principal, auth.Principal) {
	t.Helper()
	db := testutil.DB(t, append([]database.Migration{
		{Module: "courses", Version: 1, Name: "stub", SQL: `CREATE TABLE courses (id TEXT PRIMARY KEY);`},
	}, Migrations()...)...)
	if _, err := db.ExecContext(context.Background(), `INSERT INTO courses (id) VALUES ('course1')`); err != nil {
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
		default:
			return courseaccess.CourseRef{}, courseaccess.ErrForbidden
		}
	})
	svc := NewService(db, checker,
		fakeSource{items: []SourceItem{{ID: "a1", Type: "assignment", Title: "Essay", StartsAt: "2026-02-01T10:00:00Z"}}},
		fakeSource{items: []SourceItem{{ID: "q1", Type: "quiz", Title: "QCM", StartsAt: "2026-02-02T10:00:00Z"}}},
		&captureAudit{},
	)
	return svc, testutil.Principal("teacher", "org1", authz.RoleTeacher), testutil.Principal("student", "org1", authz.RoleStudent)
}

func TestCalendarEventsAndDeadlines(t *testing.T) {
	svc, teacher, student := newEnv(t)
	ctx := context.Background()

	if _, err := svc.CreateEvent(ctx, student, "course1", CreateInput{Title: "No", StartsAt: "2026-02-03T10:00:00Z"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	if _, err := svc.CreateEvent(ctx, teacher, "course1", CreateInput{Title: "Bad", StartsAt: "tomorrow"}); err == nil {
		t.Fatal("expected date validation")
	}
	event, err := svc.CreateEvent(ctx, teacher, "course1", CreateInput{
		Title: "Holiday", Description: "Week off", StartsAt: "2026-02-03T10:00:00+01:00", EndsAt: "2026-02-03T12:00:00+01:00",
	})
	if err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	if event.StartsAt != "2026-02-03T09:00:00Z" || event.EndsAt != "2026-02-03T11:00:00Z" || !event.Editable || event.Key != "event:"+event.ID {
		t.Fatalf("unexpected event: %+v", event)
	}
	events, err := svc.ListEvents(ctx, student, "course1")
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) != 3 || events[0].Type != "assignment" || events[1].Type != "quiz" || events[2].Type != "event" {
		t.Fatalf("unexpected merged events: %+v", events)
	}
	title := "Holiday updated"
	updated, err := svc.UpdateEvent(ctx, teacher, event.ID, UpdateInput{Title: &title})
	if err != nil || updated.Title != title {
		t.Fatalf("UpdateEvent: %+v err=%v", updated, err)
	}
	if _, err := svc.UpdateEvent(ctx, student, event.ID, UpdateInput{Title: &title}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden update, got %v", err)
	}
	if err := svc.DeleteEvent(ctx, student, event.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete, got %v", err)
	}
	if err := svc.DeleteEvent(ctx, teacher, event.ID); err != nil {
		t.Fatalf("DeleteEvent: %v", err)
	}
	if err := svc.DeleteEvent(ctx, teacher, event.ID); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("expected ErrEventNotFound, got %v", err)
	}
}
