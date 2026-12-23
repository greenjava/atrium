// Package backup creates and restores portable Atrium backups containing the
// logical database contents and stored files.
package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/version"
)

// Archive format constants.
const (
	Format           = "atrium-backup"
	FormatVersion    = 1
	manifestEntry    = "manifest.json"
	databaseEntry    = "database.json"
	filesEntryPrefix = "files/"
)

// Limits protecting restore from oversized or malicious archives.
const (
	maxDatabaseBytes = 256 << 20
	maxFileBytes     = 64 << 20
	maxStagedBytes   = 512 << 20
	maxArchiveFiles  = 100_000
)

var (
	// ErrInvalidArchive indicates a malformed or corrupted backup archive.
	ErrInvalidArchive = errors.New("backup: invalid archive")
	// ErrUnsupportedVersion indicates a backup format newer than supported.
	ErrUnsupportedVersion = errors.New("backup: unsupported format version")
	// ErrIncompatibleSchema indicates the backup schema does not match the target database.
	ErrIncompatibleSchema = errors.New("backup: incompatible database schema")
	// ErrStoreRequired indicates files are present but no store was configured.
	ErrStoreRequired = errors.New("backup: file store is required to restore files")
)

var keyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// Manifest describes the contents of a backup archive.
type Manifest struct {
	Format         string   `json:"format"`
	FormatVersion  int      `json:"format_version"`
	AppVersion     string   `json:"app_version"`
	CreatedAt      string   `json:"created_at"`
	Driver         string   `json:"driver"`
	Tables         []string `json:"tables"`
	Files          []File   `json:"files"`
	DatabaseSHA256 string   `json:"database_sha256"`
}

