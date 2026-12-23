package announcements

import (
	"context"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/database"
)

type repository struct {
	db *database.DB
}

func newRepository(db *database.DB) *repository {
	return &repository{db: db}
}

func (r *repository) Get(ctx context.Context, id string) (Announcement, error) {
	var a Announcement
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, author_id, title, body, created_at, updated_at
		 FROM announcements WHERE id = ?`), id).
		Scan(&a.ID, &a.CourseID, &a.AuthorID, &a.Title, &a.Body, &a.CreatedAt, &a.UpdatedAt)
	if database.IsNoRows(err) {
		return Announcement{}, ErrNotFound
	}
	if err != nil {
		return Announcement{}, fmt.Errorf("announcements: get: %w", err)
	}
	return a, nil
}

func (r *repository) ListByCourse(ctx context.Context, courseID string) ([]Announcement, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, author_id, title, body, created_at, updated_at
		 FROM announcements WHERE course_id = ? ORDER BY created_at DESC, id DESC`), courseID)
	if err != nil {
		return nil, fmt.Errorf("announcements: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Announcement, 0)
	for rows.Next() {
		var a Announcement
		if err := rows.Scan(&a.ID, &a.CourseID, &a.AuthorID, &a.Title, &a.Body, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, fmt.Errorf("announcements: scan: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("announcements: iterate: %w", err)
	}
	return out, nil
}

func (r *repository) Insert(ctx context.Context, a Announcement) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO announcements (id, course_id, author_id, title, body, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`),
		a.ID, a.CourseID, a.AuthorID, a.Title, a.Body, a.CreatedAt, a.UpdatedAt)
	if err != nil {
		return fmt.Errorf("announcements: insert: %w", err)
	}
	return nil
}

func (r *repository) Update(ctx context.Context, id, title, body, updatedAt string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`UPDATE announcements SET title = ?, body = ?, updated_at = ? WHERE id = ?`),
		title, body, updatedAt, id)
	if err != nil {
		return fmt.Errorf("announcements: update: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *repository) Delete(ctx context.Context, id string) error {
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(`DELETE FROM announcements WHERE id = ?`), id); err != nil {
		return fmt.Errorf("announcements: delete: %w", err)
	}
	return nil
}
