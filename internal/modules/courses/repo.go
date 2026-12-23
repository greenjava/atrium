package courses

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/database"
)

type courseWithEnrolment struct {
	Course
	EnrolmentRole string
}

type repository struct {
	db *database.DB
}

func newRepository(db *database.DB) *repository {
	return &repository{db: db}
}

func (r *repository) CreateCourseWithSection(ctx context.Context, course Course, section Section) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`INSERT INTO courses (id, org_id, title, summary, created_by, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`),
			course.ID, course.OrgID, course.Title, course.Summary, course.CreatedBy, course.CreatedAt, course.UpdatedAt); err != nil {
			return fmt.Errorf("courses: insert course: %w", err)
		}
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`INSERT INTO sections (id, course_id, title, position, created_at) VALUES (?, ?, ?, ?, ?)`),
			section.ID, section.CourseID, section.Title, section.Position, section.CreatedAt); err != nil {
			return fmt.Errorf("courses: insert default section: %w", err)
		}
		return nil
	})
}

func (r *repository) ListCoursesByOrg(ctx context.Context, orgID, userID string) ([]courseWithEnrolment, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT c.id, c.org_id, c.title, c.summary, c.created_by, c.created_at, c.updated_at,
		        COALESCE(e.role, '')
		 FROM courses c
		 LEFT JOIN enrolments e ON e.course_id = c.id AND e.user_id = ?
		 WHERE c.org_id = ?
		 ORDER BY c.created_at DESC, c.id DESC`), userID, orgID)
	if err != nil {
		return nil, fmt.Errorf("courses: list courses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanCoursesWithRole(rows)
}

func (r *repository) ListCoursesForUser(ctx context.Context, orgID, userID string) ([]courseWithEnrolment, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT c.id, c.org_id, c.title, c.summary, c.created_by, c.created_at, c.updated_at, e.role
		 FROM courses c
		 JOIN enrolments e ON e.course_id = c.id AND e.user_id = ?
		 WHERE c.org_id = ?
		 ORDER BY c.created_at DESC, c.id DESC`), userID, orgID)
	if err != nil {
		return nil, fmt.Errorf("courses: list enrolled courses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanCoursesWithRole(rows)
}

func scanCoursesWithRole(rows *sql.Rows) ([]courseWithEnrolment, error) {
	out := make([]courseWithEnrolment, 0)
	for rows.Next() {
		var c courseWithEnrolment
		if err := rows.Scan(&c.ID, &c.OrgID, &c.Title, &c.Summary, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt, &c.EnrolmentRole); err != nil {
			return nil, fmt.Errorf("courses: scan course: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("courses: iterate courses: %w", err)
	}
	return out, nil
}

func (r *repository) GetCourse(ctx context.Context, id string) (Course, error) {
	var c Course
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, org_id, title, summary, created_by, created_at, updated_at FROM courses WHERE id = ?`), id).
		Scan(&c.ID, &c.OrgID, &c.Title, &c.Summary, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt)
	if database.IsNoRows(err) {
		return Course{}, ErrCourseNotFound
	}
	if err != nil {
		return Course{}, fmt.Errorf("courses: get course: %w", err)
	}
	return c, nil
}

func (r *repository) UpdateCourse(ctx context.Context, id, title, summary, updatedAt string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`UPDATE courses SET title = ?, summary = ?, updated_at = ? WHERE id = ?`),
		title, summary, updatedAt, id)
	if err != nil {
		return fmt.Errorf("courses: update course: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrCourseNotFound
	}
	return nil
}

func (r *repository) DeleteCourse(ctx context.Context, id string) error {
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(`DELETE FROM courses WHERE id = ?`), id); err != nil {
		return fmt.Errorf("courses: delete course: %w", err)
	}
	return nil
}

func (r *repository) ListSections(ctx context.Context, courseID string) ([]Section, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, position, created_at FROM sections
		 WHERE course_id = ? ORDER BY position, created_at`), courseID)
	if err != nil {
		return nil, fmt.Errorf("courses: list sections: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Section, 0)
	for rows.Next() {
		var s Section
		if err := rows.Scan(&s.ID, &s.CourseID, &s.Title, &s.Position, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("courses: scan section: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("courses: iterate sections: %w", err)
	}
	return out, nil
}

func (r *repository) GetSection(ctx context.Context, courseID, sectionID string) (Section, error) {
	var s Section
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, position, created_at FROM sections WHERE id = ? AND course_id = ?`),
		sectionID, courseID).Scan(&s.ID, &s.CourseID, &s.Title, &s.Position, &s.CreatedAt)
	if database.IsNoRows(err) {
		return Section{}, ErrSectionNotFound
	}
	if err != nil {
		return Section{}, fmt.Errorf("courses: get section: %w", err)
	}
	return s, nil
}

func (r *repository) NextSectionPosition(ctx context.Context, q database.Querier, courseID string) (int, error) {
	var maxPos int
	if err := q.QueryRowContext(ctx, r.db.Rebind(
		`SELECT COALESCE(MAX(position), 0) FROM sections WHERE course_id = ?`), courseID).Scan(&maxPos); err != nil {
		return 0, fmt.Errorf("courses: next section position: %w", err)
	}
	return maxPos + 1, nil
}

func (r *repository) InsertSection(ctx context.Context, q database.Querier, s Section) error {
	if _, err := q.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO sections (id, course_id, title, position, created_at) VALUES (?, ?, ?, ?, ?)`),
		s.ID, s.CourseID, s.Title, s.Position, s.CreatedAt); err != nil {
		return fmt.Errorf("courses: insert section: %w", err)
	}
	return nil
}

func (r *repository) ListResources(ctx context.Context, courseID string) ([]Resource, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, section_id, type, title, content, url, mime_type, file_name, file_size,
		        thumbnail_mime, thumbnail_size, resized_mime, resized_size,
		        position, created_by, created_at, updated_at
		 FROM resources WHERE course_id = ? ORDER BY position, created_at`), courseID)
	if err != nil {
		return nil, fmt.Errorf("courses: list resources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Resource, 0)
	for rows.Next() {
		var res Resource
		if err := rows.Scan(&res.ID, &res.CourseID, &res.SectionID, &res.Type, &res.Title, &res.Content, &res.URL,
			&res.MimeType, &res.FileName, &res.FileSize,
			&res.ThumbnailMime, &res.ThumbnailSize, &res.ResizedMime, &res.ResizedSize,
			&res.Position, &res.CreatedBy, &res.CreatedAt, &res.UpdatedAt); err != nil {
			return nil, fmt.Errorf("courses: scan resource: %w", err)
		}
		out = append(out, res)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("courses: iterate resources: %w", err)
	}
	return out, nil
}

func (r *repository) GetResource(ctx context.Context, courseID, resourceID string) (Resource, error) {
	var res Resource
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, section_id, type, title, content, url, mime_type, file_name, file_size,
		        thumbnail_mime, thumbnail_size, resized_mime, resized_size,
		        position, created_by, created_at, updated_at
		 FROM resources WHERE id = ? AND course_id = ?`), resourceID, courseID).
		Scan(&res.ID, &res.CourseID, &res.SectionID, &res.Type, &res.Title, &res.Content, &res.URL,
			&res.MimeType, &res.FileName, &res.FileSize,
			&res.ThumbnailMime, &res.ThumbnailSize, &res.ResizedMime, &res.ResizedSize,
			&res.Position, &res.CreatedBy, &res.CreatedAt, &res.UpdatedAt)
	if database.IsNoRows(err) {
		return Resource{}, ErrResourceNotFound
	}
	if err != nil {
		return Resource{}, fmt.Errorf("courses: get resource: %w", err)
	}
	return res, nil
}

func (r *repository) NextResourcePosition(ctx context.Context, q database.Querier, sectionID string) (int, error) {
	var maxPos int
	if err := q.QueryRowContext(ctx, r.db.Rebind(
		`SELECT COALESCE(MAX(position), 0) FROM resources WHERE section_id = ?`), sectionID).Scan(&maxPos); err != nil {
		return 0, fmt.Errorf("courses: next resource position: %w", err)
	}
	return maxPos + 1, nil
}

func (r *repository) InsertResource(ctx context.Context, q database.Querier, res Resource) error {
	if _, err := q.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO resources (id, course_id, section_id, type, title, content, url, mime_type, file_name, file_size,
		                        thumbnail_mime, thumbnail_size, resized_mime, resized_size,
		                        position, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		res.ID, res.CourseID, res.SectionID, res.Type, res.Title, res.Content, res.URL,
		res.MimeType, res.FileName, res.FileSize,
		res.ThumbnailMime, res.ThumbnailSize, res.ResizedMime, res.ResizedSize,
		res.Position, res.CreatedBy, res.CreatedAt, res.UpdatedAt); err != nil {
		return fmt.Errorf("courses: insert resource: %w", err)
	}
	return nil
}

func (r *repository) DeleteResource(ctx context.Context, courseID, resourceID string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`DELETE FROM resources WHERE id = ? AND course_id = ?`), resourceID, courseID)
	if err != nil {
		return fmt.Errorf("courses: delete resource: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrResourceNotFound
	}
	return nil
}

