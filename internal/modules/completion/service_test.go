package completion

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/notify"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type fakeSource struct{ data ProgressData }

func (f fakeSource) CourseProgress(context.Context, auth.Principal, string) (ProgressData, error) {
	return f.data, nil
}

type captureNotifier struct{ items []notify.Notification }

func (c *captureNotifier) Notify(_ context.Context, n notify.Notification, userIDs ...string) error {
	for _, id := range userIDs {
		n.DedupeKey = id + ":" + n.DedupeKey
		c.items = append(c.items, n)
	}
	return nil
}

func (c *captureNotifier) NotifyCourse(context.Context, notify.Notification, string, string) error {
	return nil
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func TestCompletionSettingsAndProgress(t *testing.T) {
	db := testutil.DB(t, append([]database.Migration{
		{Module: "courses", Version: 1, Name: "stub", SQL: `CREATE TABLE courses (id TEXT PRIMARY KEY); INSERT INTO courses (id) VALUES ('course1');`},
	}, Migrations()...)...)
	checker := checkerFunc(func(_ context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
		if courseID != "course1" {
			return courseaccess.CourseRef{}, courseaccess.ErrNotFound
		}
		switch p.UserID {
		case "teacher":
			return courseaccess.CourseRef{ID: courseID, Title: "Physics", CanManage: true}, nil
		case "s1", "s2":
			return courseaccess.CourseRef{ID: courseID, Title: "Physics", Enrolled: true}, nil
		default:
			return courseaccess.CourseRef{}, courseaccess.ErrForbidden
		}
	})
	source := fakeSource{data: ProgressData{
		CourseTitle: "Physics",
		Students: []StudentData{
			{UserID: "s1", Email: "s1@example.com", DisplayName: "Student 1", GradePercentage: 75},
			{UserID: "s2", Email: "s2@example.com", DisplayName: "Student 2", GradePercentage: 50},
		},
		AssignmentTotal: 2, AssignmentsSubmitted: map[string]int{"s1": 2, "s2": 1},
		QuizTotal: 2, QuizzesAttempted: map[string]int{"s1": 2, "s2": 2},
		QuizzesPassed: map[string]int{"s1": 2, "s2": 1},
	}}
	notifier := &captureNotifier{}
	rec := &captureAudit{}
	svc := NewService(db, checker, source, rec, notifier)
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	ctx := context.Background()
	teacher := testutil.Principal("teacher", "org1", authz.RoleTeacher)
	s1 := testutil.Principal("s1", "org1", authz.RoleStudent)
	outsider := testutil.Principal("outsider", "org1", authz.RoleStudent)

	defaults, err := svc.GetSettings(ctx, teacher, "course1")
	if err != nil || defaults.Enabled || !defaults.RequireAssignments || !defaults.RequireQuizzes || defaults.MinGradePercent != 0 {
		t.Fatalf("unexpected defaults: %+v err=%v", defaults, err)
	}
	if _, err := svc.GetSettings(ctx, s1, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student settings: expected forbidden, got %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, s1, "course1", Settings{Enabled: true}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student update: expected forbidden, got %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, teacher, "course1", Settings{Enabled: true, MinGradePercent: 101}); err == nil {
		t.Fatal("expected min grade validation error")
	}
	// Disabled by default: nobody completes.
	before, err := svc.CourseCompletion(ctx, teacher, "course1")
	if err != nil || before.Enabled || before.CompletedCount != 0 || len(before.Students) != 2 {
		t.Fatalf("disabled report: %+v err=%v", before, err)
	}
	settings, err := svc.UpdateSettings(ctx, teacher, "course1", Settings{
		Enabled: true, RequireAssignments: true, RequireQuizzes: true, MinGradePercent: 60,
	})
	if err != nil || !settings.Enabled || settings.MinGradePercent != 60 {
		t.Fatalf("UpdateSettings: %+v err=%v", settings, err)
	}
	report, err := svc.CourseCompletion(ctx, teacher, "course1")
	if err != nil {
		t.Fatalf("CourseCompletion: %v", err)
	}
	if report.StudentCount != 2 || report.CompletedCount != 1 || !report.Students[0].Complete ||
		report.Students[0].CompletedAt == "" || report.Students[1].Complete {
		t.Fatalf("unexpected report: %+v", report)
	}
	if report.Students[1].MeetsCriteria {
		t.Fatalf("s2 must not meet criteria: %+v", report.Students[1])
	}
	if len(notifier.items) != 1 || notifier.items[0].Type != "course.completed" || notifier.items[0].DedupeKey != "s1:" {
		t.Fatalf("unexpected notifications: %+v", notifier.items)
	}
	// Re-running does not duplicate completions or notifications.
	again, err := svc.CourseCompletion(ctx, teacher, "course1")
	if err != nil || again.CompletedCount != 1 || len(notifier.items) != 1 {
		t.Fatalf("repeat report: %+v err=%v notifications=%d", again, err, len(notifier.items))
	}
	// Student sees only their own row.
	own, err := svc.CourseCompletion(ctx, s1, "course1")
	if err != nil || len(own.Students) != 1 || own.Students[0].UserID != "s1" || !own.Students[0].Complete {
		t.Fatalf("student report: %+v err=%v", own, err)
	}
	if _, err := svc.CourseCompletion(ctx, outsider, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider report: expected forbidden, got %v", err)
	}
	// Completion persists even if criteria become stricter.
	if _, err := svc.UpdateSettings(ctx, teacher, "course1", Settings{
		Enabled: true, RequireAssignments: true, RequireQuizzes: true, MinGradePercent: 90,
	}); err != nil {
		t.Fatal(err)
	}
	afterChange, err := svc.CourseCompletion(ctx, teacher, "course1")
	if err != nil || !afterChange.Students[0].Complete || afterChange.Students[0].CompletedAt != report.Students[0].CompletedAt {
		t.Fatalf("completion should persist: %+v err=%v", afterChange, err)
	}
	actions := map[string]bool{}
	for _, event := range rec.events {
		actions[event.Action] = true
	}
	if !actions["course.completion.settings.updated"] {
		t.Fatalf("missing settings audit event: %+v", rec.events)
	}
}
