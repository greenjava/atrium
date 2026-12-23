// Package scorm imports and serves SCORM content packages with basic tracking.
package scorm

import (
	"archive/zip"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path"
	"regexp"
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
	maxPackageBytes     = 20 << 20
	maxUncompressed     = 50 << 20
	maxZipEntries       = 2000
	maxSingleContent    = 20 << 20
	maxTOCItems         = 200
	maxTOCDepth         = 10
	maxLessonLocation   = 1000
	maxSuspendDataBytes = 64 << 10
	maxCMIKeys          = 200
	maxCMIKeyLength     = 255
	maxCMIValueBytes    = 64 << 10
	maxCMIDataBytes     = 128 << 10
	maxSessionSeconds   = 366 * 24 * 3600
)

var (
	itemIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,99}$`)
	cmiKeyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._:-]{0,254}$`)
)

// Sentinel errors.
var (
	ErrForbidden       = errors.New("scorm: forbidden")
	ErrPackageNotFound = errors.New("scorm: package not found")
	ErrContentNotFound = errors.New("scorm: content not found")
	ErrInvalidPackage  = errors.New("scorm: invalid package")
	ErrInvalidStatus   = errors.New("scorm: invalid status")
	ErrItemNotFound    = errors.New("scorm: item not found")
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

// PackageItem is an entry in the package table of contents.
type PackageItem struct {
	ID         string        `json:"id"`
	Title      string        `json:"title"`
	LaunchPath string        `json:"launch_path,omitempty"`
	Items      []PackageItem `json:"items,omitempty"`
}

// Package describes an uploaded SCORM package.
type Package struct {
	ID         string        `json:"id"`
	CourseID   string        `json:"course_id"`
	Title      string        `json:"title"`
	Version    string        `json:"version"`
	LaunchPath string        `json:"launch_path"`
	Items      []PackageItem `json:"items"`
	FileSize   int           `json:"file_size"`
	CreatedBy  string        `json:"created_by"`
	CreatedAt  string        `json:"created_at"`
	CanManage  bool          `json:"can_manage"`
}

// ItemAttemptSummary is a lightweight per-item state included in attempts.
type ItemAttemptSummary struct {
	ItemID             string `json:"item_id"`
	Status             string `json:"status"`
	Score              int    `json:"score"`
	MaxScore           int    `json:"max_score"`
	LessonLocation     string `json:"lesson_location,omitempty"`
	SessionTimeSeconds int    `json:"session_time_seconds"`
	UpdatedAt          string `json:"updated_at"`
}

// Attempt is a user's SCORM tracking state.
type Attempt struct {
	PackageID string               `json:"package_id"`
	UserID    string               `json:"user_id"`
	Status    string               `json:"status"`
	Score     int                  `json:"score"`
	MaxScore  int                  `json:"max_score"`
	UpdatedAt string               `json:"updated_at"`
	Items     []ItemAttemptSummary `json:"items,omitempty"`
}

// ItemAttempt is the persisted runtime state for one package item.
type ItemAttempt struct {
	PackageID          string            `json:"package_id"`
	ItemID             string            `json:"item_id"`
	UserID             string            `json:"user_id"`
	Status             string            `json:"status"`
	Score              int               `json:"score"`
	MaxScore           int               `json:"max_score"`
	LessonLocation     string            `json:"lesson_location,omitempty"`
	SuspendData        string            `json:"suspend_data,omitempty"`
	SessionTimeSeconds int               `json:"session_time_seconds"`
	CmiData            map[string]string `json:"cmi_data,omitempty"`
	UpdatedAt          string            `json:"updated_at"`
}

// ItemAttemptInput updates a SCORM item attempt from the runtime.
type ItemAttemptInput struct {
	Status             string            `json:"status"`
	Score              int               `json:"score"`
	MaxScore           int               `json:"max_score"`
	LessonLocation     string            `json:"lesson_location"`
	SuspendData        string            `json:"suspend_data"`
	SessionTimeSeconds int               `json:"session_time_seconds"`
	CmiData            map[string]string `json:"cmi_data"`
}

// LaunchData carries everything needed to render a SCORM item launch.
type LaunchData struct {
	Package Package
	Item    PackageItem
	Initial map[string]string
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
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("scorm: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_runtime.sql")
	if err != nil {
		panic(fmt.Sprintf("scorm: read migration 0002: %v", err))
	}
	return []database.Migration{
		{Module: "scorm", Version: 1, Name: "init", SQL: string(first)},
		{Module: "scorm", Version: 2, Name: "runtime", SQL: string(second)},
	}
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
		`SELECT id, course_id, title, version, launch_path, items, file_size, created_by, created_at
		 FROM scorm_packages WHERE course_id = ? ORDER BY created_at DESC, id DESC`), courseID)
	if err != nil {
		return nil, fmt.Errorf("scorm: list packages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Package, 0)
	for rows.Next() {
		var pkg Package
		var itemsRaw string
		if err := rows.Scan(&pkg.ID, &pkg.CourseID, &pkg.Title, &pkg.Version, &pkg.LaunchPath,
			&itemsRaw, &pkg.FileSize, &pkg.CreatedBy, &pkg.CreatedAt); err != nil {
			return nil, fmt.Errorf("scorm: scan package: %w", err)
		}
		if err := parsePackageItems(itemsRaw, &pkg); err != nil {
			return nil, err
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
	var itemsRaw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, version, launch_path, items, file_size, created_by, created_at
		 FROM scorm_packages WHERE id = ?`), packageID).
		Scan(&pkg.ID, &pkg.CourseID, &pkg.Title, &pkg.Version, &pkg.LaunchPath,
			&itemsRaw, &pkg.FileSize, &pkg.CreatedBy, &pkg.CreatedAt)
	if database.IsNoRows(err) {
		return Package{}, ErrPackageNotFound
	}
	if err != nil {
		return Package{}, fmt.Errorf("scorm: get package: %w", err)
	}
	if err := parsePackageItems(itemsRaw, &pkg); err != nil {
		return Package{}, err
	}
	return pkg, nil
}

func parsePackageItems(raw string, pkg *Package) error {
	if strings.TrimSpace(raw) != "" && strings.TrimSpace(raw) != "[]" {
		if err := json.Unmarshal([]byte(raw), &pkg.Items); err != nil {
			return fmt.Errorf("scorm: parse package items: %w", err)
		}
	}
	if len(pkg.Items) == 0 {
		pkg.Items = []PackageItem{{ID: "launch", Title: pkg.Title, LaunchPath: pkg.LaunchPath}}
	}
	return nil
}

func firstLaunchableItem(items []PackageItem) (PackageItem, bool) {
	for _, item := range items {
		if item.LaunchPath != "" {
			return item, true
		}
		if found, ok := firstLaunchableItem(item.Items); ok {
			return found, true
		}
	}
	return PackageItem{}, false
}

func findPackageItem(items []PackageItem, itemID string) (PackageItem, bool) {
	for _, item := range items {
		if item.ID == itemID {
			return item, true
		}
		if found, ok := findPackageItem(item.Items, itemID); ok {
			return found, true
		}
	}
	return PackageItem{}, false
}

func countLaunchableItems(items []PackageItem) int {
	total := 0
	for _, item := range items {
		if item.LaunchPath != "" {
			total++
		}
		total += countLaunchableItems(item.Items)
	}
	return total
}

func resolveLaunchItem(items []PackageItem, itemID string) (PackageItem, error) {
	if strings.TrimSpace(itemID) == "" {
		item, ok := firstLaunchableItem(items)
		if !ok {
			return PackageItem{}, ErrItemNotFound
		}
		return item, nil
	}
	item, ok := findPackageItem(items, strings.TrimSpace(itemID))
	if !ok || item.LaunchPath == "" {
		return PackageItem{}, ErrItemNotFound
	}
	return item, nil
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
	itemsRaw, err := json.Marshal(manifest.items)
	if err != nil {
		return Package{}, fmt.Errorf("scorm: encode package items: %w", err)
	}
	pkg := Package{
		ID: idgen.New(), CourseID: courseID, Title: title, Version: manifest.version,
		LaunchPath: manifest.launchPath, Items: manifest.items, FileSize: len(data), CreatedBy: p.UserID,
		CreatedAt: s.now().UTC().Format(time.RFC3339Nano), CanManage: true,
	}
	if err := s.files.Save(ctx, pkg.ID, data); err != nil {
		return Package{}, fmt.Errorf("scorm: store package: %w", err)
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO scorm_packages (id, course_id, title, version, launch_path, items, file_size, created_by, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		pkg.ID, pkg.CourseID, pkg.Title, pkg.Version, pkg.LaunchPath, string(itemsRaw),
		pkg.FileSize, pkg.CreatedBy, pkg.CreatedAt)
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

// Launch loads a package item and its persisted CMI data for resume.
func (s *Service) Launch(ctx context.Context, p auth.Principal, packageID, itemID string) (LaunchData, error) {
	pkg, err := s.Get(ctx, p, packageID)
	if err != nil {
		return LaunchData{}, err
	}
	item, err := resolveLaunchItem(pkg.Items, itemID)
	if err != nil {
		return LaunchData{}, err
	}
	initial := map[string]string{}
	attempt, found, err := s.loadItemAttempt(ctx, p.UserID, packageID, item.ID)
	if err != nil {
		return LaunchData{}, err
	}
	if found {
		for key, value := range attempt.CmiData {
			if key == "cmi.core.session_time" || key == "cmi.session_time" {
				continue
			}
			initial[key] = value
		}
		if attempt.LessonLocation != "" {
			if _, ok := initial["cmi.core.lesson_location"]; !ok {
				initial["cmi.core.lesson_location"] = attempt.LessonLocation
			}
			if _, ok := initial["cmi.location"]; !ok {
				initial["cmi.location"] = attempt.LessonLocation
			}
		}
		if attempt.SuspendData != "" {
			if _, ok := initial["cmi.suspend_data"]; !ok {
				initial["cmi.suspend_data"] = attempt.SuspendData
			}
		}
	}
	return LaunchData{Package: pkg, Item: item, Initial: initial}, nil
}

// UpsertItemAttempt stores runtime CMI data for one item and rolls up the
// package attempt state.
func (s *Service) UpsertItemAttempt(ctx context.Context, p auth.Principal, packageID, itemID string, in ItemAttemptInput) (ItemAttempt, error) {
	pkg, err := s.Get(ctx, p, packageID)
	if err != nil {
		return ItemAttempt{}, err
	}
	item, err := resolveLaunchItem(pkg.Items, itemID)
	if err != nil {
		return ItemAttempt{}, err
	}
	status := strings.ToLower(strings.TrimSpace(in.Status))
	if status == "" {
		status = "incomplete"
	}
	switch status {
	case "incomplete", "completed", "passed", "failed":
	default:
		return ItemAttempt{}, ErrInvalidStatus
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
	if utf8.RuneCountInString(in.LessonLocation) > maxLessonLocation {
		fields["lesson_location"] = "must be at most 1000 characters"
	}
	if len(in.SuspendData) > maxSuspendDataBytes {
		fields["suspend_data"] = "must be at most 65536 bytes"
	}
	if in.SessionTimeSeconds < 0 || in.SessionTimeSeconds > maxSessionSeconds {
		fields["session_time_seconds"] = "must be between 0 and 31536000"
	}
	cmiData, cmiErr := validateCmiData(in.CmiData)
	if cmiErr != "" {
		fields["cmi_data"] = cmiErr
	}
	if len(fields) > 0 {
		return ItemAttempt{}, &ValidationError{Fields: fields}
	}
	encodedCmi, err := json.Marshal(cmiData)
	if err != nil {
		return ItemAttempt{}, fmt.Errorf("scorm: encode cmi data: %w", err)
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	attempt := ItemAttempt{
		PackageID: packageID, ItemID: item.ID, UserID: p.UserID, Status: status,
		Score: in.Score, MaxScore: in.MaxScore, LessonLocation: in.LessonLocation,
		SuspendData: in.SuspendData, SessionTimeSeconds: in.SessionTimeSeconds,
		CmiData: cmiData, UpdatedAt: now,
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO scorm_item_attempts
		   (package_id, item_id, user_id, status, score, max_score, lesson_location, suspend_data,
		    session_time_seconds, cmi_data, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (package_id, item_id, user_id) DO UPDATE SET
		   status = excluded.status, score = excluded.score, max_score = excluded.max_score,
		   lesson_location = excluded.lesson_location, suspend_data = excluded.suspend_data,
		   session_time_seconds = excluded.session_time_seconds, cmi_data = excluded.cmi_data,
		   updated_at = excluded.updated_at`),
		attempt.PackageID, attempt.ItemID, attempt.UserID, attempt.Status, attempt.Score,
		attempt.MaxScore, attempt.LessonLocation, attempt.SuspendData, attempt.SessionTimeSeconds,
		string(encodedCmi), attempt.UpdatedAt)
	if err != nil {
		return ItemAttempt{}, fmt.Errorf("scorm: upsert item attempt: %w", err)
	}
	if err := s.refreshPackageAttempt(ctx, p, pkg); err != nil {
		return ItemAttempt{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "scorm.item.attempt.updated",
		TargetType: "scorm_package", TargetID: packageID,
		Metadata: map[string]any{
			"course_id": pkg.CourseID, "item_id": item.ID, "status": status,
			"score": attempt.Score, "max_score": attempt.MaxScore,
		},
	})
	return attempt, nil
}

func validateCmiData(input map[string]string) (map[string]string, string) {
	if len(input) == 0 {
		return map[string]string{}, ""
	}
	if len(input) > maxCMIKeys {
		return nil, fmt.Sprintf("must contain at most %d entries", maxCMIKeys)
	}
	out := make(map[string]string, len(input))
	total := 0
	for key, value := range input {
		if len(key) > maxCMIKeyLength || !cmiKeyPattern.MatchString(key) {
			return nil, "contains an invalid CMI key"
		}
		if len(value) > maxCMIValueBytes {
			return nil, "contains a value that is too large"
		}
		total += len(key) + len(value)
		if total > maxCMIDataBytes {
			return nil, "exceeds size limit"
		}
		out[key] = value
	}
	return out, ""
}

func (s *Service) refreshPackageAttempt(ctx context.Context, p auth.Principal, pkg Package) error {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT status, score, max_score FROM scorm_item_attempts
		 WHERE package_id = ? AND user_id = ?`), pkg.ID, p.UserID)
	if err != nil {
		return fmt.Errorf("scorm: list item attempts: %w", err)
	}
	attempted, terminal := 0, 0
	anyPassed, anyFailed := false, false
	scoreSum, maxSum := 0, 0
	for rows.Next() {
		var status string
		var score, maxScore int
		if err := rows.Scan(&status, &score, &maxScore); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scorm: scan item attempt: %w", err)
		}
		attempted++
		scoreSum += score
		maxSum += maxScore
		switch status {
		case "completed", "passed", "failed":
			terminal++
			if status == "passed" {
				anyPassed = true
			}
			if status == "failed" {
				anyFailed = true
			}
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("scorm: close item attempts: %w", err)
	}
	totalItems := countLaunchableItems(pkg.Items)
	status := "incomplete"
	if attempted > 0 && totalItems > 0 && terminal >= totalItems {
		switch {
		case anyFailed:
			status = "failed"
		case anyPassed:
			status = "passed"
		default:
			status = "completed"
		}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO scorm_attempts (package_id, user_id, status, score, max_score, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (package_id, user_id) DO UPDATE SET
		   status = excluded.status, score = excluded.score, max_score = excluded.max_score, updated_at = excluded.updated_at`),
		pkg.ID, p.UserID, status, scoreSum, maxSum, now)
	if err != nil {
		return fmt.Errorf("scorm: refresh package attempt: %w", err)
	}
	return nil
}

