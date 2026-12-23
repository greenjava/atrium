package orgs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/accounts"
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

func TestInvitationsLifecycle(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	rec := &captureAudit{}
	svc := NewService(db, rec)
	ctx := context.Background()

	_, _, err := svc.CreateInvitation(ctx, DefaultOrgID, "u1", "bad-email", authz.RoleTeacher)
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields["email"] == "" {
		t.Fatalf("expected email validation error, got %v", err)
	}
	_, _, err = svc.CreateInvitation(ctx, DefaultOrgID, "u1", "bob@example.com", authz.Role("admin"))
	if !errors.As(err, &validation) || validation.Fields["role"] == "" {
		t.Fatalf("expected role validation error, got %v", err)
	}

	inv, token, err := svc.CreateInvitation(ctx, DefaultOrgID, "u1", " Bob@Example.com ", authz.RoleTeacher)
	if err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	if inv.Email != "bob@example.com" || inv.Role != authz.RoleTeacher || token == "" || inv.AcceptedAt != "" {
		t.Fatalf("unexpected invitation: %+v", inv)
	}
	var rawTokenCount int
	if err := db.QueryRowContext(ctx, db.Rebind(`SELECT COUNT(*) FROM invitations WHERE token_hash = ?`), token).Scan(&rawTokenCount); err != nil {
		t.Fatal(err)
	}
	if rawTokenCount != 0 {
		t.Fatal("raw invitation token must not be stored")
	}

	list, err := svc.ListInvitations(ctx, DefaultOrgID)
	if err != nil || len(list) != 1 || list[0].ID != inv.ID {
		t.Fatalf("ListInvitations: %+v err=%v", list, err)
	}

	if _, _, err := svc.AcceptInvitation(ctx, token, "u2", "other@example.com"); !errors.Is(err, accounts.ErrInvalidInvitation) {
		t.Fatalf("email mismatch should fail, got %v", err)
	}
	if _, _, err := svc.AcceptInvitation(ctx, "wrong-token", "u2", "bob@example.com"); !errors.Is(err, accounts.ErrInvalidInvitation) {
		t.Fatalf("wrong token should fail, got %v", err)
	}
	orgID, role, err := svc.AcceptInvitation(ctx, token, "u2", "BOB@example.com")
	if err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
	if orgID != DefaultOrgID || role != authz.RoleTeacher {
		t.Fatalf("unexpected accepted invitation: org=%q role=%q", orgID, role)
	}
	storedRole, err := svc.Role(ctx, DefaultOrgID, "u2")
	if err != nil || storedRole != authz.RoleTeacher {
		t.Fatalf("member role = %q err=%v", storedRole, err)
	}
	if _, _, err := svc.AcceptInvitation(ctx, token, "u3", "bob@example.com"); !errors.Is(err, accounts.ErrInvalidInvitation) {
		t.Fatalf("token must be single-use, got %v", err)
	}
	list, _ = svc.ListInvitations(ctx, DefaultOrgID)
	if len(list) != 1 || list[0].AcceptedAt == "" {
		t.Fatalf("accepted_at not recorded: %+v", list)
	}

	expired, token2, err := svc.CreateInvitation(ctx, DefaultOrgID, "u1", "eve@example.com", authz.RoleStudent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, db.Rebind(`UPDATE invitations SET expires_at = ? WHERE id = ?`),
		time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), expired.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.AcceptInvitation(ctx, token2, "u4", "eve@example.com"); !errors.Is(err, accounts.ErrInvalidInvitation) {
		t.Fatalf("expired invitation should fail, got %v", err)
	}
	removed, err := svc.CleanupExpiredInvitations(ctx)
	if err != nil || removed != 1 {
		t.Fatalf("CleanupExpiredInvitations: removed=%d err=%v", removed, err)
	}
	list, _ = svc.ListInvitations(ctx, DefaultOrgID)
	if len(list) != 1 || list[0].ID != inv.ID {
		t.Fatalf("expired invitation should be deleted: %+v", list)
	}

	pending, _, err := svc.CreateInvitation(ctx, DefaultOrgID, "u1", "pending@example.com", authz.RoleStudent)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RevokeInvitation(ctx, DefaultOrgID, "u1", "missing"); !errors.Is(err, ErrInvitationNotFound) {
		t.Fatalf("expected ErrInvitationNotFound, got %v", err)
	}
	if err := svc.RevokeInvitation(ctx, DefaultOrgID, "u1", pending.ID); err != nil {
		t.Fatalf("RevokeInvitation: %v", err)
	}
	actions := map[string]bool{}
	for _, event := range rec.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"org.invitation.created", "org.invitation.revoked"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}