func (r *repository) ListEnrolments(ctx context.Context, courseID string) ([]Enrolment, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT course_id, user_id, role, created_at FROM enrolments WHERE course_id = ? ORDER BY created_at`), courseID)
	if err != nil {
		return nil, fmt.Errorf("courses: list enrolments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Enrolment, 0)
	for rows.Next() {
		var e Enrolment
		if err := rows.Scan(&e.CourseID, &e.UserID, &e.Role, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("courses: scan enrolment: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("courses: iterate enrolments: %w", err)
	}
	return out, nil
}

func (r *repository) GetEnrolment(ctx context.Context, courseID, userID string) (Enrolment, bool, error) {
	var e Enrolment
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT course_id, user_id, role, created_at FROM enrolments WHERE course_id = ? AND user_id = ?`),
		courseID, userID).Scan(&e.CourseID, &e.UserID, &e.Role, &e.CreatedAt)
	if database.IsNoRows(err) {
		return Enrolment{}, false, nil
	}
	if err != nil {
		return Enrolment{}, false, fmt.Errorf("courses: get enrolment: %w", err)
	}
	return e, true, nil
}

func (r *repository) UpsertEnrolment(ctx context.Context, e Enrolment) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO enrolments (course_id, user_id, role, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (course_id, user_id) DO UPDATE SET role = excluded.role`),
		e.CourseID, e.UserID, e.Role, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("courses: upsert enrolment: %w", err)
	}
	return nil
}

func (r *repository) DeleteEnrolment(ctx context.Context, courseID, userID string) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`DELETE FROM enrolments WHERE course_id = ? AND user_id = ?`), courseID, userID)
	if err != nil {
		return fmt.Errorf("courses: delete enrolment: %w", err)
	}
	return nil
}
