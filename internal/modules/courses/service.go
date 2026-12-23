package courses

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/cohortdir"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// Course roles.
const (
	CourseRoleTeacher = "teacher"
	CourseRoleStudent = "student"
)

// Resource types.
const (
	ResourceTypePage  = "page"
	ResourceTypeURL   = "url"
	ResourceTypeImage = "image"
)

const maxImageBytes = 5 << 20

var allowedImageMimes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
}

// Sentinel errors.
var (
	ErrForbidden        = errors.New("courses: forbidden")
	ErrCourseNotFound   = errors.New("courses: course not found")
	ErrSectionNotFound  = errors.New("courses: section not found")
	ErrResourceNotFound = errors.New("courses: resource not found")
	ErrUserNotFound     = errors.New("courses: user not found")
	ErrUserNotInOrg     = errors.New("courses: user is not a member of the organization")
	ErrCohortNotFound   = errors.New("courses: cohort not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "courses: validation failed" }

// OrgMembership checks organization membership.
type OrgMembership interface {
	IsMember(ctx context.Context, orgID, userID string) (bool, error)
}

// FileStore stores binary resource files.
type FileStore interface {
	Save(ctx context.Context, key string, data []byte) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// UploadImageInput is the payload for uploading an image resource.
type UploadImageInput struct {
	SectionID string
	Title     string
	FileName  string
	Data      []byte
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "courses",
		Version:      "0.1.0",
		Description:  "Courses, sections, enrolments and resources",
		Dependencies: []string{"identity", "orgs", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("courses: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_image_resources.sql")
	if err != nil {
		panic(fmt.Sprintf("courses: read migration 0002: %v", err))
	}
	third, err := migrationsFS.ReadFile("migrations/0003_image_variants.sql")
	if err != nil {
		panic(fmt.Sprintf("courses: read migration 0003: %v", err))
	}
	return []database.Migration{
		{Module: "courses", Version: 1, Name: "init", SQL: string(first)},
		{Module: "courses", Version: 2, Name: "image_resources", SQL: string(second)},
		{Module: "courses", Version: 3, Name: "image_variants", SQL: string(third)},
	}
}

// Course is a course belonging to an organization.
type Course struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// CourseSummary is a course plus the caller's relations to it.
type CourseSummary struct {
	Course
	CanManage bool `json:"can_manage"`
	Enrolled  bool `json:"enrolled"`
}

// Section is a course section.
type Section struct {
	ID        string `json:"id"`
	CourseID  string `json:"course_id"`
	Title     string `json:"title"`
	Position  int    `json:"position"`
	CreatedAt string `json:"created_at"`
}

// Resource is a learning resource inside a section.
type Resource struct {
	ID            string `json:"id"`
	CourseID      string `json:"course_id"`
	SectionID     string `json:"section_id"`
	Type          string `json:"type"`
	Title         string `json:"title"`
	Content       string `json:"content,omitempty"`
	URL           string `json:"url,omitempty"`
	MimeType      string `json:"mime_type,omitempty"`
	FileName      string `json:"file_name,omitempty"`
	FileSize      int    `json:"file_size,omitempty"`
	ThumbnailMime string `json:"thumbnail_mime,omitempty"`
	ThumbnailSize int    `json:"thumbnail_size,omitempty"`
	ResizedMime   string `json:"resized_mime,omitempty"`
	ResizedSize   int    `json:"resized_size,omitempty"`
	Position      int    `json:"position"`
	CreatedBy     string `json:"created_by"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// Enrolment is a user's course membership with resolved user details.
type Enrolment struct {
	CourseID    string `json:"course_id"`
	UserID      string `json:"user_id"`
	Role        string `json:"role"`
	CreatedAt   string `json:"created_at"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
}

// Detail is a course with its content and, for managers, enrolments.
type Detail struct {
	Course
	CanManage  bool        `json:"can_manage"`
	Enrolled   bool        `json:"enrolled"`
	Sections   []Section   `json:"sections"`
	Resources  []Resource  `json:"resources"`
	Enrolments []Enrolment `json:"enrolments,omitempty"`
}

// CreateCourseInput is the payload for creating a course.
type CreateCourseInput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// UpdateCourseInput is the payload for updating a course.
type UpdateCourseInput struct {
	Title   *string `json:"title"`
	Summary *string `json:"summary"`
}

// CreateSectionInput is the payload for creating a section.
type CreateSectionInput struct {
	Title string `json:"title"`
}

// CreateResourceInput is the payload for creating a resource.
type CreateResourceInput struct {
	SectionID string `json:"section_id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	URL       string `json:"url"`
}

// EnrolInput is the payload for enrolling a user by email.
type EnrolInput struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

// CohortEnrolInput is the payload for enrolling a cohort into a course.
type CohortEnrolInput struct {
	CohortID string `json:"cohort_id"`
	Role     string `json:"role"`
}

// Service implements course operations and authorization.
type Service struct {
	db           *database.DB
	repo         *repository
	users        directory.Users
	orgs         OrgMembership
	audit        audit.Recorder
	files        FileStore
	images       ImageOptions
	now          func() time.Time
	beforeDelete []func(ctx context.Context, courseID string) error
	cohorts      cohortdir.Directory
}

// SetCohortDirectory registers the cohort member provider used for bulk cohort
// enrolment.
func (s *Service) SetCohortDirectory(dir cohortdir.Directory) { s.cohorts = dir }

// SetBeforeDelete registers a hook called before a course is deleted from the
// database, so other modules can release their files. Hooks run in order.
func (s *Service) SetBeforeDelete(hook func(ctx context.Context, courseID string) error) {
	if hook != nil {
		s.beforeDelete = append(s.beforeDelete, hook)
	}
}

// NewService returns a courses service.
func NewService(db *database.DB, users directory.Users, orgs OrgMembership, recorder audit.Recorder, files FileStore, images ImageOptions) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{
		db:     db,
		repo:   newRepository(db),
		users:  users,
		orgs:   orgs,
		audit:  recorder,
		files:  files,
		images: images.withDefaults(),
		now:    time.Now,
	}
}

// List returns the courses visible to the caller.
func (s *Service) List(ctx context.Context, p auth.Principal) ([]CourseSummary, error) {
	staff := authz.Can(p.Role, authz.CapCoursesManage)
	var rows []courseWithEnrolment
	var err error
	if staff {
		rows, err = s.repo.ListCoursesByOrg(ctx, p.OrgID, p.UserID)
	} else {
		rows, err = s.repo.ListCoursesForUser(ctx, p.OrgID, p.UserID)
	}
	if err != nil {
		return nil, err
	}
	out := make([]CourseSummary, 0, len(rows))
	for _, row := range rows {
		out = append(out, CourseSummary{
			Course:    row.Course,
			CanManage: staff || row.EnrolmentRole == CourseRoleTeacher,
			Enrolled:  row.EnrolmentRole != "",
		})
	}
	return out, nil
}

// AccessibleCourses implements courseaccess.CourseLister for search scoping.
func (s *Service) AccessibleCourses(ctx context.Context, p auth.Principal) ([]courseaccess.CourseRef, error) {
	summaries, err := s.List(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]courseaccess.CourseRef, 0, len(summaries))
	for _, summary := range summaries {
		out = append(out, courseaccess.CourseRef{
			ID: summary.ID, OrgID: summary.OrgID, Title: summary.Title,
			CanManage: summary.CanManage, Enrolled: summary.Enrolled,
		})
	}
	return out, nil
}

// Create creates a course with a default section.
func (s *Service) Create(ctx context.Context, p auth.Principal, in CreateCourseInput) (Detail, error) {
	if !authz.Can(p.Role, authz.CapCoursesCreate) {
		return Detail{}, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	summary := strings.TrimSpace(in.Summary)
	fields := map[string]string{}
	validateCourseFields(title, summary, fields)
	if len(fields) > 0 {
		return Detail{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	course := Course{
		ID:        idgen.New(),
		OrgID:     p.OrgID,
		Title:     title,
		Summary:   summary,
		CreatedBy: p.UserID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	section := Section{
		ID:        idgen.New(),
		CourseID:  course.ID,
		Title:     "Introduction",
		Position:  1,
		CreatedAt: now,
	}
	if err := s.repo.CreateCourseWithSection(ctx, course, section); err != nil {
		return Detail{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "course.created", TargetType: "course", TargetID: course.ID,
		Metadata: map[string]any{"title": course.Title},
	})
	return Detail{
		Course:     course,
		CanManage:  true,
		Enrolled:   false,
		Sections:   []Section{section},
		Resources:  []Resource{},
		Enrolments: []Enrolment{},
	}, nil
}

// Get returns a course detail visible to the caller.
func (s *Service) Get(ctx context.Context, p auth.Principal, courseID string) (Detail, error) {
	course, err := s.getCourse(ctx, p, courseID)
	if err != nil {
		return Detail{}, err
	}
	manage, enrolled, err := s.access(ctx, p, course.ID)
	if err != nil {
		return Detail{}, err
	}
	if !manage && !enrolled {
		return Detail{}, ErrForbidden
	}
	sections, err := s.repo.ListSections(ctx, course.ID)
	if err != nil {
		return Detail{}, err
	}
	resources, err := s.repo.ListResources(ctx, course.ID)
	if err != nil {
		return Detail{}, err
	}
	detail := Detail{
		Course:    course,
		CanManage: manage,
		Enrolled:  enrolled,
		Sections:  sections,
		Resources: resources,
	}
	if manage {
		enrolments, err := s.repo.ListEnrolments(ctx, course.ID)
		if err != nil {
			return Detail{}, err
		}
		detail.Enrolments = s.enrichEnrolments(ctx, enrolments)
	}
	return detail, nil
}

// Update updates a course.
func (s *Service) Update(ctx context.Context, p auth.Principal, courseID string, in UpdateCourseInput) (Course, error) {
	course, err := s.getCourse(ctx, p, courseID)
	if err != nil {
		return Course{}, err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return Course{}, err
	}
	title := course.Title
	summary := course.Summary
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Summary != nil {
		summary = strings.TrimSpace(*in.Summary)
	}
	fields := map[string]string{}
	validateCourseFields(title, summary, fields)
	if len(fields) > 0 {
		return Course{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.UpdateCourse(ctx, course.ID, title, summary, now); err != nil {
		return Course{}, err
	}
	course.Title = title
	course.Summary = summary
	course.UpdatedAt = now
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "course.updated", TargetType: "course", TargetID: course.ID,
		Metadata: map[string]any{"title": course.Title},
	})
	return course, nil
}

// Delete deletes a course and its content.
func (s *Service) Delete(ctx context.Context, p auth.Principal, courseID string) error {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return err
	}
	resources, err := s.repo.ListResources(ctx, courseID)
	if err != nil {
		return err
	}
	for _, hook := range s.beforeDelete {
		if err := hook(ctx, courseID); err != nil {
			return err
		}
	}
	if err := s.repo.DeleteCourse(ctx, courseID); err != nil {
		return err
	}
	if s.files != nil {
		for _, res := range resources {
			if res.Type == ResourceTypeImage {
				s.deleteImageFiles(ctx, res.ID)
			}
		}
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "course.deleted", TargetType: "course", TargetID: courseID,
	})
	return nil
}

// CreateSection adds a section to a course.
func (s *Service) CreateSection(ctx context.Context, p auth.Principal, courseID string, in CreateSectionInput) (Section, error) {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return Section{}, err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return Section{}, err
	}
	title := strings.TrimSpace(in.Title)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 150 {
		fields["title"] = "must be between 1 and 150 characters"
	}
	if len(fields) > 0 {
		return Section{}, &ValidationError{Fields: fields}
	}
	section := Section{
		ID:        idgen.New(),
		CourseID:  courseID,
		Title:     title,
		CreatedAt: s.now().UTC().Format(time.RFC3339Nano),
	}
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		pos, err := s.repo.NextSectionPosition(ctx, tx, courseID)
		if err != nil {
			return err
		}
		section.Position = pos
		return s.repo.InsertSection(ctx, tx, section)
	})
	if err != nil {
		return Section{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "section.created", TargetType: "section", TargetID: section.ID,
		Metadata: map[string]any{"course_id": courseID, "title": section.Title},
	})
	return section, nil
}

// AddResource adds a resource to a course section.
func (s *Service) AddResource(ctx context.Context, p auth.Principal, courseID string, in CreateResourceInput) (Resource, error) {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return Resource{}, err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return Resource{}, err
	}
	if _, err := s.repo.GetSection(ctx, courseID, in.SectionID); err != nil {
		return Resource{}, err
	}
	title := strings.TrimSpace(in.Title)
	resourceType := strings.ToLower(strings.TrimSpace(in.Type))
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	content := strings.TrimSpace(in.Content)
	rawURL := strings.TrimSpace(in.URL)
	switch resourceType {
	case ResourceTypePage:
		if content == "" {
			fields["content"] = "is required for page resources"
		} else if utf8.RuneCountInString(content) > 100000 {
			fields["content"] = "must be at most 100000 characters"
		}
		rawURL = ""
	case ResourceTypeURL:
		if !validHTTPURL(rawURL) {
			fields["url"] = "must be a valid http or https URL"
		}
		content = ""
	default:
		fields["type"] = "must be page or url"
	}
	if len(fields) > 0 {
		return Resource{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	resource := Resource{
		ID:        idgen.New(),
		CourseID:  courseID,
		SectionID: in.SectionID,
		Type:      resourceType,
		Title:     title,
		Content:   content,
		URL:       rawURL,
		CreatedBy: p.UserID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		pos, err := s.repo.NextResourcePosition(ctx, tx, in.SectionID)
		if err != nil {
			return err
		}
		resource.Position = pos
		return s.repo.InsertResource(ctx, tx, resource)
	})
	if err != nil {
		return Resource{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "resource.created", TargetType: "resource", TargetID: resource.ID,
		Metadata: map[string]any{"course_id": courseID, "title": resource.Title, "type": resource.Type},
	})
	return resource, nil
}

// DeleteResource removes a resource from a course.
func (s *Service) DeleteResource(ctx context.Context, p auth.Principal, courseID, resourceID string) error {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return err
	}
	res, err := s.repo.GetResource(ctx, courseID, resourceID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteResource(ctx, courseID, resourceID); err != nil {
		return err
	}
	if res.Type == ResourceTypeImage && s.files != nil {
		s.deleteImageFiles(ctx, res.ID)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "resource.deleted", TargetType: "resource", TargetID: resourceID,
		Metadata: map[string]any{"course_id": courseID},
	})
	return nil
}

// UploadImageResource stores an uploaded image and creates an image resource.
func (s *Service) UploadImageResource(ctx context.Context, p auth.Principal, courseID string, in UploadImageInput) (Resource, error) {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return Resource{}, err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return Resource{}, err
	}
	if s.files == nil {
		return Resource{}, fmt.Errorf("courses: image storage is not configured")
	}
	if _, err := s.repo.GetSection(ctx, courseID, in.SectionID); err != nil {
		return Resource{}, err
	}
	title := strings.TrimSpace(in.Title)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	var variants imageVariants
	switch {
	case len(in.Data) == 0:
		fields["file"] = "is required"
	case len(in.Data) > maxImageBytes:
		fields["file"] = "must be at most 5 MiB"
	default:
		detected := http.DetectContentType(in.Data)
		if !allowedImageMimes[detected] {
			fields["file"] = "must be a JPEG, PNG, GIF or WebP image"
		} else {
			var err error
			variants, err = processImage(in.Data, s.images.MaxDimension, s.images.ThumbnailDimension)
			if err != nil {
				fields["file"] = "must be a valid JPEG, PNG, GIF or WebP image"
			}
		}
	}
	if len(fields) > 0 {
		return Resource{}, &ValidationError{Fields: fields}
	}
	fileName := sanitizeFileName(in.FileName, variants.mimeType)
	now := s.now().UTC().Format(time.RFC3339Nano)
	resource := Resource{
		ID:            idgen.New(),
		CourseID:      courseID,
		SectionID:     in.SectionID,
		Type:          ResourceTypeImage,
		Title:         title,
		MimeType:      variants.mimeType,
		FileName:      fileName,
		FileSize:      len(in.Data),
		ThumbnailMime: variants.thumbMime,
		ThumbnailSize: len(variants.thumb),
		ResizedMime:   variants.resizedMime,
		ResizedSize:   len(variants.resized),
		CreatedBy:     p.UserID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	saved := make([]string, 0, 3)
	save := func(key string, payload []byte) error {
		if err := s.files.Save(ctx, key, payload); err != nil {
			return err
		}
		saved = append(saved, key)
		return nil
	}
	cleanup := func() {
		for _, key := range saved {
			_ = s.files.Delete(ctx, key)
		}
	}
	if err := save(resource.ID, in.Data); err != nil {
		return Resource{}, fmt.Errorf("courses: save image: %w", err)
	}
	if len(variants.resized) > 0 {
		if err := save(resizedKey(resource.ID), variants.resized); err != nil {
			cleanup()
			return Resource{}, fmt.Errorf("courses: save resized image: %w", err)
		}
	}
	if len(variants.thumb) > 0 {
		if err := save(thumbKey(resource.ID), variants.thumb); err != nil {
			cleanup()
			return Resource{}, fmt.Errorf("courses: save thumbnail: %w", err)
		}
	}
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		pos, err := s.repo.NextResourcePosition(ctx, tx, in.SectionID)
		if err != nil {
			return err
		}
		resource.Position = pos
		return s.repo.InsertResource(ctx, tx, resource)
	})
	if err != nil {
		cleanup()
		return Resource{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "resource.created", TargetType: "resource", TargetID: resource.ID,
		Metadata: map[string]any{"course_id": courseID, "title": resource.Title, "type": resource.Type},
	})
	return resource, nil
}

// BackupFileKeys returns the storage keys of all image resources, including
// derived thumbnail and resized variants.
func (s *Service) BackupFileKeys(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, thumbnail_mime, resized_mime FROM resources
		 WHERE type = ? AND mime_type <> '' ORDER BY id`), string(ResourceTypeImage))
	if err != nil {
		return nil, fmt.Errorf("courses: list backup image keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var id, thumbMime, resizedMime string
		if err := rows.Scan(&id, &thumbMime, &resizedMime); err != nil {
			return nil, fmt.Errorf("courses: scan backup image key: %w", err)
		}
		keys = append(keys, id)
		if thumbMime != "" {
			keys = append(keys, thumbKey(id))
		}
		if resizedMime != "" {
			keys = append(keys, resizedKey(id))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("courses: iterate backup image keys: %w", err)
	}
	return keys, nil
}

// GetImage opens an image resource variant ("original", "large" or "thumb") for
// a course reader.
func (s *Service) GetImage(ctx context.Context, p auth.Principal, courseID, resourceID, size string) (Resource, io.ReadCloser, error) {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return Resource{}, nil, err
	}
	manage, enrolled, err := s.access(ctx, p, courseID)
	if err != nil {
		return Resource{}, nil, err
	}
	if !manage && !enrolled {
		return Resource{}, nil, ErrForbidden
	}
	if s.files == nil {
		return Resource{}, nil, fmt.Errorf("courses: image storage is not configured")
	}
	res, err := s.repo.GetResource(ctx, courseID, resourceID)
	if err != nil {
		return Resource{}, nil, err
	}
	if res.Type != ResourceTypeImage || res.MimeType == "" {
		return Resource{}, nil, ErrResourceNotFound
	}
	key, mimeType, fileSize, err := selectImageVariant(res, size)
	if err != nil {
		return Resource{}, nil, err
	}
	reader, err := s.files.Open(ctx, key)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Resource{}, nil, ErrResourceNotFound
		}
		return Resource{}, nil, fmt.Errorf("courses: open image: %w", err)
	}
	res.MimeType = mimeType
	res.FileSize = fileSize
	return res, reader, nil
}

func selectImageVariant(res Resource, rawSize string) (key, mimeType string, size int, err error) {
	switch strings.ToLower(strings.TrimSpace(rawSize)) {
	case "", "large":
		if res.ResizedMime != "" {
			return resizedKey(res.ID), res.ResizedMime, res.ResizedSize, nil
		}
		return res.ID, res.MimeType, res.FileSize, nil
	case "original":
		return res.ID, res.MimeType, res.FileSize, nil
	case "thumb":
		if res.ThumbnailMime != "" {
			return thumbKey(res.ID), res.ThumbnailMime, res.ThumbnailSize, nil
		}
		return res.ID, res.MimeType, res.FileSize, nil
	default:
		return "", "", 0, &ValidationError{Fields: map[string]string{"size": "must be original, large or thumb"}}
	}
}

func (s *Service) deleteImageFiles(ctx context.Context, resourceID string) {
	for _, key := range []string{resourceID, resizedKey(resourceID), thumbKey(resourceID)} {
		_ = s.files.Delete(ctx, key)
	}
}

func sanitizeFileName(name, mimeType string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "." || base == string(filepath.Separator) || strings.TrimSpace(base) == "" {
		base = "image" + extensionForMime(mimeType)
	}
	runes := []rune(base)
	if len(runes) > 200 {
		base = string(runes[:200])
	}
	return base
}

func extensionForMime(mimeType string) string {
	switch mimeType {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ""
	}
}

// CourseUserIDs returns all enrolled user IDs for a course. It is used by
// application-level notification fan-out.
func (s *Service) CourseUserIDs(ctx context.Context, courseID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT user_id FROM enrolments WHERE course_id = ? ORDER BY user_id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("courses: list course user ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("courses: scan course user id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("courses: iterate course user ids: %w", err)
	}
	return ids, nil
}

// CourseMembersForOrg returns enrolled members for internal service adapters
// after verifying the course belongs to the organization.
func (s *Service) CourseMembersForOrg(ctx context.Context, orgID, courseID string) ([]Enrolment, error) {
	course, err := s.repo.GetCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	if course.OrgID != orgID {
		return nil, ErrCourseNotFound
	}
	enrolments, err := s.repo.ListEnrolments(ctx, courseID)
	if err != nil {
		return nil, err
	}
	return s.enrichEnrolments(ctx, enrolments), nil
}

// Enrol enrols a user in a course by email.
func (s *Service) Enrol(ctx context.Context, p auth.Principal, courseID string, in EnrolInput) (Enrolment, error) {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return Enrolment{}, err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return Enrolment{}, err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	role := strings.ToLower(strings.TrimSpace(in.Role))
	fields := map[string]string{}
	if email == "" {
		fields["email"] = "is required"
	}
	if role != CourseRoleTeacher && role != CourseRoleStudent {
		fields["role"] = "must be teacher or student"
	}
	if len(fields) > 0 {
		return Enrolment{}, &ValidationError{Fields: fields}
	}
	user, err := s.users.FindByEmail(ctx, email)
	if errors.Is(err, directory.ErrUserNotFound) {
		return Enrolment{}, ErrUserNotFound
	}
	if err != nil {
		return Enrolment{}, err
	}
	member, err := s.orgs.IsMember(ctx, p.OrgID, user.ID)
	if err != nil {
		return Enrolment{}, err
	}
	if !member {
		return Enrolment{}, ErrUserNotInOrg
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.UpsertEnrolment(ctx, Enrolment{
		CourseID: courseID, UserID: user.ID, Role: role, CreatedAt: now,
	}); err != nil {
		return Enrolment{}, err
	}
	enrolment, found, err := s.repo.GetEnrolment(ctx, courseID, user.ID)
	if err != nil {
		return Enrolment{}, err
	}
	if !found {
		return Enrolment{}, fmt.Errorf("courses: enrolment disappeared after upsert")
	}
	enrolment.Email = user.Email
	enrolment.DisplayName = user.DisplayName
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "enrolment.created", TargetType: "enrolment", TargetID: user.ID,
		Metadata: map[string]any{"course_id": courseID, "role": role},
	})
	return enrolment, nil
}

