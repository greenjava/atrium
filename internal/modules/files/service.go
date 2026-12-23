// Package files manages general course file uploads and downloads.
package files

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

const (
	maxFileBytes = 25 << 20
	maxFiles     = 200
)

// Sentinel errors.
var (
	ErrForbidden          = errors.New("files: forbidden")
	ErrFileNotFound       = errors.New("files: file not found")
	ErrFileContentMissing = errors.New("files: stored file missing")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "files: validation failed" }

// FileStore stores uploaded file content.
type FileStore interface {
	Save(ctx context.Context, key string, data []byte) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

var allowedExtensions = map[string]bool{
	".pdf": true, ".txt": true, ".md": true, ".csv": true, ".rtf": true,
	".doc": true, ".docx": true, ".odt": true,
	".ppt": true, ".pptx": true, ".odp": true,
	".xls": true, ".xlsx": true, ".ods": true,
	".zip": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".mp3": true, ".mp4": true, ".webm": true,
}

// File is a course file metadata record.
type File struct {
	ID           string `json:"id"`
	CourseID     string `json:"course_id"`
	Title        string `json:"title"`
	FileName     string `json:"file_name"`
	MimeType     string `json:"mime_type"`
	FileSize     int    `json:"file_size"`
	Description  string `json:"description"`
	UploadedBy   string `json:"uploaded_by"`
	UploaderName string `json:"uploader_name,omitempty"`
	CreatedAt    string `json:"created_at"`
	CanManage    bool   `json:"can_manage"`
}

// UploadInput is the payload for uploading a course file.
type UploadInput struct {
	FileName    string
	Title       string
	Description string
	Data        []byte
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "files",
		Version:      "0.1.0",
		Description:  "General course file uploads and downloads",
		Dependencies: []string{"courses", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	raw, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("files: read migration 0001: %v", err))
	}
	return []database.Migration{{Module: "files", Version: 1, Name: "init", SQL: string(raw)}}
}

// Service implements course file operations.
type Service struct {
	db      *database.DB
	courses courseaccess.Checker
	users   directory.Users
	files   FileStore
	audit   audit.Recorder
	now     func() time.Time
}

// NewService returns a files service.
func NewService(db *database.DB, courses courseaccess.Checker, users directory.Users, store FileStore, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{db: db, courses: courses, users: users, files: store, audit: recorder, now: time.Now}
}

// List returns files of a course visible to readers.
func (s *Service) List(ctx context.Context, p auth.Principal, courseID string) ([]File, error) {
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
		`SELECT id, course_id, title, file_name, mime_type, file_size, description, uploaded_by, created_at
		 FROM course_files WHERE course_id = ? ORDER BY created_at DESC, id DESC`), courseID)
	if err != nil {
		return nil, fmt.Errorf("files: list files: %w", err)
	}
	out := make([]File, 0)
	ids := make([]string, 0)
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.ID, &f.CourseID, &f.Title, &f.FileName, &f.MimeType, &f.FileSize,
			&f.Description, &f.UploadedBy, &f.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("files: scan file: %w", err)
		}
		f.CanManage = ref.CanManage
		out = append(out, f)
		ids = append(ids, f.UploadedBy)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("files: close files: %w", err)
	}
	users, err := s.users.ByIDs(ctx, ids)
	if err == nil {
		for i := range out {
			if u, ok := users[out[i].UploadedBy]; ok {
				out[i].UploaderName = u.DisplayName
			}
		}
	}
	return out, nil
}

