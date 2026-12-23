// Package orgs manages organizations and their memberships.
package orgs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/jwaechter/atrium/internal/platform/accounts"
	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// DefaultOrgID is the single organization created for small deployments.
const DefaultOrgID = "org_default"

// Sentinel errors.
var (
	ErrNotMember          = errors.New("orgs: not a member")
	ErrInvalidRole        = errors.New("orgs: invalid role")
	ErrLastOwner          = errors.New("orgs: cannot demote the last owner")
	ErrInvitationNotFound = errors.New("orgs: invitation not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "orgs: validation failed" }

// Invitation is an organization invitation. The raw token is never stored.
type Invitation struct {
	ID         string     `json:"id"`
	Email      string     `json:"email"`
	Role       authz.Role `json:"role"`
	ExpiresAt  string     `json:"expires_at"`
	AcceptedAt string     `json:"accepted_at,omitempty"`
	CreatedAt  string     `json:"created_at"`
	InvitedBy  string     `json:"invited_by"`
}

// Member is an organization membership row.
type Member struct {
	UserID   string
	Role     authz.Role
	JoinedAt string
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:          "orgs",
		Version:     "0.1.0",
		Description: "Organizations and memberships",
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("orgs: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_invitations.sql")
	if err != nil {
		panic(fmt.Sprintf("orgs: read migration 0002: %v", err))
	}
	return []database.Migration{
		{Module: "orgs", Version: 1, Name: "init", SQL: string(first)},
		{Module: "orgs", Version: 2, Name: "invitations", SQL: string(second)},
	}
}

// Org is an organization.
type Org struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
}

// Membership links a user to an organization with a role.
type Membership struct {
	OrgID  string
	Role   authz.Role
	UserID string
}

// Service implements organization and membership operations.
type Service struct {
	db    *database.DB
	audit audit.Recorder
}

// NewService returns an orgs service.
func NewService(db *database.DB, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{db: db, audit: recorder}
}

// JoinDefaultOrg adds userID to the default organization. The first member
// becomes owner; subsequent members become students. It returns the org ID
// and the assigned role.
func (s *Service) JoinDefaultOrg(ctx context.Context, userID string) (string, authz.Role, error) {
	var role authz.Role
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var existing string
		err := tx.QueryRowContext(ctx, s.db.Rebind(
			`SELECT role FROM org_memberships WHERE org_id = ? AND user_id = ?`),
			DefaultOrgID, userID).Scan(&existing)
		if err == nil {
			role = authz.Role(existing)
			return nil
		}
		if !database.IsNoRows(err) {
			return fmt.Errorf("lookup membership: %w", err)
		}

		var count int
		if err := tx.QueryRowContext(ctx, s.db.Rebind(
			`SELECT COUNT(*) FROM org_memberships WHERE org_id = ?`), DefaultOrgID).Scan(&count); err != nil {
			return fmt.Errorf("count members: %w", err)
		}
		role = authz.RoleStudent
		if count == 0 {
			role = authz.RoleOwner
		}
		if _, err := tx.ExecContext(ctx, s.db.Rebind(
			`INSERT INTO org_memberships (org_id, user_id, role, created_at) VALUES (?, ?, ?, ?)`),
			DefaultOrgID, userID, string(role), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("insert membership: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return DefaultOrgID, role, nil
}

// EnsureOwner ensures userID is an owner of the default organization.
func (s *Service) EnsureOwner(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO org_memberships (org_id, user_id, role, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (org_id, user_id) DO UPDATE SET role = excluded.role`),
		DefaultOrgID, userID, string(authz.RoleOwner), time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("ensure owner: %w", err)
	}
	return nil
}

// MembershipForUser returns the user's first org membership.
func (s *Service) MembershipForUser(ctx context.Context, userID string) (Membership, error) {
	var m Membership
	var role string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT org_id, user_id, role FROM org_memberships WHERE user_id = ? ORDER BY created_at, org_id LIMIT 1`),
		userID).Scan(&m.OrgID, &m.UserID, &role)
	if database.IsNoRows(err) {
		return Membership{}, ErrNotMember
	}
	if err != nil {
		return Membership{}, fmt.Errorf("lookup membership: %w", err)
	}
	m.Role = authz.Role(role)
	return m, nil
}

// Role returns the user's role in orgID.
func (s *Service) Role(ctx context.Context, orgID, userID string) (authz.Role, error) {
	var role string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT role FROM org_memberships WHERE org_id = ? AND user_id = ?`),
		orgID, userID).Scan(&role)
	if database.IsNoRows(err) {
		return "", ErrNotMember
	}
	if err != nil {
		return "", fmt.Errorf("lookup role: %w", err)
	}
	return authz.Role(role), nil
}

// IsMember reports whether userID belongs to orgID.
func (s *Service) IsMember(ctx context.Context, orgID, userID string) (bool, error) {
	role, err := s.Role(ctx, orgID, userID)
	if errors.Is(err, ErrNotMember) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return role != "", nil
}

// GetOrg returns an organization by ID.
func (s *Service) GetOrg(ctx context.Context, orgID string) (Org, error) {
	var o Org
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, name, created_at FROM orgs WHERE id = ?`), orgID).Scan(&o.ID, &o.Name, &o.CreatedAt)
	if database.IsNoRows(err) {
		return Org{}, fmt.Errorf("org %q not found", orgID)
	}
	if err != nil {
		return Org{}, fmt.Errorf("get org: %w", err)
	}
	return o, nil
}

