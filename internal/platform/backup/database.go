package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jwaechter/atrium/internal/platform/database"
)

type databaseDump struct {
	Driver string      `json:"driver"`
	Tables []tableDump `json:"tables"`
}

type tableDump struct {
	Name    string    `json:"name"`
	Columns []string  `json:"columns"`
	Rows    [][]Value `json:"rows"`
}

// Value is a typed column value encoded in JSON.
type Value struct {
	Type   string  `json:"t"`
	Int    int64   `json:"i,omitempty"`
	Float  float64 `json:"f,omitempty"`
	String string  `json:"s,omitempty"`
	Bytes  []byte  `json:"b,omitempty"`
	Bool   bool    `json:"bool,omitempty"`
}

func (d databaseDump) tableNames() []string {
	names := make([]string, 0, len(d.Tables))
	for _, t := range d.Tables {
		names = append(names, t.Name)
	}
	return names
}

var identPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func quoteIdent(name string) (string, error) {
	if !identPattern.MatchString(name) {
		return "", fmt.Errorf("backup: invalid identifier %q", name)
	}
	return `"` + name + `"`, nil
}

func dumpDatabase(ctx context.Context, db *database.DB) (databaseDump, error) {
	schema, err := introspectSchema(ctx, db)
	if err != nil {
		return databaseDump{}, err
	}
	dump := databaseDump{Driver: db.Driver, Tables: make([]tableDump, 0, len(schema))}
	for _, table := range schema {
		td := tableDump{Name: table.Name, Columns: table.Columns}
		rows, err := dumpTableRows(ctx, db, table)
		if err != nil {
			return databaseDump{}, err
		}
		td.Rows = rows
		dump.Tables = append(dump.Tables, td)
	}
	return dump, nil
}

func dumpTableRows(ctx context.Context, db *database.DB, table tableSchema) ([][]Value, error) {
	quoted, err := quoteIdent(table.Name)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT * FROM "+quoted)
	if err != nil {
		return nil, fmt.Errorf("backup: query table %s: %w", table.Name, err)
	}
	defer func() { _ = rows.Close() }()
	out := make([][]Value, 0)
	for rows.Next() {
		raw := make([]any, len(table.Columns))
		ptrs := make([]any, len(table.Columns))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("backup: scan table %s: %w", table.Name, err)
		}
		row := make([]Value, len(raw))
		for i, v := range raw {
			encoded, err := encodeValue(v)
			if err != nil {
				return nil, fmt.Errorf("backup: table %s column %s: %w", table.Name, table.Columns[i], err)
			}
			row[i] = encoded
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backup: iterate table %s: %w", table.Name, err)
	}
	return out, nil
}

func encodeValue(v any) (Value, error) {
	switch x := v.(type) {
	case nil:
		return Value{Type: "null"}, nil
	case int64:
		return Value{Type: "int", Int: x}, nil
	case int32:
		return Value{Type: "int", Int: int64(x)}, nil
	case int:
		return Value{Type: "int", Int: int64(x)}, nil
	case float64:
		return Value{Type: "float", Float: x}, nil
	case bool:
		return Value{Type: "bool", Bool: x}, nil
	case string:
		return Value{Type: "string", String: x}, nil
	case []byte:
		return Value{Type: "bytes", Bytes: append([]byte(nil), x...)}, nil
	case time.Time:
		return Value{Type: "string", String: x.UTC().Format(time.RFC3339Nano)}, nil
	default:
		return Value{}, fmt.Errorf("unsupported value type %T", v)
	}
}

func decodeValue(v Value) (any, error) {
	switch v.Type {
	case "null":
		return nil, nil
	case "int":
		return v.Int, nil
	case "float":
		return v.Float, nil
	case "string":
		return v.String, nil
	case "bytes":
		return v.Bytes, nil
	case "bool":
		return v.Bool, nil
	default:
		return nil, fmt.Errorf("unknown value type %q", v.Type)
	}
}

type tableSchema struct {
	Name    string
	Columns []string
}