// File describes a stored file included in the backup.
type File struct {
	Key    string `json:"key"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Store reads and writes stored files. Both local and S3 file stores satisfy it.
type Store interface {
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Save(ctx context.Context, key string, data []byte) error
}

// CreateOptions configures Create.
type CreateOptions struct {
	DB         *database.DB
	Store      Store
	FileKeys   []string
	AppVersion string
	Now        func() time.Time
}

// CreateOptions includes the database, file store and referenced file keys.
func Create(ctx context.Context, w io.Writer, opts CreateOptions) (Manifest, error) {
	if opts.DB == nil {
		return Manifest{}, errors.New("backup: database is required")
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	appVersion := opts.AppVersion
	if appVersion == "" {
		appVersion = version.Version
	}
	dump, err := dumpDatabase(ctx, opts.DB)
	if err != nil {
		return Manifest{}, err
	}
	dbJSON, err := json.Marshal(dump)
	if err != nil {
		return Manifest{}, fmt.Errorf("backup: encode database: %w", err)
	}
	dbSum := sha256.Sum256(dbJSON)

	keys, err := normalizeKeys(opts.FileKeys)
	if err != nil {
		return Manifest{}, err
	}

	zw := zip.NewWriter(w)
	dbEntry, err := zw.Create(databaseEntry)
	if err != nil {
		return Manifest{}, fmt.Errorf("backup: create database entry: %w", err)
	}
	if _, err := dbEntry.Write(dbJSON); err != nil {
		return Manifest{}, fmt.Errorf("backup: write database entry: %w", err)
	}
	files, err := writeFiles(ctx, zw, opts.Store, keys)
	if err != nil {
		return Manifest{}, err
	}
	manifest := Manifest{
		Format:         Format,
		FormatVersion:  FormatVersion,
		AppVersion:     appVersion,
		CreatedAt:      now().UTC().Format(time.RFC3339Nano),
		Driver:         opts.DB.Driver,
		Tables:         dump.tableNames(),
		Files:          files,
		DatabaseSHA256: hex.EncodeToString(dbSum[:]),
	}
	if err := writeManifest(zw, manifest); err != nil {
		return Manifest{}, err
	}
	if err := zw.Close(); err != nil {
		return Manifest{}, fmt.Errorf("backup: close archive: %w", err)
	}
	return manifest, nil
}

func writeManifest(zw *zip.Writer, manifest Manifest) error {
	entry, err := zw.Create(manifestEntry)
	if err != nil {
		return fmt.Errorf("backup: create manifest entry: %w", err)
	}
	enc := json.NewEncoder(entry)
	enc.SetIndent("", "  ")
	if err := enc.Encode(manifest); err != nil {
		return fmt.Errorf("backup: write manifest: %w", err)
	}
	return nil
}

func writeFiles(ctx context.Context, zw *zip.Writer, store Store, keys []string) ([]File, error) {
	files := make([]File, 0, len(keys))
	for _, key := range keys {
		if store == nil {
			return nil, fmt.Errorf("backup: read file %q: %w", key, ErrStoreRequired)
		}
		reader, err := store.Open(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("backup: read file %q: %w", key, err)
		}
		entry, err := zw.Create(filesEntryPrefix + key)
		if err != nil {
			_ = reader.Close()
			return nil, fmt.Errorf("backup: create file entry %q: %w", key, err)
		}
		hasher := sha256.New()
		size, copyErr := io.Copy(io.MultiWriter(entry, hasher), reader)
		closeErr := reader.Close()
		if copyErr != nil {
			return nil, fmt.Errorf("backup: copy file %q: %w", key, copyErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("backup: close file %q: %w", key, closeErr)
		}
		files = append(files, File{Key: key, Size: size, SHA256: hex.EncodeToString(hasher.Sum(nil))})
	}
	return files, nil
}

func normalizeKeys(keys []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		if !keyPattern.MatchString(key) {
			return nil, fmt.Errorf("backup: invalid file key %q", key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	sort.Strings(out)
	return out, nil
}

// Inspect reads and validates the manifest of a backup archive.
func Inspect(r io.ReaderAt, size int64) (Manifest, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrInvalidArchive, err)
	}
	entries, err := indexEntries(zr)
	if err != nil {
		return Manifest{}, err
	}
	raw, ok := entries[manifestEntry]
	if !ok {
		return Manifest{}, fmt.Errorf("%w: missing %s", ErrInvalidArchive, manifestEntry)
	}
	manifest, err := parseManifest(raw)
	if err != nil {
		return Manifest{}, err
	}
	if _, ok := entries[databaseEntry]; !ok {
		return Manifest{}, fmt.Errorf("%w: missing %s", ErrInvalidArchive, databaseEntry)
	}
	if err := validateEntryNames(entries, manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func indexEntries(zr *zip.Reader) (map[string]*zip.File, error) {
	if len(zr.File) > maxArchiveFiles {
		return nil, fmt.Errorf("%w: too many entries", ErrInvalidArchive)
	}
	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		if _, exists := entries[f.Name]; exists {
			return nil, fmt.Errorf("%w: duplicate entry %q", ErrInvalidArchive, f.Name)
		}
		entries[f.Name] = f
	}
	return entries, nil
}

func parseManifest(f *zip.File) (Manifest, error) {
	reader, err := f.Open()
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: open manifest: %w", ErrInvalidArchive, err)
	}
	defer func() { _ = reader.Close() }()
	var manifest Manifest
	dec := json.NewDecoder(io.LimitReader(reader, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("%w: manifest: %w", ErrInvalidArchive, err)
	}
	if manifest.Format != Format {
		return Manifest{}, fmt.Errorf("%w: unknown format %q", ErrInvalidArchive, manifest.Format)
	}
	if manifest.FormatVersion != FormatVersion {
		return Manifest{}, fmt.Errorf("%w: %d", ErrUnsupportedVersion, manifest.FormatVersion)
	}
	if len(manifest.Tables) == 0 || manifest.DatabaseSHA256 == "" {
		return Manifest{}, fmt.Errorf("%w: incomplete manifest", ErrInvalidArchive)
	}
	if _, err := normalizeKeys(manifestFileKeys(manifest)); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func manifestFileKeys(manifest Manifest) []string {
	keys := make([]string, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		keys = append(keys, file.Key)
	}
	return keys
}

func validateEntryNames(entries map[string]*zip.File, manifest Manifest) error {
	expected := map[string]bool{manifestEntry: true, databaseEntry: true}
	for _, file := range manifest.Files {
		expected[filesEntryPrefix+file.Key] = true
	}
	for name := range entries {
		if !expected[name] {
			return fmt.Errorf("%w: unexpected entry %q", ErrInvalidArchive, name)
		}
	}
	return nil
}

// RestoreOptions configures Restore.
type RestoreOptions struct {
	DB    *database.DB
	Store Store
}

// Restore validates and applies a backup archive to the target database and
// file store. Callers should create a pre-restore backup before invoking it.
func Restore(ctx context.Context, r io.ReaderAt, size int64, opts RestoreOptions) (Manifest, error) {
	if opts.DB == nil {
		return Manifest{}, errors.New("backup: database is required")
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrInvalidArchive, err)
	}
	entries, err := indexEntries(zr)
	if err != nil {
		return Manifest{}, err
	}
	manifest, dump, err := readArchive(entries)
	if err != nil {
		return Manifest{}, err
	}
	if err := validateDump(ctx, opts.DB, dump, manifest); err != nil {
		return Manifest{}, err
	}
	staged, err := readStagedFiles(entries, manifest)
	if err != nil {
		return Manifest{}, err
	}
	if len(staged) > 0 && opts.Store == nil {
		return Manifest{}, ErrStoreRequired
	}
	if err := restoreDatabase(ctx, opts.DB, dump); err != nil {
		return Manifest{}, err
	}
	for _, file := range staged {
		if err := opts.Store.Save(ctx, file.Key, file.Data); err != nil {
			return Manifest{}, fmt.Errorf("backup: restore file %q: %w", file.Key, err)
		}
	}
	return manifest, nil
}

func readArchive(entries map[string]*zip.File) (Manifest, databaseDump, error) {
	manifestFile, ok := entries[manifestEntry]
	if !ok {
		return Manifest{}, databaseDump{}, fmt.Errorf("%w: missing %s", ErrInvalidArchive, manifestEntry)
	}
	manifest, err := parseManifest(manifestFile)
	if err != nil {
		return Manifest{}, databaseDump{}, err
	}
	if err := validateEntryNames(entries, manifest); err != nil {
		return Manifest{}, databaseDump{}, err
	}
	dbFile, ok := entries[databaseEntry]
	if !ok {
		return Manifest{}, databaseDump{}, fmt.Errorf("%w: missing %s", ErrInvalidArchive, databaseEntry)
	}
	raw, err := readEntryLimited(dbFile, maxDatabaseBytes)
	if err != nil {
		return Manifest{}, databaseDump{}, err
	}
	sum := sha256.Sum256(raw)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), manifest.DatabaseSHA256) {
		return Manifest{}, databaseDump{}, fmt.Errorf("%w: database checksum mismatch", ErrInvalidArchive)
	}
	var dump databaseDump
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&dump); err != nil {
		return Manifest{}, databaseDump{}, fmt.Errorf("%w: decode database: %w", ErrInvalidArchive, err)
	}
	if err := validateDumpShape(&dump); err != nil {
		return Manifest{}, databaseDump{}, err
	}
	return manifest, dump, nil
}

func readEntryLimited(f *zip.File, limit int64) ([]byte, error) {
	reader, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: open %s: %w", ErrInvalidArchive, f.Name, err)
	}
	defer func() { _ = reader.Close() }()
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrInvalidArchive, f.Name, err)
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%w: %s exceeds size limit", ErrInvalidArchive, f.Name)
	}
	return raw, nil
}

type stagedFile struct {
	Key  string
	Data []byte
}

func readStagedFiles(entries map[string]*zip.File, manifest Manifest) ([]stagedFile, error) {
	staged := make([]stagedFile, 0, len(manifest.Files))
	var total int64
	for _, file := range manifest.Files {
		if !keyPattern.MatchString(file.Key) {
			return nil, fmt.Errorf("%w: invalid file key %q", ErrInvalidArchive, file.Key)
		}
		entry, ok := entries[filesEntryPrefix+file.Key]
		if !ok {
			return nil, fmt.Errorf("%w: missing file %q", ErrInvalidArchive, file.Key)
		}
		raw, err := readEntryLimited(entry, maxFileBytes)
		if err != nil {
			return nil, err
		}
		if int64(len(raw)) != file.Size {
			return nil, fmt.Errorf("%w: file %q size mismatch", ErrInvalidArchive, file.Key)
		}
		total += int64(len(raw))
		if total > maxStagedBytes {
			return nil, fmt.Errorf("%w: files exceed total size limit", ErrInvalidArchive)
		}
		sum := sha256.Sum256(raw)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), file.SHA256) {
			return nil, fmt.Errorf("%w: file %q checksum mismatch", ErrInvalidArchive, file.Key)
		}
		staged = append(staged, stagedFile{Key: file.Key, Data: raw})
	}
	return staged, nil
}
