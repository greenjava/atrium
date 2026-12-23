package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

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

type memoryStore struct{ files map[string][]byte }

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

type fakeUsers map[string]directory.UserRef

func (f fakeUsers) FindByEmail(context.Context, string) (directory.UserRef, error) {
	return directory.UserRef{}, directory.ErrUserNotFound
}

func (f fakeUsers) ByIDs(_ context.Context, ids []string) (map[string]directory.UserRef, error) {
	out := map[string]directory.UserRef{}
	for _, id := range ids {
		if u, ok := f[id]; ok {
			out[id] = u
		}
	}
	return out, nil
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func newTestService(t *testing.T) (*Service, *memoryStore, auth.Principal, auth.Principal, auth.Principal) {
	t.Helper()
	db := testutil.DB(t, append([]database.Migration{
		{Module: "courses", Version: 1, Name: "stub", SQL: `CREATE TABLE courses (id TEXT PRIMARY KEY); INSERT INTO courses (id) VALUES ('course1');`},
	}, Migrations()...)...)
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
	users := fakeUsers{
		"teacher": {ID: "teacher", Email: "teacher@example.com", DisplayName: "Teacher"},
		"student": {ID: "student", Email: "student@example.com", DisplayName: "Student"},
	}
	store := &memoryStore{files: map[string][]byte{}}
	svc := NewService(db, checker, users, store, &captureAudit{})
	return svc, store,
		testutil.Principal("teacher", "org1", authz.RoleTeacher),
		testutil.Principal("student", "org1", authz.RoleStudent),
		testutil.Principal("outsider", "org1", authz.RoleStudent)
}

func TestCourseFileLifecycle(t *testing.T) {
	svc, store, teacher, student, outsider := newTestService(t)
	ctx := context.Background()

	if _, err := svc.Upload(ctx, student, "course1", UploadInput{FileName: "notes.pdf", Data: []byte("x")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student upload: expected forbidden, got %v", err)
	}
	for _, tc := range []UploadInput{
		{FileName: "bad.exe", Data: []byte("x")},
		{FileName: "empty.pdf", Data: nil},
	} {
		if _, err := svc.Upload(ctx, teacher, "course1", tc); err == nil {
			t.Errorf("expected validation error for %+v", tc)
		}
	}
	file, err := svc.Upload(ctx, teacher, "course1", UploadInput{
		FileName: " ../../notes.csv", Title: "Syllabus", Description: "Week 1", Data: []byte("a,b\n1,2\n"),
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if file.FileName != "notes.csv" || file.Title != "Syllabus" || file.FileSize != 8 ||
		file.MimeType != "text/csv; charset=utf-8" {
		t.Fatalf("unexpected file: %+v", file)
	}
	list, err := svc.List(ctx, student, "course1")
	if err != nil || len(list) != 1 || list[0].UploaderName != "Teacher" || list[0].CanManage {
		t.Fatalf("List: %+v err=%v", list, err)
	}
	if _, err := svc.List(ctx, outsider, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider list: expected forbidden, got %v", err)
	}
	got, reader, err := svc.Download(ctx, student, file.ID)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	data, _ := io.ReadAll(reader)
	_ = reader.Close()
	if got.FileName != "notes.csv" || string(data) != "a,b\n1,2\n" {
		t.Fatalf("unexpected download: %+v %q", got, data)
	}
	if _, _, err := svc.Download(ctx, outsider, file.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider download: expected forbidden, got %v", err)
	}
	if _, _, err := svc.Download(ctx, student, "missing"); !errors.Is(err, ErrFileNotFound) {
		t.Fatalf("expected ErrFileNotFound, got %v", err)
	}
	if err := svc.Delete(ctx, student, file.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student delete: expected forbidden, got %v", err)
	}
	keys, err := svc.BackupFileKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0] != file.ID {
		t.Fatalf("BackupFileKeys: %v err=%v", keys, err)
	}
	if err := svc.Delete(ctx, teacher, file.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := store.files[file.ID]; ok {
		t.Fatal("stored content should be deleted")
	}
	if err := svc.Delete(ctx, teacher, file.ID); !errors.Is(err, ErrFileNotFound) {
		t.Fatalf("expected ErrFileNotFound, got %v", err)
	}

	second, err := svc.Upload(ctx, teacher, "course1", UploadInput{FileName: "image.png", Data: []byte("png")})
	if err != nil {
		t.Fatal(err)
	}
	if second.Title != "image.png" {
		t.Fatalf("expected fallback title, got %q", second.Title)
	}
	if err := svc.CleanupCourseFiles(ctx, "course1"); err != nil {
		t.Fatalf("CleanupCourseFiles: %v", err)
	}
	if _, ok := store.files[second.ID]; ok {
		t.Fatal("cleanup should remove stored files")
	}
}