// CohortEnrolResult summarizes a cohort enrolment operation.
type CohortEnrolResult struct {
	Total    int `json:"total"`
	Enrolled int `json:"enrolled"`
	Updated  int `json:"updated"`
	Skipped  int `json:"skipped"`
}

// EnrolCohort enrols all members of an organization cohort into a course.
func (s *Service) EnrolCohort(ctx context.Context, p auth.Principal, courseID string, in CohortEnrolInput) (CohortEnrolResult, error) {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return CohortEnrolResult{}, err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return CohortEnrolResult{}, err
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	fields := map[string]string{}
	if strings.TrimSpace(in.CohortID) == "" {
		fields["cohort_id"] = "is required"
	}
	if role != CourseRoleTeacher && role != CourseRoleStudent {
		fields["role"] = "must be teacher or student"
	}
	if len(fields) > 0 {
		return CohortEnrolResult{}, &ValidationError{Fields: fields}
	}
	if s.cohorts == nil {
		return CohortEnrolResult{}, fmt.Errorf("courses: cohort directory is not configured")
	}
	memberIDs, err := s.cohorts.MemberIDs(ctx, p.OrgID, in.CohortID)
	if err != nil {
		if errors.Is(err, cohortdir.ErrNotFound) {
			return CohortEnrolResult{}, ErrCohortNotFound
		}
		return CohortEnrolResult{}, err
	}
	result := CohortEnrolResult{Total: len(memberIDs)}
	now := s.now().UTC().Format(time.RFC3339Nano)
	seen := map[string]bool{}
	for _, userID := range memberIDs {
		if seen[userID] {
			continue
		}
		seen[userID] = true
		member, err := s.orgs.IsMember(ctx, p.OrgID, userID)
		if err != nil {
			return CohortEnrolResult{}, err
		}
		if !member {
			result.Skipped++
			continue
		}
		existing, found, err := s.repo.GetEnrolment(ctx, courseID, userID)
		if err != nil {
			return CohortEnrolResult{}, err
		}
		if found && existing.Role == role {
			result.Skipped++
			continue
		}
		if err := s.repo.UpsertEnrolment(ctx, Enrolment{
			CourseID: courseID, UserID: userID, Role: role, CreatedAt: now,
		}); err != nil {
			return CohortEnrolResult{}, err
		}
		if found {
			result.Updated++
		} else {
			result.Enrolled++
		}
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "enrolment.cohort.applied",
		TargetType: "cohort", TargetID: in.CohortID,
		Metadata: map[string]any{
			"course_id": courseID, "role": role,
			"enrolled": result.Enrolled, "updated": result.Updated, "skipped": result.Skipped,
		},
	})
	return result, nil
}