// ListMembers returns the memberships of an organization in join order.
func (s *Service) ListMembers(ctx context.Context, orgID string) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT user_id, role, created_at FROM org_memberships WHERE org_id = ? ORDER BY created_at, user_id`), orgID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	members := make([]Member, 0)
	for rows.Next() {
		var m Member
		var role string
		if err := rows.Scan(&m.UserID, &role, &m.JoinedAt); err != nil {
			return nil, fmt.Errorf("scan member: %w", err)
		}
		m.Role = authz.Role(role)
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate members: %w", err)
	}
	return members, nil
}

// UpdateMemberRole changes a member's organization role. It refuses to demote
// the last remaining owner.
func (s *Service) UpdateMemberRole(ctx context.Context, orgID, actorID, userID string, role authz.Role) error {
	if !authz.Valid(role) {
		return ErrInvalidRole
	}
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var current string
		err := tx.QueryRowContext(ctx, s.db.Rebind(
			`SELECT role FROM org_memberships WHERE org_id = ? AND user_id = ?`), orgID, userID).Scan(&current)
		if database.IsNoRows(err) {
			return ErrNotMember
		}
		if err != nil {
			return fmt.Errorf("lookup member: %w", err)
		}
		if authz.Role(current) == authz.RoleOwner && role != authz.RoleOwner {
			var owners int
			if err := tx.QueryRowContext(ctx, s.db.Rebind(
				`SELECT COUNT(*) FROM org_memberships WHERE org_id = ? AND role = ?`),
				orgID, string(authz.RoleOwner)).Scan(&owners); err != nil {
				return fmt.Errorf("count owners: %w", err)
			}
			if owners <= 1 {
				return ErrLastOwner
			}
		}
		if _, err := tx.ExecContext(ctx, s.db.Rebind(
			`UPDATE org_memberships SET role = ? WHERE org_id = ? AND user_id = ?`),
			string(role), orgID, userID); err != nil {
			return fmt.Errorf("update member role: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: orgID, ActorID: actorID, Action: "org.member.role_updated",
		TargetType: "user", TargetID: userID,
		Metadata: map[string]any{"role": string(role)},
	})
	return nil
}

// CreateInvitation creates an organization invitation token valid for 7 days.
func (s *Service) CreateInvitation(ctx context.Context, orgID, actorID, rawEmail string, role authz.Role) (Invitation, string, error) {
	email := normalizeEmail(rawEmail)
	fields := map[string]string{}
	if err := validateEmail(email); err != nil {
		fields["email"] = err.Error()
	}
	if !authz.Valid(role) {
		fields["role"] = "must be owner, teacher or student"
	}
	if len(fields) > 0 {
		return Invitation{}, "", &ValidationError{Fields: fields}
	}
	token, err := idgen.Token(32)
	if err != nil {
		return Invitation{}, "", err
	}
	now := time.Now().UTC()
	inv := Invitation{
		ID:        idgen.New(),
		Email:     email,
		Role:      role,
		ExpiresAt: now.Add(7 * 24 * time.Hour).Format(time.RFC3339),
		CreatedAt: now.Format(time.RFC3339),
		InvitedBy: actorID,
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO invitations (id, org_id, email, role, token_hash, invited_by, expires_at, accepted_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, '', ?)`),
		inv.ID, orgID, inv.Email, string(inv.Role), hashCode(token), actorID, inv.ExpiresAt, inv.CreatedAt)
	if err != nil {
		return Invitation{}, "", fmt.Errorf("orgs: insert invitation: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: orgID, ActorID: actorID, Action: "org.invitation.created",
		TargetType: "invitation", TargetID: inv.ID,
		Metadata: map[string]any{"email": inv.Email, "role": string(inv.Role)},
	})
	return inv, token, nil
}