func (s *Service) loadItemAttempt(ctx context.Context, userID, packageID, itemID string) (ItemAttempt, bool, error) {
	var attempt ItemAttempt
	var cmiRaw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT package_id, item_id, user_id, status, score, max_score, lesson_location, suspend_data,
		        session_time_seconds, cmi_data, updated_at
		 FROM scorm_item_attempts WHERE package_id = ? AND item_id = ? AND user_id = ?`),
		packageID, itemID, userID).
		Scan(&attempt.PackageID, &attempt.ItemID, &attempt.UserID, &attempt.Status,
			&attempt.Score, &attempt.MaxScore, &attempt.LessonLocation, &attempt.SuspendData,
			&attempt.SessionTimeSeconds, &cmiRaw, &attempt.UpdatedAt)
	if database.IsNoRows(err) {
		return ItemAttempt{}, false, nil
	}
	if err != nil {
		return ItemAttempt{}, false, fmt.Errorf("scorm: load item attempt: %w", err)
	}
	if strings.TrimSpace(cmiRaw) != "" {
		if err := json.Unmarshal([]byte(cmiRaw), &attempt.CmiData); err != nil {
			return ItemAttempt{}, false, fmt.Errorf("scorm: decode item CMI data: %w", err)
		}
	}
	return attempt, true, nil
}

// GetItemAttempt returns the current user's full CMI state for one item.
func (s *Service) GetItemAttempt(ctx context.Context, p auth.Principal, packageID, itemID string) (ItemAttempt, error) {
	pkg, err := s.Get(ctx, p, packageID)
	if err != nil {
		return ItemAttempt{}, err
	}
	item, err := resolveLaunchItem(pkg.Items, itemID)
	if err != nil {
		return ItemAttempt{}, err
	}
	attempt, found, err := s.loadItemAttempt(ctx, p.UserID, packageID, item.ID)
	if err != nil {
		return ItemAttempt{}, err
	}
	if !found {
		return ItemAttempt{PackageID: packageID, ItemID: item.ID, UserID: p.UserID, Status: "not attempted"}, nil
	}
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
		attempt = Attempt{PackageID: packageID, UserID: p.UserID, Status: "not attempted"}
	} else if err != nil {
		return Attempt{}, fmt.Errorf("scorm: get attempt: %w", err)
	}
	items, err := s.itemAttemptSummaries(ctx, p.UserID, packageID)
	if err != nil {
		return Attempt{}, err
	}
	attempt.Items = items
	return attempt, nil
}

func (s *Service) itemAttemptSummaries(ctx context.Context, userID, packageID string) ([]ItemAttemptSummary, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT item_id, status, score, max_score, lesson_location, session_time_seconds, updated_at
		 FROM scorm_item_attempts WHERE package_id = ? AND user_id = ? ORDER BY item_id`), packageID, userID)
	if err != nil {
		return nil, fmt.Errorf("scorm: list item attempt summaries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ItemAttemptSummary
	for rows.Next() {
		var summary ItemAttemptSummary
		if err := rows.Scan(&summary.ItemID, &summary.Status, &summary.Score, &summary.MaxScore,
			&summary.LessonLocation, &summary.SessionTimeSeconds, &summary.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scorm: scan item attempt summary: %w", err)
		}
		out = append(out, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scorm: iterate item attempt summaries: %w", err)
	}
	return out, nil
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
	items      []PackageItem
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
	Identifier    string    `xml:"identifier,attr"`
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

type tocBuilder struct {
	used map[string]bool
	seq  int
}

func (b *tocBuilder) id(candidate string) string {
	candidate = strings.TrimSpace(candidate)
	if itemIDPattern.MatchString(candidate) && !b.used[candidate] {
		b.used[candidate] = true
		return candidate
	}
	for {
		b.seq++
		id := fmt.Sprintf("item-%d", b.seq)
		if !b.used[id] {
			b.used[id] = true
			return id
		}
	}
}

func resolveManifest(manifest manifestXML, files map[string]*zip.File) (parsedManifest, error) {
	org := selectedOrganization(manifest)
	resources := make(map[string]string, len(manifest.Resources.Resources))
	for _, res := range manifest.Resources.Resources {
		if strings.TrimSpace(res.Href) != "" {
			resources[strings.TrimSpace(res.Identifier)] = res.Href
		}
	}
	builder := &tocBuilder{used: map[string]bool{}}
	items, err := buildTOCItems(org.Items, resources, files, 0, builder)
	if err != nil {
		return parsedManifest{}, err
	}
	if len(items) == 0 {
		items, err = fallbackPackageItems(manifest, files, builder)
		if err != nil {
			return parsedManifest{}, err
		}
	}
	firstLaunch, ok := firstLaunchableItem(items)
	if !ok {
		return parsedManifest{}, errors.New("package has no launchable resource")
	}
	title := strings.TrimSpace(org.Title)
	if title == "" {
		title = strings.TrimSpace(firstLaunch.Title)
	}
	if title == "" {
		title = strings.TrimSuffix(path.Base(firstLaunch.LaunchPath), path.Ext(firstLaunch.LaunchPath))
	}
	version := strings.TrimSpace(manifest.Metadata.SchemaVersion)
	if version == "" {
		version = "SCORM 1.2"
	}
	return parsedManifest{title: title, version: version, launchPath: firstLaunch.LaunchPath, items: items}, nil
}

func selectedOrganization(manifest manifestXML) organizationXML {
	if len(manifest.Organizations.Organizations) == 0 {
		return organizationXML{}
	}
	org := manifest.Organizations.Organizations[0]
	for _, candidate := range manifest.Organizations.Organizations {
		if candidate.Identifier == manifest.Organizations.Default {
			return candidate
		}
	}
	return org
}

func buildTOCItems(rawItems []itemXML, resources map[string]string, files map[string]*zip.File, depth int, builder *tocBuilder) ([]PackageItem, error) {
	if depth > maxTOCDepth {
		return nil, errors.New("manifest organization is too deeply nested")
	}
	out := make([]PackageItem, 0, len(rawItems))
	for _, raw := range rawItems {
		launchPath, err := resolveItemLaunchPath(raw.IdentifierRef, resources, files)
		if err != nil {
			return nil, err
		}
		children, err := buildTOCItems(raw.Items, resources, files, depth+1, builder)
		if err != nil {
			return nil, err
		}
		if launchPath == "" && len(children) == 0 {
			continue
		}
		if len(builder.used) >= maxTOCItems {
			return nil, errors.New("manifest contains too many items")
		}
		id := builder.id(raw.Identifier)
		title := truncateTitle(raw.Title)
		if title == "" {
			title = id
		}
		out = append(out, PackageItem{ID: id, Title: title, LaunchPath: launchPath, Items: children})
	}
	return out, nil
}

func resolveItemLaunchPath(identifierRef string, resources map[string]string, files map[string]*zip.File) (string, error) {
	ref := strings.TrimSpace(identifierRef)
	if ref == "" {
		return "", nil
	}
	href, ok := resources[ref]
	if !ok || strings.TrimSpace(href) == "" {
		return "", nil
	}
	clean, err := cleanPath(href)
	if err != nil {
		return "", errors.New("package launch path is unsafe")
	}
	if _, exists := files[clean]; !exists {
		return "", errors.New("package launch file is missing from the archive")
	}
	return clean, nil
}

func fallbackPackageItems(manifest manifestXML, files map[string]*zip.File, builder *tocBuilder) ([]PackageItem, error) {
	identifier, href := "", ""
	for _, res := range manifest.Resources.Resources {
		if strings.TrimSpace(res.Href) == "" {
			continue
		}
		if res.Type == "" || strings.EqualFold(res.Type, "webcontent") || strings.EqualFold(res.Type, "sco") {
			identifier, href = strings.TrimSpace(res.Identifier), res.Href
			break
		}
	}
	if href == "" {
		return nil, errors.New("package has no launchable resource")
	}
	clean, err := cleanPath(href)
	if err != nil {
		return nil, errors.New("package launch path is unsafe")
	}
	if _, ok := files[clean]; !ok {
		return nil, errors.New("package launch file is missing from the archive")
	}
	id := builder.id(identifier)
	title := strings.TrimSuffix(path.Base(clean), path.Ext(clean))
	if title == "" {
		title = id
	}
	return []PackageItem{{ID: id, Title: title, LaunchPath: clean}}, nil
}

func truncateTitle(raw string) string {
	trimmed := strings.TrimSpace(raw)
	runes := []rune(trimmed)
	if len(runes) > 200 {
		return string(runes[:200])
	}
	return trimmed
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
