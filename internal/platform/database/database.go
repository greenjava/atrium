// Package database opens database connections, runs migrations and provides
// dialect helpers shared by modules.
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // postgres driver
	_ "modernc.org/sqlite"             // pure Go sqlite driver
)

// DB wraps *sql.DB with the database dialect.
type DB struct {
	*sql.DB
	Driver string
}

// Open opens a SQLite or PostgreSQL database and verifies connectivity.
func Open(ctx context.Context, driver, dsn string) (*DB, error) {
	switch driver {
	case "sqlite":
		dsn = prepareSQLiteDSN(dsn)
	case "postgres":
		// Use the DSN as provided.
	default:
		return nil, fmt.Errorf("unsupported database driver %q", driver)
	}

	var sqlDriver string
	switch driver {
	case "sqlite":
		sqlDriver = "sqlite"
	case "postgres":
		sqlDriver = "pgx"
	}

	sqldb, err := sql.Open(sqlDriver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if driver == "sqlite" {
		// SQLite writes are serialized; a single connection keeps transactions
		// and in-memory databases predictable for small self-hosted instances.
		sqldb.SetMaxOpenConns(1)
	}
	sqldb.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := sqldb.PingContext(pingCtx); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	if driver == "sqlite" {
		if _, err := sqldb.ExecContext(pingCtx, "PRAGMA foreign_keys = ON"); err != nil {
			_ = sqldb.Close()
			return nil, fmt.Errorf("enable sqlite foreign keys: %w", err)
		}
	}
	return &DB{DB: sqldb, Driver: driver}, nil
}

func prepareSQLiteDSN(dsn string) string {
	if dsn == ":memory:" || strings.HasPrefix(dsn, "file:") {
		return dsn
	}
	if dir := filepath.Dir(dsn); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			// Open will surface the real error later.
			return dsn
		}
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
}

// Rebind rewrites SQL placeholders (?) for the configured dialect.
func (d *DB) Rebind(query string) string {
	return Rebind(d.Driver, query)
}

// Rebind rewrites SQL placeholders (?) for the given dialect.
func Rebind(driver, query string) string {
	if driver != "postgres" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 8)
	arg := 1
	inSingle := false
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch == '\'' {
			inSingle = !inSingle
			b.WriteByte(ch)
			continue
		}
		if ch == '?' && !inSingle {
			b.WriteByte('$')
			b.WriteString(fmt.Sprint(arg))
			arg++
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// WithTx runs fn inside a transaction, rolling back on error or panic.
func (d *DB) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// Querier is implemented by *sql.DB and *sql.Tx.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Migration is a versioned SQL migration owned by a module (or platform).
type Migration struct {
	Module  string
	Version int
	Name    string
	SQL     string
}

// Migrate applies pending migrations in order. Each migration runs in a
// transaction together with its schema_migrations record.
func Migrate(ctx context.Context, db *DB, migrations []Migration) error {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			module TEXT NOT NULL,
			version INTEGER NOT NULL,
			name TEXT NOT NULL,
			applied_at TEXT NOT NULL,
			PRIMARY KEY (module, version)
		)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	sorted := make([]Migration, len(migrations))
	copy(sorted, migrations)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Module != sorted[j].Module {
			return sorted[i].Module < sorted[j].Module
		}
		return sorted[i].Version < sorted[j].Version
	})

	seen := map[string]bool{}
	for _, m := range sorted {
		key := fmt.Sprintf("%s/%d", m.Module, m.Version)
		if seen[key] {
			return fmt.Errorf("duplicate migration %s", key)
		}
		seen[key] = true

		var count int
		if err := db.QueryRowContext(ctx,
			db.Rebind(`SELECT COUNT(*) FROM schema_migrations WHERE module = ? AND version = ?`),
			m.Module, m.Version).Scan(&count); err != nil {
			return fmt.Errorf("check migration %s: %w", key, err)
		}
		if count > 0 {
			continue
		}

		statements := SplitStatements(m.SQL)
		if len(statements) == 0 {
			return fmt.Errorf("migration %s is empty", key)
		}
		if err := db.WithTx(ctx, func(tx *sql.Tx) error {
			for _, stmt := range statements {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("migration %s statement failed: %w", key, err)
				}
			}
			_, err := tx.ExecContext(ctx,
				db.Rebind(`INSERT INTO schema_migrations (module, version, name, applied_at) VALUES (?, ?, ?, ?)`),
				m.Module, m.Version, m.Name, time.Now().UTC().Format(time.RFC3339Nano))
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// SplitStatements splits a SQL script into individual statements, ignoring
// line comments and semicolons inside single-quoted strings.
func SplitStatements(script string) []string {
	var statements []string
	var cur strings.Builder
	inSingle := false

	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			statements = append(statements, s)
		}
		cur.Reset()
	}

	for i := 0; i < len(script); i++ {
		ch := script[i]
		if !inSingle && ch == '-' && i+1 < len(script) && script[i+1] == '-' {
			for i < len(script) && script[i] != '\n' {
				i++
			}
			cur.WriteByte('\n')
			continue
		}
		if ch == '\'' {
			if inSingle && i+1 < len(script) && script[i+1] == '\'' {
				cur.WriteString("''")
				i++
				continue
			}
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == ';' && !inSingle {
			flush()
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return statements
}

// IsNoRows reports whether err is sql.ErrNoRows.
func IsNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