// ListInvitations returns recent invitations for an organization.
func (s *Service) ListInvitations(ctx context.Context, orgID string) ([]Invitation, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, email, role, expires_at, accepted_at, created_at, invited_by
		 FROM invitations WHERE org_id = ? ORDER BY created_at DESC, id DESC LIMIT 200`), orgID)
	if err != nil {
		return nil, fmt.Errorf("orgs: list invitations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Invitation, 0)
	for rows.Next() {
		var inv Invitation
		var role string
		if err := rows.Scan(&inv.ID, &inv.Email, &role, &inv.ExpiresAt, &inv.AcceptedAt, &inv.CreatedAt, &inv.InvitedBy); err != nil {
			return nil, fmt.Errorf("orgs: scan invitation: %w", err)
		}
		inv.Role = authz.Role(role)
		out = append(out, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orgs: iterate invitations: %w", err)
	}
	return out, nil
}

// AcceptInvitation consumes an invitation token and adds the user to the
// inviting organization.
func (s *Service) AcceptInvitation(ctx context.Context, token, userID, userEmail string) (string, authz.Role, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", "", accounts.ErrInvalidInvitation
	}
	var orgID, role, email, expiresRaw, id string
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var acceptedAt string
		err := tx.QueryRowContext(ctx, s.db.Rebind(
			`SELECT id, org_id, email, role, expires_at, accepted_at FROM invitations WHERE token_hash = ?`),
			hashCode(token)).Scan(&id, &orgID, &email, &role, &expiresRaw, &acceptedAt)
		if database.IsNoRows(err) {
			return accounts.ErrInvalidInvitation
		}
		if err != nil {
			return fmt.Errorf("orgs: lookup invitation: %w", err)
		}
		if acceptedAt != "" || normalizeEmail(userEmail) != email {
			return accounts.ErrInvalidInvitation
		}
		expires, err := time.Parse(time.RFC3339, expiresRaw)
		if err != nil || !time.Now().UTC().Before(expires) {
			return accounts.ErrInvalidInvitation
		}
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := tx.ExecContext(ctx, s.db.Rebind(
			`INSERT INTO org_memberships (org_id, user_id, role, created_at) VALUES (?, ?, ?, ?)`),
			orgID, userID, role, now); err != nil {
			return fmt.Errorf("orgs: add invited member: %w", err)
		}
		if _, err := tx.ExecContext(ctx, s.db.Rebind(
			`UPDATE invitations SET accepted_at = ? WHERE id = ?`), now, id); err != nil {
			return fmt.Errorf("orgs: mark invitation accepted: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return orgID, authz.Role(role), nil
}

// CleanupExpiredInvitations deletes unaccepted invitations whose expiry has
// passed.
func (s *Service) CleanupExpiredInvitations(ctx context.Context) (int64, error) {
	cutoff := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, s.db.Rebind(
		`DELETE FROM invitations WHERE accepted_at = '' AND expires_at < ?`), cutoff)
	if err != nil {
		return 0, fmt.Errorf("orgs: cleanup expired invitations: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// RevokeInvitation deletes a pending invitation.
func (s *Service) RevokeInvitation(ctx context.Context, orgID, actorID, invitationID string) error {
	res, err := s.db.ExecContext(ctx, s.db.Rebind(
		`DELETE FROM invitations WHERE id = ? AND org_id = ?`), invitationID, orgID)
	if err != nil {
		return fmt.Errorf("orgs: revoke invitation: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInvitationNotFound
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: orgID, ActorID: actorID, Action: "org.invitation.revoked",
		TargetType: "invitation", TargetID: invitationID,
	})
	return nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateEmail(email string) error {
	if email == "" {
		return errors.New("is required")
	}
	if len(email) > 254 {
		return errors.New("is too long")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !strings.Contains(email, "@") {
		return errors.New("must be a valid email address")
	}
	return nil
}

func hashCode(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