func introspectSchema(ctx context.Context, db *database.DB) ([]tableSchema, error) {
	tables, err := listTables(ctx, db)
	if err != nil {
		return nil, err
	}
	out := make([]tableSchema, 0, len(tables))
	for _, name := range tables {
		quoted, err := quoteIdent(name)
		if err != nil {
			return nil, err
		}
		rows, err := db.QueryContext(ctx, "SELECT * FROM "+quoted+" WHERE 1 = 0")
		if err != nil {
			return nil, fmt.Errorf("backup: inspect table %s: %w", name, err)
		}
		cols, err := rows.Columns()
		_ = rows.Close()
		if err != nil {
			return nil, fmt.Errorf("backup: columns table %s: %w", name, err)
		}
		out = append(out, tableSchema{Name: name, Columns: cols})
	}
	return out, nil
}

func listTables(ctx context.Context, db *database.DB) ([]string, error) {
	var query string
	if db.Driver == "sqlite" {
		query = `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`
	} else {
		query = `SELECT table_name FROM information_schema.tables
			WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'
			ORDER BY table_name`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("backup: list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("backup: scan table name: %w", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backup: iterate table names: %w", err)
	}
	sort.Strings(tables)
	return tables, nil
}

func validateDumpShape(dump *databaseDump) error {
	if dump.Driver == "" {
		return fmt.Errorf("%w: missing database driver", ErrInvalidArchive)
	}
	seen := map[string]bool{}
	for i := range dump.Tables {
		table := &dump.Tables[i]
		if _, err := quoteIdent(table.Name); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidArchive, err)
		}
		if seen[table.Name] {
			return fmt.Errorf("%w: duplicate table %q", ErrInvalidArchive, table.Name)
		}
		seen[table.Name] = true
		if len(table.Columns) == 0 {
			return fmt.Errorf("%w: table %q has no columns", ErrInvalidArchive, table.Name)
		}
		for _, row := range table.Rows {
			if len(row) != len(table.Columns) {
				return fmt.Errorf("%w: table %q row width mismatch", ErrInvalidArchive, table.Name)
			}
			for _, v := range row {
				if _, err := decodeValue(v); err != nil {
					return fmt.Errorf("%w: table %q: %w", ErrInvalidArchive, table.Name, err)
				}
			}
		}
	}
	sort.Slice(dump.Tables, func(i, j int) bool { return dump.Tables[i].Name < dump.Tables[j].Name })
	return nil
}

func validateDump(ctx context.Context, db *database.DB, dump databaseDump, manifest Manifest) error {
	if dump.Driver != db.Driver || manifest.Driver != db.Driver {
		return fmt.Errorf("%w: backup driver %q cannot be restored into %q", ErrIncompatibleSchema, dump.Driver, db.Driver)
	}
	if len(manifest.Tables) != len(dump.Tables) {
		return fmt.Errorf("%w: table count differs", ErrIncompatibleSchema)
	}
	manifestTables := append([]string(nil), manifest.Tables...)
	sort.Strings(manifestTables)
	for i, t := range dump.Tables {
		if manifestTables[i] != t.Name {
			return fmt.Errorf("%w: manifest table list differs", ErrIncompatibleSchema)
		}
	}
	current, err := introspectSchema(ctx, db)
	if err != nil {
		return err
	}
	if len(current) != len(dump.Tables) {
		return fmt.Errorf("%w: database has %d tables, backup has %d", ErrIncompatibleSchema, len(current), len(dump.Tables))
	}
	for i, table := range dump.Tables {
		if current[i].Name != table.Name {
			return fmt.Errorf("%w: expected table %q, backup has %q", ErrIncompatibleSchema, current[i].Name, table.Name)
		}
		if !equalStrings(current[i].Columns, table.Columns) {
			return fmt.Errorf("%w: table %q columns differ", ErrIncompatibleSchema, table.Name)
		}
	}
	return validateMigrationMetadata(ctx, db, dump)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func validateMigrationMetadata(ctx context.Context, db *database.DB, dump databaseDump) error {
	currentRows, err := queryMigrations(ctx, db)
	if err != nil {
		return err
	}
	var backupTable *tableDump
	for i := range dump.Tables {
		if dump.Tables[i].Name == "schema_migrations" {
			backupTable = &dump.Tables[i]
			break
		}
	}
	if backupTable == nil {
		return fmt.Errorf("%w: backup does not contain schema_migrations", ErrIncompatibleSchema)
	}
	moduleIdx := columnIndex(backupTable.Columns, "module")
	versionIdx := columnIndex(backupTable.Columns, "version")
	nameIdx := columnIndex(backupTable.Columns, "name")
	if moduleIdx < 0 || versionIdx < 0 || nameIdx < 0 {
		return fmt.Errorf("%w: schema_migrations columns are invalid", ErrIncompatibleSchema)
	}
	backupRows := make([]migrationKey, 0, len(backupTable.Rows))
	for _, row := range backupTable.Rows {
		key, err := migrationKeyFromRow(row, moduleIdx, versionIdx, nameIdx)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrIncompatibleSchema, err)
		}
		backupRows = append(backupRows, key)
	}
	if !equalMigrationKeys(backupRows, currentRows) {
		return fmt.Errorf("%w: applied migrations differ", ErrIncompatibleSchema)
	}
	return nil
}

