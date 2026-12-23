// Package scorm imports and serves SCORM content packages with basic tracking.
package scorm

import (
	"archive/zip"
	"bytes"
	"context"
	"embed"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

const (
	maxPackageBytes  = 20 << 20
	maxUncompressed  = 50 << 20
	maxZipEntries    = 2000
	maxSingleContent = 20 << 20
)

// Sentinel errors.
var (
	ErrForbidden       = errors.New("scorm: forbidden")
	ErrPackageNotFound = errors.New("scorm: package not found")
	ErrContentNotFound = errors.New("scorm: content not found")
	ErrInvalidPackage  = errors.New("scorm: invalid package")
	ErrInvalidStatus   = errors.New("scorm: invalid status")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "scorm: validation failed" }

// FileStore stores SCORM package archives.
type FileStore interface {
	Save(ctx context.Context, key string, data []byte) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// Package describes an uploaded SCORM package.
type Package struct {
	ID         string `json:"id"`
	CourseID   string `json:"course_id"`
	Title      string `json:"title"`
	Version    string `json:"version"`
	LaunchPath string `json:"launch_path"`
	FileSize   int    `json:"file_size"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  string `json:"created_at"`
	CanManage  bool   `json:"can_manage"`
}

// Attempt is a user's SCORM tracking state.
type Attempt struct {
	PackageID string `json:"package_id"`
	UserID    string `json:"user_id"`
	Status    string `json:"status"`
	Score     int    `json:"score"`
	MaxScore  int    `json:"max_score"`
	UpdatedAt string `json:"updated_at"`
}

// AttemptInput updates a SCORM attempt.
type AttemptInput struct {
	Status   string `json:"status"`
	Score    int    `json:"score"`
	MaxScore int    `json:"max_score"`
}

// Content is a single file extracted from a package.
type Content struct {
	Path     string
	MimeType string
	Data     []byte
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "scorm",
		Version:      "0.1.0",
		Description:  "SCORM package import, content serving and completion tracking",
		Dependencies: []string{"courses", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	raw, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("scorm: read migration 0001: %v", err))
	}
	return []database.Migration{{Module: "scorm", Version: 1, Name: "init", SQL: string(raw)}}
}

// Service implements SCORM package operations.
type Service struct {
	db      *database.DB
	courses courseaccess.Checker
	files   FileStore
	audit   audit.Recorder
	now     func() time.Time
}

// NewService returns a SCORM service.
func NewService(db *database.DB, courses courseaccess.Checker, files FileStore, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{db: db, courses: courses, files: files, audit: recorder, now: time.Now}
}

// List returns SCORM packages of a course visible to a reader.
func (s *Service) List(ctx context.Context, p auth.Principal, courseID string) ([]Package, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return nil, ErrForbidden
		}
		return nil, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return nil, ErrForbidden
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, version, launch_path, file_size, created_by, created_at
		 FROM scorm_packages WHERE course_id = ? ORDER BY created_at DESC, id DESC`), courseID)
	if err != nil {
		return nil, fmt.Errorf("scorm: list packages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Package, 0)
	for rows.Next() {
		var pkg Package
		if err := rows.Scan(&pkg.ID, &pkg.CourseID, &pkg.Title, &pkg.Version, &pkg.LaunchPath,
			&pkg.FileSize, &pkg.CreatedBy, &pkg.CreatedAt); err != nil {
			return nil, fmt.Errorf("scorm: scan package: %w", err)
		}
		pkg.CanManage = ref.CanManage
		out = append(out, pkg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scorm: iterate packages: %w", err)
	}
	return out, nil
}

// Get returns one package after checking course access.
func (s *Service) Get(ctx context.Context, p auth.Principal, packageID string) (Package, error) {
	pkg, err := s.loadPackage(ctx, packageID)
	if err != nil {
		return Package{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, pkg.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Package{}, ErrPackageNotFound
		}
		if errors.Is(err, courseaccess.ErrForbidden) {
			return Package{}, ErrForbidden
		}
		return Package{}, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return Package{}, ErrForbidden
	}
	pkg.CanManage = ref.CanManage
	return pkg, nil
}

func (s *Service) loadPackage(ctx context.Context, packageID string) (Package, error) {
	var pkg Package
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, version, launch_path, file_size, created_by, created_at
		 FROM scorm_packages WHERE id = ?`), packageID).
		Scan(&pkg.ID, &pkg.CourseID, &pkg.Title, &pkg.Version, &pkg.LaunchPath,
			&pkg.FileSize, &pkg.CreatedBy, &pkg.CreatedAt)
	if database.IsNoRows(err) {
		return Package{}, ErrPackageNotFound
	}
	if err != nil {
		return Package{}, fmt.Errorf("scorm: get package: %w", err)
	}
	return pkg, nil
}

// Upload validates and stores a SCORM zip package.
func (s *Service) Upload(ctx context.Context, p auth.Principal, courseID, titleOverride string, data []byte) (Package, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Package{}, err
	}
	if !ref.CanManage {
		return Package{}, ErrForbidden
	}
	manifest, err := inspectPackage(data)
	if err != nil {
		return Package{}, &ValidationError{Fields: map[string]string{"file": err.Error()}}
	}
	title := strings.TrimSpace(titleOverride)
	if title == "" {
		title = manifest.title
	}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		return Package{}, &ValidationError{Fields: map[string]string{"title": "must be between 1 and 200 characters"}}
	}
	pkg := Package{
		ID: idgen.New(), CourseID: courseID, Title: title, Version: manifest.version,
		LaunchPath: manifest.launchPath, FileSize: len(data), CreatedBy: p.UserID,
		CreatedAt: s.now().UTC().Format(time.RFC3339Nano), CanManage: true,
	}
	if err := s.files.Save(ctx, pkg.ID, data); err != nil {
		return Package{}, fmt.Errorf("scorm: store package: %w", err)
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO scorm_packages (id, course_id, title, version, launch_path, file_size, created_by, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
		pkg.ID, pkg.CourseID, pkg.Title, pkg.Version, pkg.LaunchPath, pkg.FileSize, pkg.CreatedBy, pkg.CreatedAt)
	if err != nil {
		_ = s.files.Delete(ctx, pkg.ID)
		return Package{}, fmt.Errorf("scorm: insert package: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "scorm.package.uploaded",
		TargetType: "scorm_package", TargetID: pkg.ID,
		Metadata: map[string]any{"course_id": courseID, "title": pkg.Title, "size": len(data)},
	})
	return pkg, nil
}

// Delete removes a package and its stored archive.
func (s *Service) Delete(ctx context.Context, p auth.Principal, packageID string) error {
	pkg, err := s.loadPackage(ctx, packageID)
	if err != nil {
		return err
	}
	ref, err := s.courses.CheckAccess(ctx, p, pkg.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return ErrPackageNotFound
		}
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM scorm_packages WHERE id = ?`), packageID); err != nil {
		return fmt.Errorf("scorm: delete package: %w", err)
	}
	_ = s.files.Delete(ctx, packageID)
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "scorm.package.deleted",
		TargetType: "scorm_package", TargetID: packageID,
		Metadata: map[string]any{"course_id": pkg.CourseID, "title": pkg.Title},
	})
	return nil
}

