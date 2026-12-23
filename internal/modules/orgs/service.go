// Package orgs manages organizations and their memberships.
package orgs

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// DefaultOrgID is the single organization created for small deployments.
const DefaultOrgID = "org_default"

// Sentinel errors.
var (
	ErrNotMember   = errors.New("orgs: not a member")
	ErrInvalidRole = errors.New("orgs: invalid role")
	ErrLastOwner   = errors.New("orgs: cannot demote the last owner")
)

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
	sql, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("orgs: read migration: %v", err))
	}
	return []database.Migration{{
		Module:  "orgs",
		Version: 1,
		Name:    "init",
		SQL:     string(sql),
	}}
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
