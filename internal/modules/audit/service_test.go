package audit

import (
	"context"
	"testing"

	platformaudit "github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

func TestRecordAndList(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	svc := NewService(db)
	ctx := context.Background()

	if err := svc.Record(ctx, platformaudit.Event{
		OrgID: "org1", ActorID: "u1", Action: "course.created", TargetType: "course", TargetID: "c1",
		Metadata: map[string]any{"title": "Math"},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := svc.Record(ctx, platformaudit.Event{
		OrgID: "org1", ActorID: "u1", Action: "course.deleted", TargetType: "course", TargetID: "c1",
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if err := svc.Record(ctx, platformaudit.Event{
		OrgID: "org2", ActorID: "u2", Action: "course.created", TargetType: "course", TargetID: "c2",
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	entries, err := svc.List(ctx, "org1", 50, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries for org1, got %d", len(entries))
	}
	actions := map[string]bool{}
	for _, e := range entries {
		actions[e.Action] = true
		if e.OrgID != "org1" || e.ActorID != "u1" {
			t.Fatalf("unexpected entry: %+v", e)
		}
	}
	if !actions["course.created"] || !actions["course.deleted"] {
		t.Fatalf("missing actions: %+v", entries)
	}

	limited, err := svc.List(ctx, "org1", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 {
		t.Fatalf("limit not applied: %d", len(limited))
	}
	offsetEntries, err := svc.List(ctx, "org1", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(offsetEntries) != 1 || offsetEntries[0].ID == limited[0].ID {
		t.Fatalf("offset not applied: %+v vs %+v", limited, offsetEntries)
	}
	defaulted, err := svc.List(ctx, "org1", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(defaulted) != 2 {
		t.Fatalf("default limit broke listing: %d", len(defaulted))
	}
	capped, err := svc.List(ctx, "org1", 100000, -5)
	if err != nil {
		t.Fatal(err)
	}
	if len(capped) != 2 {
		t.Fatalf("upper limit broke listing: %d", len(capped))
	}
	count, err := svc.Count(ctx, "org1")
	if err != nil || count != 2 {
		t.Fatalf("Count org1 = %d err=%v", count, err)
	}
	count, err = svc.Count(ctx, "other-org")
	if err != nil || count != 0 {
		t.Fatalf("Count other-org = %d err=%v", count, err)
	}
	if _, err := svc.List(ctx, "other-org", 10, 0); err != nil {
		t.Fatalf("empty list error: %v", err)
	}
	empty, err := svc.List(ctx, "other-org", 10, 0)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty entries, got %v %v", empty, err)
	}
}

func TestRecordRejectsUnmarshalableMetadata(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	svc := NewService(db)
	err := svc.Record(context.Background(), platformaudit.Event{
		OrgID: "org1", ActorID: "u1", Action: "x", TargetType: "y", TargetID: "z",
		Metadata: map[string]any{"bad": func() {}},
	})
	if err == nil {
		t.Fatal("expected metadata marshal error")
	}
}