// IsEnrolled reports whether a user has an enrolment in a course.
func (s *Service) IsEnrolled(ctx context.Context, courseID, userID string) (bool, error) {
	_, found, err := s.repo.GetEnrolment(ctx, courseID, userID)
	return found, err
}

// Unenrol removes a user's membership from a course.
func (s *Service) Unenrol(ctx context.Context, p auth.Principal, courseID, userID string) error {
	if _, err := s.getCourse(ctx, p, courseID); err != nil {
		return err
	}
	if err := s.requireManage(ctx, p, courseID); err != nil {
		return err
	}
	if err := s.repo.DeleteEnrolment(ctx, courseID, userID); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "enrolment.deleted", TargetType: "enrolment", TargetID: userID,
		Metadata: map[string]any{"course_id": courseID},
	})
	return nil
}

// CheckAccess implements courseaccess.Checker for other modules.
func (s *Service) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	course, err := s.getCourse(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, ErrCourseNotFound) {
			return courseaccess.CourseRef{}, courseaccess.ErrNotFound
		}
		return courseaccess.CourseRef{}, err
	}
	manage, enrolled, err := s.access(ctx, p, course.ID)
	if err != nil {
		return courseaccess.CourseRef{}, err
	}
	if !manage && !enrolled {
		return courseaccess.CourseRef{}, courseaccess.ErrForbidden
	}
	return courseaccess.CourseRef{
		ID:        course.ID,
		OrgID:     course.OrgID,
		Title:     course.Title,
		CanManage: manage,
		Enrolled:  enrolled,
	}, nil
}