// CleanupCourseFiles removes stored archives for a deleted course.
func (s *Service) CleanupCourseFiles(ctx context.Context, courseID string) error {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(`SELECT id FROM scorm_packages WHERE course_id = ?`), courseID)
	if err != nil {
		return fmt.Errorf("scorm: list course packages: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scorm: scan course package: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("scorm: close course packages: %w", err)
	}
	for _, id := range ids {
		_ = s.files.Delete(ctx, id)
	}
	return nil
}

// BackupFileKeys returns storage keys of all SCORM package archives.
func (s *Service) BackupFileKeys(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(`SELECT id FROM scorm_packages ORDER BY id`))
	if err != nil {
		return nil, fmt.Errorf("scorm: list backup package keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scorm: scan backup package key: %w", err)
		}
		keys = append(keys, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scorm: iterate backup package keys: %w", err)
	}
	return keys, nil
}

// OpenContent returns a file from the package archive. An empty path opens the
// package launch file.
func (s *Service) OpenContent(ctx context.Context, p auth.Principal, packageID, requestedPath string) (Content, error) {
	pkg, err := s.Get(ctx, p, packageID)
	if err != nil {
		return Content{}, err
	}
	target := pkg.LaunchPath
	if strings.TrimSpace(requestedPath) != "" {
		clean, err := cleanPath(requestedPath)
		if err != nil {
			return Content{}, ErrContentNotFound
		}
		target = clean
	}
	raw, err := s.readPackage(ctx, packageID)
	if err != nil {
		return Content{}, err
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return Content{}, fmt.Errorf("scorm: open archive: %w", err)
	}
	for _, entry := range zr.File {
		raw := strings.TrimSuffix(entry.Name, "/")
		if raw == "" || entry.FileInfo().IsDir() {
			continue
		}
		entryPath, pathErr := cleanPath(raw)
		if pathErr != nil || entryPath != target {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			return Content{}, fmt.Errorf("scorm: open content: %w", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(reader, maxSingleContent+1))
		_ = reader.Close()
		if readErr != nil {
			return Content{}, fmt.Errorf("scorm: read content: %w", readErr)
		}
		if len(data) > maxSingleContent {
			return Content{}, fmt.Errorf("scorm: content file too large")
		}
		mimeType := mime.TypeByExtension(path.Ext(target))
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		return Content{Path: target, MimeType: mimeType, Data: data}, nil
	}
	return Content{}, ErrContentNotFound
}

func (s *Service) readPackage(ctx context.Context, packageID string) ([]byte, error) {
	reader, err := s.files.Open(ctx, packageID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrPackageNotFound
		}
		return nil, fmt.Errorf("scorm: open package: %w", err)
	}
	defer func() { _ = reader.Close() }()
	raw, err := io.ReadAll(io.LimitReader(reader, maxPackageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("scorm: read package: %w", err)
	}
	if len(raw) > maxPackageBytes {
		return nil, fmt.Errorf("scorm: package exceeds size limit")
	}
	return raw, nil
}

// UpsertAttempt stores the current user's SCORM attempt state.
func (s *Service) UpsertAttempt(ctx context.Context, p auth.Principal, packageID string, in AttemptInput) (Attempt, error) {
	pkg, err := s.Get(ctx, p, packageID)
	if err != nil {
		return Attempt{}, err
	}
	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status == "" {
		status = "incomplete"
	}
	switch status {
	case "incomplete", "completed", "passed", "failed":
	default:
		return Attempt{}, ErrInvalidStatus
	}
	fields := map[string]string{}
	if in.Score < 0 || in.Score > 10000 {
		fields["score"] = "must be between 0 and 10000"
	}
	if in.MaxScore < 0 || in.MaxScore > 10000 {
		fields["max_score"] = "must be between 0 and 10000"
	}
	if in.MaxScore > 0 && in.Score > in.MaxScore {
		fields["score"] = "must not exceed max_score"
	}
	if len(fields) > 0 {
		return Attempt{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	attempt := Attempt{
		PackageID: packageID, UserID: p.UserID, Status: status,
		Score: in.Score, MaxScore: in.MaxScore, UpdatedAt: now,
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO scorm_attempts (package_id, user_id, status, score, max_score, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (package_id, user_id) DO UPDATE SET
		   status = excluded.status, score = excluded.score, max_score = excluded.max_score, updated_at = excluded.updated_at`),
		attempt.PackageID, attempt.UserID, attempt.Status, attempt.Score, attempt.MaxScore, attempt.UpdatedAt)
	if err != nil {
		return Attempt{}, fmt.Errorf("scorm: upsert attempt: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "scorm.attempt.updated",
		TargetType: "scorm_package", TargetID: packageID,
		Metadata: map[string]any{"course_id": pkg.CourseID, "status": status, "score": attempt.Score},
	})
	return attempt, nil
}

// GetAttempt returns the current user's attempt (zero status when absent).
func (s *Service) GetAttempt(ctx context.Context, p auth.Principal, packageID string) (Attempt, error) {
	if _, err := s.Get(ctx, p, packageID); err != nil {
		return Attempt{}, err
	}
	var attempt Attempt
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT package_id, user_id, status, score, max_score, updated_at
		 FROM scorm_attempts WHERE package_id = ? AND user_id = ?`), packageID, p.UserID).
		Scan(&attempt.PackageID, &attempt.UserID, &attempt.Status, &attempt.Score, &attempt.MaxScore, &attempt.UpdatedAt)
	if database.IsNoRows(err) {
		return Attempt{PackageID: packageID, UserID: p.UserID, Status: "not attempted"}, nil
	}
	if err != nil {
		return Attempt{}, fmt.Errorf("scorm: get attempt: %w", err)
	}
	return attempt, nil
}

// ListAttempts lists all attempts of a package (course manager only).
func (s *Service) ListAttempts(ctx context.Context, p auth.Principal, packageID string) ([]Attempt, error) {
	pkg, err := s.Get(ctx, p, packageID)
	if err != nil {
		return nil, err
	}
	if !pkg.CanManage {
		return nil, ErrForbidden
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT package_id, user_id, status, score, max_score, updated_at
		 FROM scorm_attempts WHERE package_id = ? ORDER BY updated_at DESC`), packageID)
	if err != nil {
		return nil, fmt.Errorf("scorm: list attempts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Attempt, 0)
	for rows.Next() {
		var a Attempt
		if err := rows.Scan(&a.PackageID, &a.UserID, &a.Status, &a.Score, &a.MaxScore, &a.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scorm: scan attempt: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scorm: iterate attempts: %w", err)
	}
	return out, nil
}

type parsedManifest struct {
	title      string
	version    string
	launchPath string
}

type manifestXML struct {
	Metadata struct {
		SchemaVersion string `xml:"schemaversion"`
	} `xml:"metadata"`
	Organizations struct {
		Default       string            `xml:"default,attr"`
		Organizations []organizationXML `xml:"organization"`
	} `xml:"organizations"`
	Resources struct {
		Resources []resourceXML `xml:"resource"`
	} `xml:"resources"`
}

type organizationXML struct {
	Identifier string    `xml:"identifier,attr"`
	Title      string    `xml:"title"`
	Items      []itemXML `xml:"item"`
}

type itemXML struct {
	IdentifierRef string    `xml:"identifierref,attr"`
	Title         string    `xml:"title"`
	Items         []itemXML `xml:"item"`
}

type resourceXML struct {
	Identifier string `xml:"identifier,attr"`
	Type       string `xml:"type,attr"`
	Href       string `xml:"href,attr"`
}

func inspectPackage(data []byte) (parsedManifest, error) {
	if len(data) == 0 {
		return parsedManifest{}, errors.New("package is empty")
	}
	if len(data) > maxPackageBytes {
		return parsedManifest{}, errors.New("package exceeds 20 MiB")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return parsedManifest{}, errors.New("package must be a valid zip archive")
	}
	files, manifestFile, err := collectPackageFiles(zr)
	if err != nil {
		return parsedManifest{}, err
	}
	manifest, err := parseManifestFile(manifestFile)
	if err != nil {
		return parsedManifest{}, err
	}
	return resolveManifest(manifest, files)
}

func collectPackageFiles(zr *zip.Reader) (map[string]*zip.File, *zip.File, error) {
	if len(zr.File) > maxZipEntries {
		return nil, nil, errors.New("package contains too many files")
	}
	files := map[string]*zip.File{}
	var total uint64
	var manifestFile *zip.File
	for _, entry := range zr.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if name == "" {
			continue
		}
		clean, err := cleanPath(name)
		if err != nil {
			return nil, nil, errors.New("package contains an unsafe file path")
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		total += entry.UncompressedSize64
		if total > maxUncompressed {
			return nil, nil, errors.New("package uncompressed size exceeds 50 MiB")
		}
		if clean == "imsmanifest.xml" {
			manifestFile = entry
		}
		files[clean] = entry
	}
	if manifestFile == nil {
		return nil, nil, errors.New("package must contain imsmanifest.xml at its root")
	}
	return files, manifestFile, nil
}

func parseManifestFile(manifestFile *zip.File) (manifestXML, error) {
	reader, err := manifestFile.Open()
	if err != nil {
		return manifestXML{}, errors.New("cannot open imsmanifest.xml")
	}
	raw, err := io.ReadAll(io.LimitReader(reader, 1<<20))
	_ = reader.Close()
	if err != nil {
		return manifestXML{}, errors.New("cannot read imsmanifest.xml")
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	var manifest manifestXML
	if err := xml.Unmarshal(raw, &manifest); err != nil {
		return manifestXML{}, errors.New("imsmanifest.xml is not valid XML")
	}
	return manifest, nil
}

func resolveManifest(manifest manifestXML, files map[string]*zip.File) (parsedManifest, error) {
	orgTitle, resourceID := manifestTitleAndResource(manifest)
	launchPath := resourceLaunchPath(manifest, resourceID)
	if launchPath == "" {
		for _, res := range manifest.Resources.Resources {
			if res.Href != "" && (res.Type == "" || strings.EqualFold(res.Type, "webcontent") || strings.EqualFold(res.Type, "sco")) {
				launchPath = res.Href
				break
			}
		}
	}
	if launchPath == "" {
		return parsedManifest{}, errors.New("package has no launchable resource")
	}
	cleanLaunch, err := cleanPath(launchPath)
	if err != nil {
		return parsedManifest{}, errors.New("package launch path is unsafe")
	}
	if _, ok := files[cleanLaunch]; !ok {
		return parsedManifest{}, errors.New("package launch file is missing from the archive")
	}
	title := strings.TrimSpace(orgTitle)
	if title == "" {
		title = strings.TrimSuffix(path.Base(cleanLaunch), path.Ext(cleanLaunch))
	}
	version := strings.TrimSpace(manifest.Metadata.SchemaVersion)
	if version == "" {
		version = "SCORM 1.2"
	}
	return parsedManifest{title: title, version: version, launchPath: cleanLaunch}, nil
}

func manifestTitleAndResource(manifest manifestXML) (string, string) {
	if len(manifest.Organizations.Organizations) == 0 {
		return "", ""
	}
	org := manifest.Organizations.Organizations[0]
	for _, candidate := range manifest.Organizations.Organizations {
		if candidate.Identifier == manifest.Organizations.Default {
			org = candidate
			break
		}
	}
	title := strings.TrimSpace(org.Title)
	resourceID, itemTitle := firstLaunchItem(org.Items)
	if title == "" {
		title = itemTitle
	}
	return title, resourceID
}

func firstLaunchItem(items []itemXML) (string, string) {
	for _, item := range items {
		if strings.TrimSpace(item.IdentifierRef) != "" {
			return strings.TrimSpace(item.IdentifierRef), strings.TrimSpace(item.Title)
		}
		if id, title := firstLaunchItem(item.Items); id != "" {
			if title == "" {
				title = strings.TrimSpace(item.Title)
			}
			return id, title
		}
	}
	return "", ""
}

func resourceLaunchPath(manifest manifestXML, resourceID string) string {
	for _, res := range manifest.Resources.Resources {
		if res.Identifier == resourceID && res.Href != "" {
			return res.Href
		}
	}
	return ""
}

func cleanPath(raw string) (string, error) {
	normalized := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(normalized, "/") || strings.ContainsRune(normalized, '\x00') {
		return "", errors.New("unsafe path")
	}
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("unsafe path")
	}
	return cleaned, nil
}
