package scorm

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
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

type memoryStore struct{ files map[string][]byte }

func newMemoryStore() *memoryStore { return &memoryStore{files: map[string][]byte{}} }

func (m *memoryStore) Save(_ context.Context, key string, data []byte) error {
	m.files[key] = append([]byte(nil), data...)
	return nil
}

func (m *memoryStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := m.files[key]
	if !ok {
		return nil, errors.New("missing")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (m *memoryStore) Delete(_ context.Context, key string) error {
	delete(m.files, key)
	return nil
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

const testManifest = `<?xml version="1.0" encoding="UTF-8"?>
<manifest identifier="demo" xmlns="http://www.imsproject.org/xsd/imscp_rootv1p1p2">
  <metadata><schemaversion>1.2</schemaversion></metadata>
  <organizations default="ORG-1">
    <organization identifier="ORG-1">
      <title>Demo Course</title>
      <item identifier="ITEM-1" identifierref="RES-1"><title>Lesson</title></item>
    </organization>
  </organizations>
  <resources>
    <resource identifier="RES-1" type="webcontent" href="content/index.html">
      <file href="content/index.html"/>
      <file href="content/app.js"/>
    </resource>
  </resources>
</manifest>`

func zipPackage(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newTestService(t *testing.T) (*Service, *memoryStore, auth.Principal, auth.Principal, auth.Principal) {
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
	store := newMemoryStore()
	svc := NewService(db, checker, store, &captureAudit{})
	return svc, store,
		testutil.Principal("teacher", "org1", authz.RoleTeacher),
		testutil.Principal("student", "org1", authz.RoleStudent),
		testutil.Principal("outsider", "org1", authz.RoleStudent)
}

func TestSCORMPackageLifecycle(t *testing.T) {
	svc, store, teacher, student, outsider := newTestService(t)
	ctx := context.Background()
	data := zipPackage(t, map[string]string{
		"imsmanifest.xml":    testManifest,
		"content/index.html": "<html><body>Hello SCORM</body></html>",
		"content/app.js":     "console.log('ok');",
	})

	if _, err := svc.Upload(ctx, student, "course1", "", data); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student upload: expected forbidden, got %v", err)
	}
	pkg, err := svc.Upload(ctx, teacher, "course1", "", data)
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if pkg.Title != "Demo Course" || pkg.LaunchPath != "content/index.html" || pkg.Version != "1.2" || pkg.FileSize != len(data) {
		t.Fatalf("unexpected package: %+v", pkg)
	}
	list, err := svc.List(ctx, student, "course1")
	if err != nil || len(list) != 1 || list[0].ID != pkg.ID {
		t.Fatalf("List: %+v err=%v", list, err)
	}
	content, err := svc.OpenContent(ctx, student, pkg.ID, "")
	if err != nil || !strings.Contains(string(content.Data), "Hello SCORM") || !strings.HasPrefix(content.MimeType, "text/html") {
		t.Fatalf("OpenContent launch: %+v err=%v", content, err)
	}
	asset, err := svc.OpenContent(ctx, student, pkg.ID, "content/app.js")
	if err != nil || string(asset.Data) != "console.log('ok');" {
		t.Fatalf("OpenContent asset: %+v err=%v", asset, err)
	}
	if _, err := svc.OpenContent(ctx, student, pkg.ID, "missing.txt"); !errors.Is(err, ErrContentNotFound) {
		t.Fatalf("expected content not found, got %v", err)
	}
	if _, err := svc.OpenContent(ctx, outsider, pkg.ID, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider content: expected forbidden, got %v", err)
	}

	attempt, err := svc.UpsertAttempt(ctx, student, pkg.ID, AttemptInput{Status: "passed", Score: 8, MaxScore: 10})
	if err != nil || attempt.Status != "passed" || attempt.Score != 8 {
		t.Fatalf("UpsertAttempt: %+v err=%v", attempt, err)
	}
	if _, err := svc.UpsertAttempt(ctx, student, pkg.ID, AttemptInput{Status: "bad"}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("expected invalid status, got %v", err)
	}
	if _, err := svc.UpsertAttempt(ctx, student, pkg.ID, AttemptInput{Status: "completed", Score: 12, MaxScore: 10}); err == nil {
		t.Fatal("expected score validation error")
	}
	got, err := svc.GetAttempt(ctx, student, pkg.ID)
	if err != nil || got.Status != "passed" || got.Score != 8 {
		t.Fatalf("GetAttempt: %+v err=%v", got, err)
	}
	if _, err := svc.ListAttempts(ctx, student, pkg.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student list attempts: expected forbidden, got %v", err)
	}
	attempts, err := svc.ListAttempts(ctx, teacher, pkg.ID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("ListAttempts: %+v err=%v", attempts, err)
	}

	if err := svc.Delete(ctx, student, pkg.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student delete: expected forbidden, got %v", err)
	}
	if err := svc.Delete(ctx, teacher, pkg.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := svc.Get(ctx, teacher, pkg.ID); !errors.Is(err, ErrPackageNotFound) {
		t.Fatalf("expected package not found, got %v", err)
	}
	if _, ok := store.files[pkg.ID]; ok {
		t.Fatal("archive should be removed from store")
	}

	// Course cleanup removes stored packages.
	pkg2, err := svc.Upload(ctx, teacher, "course1", "Custom title", data)
	if err != nil || pkg2.Title != "Custom title" {
		t.Fatalf("Upload custom title: %+v err=%v", pkg2, err)
	}
	if err := svc.CleanupCourseFiles(ctx, "course1"); err != nil {
		t.Fatalf("CleanupCourseFiles: %v", err)
	}
	if _, ok := store.files[pkg2.ID]; ok {
		t.Fatal("course cleanup should remove archive")
	}
}

func TestSCORMRejectsInvalidPackages(t *testing.T) {
	svc, _, teacher, _, _ := newTestService(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		files map[string]string
	}{
		{"not zip", nil},
		{"missing manifest", map[string]string{"index.html": "x"}},
		{"unsafe path", map[string]string{"imsmanifest.xml": testManifest, "content/index.html": "x", "../evil": "bad"}},
		{"missing launch", map[string]string{"imsmanifest.xml": testManifest, "content/app.js": "x"}},
		{"bad xml", map[string]string{"imsmanifest.xml": "<manifest"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var data []byte
			if tc.files == nil {
				data = []byte("not a zip")
			} else {
				data = zipPackage(t, tc.files)
			}
			_, err := svc.Upload(ctx, teacher, "course1", "", data)
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields["file"] == "" {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
}
