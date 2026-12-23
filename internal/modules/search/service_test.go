package search

import (
	"context"
	"errors"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type fakeProvider struct {
	results   []platformsearch.Result
	err       error
	lastLimit int
}

func (f *fakeProvider) Search(_ context.Context, _ auth.Principal, _ string, limit int) ([]platformsearch.Result, error) {
	f.lastLimit = limit
	return f.results, f.err
}

func TestQueryRanksDeduplicatesAndLimits(t *testing.T) {
	ctx := context.Background()
	principal := testutil.Principal("student", "org1", authz.RoleStudent)
	first := &fakeProvider{results: []platformsearch.Result{
		{Type: "assignment", ID: "a1", Title: "Graph traversal", URL: "/courses/c1"},
		{Type: "course", ID: "c1", Title: "Graph", URL: "/courses/c1"},
		{Type: "assignment", ID: "a1", Title: "Graph traversal", URL: "/courses/c1"},
	}}
	second := &fakeProvider{results: []platformsearch.Result{
		{Type: "quiz", ID: "q1", Title: "Graph quiz", URL: "/courses/c1/quizzes"},
		{Type: "assignment", ID: "a2", Title: "Algorithms graph theory", URL: "/courses/c1"},
	}}
	svc := NewService(first, nil, second)
	results, err := svc.Query(ctx, principal, "graph", 3)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %+v", results)
	}
	if results[0].Type != "course" || results[0].Title != "Graph" {
		t.Fatalf("exact title should rank first: %+v", results)
	}
	if results[1].Type != "assignment" || results[1].ID != "a1" ||
		results[2].Type != "quiz" || results[2].ID != "q1" {
		t.Fatalf("expected prefix title type ordering: %+v", results)
	}
	if first.lastLimit != 3 || second.lastLimit != 3 {
		t.Fatalf("providers did not receive limit: %d %d", first.lastLimit, second.lastLimit)
	}
	// Default and capped limits.
	if _, err := svc.Query(ctx, principal, "graph", 0); err != nil || first.lastLimit != platformsearch.DefaultLimit {
		t.Fatalf("default limit not applied: last=%d err=%v", first.lastLimit, err)
	}
	if _, err := svc.Query(ctx, principal, "graph", 999); err != nil || first.lastLimit != platformsearch.MaxLimit {
		t.Fatalf("max limit not applied: last=%d err=%v", first.lastLimit, err)
	}

	failing := &fakeProvider{err: errors.New("boom")}
	if _, err := NewService(failing).Query(ctx, principal, "graph", 5); err == nil {
		t.Fatal("expected provider error")
	}
	if results, err := NewService().Query(ctx, principal, "graph", 5); err != nil || len(results) != 0 {
		t.Fatalf("empty service: %+v err=%v", results, err)
	}
}