func (s *Service) getCourse(ctx context.Context, p auth.Principal, courseID string) (Course, error) {
	course, err := s.repo.GetCourse(ctx, courseID)
	if err != nil {
		return Course{}, err
	}
	if course.OrgID != p.OrgID {
		return Course{}, ErrCourseNotFound
	}
	return course, nil
}

func (s *Service) access(ctx context.Context, p auth.Principal, courseID string) (manage, enrolled bool, err error) {
	manage = authz.Can(p.Role, authz.CapCoursesManage)
	enrolment, found, err := s.repo.GetEnrolment(ctx, courseID, p.UserID)
	if err != nil {
		return false, false, err
	}
	if found {
		enrolled = true
		if enrolment.Role == CourseRoleTeacher {
			manage = true
		}
	}
	return manage, enrolled, nil
}

func (s *Service) requireManage(ctx context.Context, p auth.Principal, courseID string) error {
	manage, _, err := s.access(ctx, p, courseID)
	if err != nil {
		return err
	}
	if !manage {
		return ErrForbidden
	}
	return nil
}

func (s *Service) enrichEnrolments(ctx context.Context, enrolments []Enrolment) []Enrolment {
	ids := make([]string, 0, len(enrolments))
	for _, e := range enrolments {
		ids = append(ids, e.UserID)
	}
	users, err := s.users.ByIDs(ctx, ids)
	if err == nil {
		for i := range enrolments {
			if ref, ok := users[enrolments[i].UserID]; ok {
				enrolments[i].Email = ref.Email
				enrolments[i].DisplayName = ref.DisplayName
			}
		}
	}
	return enrolments
}

func validateCourseFields(title, summary string, fields map[string]string) {
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if utf8.RuneCountInString(summary) > 2000 {
		fields["summary"] = "must be at most 2000 characters"
	}
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}
