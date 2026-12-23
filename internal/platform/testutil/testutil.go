// Package testutil provides helpers for integration tests.
package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
)

// DB opens a migrated test database in a temporary directory. When
// ATRIUM_TEST_POSTGRES_DSN is set, it instead creates an isolated PostgreSQL
// schema per test so the same suite can run against PostgreSQL.
func DB(t testing.TB, migrations ...database.Migration) *database.DB {
	t.Helper()
	driver := "sqlite"
	dsn := filepath.Join(t.TempDir(), "test.db")
	if baseDSN := os.Getenv("ATRIUM_TEST_POSTGRES_DSN"); baseDSN != "" {
		driver = "postgres"
		dsn = PostgresTestDSN(t, baseDSN)
	}
	db, err := database.Open(context.Background(), driver, dsn)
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

// PostgresTestDSN creates an isolated schema in the PostgreSQL database at
// baseDSN and returns a DSN whose connections use that schema. The schema is
// dropped when the test finishes.
func PostgresTestDSN(t testing.TB, baseDSN string) string {
	t.Helper()
	ctx := context.Background()
	admin, err := database.Open(ctx, "postgres", baseDSN)
	if err != nil {
		t.Fatalf("connect postgres for test schema: %v", err)
	}
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		_ = admin.Close()
		t.Fatalf("generate test schema name: %v", err)
	}
	schema := "atrium_test_" + hex.EncodeToString(raw)
	if _, err := admin.ExecContext(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		_ = admin.Close()
		t.Fatalf("create test schema: %v", err)
	}
	_ = admin.Close()
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cleanupAdmin, err := database.Open(cleanupCtx, "postgres", baseDSN)
		if err != nil {
			t.Logf("drop test schema %s: connect: %v", schema, err)
			return
		}
		defer func() { _ = cleanupAdmin.Close() }()
		if _, err := cleanupAdmin.ExecContext(cleanupCtx, `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`); err != nil {
			t.Logf("drop test schema %s: %v", schema, err)
		}
	})
	return dsnWithSearchPath(t, baseDSN, schema)
}

func dsnWithSearchPath(t testing.TB, baseDSN, schema string) string {
	t.Helper()
	trimmed := strings.TrimSpace(baseDSN)
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			t.Fatalf("parse postgres DSN: %v", err)
		}
		query := parsed.Query()
		query.Set("search_path", schema)
		parsed.RawQuery = query.Encode()
		return parsed.String()
	}
	return trimmed + " search_path=" + schema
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
