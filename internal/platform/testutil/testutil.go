// Package testutil provides helpers for integration tests.
package testutil

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
)

// DB opens a migrated SQLite database in a temporary directory.
func DB(t testing.TB, migrations ...database.Migration) *database.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := database.Open(context.Background(), "sqlite", path)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	if len(migrations) > 0 {
		if err := database.Migrate(context.Background(), db, migrations); err != nil {
			t.Fatalf("migrate test db: %v", err)
		}
	}
	return db
}

// Principal builds an authenticated principal for service tests.
func Principal(userID, orgID string, role authz.Role) auth.Principal {
	return auth.Principal{
		UserID:      userID,
		OrgID:       orgID,
		Email:       userID + "@example.test",
		DisplayName: userID,
		Role:        role,
		CSRFToken:   "csrf-" + userID,
	}
}
