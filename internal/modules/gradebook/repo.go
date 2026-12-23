package gradebook

import (
	"context"
	"database/sql"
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
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`DELETE FROM gradebook_category_items WHERE item_key = ?`), "manual:"+id); err != nil {
			return fmt.Errorf("gradebook: delete item category mapping: %w", err)
		}
		if _, err := tx.ExecContext(ctx, r.db.Rebind(`DELETE FROM grade_items WHERE id = ?`), id); err != nil {
			return fmt.Errorf("gradebook: delete item: %w", err)
		}
		return nil
	})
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

func (r *repository) InsertCategory(ctx context.Context, category Category) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO gradebook_categories (id, course_id, title, weight, position, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`),
		category.ID, category.CourseID, category.Title, category.Weight, category.Position,
		category.CreatedAt, category.UpdatedAt)
	if err != nil {
		return fmt.Errorf("gradebook: insert category: %w", err)
	}
	return nil
}

func (r *repository) GetCategory(ctx context.Context, id string) (Category, error) {
	var c Category
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, weight, position, created_at, updated_at
		 FROM gradebook_categories WHERE id = ?`), id).
		Scan(&c.ID, &c.CourseID, &c.Title, &c.Weight, &c.Position, &c.CreatedAt, &c.UpdatedAt)
	if database.IsNoRows(err) {
		return Category{}, ErrCategoryNotFound
	}
	if err != nil {
		return Category{}, fmt.Errorf("gradebook: get category: %w", err)
	}
	keys, err := r.ListCategoryItemKeys(ctx, c.CourseID, c.ID)
	if err != nil {
		return Category{}, err
	}
	c.ItemKeys = keys
	return c, nil
}

func (r *repository) UpdateCategory(ctx context.Context, id, title string, weight int, updatedAt string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`UPDATE gradebook_categories SET title = ?, weight = ?, updated_at = ? WHERE id = ?`),
		title, weight, updatedAt, id)
	if err != nil {
		return fmt.Errorf("gradebook: update category: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCategoryNotFound
	}
	return nil
}

func (r *repository) DeleteCategory(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(`DELETE FROM gradebook_categories WHERE id = ?`), id)
	if err != nil {
		return fmt.Errorf("gradebook: delete category: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCategoryNotFound
	}
	return nil
}

func (r *repository) ListCategories(ctx context.Context, courseID string) ([]Category, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, weight, position, created_at, updated_at
		 FROM gradebook_categories WHERE course_id = ? ORDER BY position, id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("gradebook: list categories: %w", err)
	}
	out := make([]Category, 0)
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.CourseID, &c.Title, &c.Weight, &c.Position, &c.CreatedAt, &c.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("gradebook: scan category: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("gradebook: close categories: %w", err)
	}
	keysByCategory, err := r.ListCategoryItemKeysByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].ItemKeys = keysByCategory[out[i].ID]
		if out[i].ItemKeys == nil {
			out[i].ItemKeys = []string{}
		}
	}
	return out, nil
}

func (r *repository) ListCategoryItemKeysByCourse(ctx context.Context, courseID string) (map[string][]string, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT category_id, item_key FROM gradebook_category_items
		 WHERE course_id = ? ORDER BY category_id, item_key`), courseID)
	if err != nil {
		return nil, fmt.Errorf("gradebook: list category items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var categoryID, itemKey string
		if err := rows.Scan(&categoryID, &itemKey); err != nil {
			return nil, fmt.Errorf("gradebook: scan category item: %w", err)
		}
		out[categoryID] = append(out[categoryID], itemKey)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gradebook: iterate category items: %w", err)
	}
	return out, nil
}

func (r *repository) ListCategoryItemKeys(ctx context.Context, courseID, categoryID string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT item_key FROM gradebook_category_items
		 WHERE course_id = ? AND category_id = ? ORDER BY item_key`), courseID, categoryID)
	if err != nil {
		return nil, fmt.Errorf("gradebook: list category item keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("gradebook: scan item key: %w", err)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gradebook: iterate item keys: %w", err)
	}
	return out, nil
}

func (r *repository) SetCategoryItems(ctx context.Context, category Category, keys []string) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`DELETE FROM gradebook_category_items WHERE category_id = ?`), category.ID); err != nil {
			return fmt.Errorf("gradebook: clear category items: %w", err)
		}
		for _, key := range keys {
			if _, err := tx.ExecContext(ctx, r.db.Rebind(
				`DELETE FROM gradebook_category_items WHERE course_id = ? AND item_key = ?`),
				category.CourseID, key); err != nil {
				return fmt.Errorf("gradebook: detach item from other categories: %w", err)
			}
			if _, err := tx.ExecContext(ctx, r.db.Rebind(
				`INSERT INTO gradebook_category_items (category_id, course_id, item_key) VALUES (?, ?, ?)`),
				category.ID, category.CourseID, key); err != nil {
				return fmt.Errorf("gradebook: assign category item: %w", err)
			}
		}
		return nil
	})
}
