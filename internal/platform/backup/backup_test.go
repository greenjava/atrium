package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type memoryStore struct {
	files map[string][]byte
}

func newMemoryStore() *memoryStore { return &memoryStore{files: map[string][]byte{}} }

func (m *memoryStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := m.files[key]
	if !ok {
		return nil, io.EOF
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (m *memoryStore) Save(_ context.Context, key string, data []byte) error {
	m.files[key] = append([]byte(nil), data...)
	return nil
}

func testMigrations(extra ...database.Migration) []database.Migration {
	base := database.Migration{
		Module: "test", Version: 1, Name: "init",
		SQL: `CREATE TABLE parents (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			count INTEGER NOT NULL,
			note TEXT
		);
		CREATE TABLE children (
			id TEXT PRIMARY KEY,
			parent_id TEXT NOT NULL REFERENCES parents(id) ON DELETE CASCADE,
			data BYTEA
		);`,
	}
	return append([]database.Migration{base}, extra...)
}

func TestRestoreRejectsDriverMismatch(t *testing.T) {
	ctx := context.Background()
	db := testutil.DB(t, testMigrations()...)
	cases := []struct {
		name     string
		driver   string
		manifest string
	}{
		{"dump driver", "postgres", "postgres"},
		{"manifest driver", db.Driver, "sqlite"},
	}
	if db.Driver == "postgres" {
		cases[0].driver = "sqlite"
		cases[0].manifest = "sqlite"
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dump := databaseDump{Driver: tc.driver}
			manifest := Manifest{Driver: tc.manifest}
			if err := validateDump(ctx, db, dump, manifest); !errors.Is(err, ErrIncompatibleSchema) {
				t.Fatalf("expected incompatible schema error, got %v", err)
			}
		})
	}
	value, err := encodeValue(true)
	if err != nil || value.Type != "bool" || !value.Bool {
		t.Fatalf("encode bool: %+v err=%v", value, err)
	}
	decoded, err := decodeValue(value)
	if err != nil || decoded != true {
		t.Fatalf("decode bool: %v err=%v", decoded, err)
	}
}

func TestCreateInspectAndRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	migrations := testMigrations()
	source := testutil.DB(t, migrations...)
	if _, err := source.ExecContext(ctx,
		`INSERT INTO parents (id, name, count, note) VALUES ('p1', 'Alice', 3, NULL), ('p2', 'Bob', 0, 'hello')`); err != nil {
		t.Fatal(err)
	}
	if _, err := source.ExecContext(ctx,
		source.Rebind(`INSERT INTO children (id, parent_id, data) VALUES ('c1', 'p1', ?)`), []byte{0x00, 0x01, 0xfe}); err != nil {
		t.Fatal(err)
	}
	sourceStore := newMemoryStore()
	sourceStore.files["doc-1"] = []byte("first file")
	sourceStore.files["doc-2"] = []byte{0x00, 0xff, 0x10}

	var archive bytes.Buffer
	manifest, err := Create(ctx, &archive, CreateOptions{
		DB: source, Store: sourceStore, FileKeys: []string{"doc-2", "doc-1", "doc-1"}, AppVersion: "test",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if manifest.Format != Format || manifest.FormatVersion != FormatVersion || manifest.AppVersion != "test" ||
		manifest.Driver != source.Driver || len(manifest.Files) != 2 || manifest.Files[0].Key != "doc-1" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	raw := archive.Bytes()
	inspected, err := Inspect(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if len(inspected.Tables) != 3 || inspected.Tables[0] != "children" || inspected.Tables[2] != "schema_migrations" {
		t.Fatalf("unexpected inspected tables: %+v", inspected.Tables)
	}

	target := testutil.DB(t, migrations...)
	if _, err := target.ExecContext(ctx, `INSERT INTO parents (id, name, count) VALUES ('old', 'Old', 1)`); err != nil {
		t.Fatal(err)
	}
	targetStore := newMemoryStore()
	if _, err := Restore(ctx, bytes.NewReader(raw), int64(len(raw)), RestoreOptions{DB: target, Store: targetStore}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	var name, note string
	var count int
	var noteNull bool
	var scannedNote sql.NullString
	if err := target.QueryRowContext(ctx,
		`SELECT name, count, note FROM parents WHERE id = 'p1'`).Scan(&name, &count, &scannedNote); err != nil {
		t.Fatalf("query parent p1: %v", err)
	}
	note, noteNull = scannedNote.String, !scannedNote.Valid
	if name != "Alice" || count != 3 || !noteNull || note != "" {
		t.Fatalf("unexpected p1: %q %d %q null=%v", name, count, note, noteNull)
	}
	var blob []byte
	if err := target.QueryRowContext(ctx, `SELECT data FROM children WHERE id = 'c1'`).Scan(&blob); err != nil {
		t.Fatalf("query child: %v", err)
	}
	if !bytes.Equal(blob, []byte{0x00, 0x01, 0xfe}) {
		t.Fatalf("unexpected blob: %v", blob)
	}
	var oldCount int
	if err := target.QueryRowContext(ctx, `SELECT COUNT(*) FROM parents WHERE id = 'old'`).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 0 {
		t.Fatalf("restore should replace existing rows, found %d old rows", oldCount)
	}
	if !bytes.Equal(targetStore.files["doc-1"], []byte("first file")) ||
		!bytes.Equal(targetStore.files["doc-2"], []byte{0x00, 0xff, 0x10}) {
		t.Fatalf("files not restored: %+v", targetStore.files)
	}
}

func TestRestoreRejectsBadArchives(t *testing.T) {
	migrations := testMigrations()
	source := testutil.DB(t, migrations...)
	if _, err := source.ExecContext(context.Background(), `INSERT INTO parents (id, name, count) VALUES ('p1', 'Alice', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(context.Background(), io.Discard, CreateOptions{DB: source, FileKeys: []string{"../escape"}}); err == nil {
		t.Fatal("expected invalid file key error")
	}
	var archive bytes.Buffer
	store := newMemoryStore()
	store.files["doc-1"] = []byte("content")
	if _, err := Create(context.Background(), &archive, CreateOptions{DB: source, Store: store, FileKeys: []string{"doc-1"}}); err != nil {
		t.Fatal(err)
	}
	raw := archive.Bytes()

	t.Run("missing store", func(t *testing.T) {
		target := testutil.DB(t, migrations...)
		_, err := Restore(context.Background(), bytes.NewReader(raw), int64(len(raw)), RestoreOptions{DB: target})
		if !errors.Is(err, ErrStoreRequired) {
			t.Fatalf("expected ErrStoreRequired, got %v", err)
		}
	})

	t.Run("incompatible schema", func(t *testing.T) {
		extra := database.Migration{
			Module: "test", Version: 2, Name: "extra",
			SQL: `CREATE TABLE extra (id TEXT PRIMARY KEY);`,
		}
		target := testutil.DB(t, testMigrations(extra)...)
		_, err := Restore(context.Background(), bytes.NewReader(raw), int64(len(raw)), RestoreOptions{DB: target, Store: newMemoryStore()})
		if !errors.Is(err, ErrIncompatibleSchema) {
			t.Fatalf("expected ErrIncompatibleSchema, got %v", err)
		}
	})

	t.Run("checksum mismatch", func(t *testing.T) {
		corrupt := rewriteArchive(t, raw, databaseEntry, func(data []byte) []byte {
			return append(data, ' ')
		})
		target := testutil.DB(t, migrations...)
		_, err := Restore(context.Background(), bytes.NewReader(corrupt), int64(len(corrupt)), RestoreOptions{DB: target, Store: newMemoryStore()})
		if !errors.Is(err, ErrInvalidArchive) {
			t.Fatalf("expected ErrInvalidArchive, got %v", err)
		}
	})

	t.Run("unexpected entry", func(t *testing.T) {
		extra := rewriteArchiveWithExtra(t, raw, "unexpected.txt")
		if _, err := Inspect(bytes.NewReader(extra), int64(len(extra))); !errors.Is(err, ErrInvalidArchive) {
			t.Fatalf("expected ErrInvalidArchive, got %v", err)
		}
	})

	t.Run("unsupported format version", func(t *testing.T) {
		changed := rewriteArchive(t, raw, manifestEntry, func(data []byte) []byte {
			return bytes.Replace(data, []byte(`"format_version": 1`), []byte(`"format_version": 99`), 1)
		})
		if _, err := Inspect(bytes.NewReader(changed), int64(len(changed))); !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("expected ErrUnsupportedVersion, got %v", err)
		}
	})

	t.Run("not a zip", func(t *testing.T) {
		if _, err := Inspect(bytes.NewReader([]byte("nope")), 4); !errors.Is(err, ErrInvalidArchive) {
			t.Fatalf("expected ErrInvalidArchive, got %v", err)
		}
	})
}

func rewriteArchive(t *testing.T, raw []byte, target string, mutate func([]byte) []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == target {
			data = mutate(data)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func rewriteArchiveWithExtra(t *testing.T, raw []byte, extraName string) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(w, rc); err != nil {
			t.Fatal(err)
		}
		_ = rc.Close()
	}
	w, err := zw.Create(extraName)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(w, "extra")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestBackupFileKeyStoreErrors(t *testing.T) {
	ctx := context.Background()
	db := testutil.DB(t, testMigrations()...)
	store := &failingStore{openErr: errors.New("boom")}
	var out bytes.Buffer
	if _, err := Create(ctx, &out, CreateOptions{DB: db, Store: store, FileKeys: []string{"missing"}}); err == nil ||
		!strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected open error, got %v", err)
	}
	if _, err := Restore(ctx, strings.NewReader("nope"), 4, RestoreOptions{DB: db}); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("expected ErrInvalidArchive, got %v", err)
	}
}

type failingStore struct{ openErr error }

func (f *failingStore) Open(context.Context, string) (io.ReadCloser, error) { return nil, f.openErr }
func (f *failingStore) Save(context.Context, string, []byte) error          { return nil }