// Upload validates and stores a course file (course manager only).
func (s *Service) Upload(ctx context.Context, p auth.Principal, courseID string, in UploadInput) (File, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return File{}, ErrForbidden
		}
		return File{}, err
	}
	if !ref.CanManage {
		return File{}, ErrForbidden
	}
	name := sanitizeFileName(in.FileName)
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = name
	}
	description := strings.TrimSpace(in.Description)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if utf8.RuneCountInString(description) > 2000 {
		fields["description"] = "must be at most 2000 characters"
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !allowedExtensions[ext] {
		fields["file"] = "file type is not allowed"
	}
	if len(in.Data) == 0 {
		fields["file"] = "is required"
	} else if len(in.Data) > maxFileBytes {
		fields["file"] = "must be at most 25 MiB"
	}
	var count int
	if err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT COUNT(*) FROM course_files WHERE course_id = ?`), courseID).Scan(&count); err != nil {
		return File{}, fmt.Errorf("files: count files: %w", err)
	}
	if count >= maxFiles {
		fields["file"] = "course file limit reached"
	}
	if len(fields) > 0 {
		return File{}, &ValidationError{Fields: fields}
	}
	mimeType := mime.TypeByExtension(ext)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	file := File{
		ID: idgen.New(), CourseID: courseID, Title: title, FileName: name, MimeType: mimeType,
		FileSize: len(in.Data), Description: description, UploadedBy: p.UserID,
		CreatedAt: now, CanManage: true,
	}
	if err := s.files.Save(ctx, file.ID, in.Data); err != nil {
		return File{}, fmt.Errorf("files: save content: %w", err)
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO course_files (id, course_id, title, file_name, mime_type, file_size, description, uploaded_by, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		file.ID, file.CourseID, file.Title, file.FileName, file.MimeType, file.FileSize,
		file.Description, file.UploadedBy, file.CreatedAt)
	if err != nil {
		_ = s.files.Delete(ctx, file.ID)
		return File{}, fmt.Errorf("files: insert file: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "file.uploaded",
		TargetType: "course_file", TargetID: file.ID,
		Metadata: map[string]any{"course_id": courseID, "file_name": file.FileName, "size": file.FileSize},
	})
	return file, nil
}

// Download returns a course file and its content stream for a course reader.
func (s *Service) Download(ctx context.Context, p auth.Principal, fileID string) (File, io.ReadCloser, error) {
	file, err := s.loadFile(ctx, fileID)
	if err != nil {
		return File{}, nil, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, file.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return File{}, nil, ErrFileNotFound
		}
		if errors.Is(err, courseaccess.ErrForbidden) {
			return File{}, nil, ErrForbidden
		}
		return File{}, nil, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return File{}, nil, ErrForbidden
	}
	reader, err := s.files.Open(ctx, file.ID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return File{}, nil, ErrFileContentMissing
		}
		return File{}, nil, fmt.Errorf("files: open content: %w", err)
	}
	file.CanManage = ref.CanManage
	return file, reader, nil
}

// Delete removes a course file (course manager only).
func (s *Service) Delete(ctx context.Context, p auth.Principal, fileID string) error {
	file, err := s.loadFile(ctx, fileID)
	if err != nil {
		return err
	}
	ref, err := s.courses.CheckAccess(ctx, p, file.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return ErrFileNotFound
		}
		if errors.Is(err, courseaccess.ErrForbidden) {
			return ErrForbidden
		}
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM course_files WHERE id = ?`), fileID); err != nil {
		return fmt.Errorf("files: delete file: %w", err)
	}
	_ = s.files.Delete(ctx, fileID)
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "file.deleted",
		TargetType: "course_file", TargetID: fileID,
		Metadata: map[string]any{"course_id": file.CourseID, "file_name": file.FileName},
	})
	return nil
}

func (s *Service) loadFile(ctx context.Context, fileID string) (File, error) {
	var f File
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, file_name, mime_type, file_size, description, uploaded_by, created_at
		 FROM course_files WHERE id = ?`), fileID).
		Scan(&f.ID, &f.CourseID, &f.Title, &f.FileName, &f.MimeType, &f.FileSize,
			&f.Description, &f.UploadedBy, &f.CreatedAt)
	if database.IsNoRows(err) {
		return File{}, ErrFileNotFound
	}
	if err != nil {
		return File{}, fmt.Errorf("files: get file: %w", err)
	}
	return f, nil
}

// CleanupCourseFiles removes stored content for a deleted course.
func (s *Service) CleanupCourseFiles(ctx context.Context, courseID string) error {
	keys, err := s.fileKeys(ctx, `SELECT id FROM course_files WHERE course_id = ?`, courseID)
	if err != nil {
		return err
	}
	for _, key := range keys {
		_ = s.files.Delete(ctx, key)
	}
	return nil
}

// BackupFileKeys returns storage keys of all course files.
func (s *Service) BackupFileKeys(ctx context.Context) ([]string, error) {
	return s.fileKeys(ctx, `SELECT id FROM course_files ORDER BY id`)
}

func (s *Service) fileKeys(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("files: list file keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("files: scan file key: %w", err)
		}
		keys = append(keys, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("files: iterate file keys: %w", err)
	}
	return keys, nil
}

func sanitizeFileName(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	if base == "." || base == string(filepath.Separator) || strings.TrimSpace(base) == "" {
		base = "file"
	}
	runes := []rune(base)
	if len(runes) > 200 {
		base = string(runes[:200])
	}
	return base
}
