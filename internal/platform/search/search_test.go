package search

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type listingChecker struct {
	courses []courseaccess.CourseRef
}

func (c listingChecker) CheckAccess(context.Context, auth.Principal, string) (courseaccess.CourseRef, error) {
	return courseaccess.CourseRef{}, courseaccess.ErrForbidden
}

func (c listingChecker) AccessibleCourses(context.Context, auth.Principal) ([]courseaccess.CourseRef, error) {
	return c.courses, nil
}

type plainChecker struct{}

func (plainChecker) CheckAccess(context.Context, auth.Principal, string) (courseaccess.CourseRef, error) {
	return courseaccess.CourseRef{}, nil
}

func TestHelpers(t *testing.T) {
	if query, ok := NormalizeQuery("  graph  "); !ok || query != "graph" {
		t.Fatalf("NormalizeQuery valid: %q %v", query, ok)
	}
	for _, bad := range []string{"", " ", "a", strings.Repeat("x", MaxQueryRunes+1)} {
		if _, ok := NormalizeQuery(bad); ok {
			t.Errorf("NormalizeQuery accepted %q", bad)
		}
	}
	if got := LikePattern(`100%_a\`); got != `%100\%\_a\\%` {
		t.Fatalf("LikePattern = %q", got)
	}
	if got := Placeholders(3); got != "?,?,?" {
		t.Fatalf("Placeholders(3) = %q", got)
	}
	if got := Placeholders(0); got != "" {
		t.Fatalf("Placeholders(0) = %q", got)
	}

	short := Snippet("  line one\n\tline   two ", "line")
	if short != "line one line two" {
		t.Fatalf("short snippet = %q", short)
	}
	long := strings.Repeat("alpha ", 30) + "needle " + strings.Repeat("beta ", 40)
	snippet := Snippet(long, "needle")
	if !strings.Contains(snippet, "needle") || !strings.Contains(snippet, "…") {
		t.Fatalf("unexpected long snippet: %q", snippet)
	}
	if empty := Snippet("   ", "x"); empty != "" {
		t.Fatalf("empty snippet = %q", empty)
	}

	ctx := context.Background()
	principal := testutil.Principal("student", "org1", authz.RoleStudent)
	checker := listingChecker{courses: []courseaccess.CourseRef{
		{ID: "c2", Title: "Two", Enrolled: true},
		{ID: "c1", Title: "One", CanManage: true},
		{ID: "c1", Title: "Duplicate", CanManage: true},
	}}
	scope, ids, err := AccessibleCourses(ctx, checker, principal)
	if err != nil || len(scope) != 2 || len(ids) != 2 || ids[0] != "c1" || ids[1] != "c2" || scope["c1"].Title != "One" {
		t.Fatalf("AccessibleCourses: scope=%+v ids=%v err=%v", scope, ids, err)
	}
	if _, _, err := AccessibleCourses(ctx, plainChecker{}, principal); !errors.Is(err, ErrCourseListingUnavailable) {
		t.Fatalf("expected ErrCourseListingUnavailable, got %v", err)
	}
}
