package database

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSplitStatements(t *testing.T) {
	script := `
-- comment; with semicolon
CREATE TABLE a (id TEXT);
INSERT INTO a VALUES ('semi;colon');
-- trailing comment
INSERT INTO a VALUES ('it''s fine');
`
	got := SplitStatements(script)
	if len(got) != 3 {
		t.Fatalf("expected 3 statements, got %d: %#v", len(got), got)
	}
	if !strings.Contains(got[1], "semi;colon") {
		t.Fatalf("string literal not preserved: %q", got[1])
	}
	if !strings.Contains(got[2], "it''s fine") {
		t.Fatalf("escaped quote not preserved: %q", got[2])
	}
}

func TestRebind(t *testing.T) {
	if got := Rebind("sqlite", "SELECT * FROM t WHERE a = ? AND b = ?"); got != "SELECT * FROM t WHERE a = ? AND b = ?" {
		t.Fatalf("sqlite rebind changed query: %q", got)
	}
	if got := Rebind("postgres", "SELECT * FROM t WHERE a = ? AND b = ?"); got != "SELECT * FROM t WHERE a = $1 AND b = $2" {
		t.Fatalf("postgres rebind wrong: %q", got)
	}
	if got := Rebind("postgres", "SELECT '?' WHERE a = ?"); got != "SELECT '?' WHERE a = $1" {
		t.Fatalf("postgres rebind inside string wrong: %q", got)
	}
}

func TestRebindQuotesCommentsAndDollarQuotes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`SELECT * FROM "col?name" WHERE a = ?`, `SELECT * FROM "col?name" WHERE a = $1`},
		{`SELECT 'it''s ?' , ? FROM t WHERE "quoted""?" = ?`, `SELECT 'it''s ?' , $1 FROM t WHERE "quoted""?" = $2`},
		{"SELECT ? -- ? still comment\n, ? FROM t", "SELECT $1 -- ? still comment\n, $2 FROM t"},
		{`SELECT /* ? /* nested ? */ ? */ ?, ?`, `SELECT /* ? /* nested ? */ ? */ $1, $2`},
		{`SELECT $$?$$, $tag$?$tag$, ?`, `SELECT $$?$$, $tag$?$tag$, $1`},
	}
	for _, tc := range cases {
		if got := Rebind("postgres", tc.in); got != tc.want {
			t.Errorf("Rebind(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOpenWithOptions(t *testing.T) {
	ctx := context.Background()
	if _, err := OpenWithOptions(ctx, "sqlite", filepath.Join(t.TempDir(), "x.db"), Options{MaxOpenConns: -1}); err == nil {
		t.Fatal("expected negative pool option error")
	}
	if _, err := OpenWithOptions(ctx, "sqlite", filepath.Join(t.TempDir(), "x.db"), Options{MaxOpenConns: 2, MaxIdleConns: 3}); err == nil {
		t.Fatal("expected idle > open error")
	}
	db, err := OpenWithOptions(ctx, "sqlite", filepath.Join(t.TempDir(), "pool.db"), Options{MaxOpenConns: 7, MaxIdleConns: 3})
	if err != nil {
		t.Fatalf("OpenWithOptions sqlite: %v", err)
	}
	defer db.Close()
	if stats := db.Stats(); stats.MaxOpenConnections != 1 {
		t.Fatalf("sqlite max open = %d, want 1", stats.MaxOpenConnections)
	}
	if dsn := os.Getenv("ATRIUM_TEST_POSTGRES_DSN"); dsn != "" {
		pg, err := OpenWithOptions(ctx, "postgres", dsn, Options{
			MaxOpenConns: 7, MaxIdleConns: 3, ConnMaxLifetime: time.Minute, ConnMaxIdleTime: 30 * time.Second,
		})
		if err != nil {
			t.Fatalf("OpenWithOptions postgres: %v", err)
		}
		defer pg.Close()
		if stats := pg.Stats(); stats.MaxOpenConnections != 7 {
			t.Fatalf("postgres max open = %d, want 7", stats.MaxOpenConnections)
		}
	}
}

func TestOpenAndMigrate(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, "sqlite", filepath.Join(t.TempDir(), "nested", "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	migrations := []Migration{
		{Module: "b", Version: 2, Name: "second", SQL: "CREATE TABLE b (id TEXT);"},
		{Module: "a", Version: 1, Name: "first", SQL: "CREATE TABLE a (id TEXT);"},
	}
	if err := Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	// Re-running is a no-op.
	if err := Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("Migrate again: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected 2 applied migrations, got %d", count)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO a VALUES ('x')`); err != nil {
		t.Fatalf("table a missing: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO b VALUES ('y')`); err != nil {
		t.Fatalf("table b missing: %v", err)
	}
}

func TestMigrateRollsBackFailedMigration(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, "sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bad := []Migration{{
		Module: "a", Version: 1, Name: "bad",
		SQL: "CREATE TABLE good (id TEXT); INVALID SQL HERE;",
	}}
	if err := Migrate(ctx, db, bad); err == nil {
		t.Fatal("expected migration error")
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed migration recorded: %d", count)
	}
	var name string
	err = db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='good'`).Scan(&name)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected failed migration DDL to roll back, got %v", err)
	}
}

func TestMigrateRejectsDuplicatesAndEmpty(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, "sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	dupes := []Migration{
		{Module: "a", Version: 1, Name: "x", SQL: "CREATE TABLE x (id TEXT);"},
		{Module: "a", Version: 1, Name: "y", SQL: "CREATE TABLE y (id TEXT);"},
	}
	if err := Migrate(ctx, db, dupes); err == nil {
		t.Fatal("expected duplicate migration error")
	}
	if err := Migrate(ctx, db, []Migration{{Module: "a", Version: 2, Name: "empty", SQL: "-- nothing"}}); err == nil {
		t.Fatal("expected empty migration error")
	}
}

func TestWithTxAndForeignKeys(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, "sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	err = db.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE parent (id TEXT PRIMARY KEY)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("rollback")
	err = db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO parent VALUES ('p')`); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM parent`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("transaction was not rolled back")
	}

	_, _ = db.ExecContext(ctx, `CREATE TABLE child (id TEXT PRIMARY KEY, parent_id TEXT NOT NULL REFERENCES parent(id))`)
	if _, err := db.ExecContext(ctx, `INSERT INTO child VALUES ('c', 'missing')`); err == nil {
		t.Fatal("expected foreign key violation")
	}
}

func TestOpenRejectsUnknownDriver(t *testing.T) {
	if _, err := Open(context.Background(), "oracle", "dsn"); err == nil {
		t.Fatal("expected error for unsupported driver")
	}
}
