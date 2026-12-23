package forums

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
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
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

func newEnv(t *testing.T) (*Service, auth.Principal, auth.Principal, auth.Principal) {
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
		case "student", "student2":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", Enrolled: true}, nil
		default:
			return courseaccess.CourseRef{}, courseaccess.ErrForbidden
		}
	})
	users := fakeUsers{
		"teacher":  {ID: "teacher", Email: "teacher@example.com", DisplayName: "Teacher"},
		"student":  {ID: "student", Email: "student@example.com", DisplayName: "Student"},
		"student2": {ID: "student2", Email: "student2@example.com", DisplayName: "Student Two"},
	}
	svc := NewService(db, checker, users, &captureAudit{})
	svc.now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	return svc, testutil.Principal("teacher", "org1", authz.RoleTeacher),
		testutil.Principal("student", "org1", authz.RoleStudent),
		testutil.Principal("student2", "org1", authz.RoleStudent)
}

func TestForumLifecycle(t *testing.T) {
	svc, teacher, student, student2 := newEnv(t)
	ctx := context.Background()

	if _, err := svc.CreateForum(ctx, student, "course1", ForumInput{Title: "No"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	if _, err := svc.CreateForum(ctx, teacher, "course1", ForumInput{Title: " "}); err == nil {
		t.Fatal("expected validation error")
	}
	forum, err := svc.CreateForum(ctx, teacher, "course1", ForumInput{Title: "General", Description: "News"})
	if err != nil {
		t.Fatalf("CreateForum: %v", err)
	}
	if _, err := svc.CreateDiscussion(ctx, student, forum.ID, DiscussionInput{Title: "", Body: "x"}); err == nil {
		t.Fatal("expected title validation")
	}
	disc, err := svc.CreateDiscussion(ctx, student, forum.ID, DiscussionInput{Title: "Question", Body: "How are you?"})
	if err != nil {
		t.Fatalf("CreateDiscussion: %v", err)
	}
	post, err := svc.CreatePost(ctx, teacher, disc.ID, PostInput{Body: "Welcome!"})
	if err != nil {
		t.Fatalf("CreatePost: %v", err)
	}
	if _, err := svc.CreatePost(ctx, student, disc.ID, PostInput{Body: " "}); err == nil {
		t.Fatal("expected body validation")
	}
	detail, err := svc.GetForum(ctx, student, forum.ID)
	if err != nil || len(detail.Discussions) != 1 || detail.Discussions[0].AuthorName != "Student" || detail.Discussions[0].PostCount != 1 {
		t.Fatalf("GetForum: %+v err=%v", detail, err)
	}
	discDetail, err := svc.GetDiscussion(ctx, student, disc.ID)
	if err != nil || len(discDetail.Posts) != 1 || discDetail.Posts[0].AuthorName != "Teacher" {
		t.Fatalf("GetDiscussion: %+v err=%v", discDetail, err)
	}
	if err := svc.DeletePost(ctx, student2, post.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete post, got %v", err)
	}
	if err := svc.DeletePost(ctx, teacher, post.ID); err != nil {
		t.Fatalf("DeletePost: %v", err)
	}
	if err := svc.DeleteDiscussion(ctx, student2, disc.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete discussion, got %v", err)
	}
	if err := svc.DeleteDiscussion(ctx, student, disc.ID); err != nil {
		t.Fatalf("author delete discussion: %v", err)
	}
	if _, err := svc.GetDiscussion(ctx, student, disc.ID); !errors.Is(err, ErrDiscussionNotFound) {
		t.Fatalf("expected ErrDiscussionNotFound, got %v", err)
	}
	name := "General 2"
	if updated, err := svc.UpdateForum(ctx, teacher, forum.ID, UpdateForumInput{Title: &name}); err != nil || updated.Title != name {
		t.Fatalf("UpdateForum: %+v err=%v", updated, err)
	}
	if err := svc.DeleteForum(ctx, teacher, forum.ID); err != nil {
		t.Fatalf("DeleteForum: %v", err)
	}
	if _, err := svc.GetForum(ctx, teacher, forum.ID); !errors.Is(err, ErrForumNotFound) {
		t.Fatalf("expected ErrForumNotFound, got %v", err)
	}
	if err := svc.DeletePost(ctx, teacher, "missing"); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("expected ErrPostNotFound, got %v", err)
	}
}
