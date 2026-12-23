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
	"strconv"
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

// Options configures the database connection pool. Zero values select
// defaults suitable for small self-hosted instances.
type Options struct {
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
}

// Open opens a SQLite or PostgreSQL database with default pool settings and
// verifies connectivity.
func Open(ctx context.Context, driver, dsn string) (*DB, error) {
	return OpenWithOptions(ctx, driver, dsn, Options{})
}

// OpenWithOptions opens a SQLite or PostgreSQL database and verifies connectivity.
func OpenWithOptions(ctx context.Context, driver, dsn string, opts Options) (*DB, error) {
	if opts.MaxOpenConns < 0 || opts.MaxIdleConns < 0 || opts.ConnMaxLifetime < 0 || opts.ConnMaxIdleTime < 0 {
		return nil, errors.New("database pool options must not be negative")
	}
	if opts.MaxOpenConns == 0 {
		opts.MaxOpenConns = 25
	}
	if opts.MaxIdleConns == 0 {
		opts.MaxIdleConns = 5
	}
	if opts.MaxIdleConns > opts.MaxOpenConns {
		return nil, errors.New("database max idle connections must not exceed max open connections")
	}
	if opts.ConnMaxLifetime == 0 {
		opts.ConnMaxLifetime = 30 * time.Minute
	}
	if opts.ConnMaxIdleTime == 0 {
		opts.ConnMaxIdleTime = 5 * time.Minute
	}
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
		sqldb.SetMaxIdleConns(1)
	} else {
		sqldb.SetMaxOpenConns(opts.MaxOpenConns)
		sqldb.SetMaxIdleConns(opts.MaxIdleConns)
	}
	sqldb.SetConnMaxLifetime(opts.ConnMaxLifetime)
	sqldb.SetConnMaxIdleTime(opts.ConnMaxIdleTime)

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
		if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // path is the operator-configured local SQLite DSN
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

// Rebind rewrites SQL placeholders (?) for the given dialect. Placeholders
// inside single-quoted strings, double-quoted identifiers, comments and
// PostgreSQL dollar-quoted strings are left untouched.
func Rebind(driver, query string) string {
	if driver != "postgres" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 8)
	arg := 1
	for i := 0; i < len(query); {
		ch := query[i]
		switch {
		case ch == '\'' || ch == '"':
			i = copySQLQuoted(query, i, &b)
		case ch == '-' && i+1 < len(query) && query[i+1] == '-':
			i = copySQLLineComment(query, i, &b)
		case ch == '/' && i+1 < len(query) && query[i+1] == '*':
			i = copySQLBlockComment(query, i, &b)
		case ch == '$':
			stop := dollarQuoteStop(query, i)
			if stop > i {
				b.WriteString(query[i:stop])
				i = stop
			} else {
				b.WriteByte(ch)
				i++
			}
		case ch == '?':
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(arg))
			arg++
			i++
		default:
			b.WriteByte(ch)
			i++
		}
	}
	return b.String()
}

func copySQLQuoted(query string, start int, b *strings.Builder) int {
	quote := query[start]
	b.WriteByte(quote)
	for i := start + 1; i < len(query); {
		b.WriteByte(query[i])
		if query[i] == quote {
			if i+1 < len(query) && query[i+1] == quote {
				b.WriteByte(query[i+1])
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(query)
}

func copySQLLineComment(query string, start int, b *strings.Builder) int {
	i := start
	for i < len(query) && query[i] != '\n' {
		b.WriteByte(query[i])
		i++
	}
	return i
}

func copySQLBlockComment(query string, start int, b *strings.Builder) int {
	depth := 0
	for i := start; i < len(query); {
		if i+1 < len(query) && query[i] == '/' && query[i+1] == '*' {
			depth++
			b.WriteString("/*")
			i += 2
			continue
		}
		if i+1 < len(query) && query[i] == '*' && query[i+1] == '/' {
			depth--
			b.WriteString("*/")
			i += 2
			if depth == 0 {
				return i
			}
			continue
		}
		b.WriteByte(query[i])
		i++
	}
	return len(query)
}

func dollarQuoteStop(query string, start int) int {
	end := strings.IndexByte(query[start+1:], '$')
	if end < 0 {
		return start
	}
	tagEnd := start + 1 + end
	tag := query[start : tagEnd+1]
	for i := 1; i < len(tag)-1; i++ {
		c := tag[i]
		if i == 1 && !isDollarTagStart(c) {
			return start
		}
		if i > 1 && !isDollarTagChar(c) {
			return start
		}
	}
	closeOffset := strings.Index(query[tagEnd+1:], tag)
	if closeOffset < 0 {
		return len(query)
	}
	return tagEnd + 1 + closeOffset + len(tag)
}

func isDollarTagStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isDollarTagChar(c byte) bool {
	return isDollarTagStart(c) || c >= '0' && c <= '9'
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

// Migrate applies pending migrations in the order provided. Each migration
// runs in a transaction together with its schema_migrations record.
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

	ordered := make([]Migration, len(migrations))
	copy(ordered, migrations)

	seen := map[string]bool{}
	for _, m := range ordered {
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
