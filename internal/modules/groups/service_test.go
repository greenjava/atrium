package groups

import (
	"context"
	"errors"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/cohortdir"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type fakeOrgs map[string]bool

func (f fakeOrgs) IsMember(_ context.Context, _, userID string) (bool, error) { return f[userID], nil }

type fakeEnrolments map[string]bool

func (f fakeEnrolments) IsEnrolled(_ context.Context, _, userID string) (bool, error) {
	return f[userID], nil
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func newEnv(t *testing.T) (*Service, *captureAudit, auth.Principal) {
	t.Helper()
	orgsTable := database.Migration{Module: "orgs", Version: 1, Name: "stub", SQL: `CREATE TABLE orgs (id TEXT PRIMARY KEY);`}
	coursesTable := database.Migration{Module: "courses", Version: 1, Name: "stub", SQL: `CREATE TABLE courses (id TEXT PRIMARY KEY);`}
	db := testutil.DB(t, append([]database.Migration{orgsTable, coursesTable}, Migrations()...)...)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO orgs (id) VALUES ('org1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO courses (id) VALUES ('course1')`); err != nil {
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
	orgs := fakeOrgs{"u1": true, "u2": true, "u3": true}
	enrolments := fakeEnrolments{"u1": true, "u2": true}
	rec := &captureAudit{}
	svc := NewService(db, checker, orgs, enrolments, rec)
	return svc, rec, testutil.Principal("owner", "org1", authz.RoleOwner)
}

func TestCohortsLifecycleAndPermissions(t *testing.T) {
	svc, rec, owner := newEnv(t)
	ctx := context.Background()
	teacher := testutil.Principal("teacher", "org1", authz.RoleTeacher)
	student := testutil.Principal("student", "org1", authz.RoleStudent)

	if _, err := svc.CreateCohort(ctx, teacher, CreateInput{Name: "No"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden create, got %v", err)
	}
	if _, err := svc.ListCohorts(ctx, student); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden list, got %v", err)
	}
	if _, err := svc.CreateCohort(ctx, owner, CreateInput{Name: " "}); err == nil {
		t.Fatal("expected name validation error")
	}
	cohort, err := svc.CreateCohort(ctx, owner, CreateInput{Name: " 2026 ", Description: "First year"})
	if err != nil {
		t.Fatalf("CreateCohort: %v", err)
	}
	if cohort.Name != "2026" || cohort.MemberCount != 0 {
		t.Fatalf("unexpected cohort: %+v", cohort)
	}

	if _, err := svc.SetCohortMembers(ctx, owner, cohort.ID, SetMembersInput{UserIDs: []string{"u1", "u1"}}); err == nil {
		t.Fatal("expected duplicate validation")
	}
	if _, err := svc.SetCohortMembers(ctx, owner, cohort.ID, SetMembersInput{UserIDs: []string{"missing"}}); err == nil {
		t.Fatal("expected non-member validation")
	}
	updated, err := svc.SetCohortMembers(ctx, owner, cohort.ID, SetMembersInput{UserIDs: []string{"u1", "u2"}})
	if err != nil {
		t.Fatalf("SetCohortMembers: %v", err)
	}
	if updated.MemberCount != 2 {
		t.Fatalf("unexpected members: %+v", updated)
	}
	ids, err := svc.MemberIDs(ctx, "org1", cohort.ID)
	if err != nil || len(ids) != 2 {
		t.Fatalf("MemberIDs: %v %v", ids, err)
	}
	if _, err := svc.MemberIDs(ctx, "other", cohort.ID); !errors.Is(err, cohortdir.ErrNotFound) {
		t.Fatalf("expected cohortdir.ErrNotFound, got %v", err)
	}
	list, err := svc.ListCohorts(ctx, teacher)
	if err != nil || len(list) != 1 || list[0].MemberCount != 2 {
		t.Fatalf("teacher list should work: %+v %v", list, err)
	}
	name := "2025"
	renamed, err := svc.UpdateCohort(ctx, owner, cohort.ID, UpdateInput{Name: &name})
	if err != nil || renamed.Name != "2025" {
		t.Fatalf("UpdateCohort: %+v %v", renamed, err)
	}
	if err := svc.DeleteCohort(ctx, teacher, cohort.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete, got %v", err)
	}
	if err := svc.DeleteCohort(ctx, owner, cohort.ID); err != nil {
		t.Fatalf("DeleteCohort: %v", err)
	}
	actions := map[string]bool{}
	for _, event := range rec.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"cohort.created", "cohort.members.updated", "cohort.updated", "cohort.deleted"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}

func TestCourseGroupsLifecycle(t *testing.T) {
	svc, rec, owner := newEnv(t)
	ctx := context.Background()
	teacher := testutil.Principal("teacher", "org1", authz.RoleTeacher)
	student := testutil.Principal("student", "org1", authz.RoleStudent)

	if _, err := svc.CreateGroup(ctx, student, "course1", CreateInput{Name: "No"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden create, got %v", err)
	}
	if _, err := svc.CreateGroup(ctx, teacher, "course1", CreateInput{Name: " "}); err == nil {
		t.Fatal("expected validation error")
	}
	group, err := svc.CreateGroup(ctx, teacher, "course1", CreateInput{Name: "Group A", Description: "Lab"})
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := svc.SetGroupMembers(ctx, teacher, group.ID, SetMembersInput{UserIDs: []string{"u3"}}); err == nil {
		t.Fatal("expected non-enrolled validation")
	}
	members, err := svc.SetGroupMembers(ctx, teacher, group.ID, SetMembersInput{UserIDs: []string{"u1", "u2"}})
	if err != nil || members.MemberCount != 2 {
		t.Fatalf("SetGroupMembers: %+v %v", members, err)
	}
	list, err := svc.ListGroups(ctx, teacher, "course1")
	if err != nil || len(list) != 1 || list[0].MemberCount != 2 {
		t.Fatalf("ListGroups: %+v %v", list, err)
	}
	if _, err := svc.ListGroups(ctx, student, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden list, got %v", err)
	}
	name := "Group B"
	if renamed, err := svc.UpdateGroup(ctx, teacher, group.ID, UpdateInput{Name: &name}); err != nil || renamed.Name != "Group B" {
		t.Fatalf("UpdateGroup: %+v %v", renamed, err)
	}
	if err := svc.DeleteGroup(ctx, teacher, group.ID); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	if err := svc.DeleteGroup(ctx, owner, group.ID); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("expected ErrGroupNotFound, got %v", err)
	}
	actions := map[string]bool{}
	for _, event := range rec.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"group.created", "group.members.updated", "group.updated", "group.deleted"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}
