package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
)

// ManagedUser is an administrative user view used by provisioning.
type ManagedUser struct {
	ID          string
	Email       string
	DisplayName string
	Active      bool
	ExternalID  string
	CreatedAt   string
	UpdatedAt   string
}

// ListManagedUsers returns all user accounts.
func (s *Service) ListManagedUsers(ctx context.Context) ([]ManagedUser, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, email, display_name, active, external_id, created_at, updated_at
		 FROM users ORDER BY email, id`))
	if err != nil {
		return nil, fmt.Errorf("identity: list managed users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]ManagedUser, 0)
	for rows.Next() {
		var u ManagedUser
		var active int
		if err := rows.Scan(&u.ID, &u.Email, &u.DisplayName, &active, &u.ExternalID, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, fmt.Errorf("identity: scan managed user: %w", err)
		}
		u.Active = active != 0
		if u.UpdatedAt == "" {
			u.UpdatedAt = u.CreatedAt
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("identity: iterate managed users: %w", err)
	}
	return out, nil
}

// GetManagedUser returns one administrative user view.
func (s *Service) GetManagedUser(ctx context.Context, id string) (ManagedUser, error) {
	var u ManagedUser
	var active int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, email, display_name, active, external_id, created_at, updated_at
		 FROM users WHERE id = ?`), id).
		Scan(&u.ID, &u.Email, &u.DisplayName, &active, &u.ExternalID, &u.CreatedAt, &u.UpdatedAt)
	if database.IsNoRows(err) {
		return ManagedUser{}, directory.ErrUserNotFound
	}
	if err != nil {
		return ManagedUser{}, fmt.Errorf("identity: get managed user: %w", err)
	}
	u.Active = active != 0
	if u.UpdatedAt == "" {
		u.UpdatedAt = u.CreatedAt
	}
	return u, nil
}

// UpdateManagedUser updates profile, provisioning state and active status.
func (s *Service) UpdateManagedUser(ctx context.Context, id, rawEmail, displayName, externalID string, active bool) (ManagedUser, error) {
	email := normalizeEmail(rawEmail)
	displayName = strings.TrimSpace(displayName)
	fields := map[string]string{}
	if err := validateEmail(email); err != nil {
		fields["email"] = err.Error()
	}
	if n := utf8.RuneCountInString(displayName); n < 1 || n > 100 {
		fields["display_name"] = "must be between 1 and 100 characters"
	}
	if len(fields) > 0 {
		return ManagedUser{}, &ValidationError{Fields: fields}
	}
	externalID = strings.TrimSpace(externalID)
	if len(externalID) > 200 {
		return ManagedUser{}, &ValidationError{Fields: map[string]string{"external_id": "must be at most 200 characters"}}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	var duplicateID string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id FROM users WHERE email = ? AND id <> ?`), email, id).Scan(&duplicateID)
	if err == nil {
		return ManagedUser{}, ErrEmailTaken
	}
	if !database.IsNoRows(err) {
		return ManagedUser{}, fmt.Errorf("identity: check managed email: %w", err)
	}
	var activeInt int
	if active {
		activeInt = 1
	}
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, s.db.Rebind(
			`UPDATE users SET email = ?, display_name = ?, active = ?, external_id = ?, updated_at = ? WHERE id = ?`),
			email, displayName, activeInt, externalID, now, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return directory.ErrUserNotFound
		}
		if !active {
			if _, err := tx.ExecContext(ctx, s.db.Rebind(`DELETE FROM sessions WHERE user_id = ?`), id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, directory.ErrUserNotFound) {
			return ManagedUser{}, err
		}
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return ManagedUser{}, ErrEmailTaken
		}
		return ManagedUser{}, fmt.Errorf("identity: update managed user: %w", err)
	}
	return s.GetManagedUser(ctx, id)
}
