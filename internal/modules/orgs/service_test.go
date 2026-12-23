package orgs

import (
	"context"
	"errors"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type captureAudit struct {
	events []audit.Event
}

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func newTestService(t *testing.T) *Service {
	t.Helper()
	db := testutil.DB(t, Migrations()...)
	return NewService(db, nil)
}

func TestDefaultOrgExists(t *testing.T) {
	svc := newTestService(t)
	org, err := svc.GetOrg(context.Background(), DefaultOrgID)
	if err != nil {
		t.Fatalf("GetOrg: %v", err)
	}
	if org.ID != DefaultOrgID || org.Name == "" {
		t.Fatalf("unexpected org: %+v", org)
	}
	if _, err := svc.GetOrg(context.Background(), "missing"); err == nil {
		t.Fatal("expected error for missing org")
	}
}

func TestJoinDefaultOrgRoles(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	_, role, err := svc.JoinDefaultOrg(ctx, "u1")
	if err != nil || role != authz.RoleOwner {
		t.Fatalf("first member: role=%q err=%v", role, err)
	}
	_, role, err = svc.JoinDefaultOrg(ctx, "u2")
	if err != nil || role != authz.RoleStudent {
		t.Fatalf("second member: role=%q err=%v", role, err)
	}
	_, role, err = svc.JoinDefaultOrg(ctx, "u2")
	if err != nil || role != authz.RoleStudent {
		t.Fatalf("repeat join: role=%q err=%v", role, err)
	}

	m, err := svc.MembershipForUser(ctx, "u1")
	if err != nil {
		t.Fatalf("MembershipForUser: %v", err)
	}
	if m.OrgID != DefaultOrgID || m.UserID != "u1" || m.Role != authz.RoleOwner {
		t.Fatalf("unexpected membership: %+v", m)
	}
	if _, err := svc.MembershipForUser(ctx, "nobody"); !errors.Is(err, ErrNotMember) {
		t.Fatalf("expected ErrNotMember, got %v", err)
	}
}

func TestRoleIsMemberAndEnsureOwner(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	if _, _, err := svc.JoinDefaultOrg(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.JoinDefaultOrg(ctx, "u2"); err != nil {
		t.Fatal(err)
	}

	role, err := svc.Role(ctx, DefaultOrgID, "u2")
	if err != nil || role != authz.RoleStudent {
		t.Fatalf("role=%q err=%v", role, err)
	}
	if _, err := svc.Role(ctx, "other-org", "u2"); !errors.Is(err, ErrNotMember) {
		t.Fatalf("expected ErrNotMember, got %v", err)
	}

	member, err := svc.IsMember(ctx, DefaultOrgID, "u2")
	if err != nil || !member {
		t.Fatalf("member=%v err=%v", member, err)
	}
	member, err = svc.IsMember(ctx, DefaultOrgID, "nobody")
	if err != nil || member {
		t.Fatalf("unknown user: member=%v err=%v", member, err)
	}

	if err := svc.EnsureOwner(ctx, "u2"); err != nil {
		t.Fatalf("EnsureOwner: %v", err)
	}
	role, err = svc.Role(ctx, DefaultOrgID, "u2")
	if err != nil || role != authz.RoleOwner {
		t.Fatalf("after EnsureOwner role=%q err=%v", role, err)
	}
	// Promoting an existing owner again is idempotent.
	if err := svc.EnsureOwner(ctx, "u2"); err != nil {
		t.Fatalf("EnsureOwner again: %v", err)
	}
}

func TestListMembersAndUpdateMemberRole(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	rec := &captureAudit{}
	svc := NewService(db, rec)
	ctx := context.Background()
	for _, user := range []string{"u1", "u2", "u3"} {
		if _, _, err := svc.JoinDefaultOrg(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	members, err := svc.ListMembers(ctx, DefaultOrgID)
	if err != nil || len(members) != 3 {
		t.Fatalf("ListMembers: %+v err=%v", members, err)
	}
	roles := map[string]authz.Role{}
	for _, m := range members {
		roles[m.UserID] = m.Role
		if m.JoinedAt == "" {
			t.Errorf("missing joined_at for %s", m.UserID)
		}
	}
	if roles["u1"] != authz.RoleOwner || roles["u2"] != authz.RoleStudent {
		t.Fatalf("unexpected roles: %+v", roles)
	}

	if err := svc.UpdateMemberRole(ctx, DefaultOrgID, "u1", "u2", authz.Role("bad")); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("expected ErrInvalidRole, got %v", err)
	}
	if err := svc.UpdateMemberRole(ctx, DefaultOrgID, "u1", "missing", authz.RoleTeacher); !errors.Is(err, ErrNotMember) {
		t.Fatalf("expected ErrNotMember, got %v", err)
	}
	if err := svc.UpdateMemberRole(ctx, DefaultOrgID, "u1", "u1", authz.RoleStudent); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("expected ErrLastOwner, got %v", err)
	}
	if err := svc.UpdateMemberRole(ctx, DefaultOrgID, "u1", "u2", authz.RoleTeacher); err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	role, err := svc.Role(ctx, DefaultOrgID, "u2")
	if err != nil || role != authz.RoleTeacher {
		t.Fatalf("role = %q err=%v", role, err)
	}
	if len(rec.events) != 1 || rec.events[0].Action != "org.member.role_updated" ||
		rec.events[0].TargetID != "u2" || rec.events[0].Metadata["role"] != string(authz.RoleTeacher) {
		t.Fatalf("unexpected audit events: %+v", rec.events)
	}
	if err := svc.UpdateMemberRole(ctx, DefaultOrgID, "u1", "u2", authz.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateMemberRole(ctx, DefaultOrgID, "u2", "u1", authz.RoleTeacher); err != nil {
		t.Fatalf("demoting one of two owners should work: %v", err)
	}
}
