package plugins

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/plugin"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(context.Context, auth.Principal, string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

func TestWidgetServiceDashboardAndCourse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins")
	exampleDir := filepath.Join("..", "..", "..", "examples", "plugins", "widget-demo")
	if err := os.MkdirAll(filepath.Join(dir, "widget-demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plugin.json", "plugin.wasm"} {
		raw, err := os.ReadFile(filepath.Join(exampleDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "widget-demo", name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A plugin whose widget action returns a non-widget document must be skipped.
	if err := os.MkdirAll(filepath.Join(dir, "bad-widget"), 0o755); err != nil {
		t.Fatal(err)
	}
	studyWasm, err := os.ReadFile(filepath.Join("..", "..", "..", "examples", "plugins", "study-tips", "plugin.wasm"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad-widget", "plugin.wasm"), studyWasm, 0o600); err != nil {
		t.Fatal(err)
	}
	badManifest := `{"id":"bad-widget","name":"Bad Widget","version":"1.0.0","api_version":1,
	  "capabilities":["widgets"],"actions":[{"name":"tip"}],
	  "widgets":[{"id":"broken","slot":"dashboard","action":"tip"}]}`
	if err := os.WriteFile(filepath.Join(dir, "bad-widget", "plugin.json"), []byte(badManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := plugin.Load(context.Background(), plugin.Options{
		Dir: dir, DataDir: t.TempDir(), Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("plugin.Load: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	db := testutil.DB(t, Migrations()...)
	svc := NewService(db, rt, &captureAudit{})
	svc.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	student := testutil.Principal("student", "org1", authz.RoleStudent)
	outsider := testutil.Principal("outsider", "org1", authz.RoleStudent)
	owner := testutil.Principal("owner", "org1", authz.RoleOwner)

	widgets := svc.DashboardWidgets(ctx, student, "fr")
	if len(widgets) != 1 {
		t.Fatalf("expected one dashboard widget, got %+v", widgets)
	}
	widget := widgets[0]
	if widget.PluginID != "widget-demo" || widget.WidgetID != "study-summary" || widget.Slot != "dashboard" ||
		widget.Title != "Study summary" || len(widget.Elements) != 4 {
		t.Fatalf("unexpected dashboard widget: %+v", widget)
	}
	if widget.Elements[0].Type != "text" || !strings.Contains(widget.Elements[0].Text, "séances") {
		t.Fatalf("widget did not use locale: %+v", widget.Elements[0])
	}
	if widget.Elements[2].Type != "list" || len(widget.Elements[2].Items) != 3 {
		t.Fatalf("unexpected list element: %+v", widget.Elements[2])
	}

	svc.SetCourseAccess(checkerFunc(func(_ context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
		switch {
		case courseID == "course1" && p.UserID == "student":
			return courseaccess.CourseRef{ID: "course1", OrgID: "org1", Title: "Widget Course", Enrolled: true}, nil
		case courseID == "missing":
			return courseaccess.CourseRef{}, courseaccess.ErrNotFound
		default:
			return courseaccess.CourseRef{}, courseaccess.ErrForbidden
		}
	}))
	courseWidgets, err := svc.CourseWidgets(ctx, student, "course1", "en")
	if err != nil || len(courseWidgets) != 1 {
		t.Fatalf("CourseWidgets: %+v err=%v", courseWidgets, err)
	}
	cw := courseWidgets[0]
	if cw.WidgetID != "course-context" || cw.Slot != "course" || len(cw.Elements) != 4 {
		t.Fatalf("unexpected course widget: %+v", cw)
	}
	if cw.Elements[1].Type != "stat" || cw.Elements[1].Label != "Course" || cw.Elements[1].Value != "Widget Course" {
		t.Fatalf("course context not passed to widget: %+v", cw.Elements[1])
	}
	if cw.Elements[3].Href != "/courses/course1" {
		t.Fatalf("unexpected course link: %+v", cw.Elements[3])
	}
	adminWidgets, err := svc.AdminWidgets(ctx, owner, "en")
	if err != nil || len(adminWidgets) != 1 || adminWidgets[0].Slot != "admin" ||
		adminWidgets[0].WidgetID != "admin-overview" || adminWidgets[0].Title != "Admin overview" {
		t.Fatalf("AdminWidgets: %+v err=%v", adminWidgets, err)
	}
	if elements := adminWidgets[0].Elements; len(elements) != 3 || elements[1].Value != "admin" {
		t.Fatalf("unexpected admin widget elements: %+v", elements)
	}
	if _, err := svc.AdminWidgets(ctx, student, "en"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student admin widget: expected forbidden, got %v", err)
	}
	if _, err := svc.CourseWidgets(ctx, outsider, "course1", "en"); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("outsider course widget: expected forbidden, got %v", err)
	}
	if _, err := svc.CourseWidgets(ctx, student, "missing", "en"); !errors.Is(err, courseaccess.ErrNotFound) {
		t.Fatalf("missing course widget: expected not found, got %v", err)
	}
}
