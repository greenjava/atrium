package gradebook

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

func (r *repository) InsertItem(ctx context.Context, item manualItem) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO grade_items (id, course_id, title, max_score, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`),
		item.ID, item.CourseID, item.Title, item.MaxScore, item.CreatedBy, item.CreatedAt, item.UpdatedAt)
	if err != nil {
		return fmt.Errorf("gradebook: insert item: %w", err)
	}
	return nil
}

func (r *repository) GetItem(ctx context.Context, id string) (manualItem, error) {
	var item manualItem
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, max_score, created_by, created_at, updated_at
		 FROM grade_items WHERE id = ?`), id).
		Scan(&item.ID, &item.CourseID, &item.Title, &item.MaxScore, &item.CreatedBy, &item.CreatedAt, &item.UpdatedAt)
	if database.IsNoRows(err) {
		return manualItem{}, ErrItemNotFound
	}
	if err != nil {
		return manualItem{}, fmt.Errorf("gradebook: get item: %w", err)
	}
	return item, nil
}

func (r *repository) ListItems(ctx context.Context, courseID string) ([]manualItem, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, max_score, created_by, created_at, updated_at
		 FROM grade_items WHERE course_id = ? ORDER BY created_at, id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("gradebook: list items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]manualItem, 0)
	for rows.Next() {
		var item manualItem
		if err := rows.Scan(&item.ID, &item.CourseID, &item.Title, &item.MaxScore, &item.CreatedBy, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("gradebook: scan item: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gradebook: iterate items: %w", err)
	}
	return out, nil
}

func (r *repository) UpdateItem(ctx context.Context, id, title string, maxScore int, updatedAt string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`UPDATE grade_items SET title = ?, max_score = ?, updated_at = ? WHERE id = ?`),
		title, maxScore, updatedAt, id)
	if err != nil {
		return fmt.Errorf("gradebook: update item: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrItemNotFound
	}
	return nil
}

func (r *repository) DeleteItem(ctx context.Context, id string) error {
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(`DELETE FROM grade_items WHERE id = ?`), id); err != nil {
		return fmt.Errorf("gradebook: delete item: %w", err)
	}
	return nil
}

func (r *repository) UpsertGrade(ctx context.Context, grade ManualGrade) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO grade_item_grades (item_id, user_id, grade, feedback, updated_by, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (item_id, user_id) DO UPDATE SET
		   grade = excluded.grade,
		   feedback = excluded.feedback,
		   updated_by = excluded.updated_by,
		   updated_at = excluded.updated_at`),
		grade.ItemID, grade.UserID, grade.Grade, grade.Feedback, grade.UpdatedBy, grade.UpdatedAt)
	if err != nil {
		return fmt.Errorf("gradebook: upsert grade: %w", err)
	}
	return nil
}

func (r *repository) ListGradesByCourse(ctx context.Context, courseID string) (map[string]map[string]ManualGrade, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT g.item_id, g.user_id, g.grade, g.feedback, g.updated_by, g.updated_at
		 FROM grade_item_grades g
		 JOIN grade_items i ON i.id = g.item_id
		 WHERE i.course_id = ?`), courseID)
	if err != nil {
		return nil, fmt.Errorf("gradebook: list grades: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]ManualGrade{}
	for rows.Next() {
		var g ManualGrade
		if err := rows.Scan(&g.ItemID, &g.UserID, &g.Grade, &g.Feedback, &g.UpdatedBy, &g.UpdatedAt); err != nil {
			return nil, fmt.Errorf("gradebook: scan grade: %w", err)
		}
		if _, ok := out[g.ItemID]; !ok {
			out[g.ItemID] = map[string]ManualGrade{}
		}
		out[g.ItemID][g.UserID] = g
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gradebook: iterate grades: %w", err)
	}
	return out, nil
}