type migrationKey struct {
	module  string
	version int64
	name    string
}

func migrationKeyFromRow(row []Value, moduleIdx, versionIdx, nameIdx int) (migrationKey, error) {
	if row[moduleIdx].Type != "string" || row[versionIdx].Type != "int" || row[nameIdx].Type != "string" {
		return migrationKey{}, errors.New("invalid schema_migrations row")
	}
	return migrationKey{module: row[moduleIdx].String, version: row[versionIdx].Int, name: row[nameIdx].String}, nil
}

func queryMigrations(ctx context.Context, db *database.DB) ([]migrationKey, error) {
	rows, err := db.QueryContext(ctx, `SELECT module, version, name FROM schema_migrations ORDER BY module, version`)
	if err != nil {
		return nil, fmt.Errorf("backup: read migrations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []migrationKey
	for rows.Next() {
		var key migrationKey
		if err := rows.Scan(&key.module, &key.version, &key.name); err != nil {
			return nil, fmt.Errorf("backup: scan migration: %w", err)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backup: iterate migrations: %w", err)
	}
	return out, nil
}

func equalMigrationKeys(a, b []migrationKey) bool {
	norm := func(keys []migrationKey) []migrationKey {
		out := append([]migrationKey(nil), keys...)
		sort.Slice(out, func(i, j int) bool {
			if out[i].module != out[j].module {
				return out[i].module < out[j].module
			}
			return out[i].version < out[j].version
		})
		return out
	}
	na, nb := norm(a), norm(b)
	if len(na) != len(nb) {
		return false
	}
	for i := range na {
		if na[i] != nb[i] {
			return false
		}
	}
	return true
}

func columnIndex(columns []string, name string) int {
	for i, col := range columns {
		if col == name {
			return i
		}
	}
	return -1
}

func restoreDatabase(ctx context.Context, db *database.DB, dump databaseDump) error {
	order, err := tableOrder(ctx, db, dump.tableNames())
	if err != nil {
		return err
	}
	byName := make(map[string]tableDump, len(dump.Tables))
	for _, table := range dump.Tables {
		byName[table.Name] = table
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("backup: acquire connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("backup: begin restore transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := len(order) - 1; i >= 0; i-- {
		quoted, err := quoteIdent(order[i])
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+quoted); err != nil { //nolint:gosec // identifier is validated by quoteIdent
			return fmt.Errorf("backup: clear table %s: %w", order[i], err)
		}
	}
	for _, name := range order {
		if err := insertTableRows(ctx, tx, db, byName[name]); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("backup: commit restore: %w", err)
	}
	return nil
}

func insertTableRows(ctx context.Context, tx *sql.Tx, db *database.DB, table tableDump) error {
	if len(table.Rows) == 0 {
		return nil
	}
	quotedTable, err := quoteIdent(table.Name)
	if err != nil {
		return err
	}
	quotedCols := make([]string, len(table.Columns))
	placeholders := make([]string, len(table.Columns))
	for i, col := range table.Columns {
		quoted, err := quoteIdent(col)
		if err != nil {
			return err
		}
		quotedCols[i] = quoted
		placeholders[i] = "?"
	}
	query := db.Rebind("INSERT INTO " + quotedTable + " (" + strings.Join(quotedCols, ", ") +
		") VALUES (" + strings.Join(placeholders, ", ") + ")")
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return fmt.Errorf("backup: prepare insert %s: %w", table.Name, err)
	}
	defer func() { _ = stmt.Close() }()
	for _, row := range table.Rows {
		args := make([]any, len(row))
		for i, v := range row {
			decoded, err := decodeValue(v)
			if err != nil {
				return err
			}
			args[i] = decoded
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return fmt.Errorf("backup: insert row into %s: %w", table.Name, err)
		}
	}
	return nil
}

func tableOrder(ctx context.Context, db *database.DB, tables []string) ([]string, error) {
	deps, err := foreignKeyDependencies(ctx, db, tables)
	if err != nil {
		return nil, err
	}
	indegree := make(map[string]int, len(tables))
	children := make(map[string][]string, len(tables))
	for _, t := range tables {
		indegree[t] = 0
	}
	for child, parents := range deps {
		seen := map[string]bool{}
		for _, parent := range parents {
			if parent == child || seen[parent] {
				continue
			}
			if _, ok := indegree[parent]; !ok {
				continue
			}
			seen[parent] = true
			children[parent] = append(children[parent], child)
			indegree[child]++
		}
	}
	var ready []string
	for t, deg := range indegree {
		if deg == 0 {
			ready = append(ready, t)
		}
	}
	sort.Strings(ready)
	order := make([]string, 0, len(tables))
	for len(ready) > 0 {
		name := ready[0]
		ready = ready[1:]
		order = append(order, name)
		kids := children[name]
		sort.Strings(kids)
		for _, child := range kids {
			indegree[child]--
			if indegree[child] == 0 {
				ready = append(ready, child)
				sort.Strings(ready)
			}
		}
	}
	if len(order) != len(tables) {
		return nil, fmt.Errorf("backup: foreign key cycle between tables")
	}
	return order, nil
}

func foreignKeyDependencies(ctx context.Context, db *database.DB, tables []string) (map[string][]string, error) {
	deps := make(map[string][]string, len(tables))
	if db.Driver == "sqlite" {
		for _, table := range tables {
			refs, err := sqliteForeignKeyRefs(ctx, db, table)
			if err != nil {
				return nil, err
			}
			deps[table] = refs
		}
		return deps, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT tc.table_name, ccu.table_name
		FROM information_schema.table_constraints tc
		JOIN information_schema.referential_constraints rc
		  ON tc.constraint_name = rc.constraint_name AND tc.constraint_schema = rc.constraint_schema
		JOIN information_schema.constraint_column_usage ccu
		  ON ccu.constraint_name = rc.unique_constraint_name AND ccu.constraint_schema = rc.unique_constraint_schema
		WHERE tc.constraint_type = 'FOREIGN KEY' AND tc.table_schema = current_schema()`)
	if err != nil {
		return nil, fmt.Errorf("backup: list foreign keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, fmt.Errorf("backup: scan foreign key: %w", err)
		}
		deps[child] = append(deps[child], parent)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backup: iterate foreign keys: %w", err)
	}
	return deps, nil
}

func sqliteForeignKeyRefs(ctx context.Context, db *database.DB, table string) ([]string, error) {
	quoted, err := quoteIdent(table)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_list("+quoted+")")
	if err != nil {
		return nil, fmt.Errorf("backup: foreign keys for %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	var refs []string
	for rows.Next() {
		var (
			id, seq                                          int
			refTable, from, to, onUpdate, onDelete, matching sql.NullString
		)
		if err := rows.Scan(&id, &seq, &refTable, &from, &to, &onUpdate, &onDelete, &matching); err != nil {
			return nil, fmt.Errorf("backup: scan foreign key of %s: %w", table, err)
		}
		if refTable.Valid {
			refs = append(refs, refTable.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backup: iterate foreign keys of %s: %w", table, err)
	}
	return refs, nil
}
