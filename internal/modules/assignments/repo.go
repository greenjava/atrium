package assignments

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

func (r *repository) GetAssignment(ctx context.Context, id string) (Assignment, error) {
	var a Assignment
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, description, due_at, max_score, created_by, created_at, updated_at
		 FROM assignments WHERE id = ?`), id).
		Scan(&a.ID, &a.CourseID, &a.Title, &a.Description, &a.DueAt, &a.MaxScore, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt)
	if database.IsNoRows(err) {
		return Assignment{}, ErrAssignmentNotFound
	}
	if err != nil {
		return Assignment{}, fmt.Errorf("assignments: get assignment: %w", err)
	}
	return a, nil
}

func (r *repository) ListAssignmentsByCourse(ctx context.Context, courseID string) ([]Assignment, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, description, due_at, max_score, created_by, created_at, updated_at
		 FROM assignments WHERE course_id = ? ORDER BY created_at DESC, id DESC`), courseID)
	if err != nil {
		return nil, fmt.Errorf("assignments: list assignments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Assignment, 0)
	for rows.Next() {
		var a Assignment
		if err := rows.Scan(&a.ID, &a.CourseID, &a.Title, &a.Description, &a.DueAt, &a.MaxScore, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, fmt.Errorf("assignments: scan assignment: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("assignments: iterate assignments: %w", err)
	}
	return out, nil
}

func (r *repository) InsertAssignment(ctx context.Context, a Assignment) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO assignments (id, course_id, title, description, due_at, max_score, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		a.ID, a.CourseID, a.Title, a.Description, a.DueAt, a.MaxScore, a.CreatedBy, a.CreatedAt, a.UpdatedAt)
	if err != nil {
		return fmt.Errorf("assignments: insert assignment: %w", err)
	}
	return nil
}

func (r *repository) UpdateAssignment(ctx context.Context, id, title, description, dueAt string, maxScore int, updatedAt string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`UPDATE assignments SET title = ?, description = ?, due_at = ?, max_score = ?, updated_at = ? WHERE id = ?`),
		title, description, dueAt, maxScore, updatedAt, id)
	if err != nil {
		return fmt.Errorf("assignments: update assignment: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAssignmentNotFound
	}
	return nil
}

func (r *repository) DeleteAssignment(ctx context.Context, id string) error {
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(`DELETE FROM assignments WHERE id = ?`), id); err != nil {
		return fmt.Errorf("assignments: delete assignment: %w", err)
	}
	return nil
}

func (r *repository) GetSubmission(ctx context.Context, assignmentID, userID string) (Submission, bool, error) {
	var s Submission
	var grade sql.NullInt64
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT assignment_id, user_id, content, submitted_at, updated_at, grade, feedback, graded_at, graded_by
		 FROM assignment_submissions WHERE assignment_id = ? AND user_id = ?`),
		assignmentID, userID).
		Scan(&s.AssignmentID, &s.UserID, &s.Content, &s.SubmittedAt, &s.UpdatedAt, &grade, &s.Feedback, &s.GradedAt, &s.GradedBy)
	if database.IsNoRows(err) {
		return Submission{}, false, nil
	}
	if err != nil {
		return Submission{}, false, fmt.Errorf("assignments: get submission: %w", err)
	}
	if grade.Valid {
		v := int(grade.Int64)
		s.Grade = &v
	}
	return s, true, nil
}

func (r *repository) ListSubmissionsByAssignment(ctx context.Context, assignmentID string) ([]Submission, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT assignment_id, user_id, content, submitted_at, updated_at, grade, feedback, graded_at, graded_by
		 FROM assignment_submissions WHERE assignment_id = ? ORDER BY submitted_at, user_id`), assignmentID)
	if err != nil {
		return nil, fmt.Errorf("assignments: list submissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanSubmissions(rows)
}

func (r *repository) ListSubmissionsByUserInCourse(ctx context.Context, courseID, userID string) (map[string]Submission, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT s.assignment_id, s.user_id, s.content, s.submitted_at, s.updated_at, s.grade, s.feedback, s.graded_at, s.graded_by
		 FROM assignment_submissions s
		 JOIN assignments a ON a.id = s.assignment_id
		 WHERE a.course_id = ? AND s.user_id = ?`), courseID, userID)
	if err != nil {
		return nil, fmt.Errorf("assignments: list own submissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	subs, err := scanSubmissions(rows)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Submission, len(subs))
	for _, sub := range subs {
		out[sub.AssignmentID] = sub
	}
	return out, nil
}

func scanSubmissions(rows *sql.Rows) ([]Submission, error) {
	out := make([]Submission, 0)
	for rows.Next() {
		var s Submission
		var grade sql.NullInt64
		if err := rows.Scan(&s.AssignmentID, &s.UserID, &s.Content, &s.SubmittedAt, &s.UpdatedAt, &grade, &s.Feedback, &s.GradedAt, &s.GradedBy); err != nil {
			return nil, fmt.Errorf("assignments: scan submission: %w", err)
		}
		if grade.Valid {
			v := int(grade.Int64)
			s.Grade = &v
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("assignments: iterate submissions: %w", err)
	}
	return out, nil
}

func (r *repository) UpsertSubmission(ctx context.Context, s Submission) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO assignment_submissions
		 (assignment_id, user_id, content, submitted_at, updated_at, grade, feedback, graded_at, graded_by)
		 VALUES (?, ?, ?, ?, ?, NULL, '', '', '')
		 ON CONFLICT (assignment_id, user_id) DO UPDATE SET
		   content = excluded.content,
		   updated_at = excluded.updated_at,
		   grade = NULL,
		   feedback = '',
		   graded_at = '',
		   graded_by = ''`),
		s.AssignmentID, s.UserID, s.Content, s.SubmittedAt, s.UpdatedAt)
	if err != nil {
		return fmt.Errorf("assignments: upsert submission: %w", err)
	}
	return nil
}

func (r *repository) GradeSubmission(ctx context.Context, assignmentID, userID string, grade int, feedback, gradedAt, gradedBy string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`UPDATE assignment_submissions SET grade = ?, feedback = ?, graded_at = ?, graded_by = ?
		 WHERE assignment_id = ? AND user_id = ?`),
		grade, feedback, gradedAt, gradedBy, assignmentID, userID)
	if err != nil {
		return fmt.Errorf("assignments: grade submission: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrSubmissionNotFound
	}
	return nil
}

func (r *repository) CountSubmissionsByCourse(ctx context.Context, courseID string) (map[string]submissionCounts, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT a.id, COUNT(s.user_id), COALESCE(SUM(CASE WHEN s.grade IS NOT NULL THEN 1 ELSE 0 END), 0)
		 FROM assignments a
		 LEFT JOIN assignment_submissions s ON s.assignment_id = a.id
		 WHERE a.course_id = ?
		 GROUP BY a.id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("assignments: count submissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]submissionCounts{}
	for rows.Next() {
		var id string
		var c submissionCounts
		if err := rows.Scan(&id, &c.total, &c.graded); err != nil {
			return nil, fmt.Errorf("assignments: scan counts: %w", err)
		}
		out[id] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("assignments: iterate counts: %w", err)
	}
	return out, nil
}

func (r *repository) ListGradedByAssignment(ctx context.Context, assignmentID string) (map[string]int, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT user_id, grade FROM assignment_submissions WHERE assignment_id = ? AND grade IS NOT NULL`), assignmentID)
	if err != nil {
		return nil, fmt.Errorf("assignments: list grades: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var userID string
		var grade int
		if err := rows.Scan(&userID, &grade); err != nil {
			return nil, fmt.Errorf("assignments: scan grade: %w", err)
		}
		out[userID] = grade
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("assignments: iterate grades: %w", err)
	}
	return out, nil
}

func (r *repository) ListSubmissionFiles(ctx context.Context, assignmentID, userID string) ([]SubmissionFile, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, assignment_id, user_id, file_name, mime_type, file_size, created_at
		 FROM assignment_files WHERE assignment_id = ? AND user_id = ? ORDER BY created_at, id`),
		assignmentID, userID)
	if err != nil {
		return nil, fmt.Errorf("assignments: list submission files: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanSubmissionFiles(rows)
}

func (r *repository) ListFilesByAssignment(ctx context.Context, assignmentID string) ([]SubmissionFile, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, assignment_id, user_id, file_name, mime_type, file_size, created_at
		 FROM assignment_files WHERE assignment_id = ? ORDER BY created_at, id`), assignmentID)
	if err != nil {
		return nil, fmt.Errorf("assignments: list assignment files: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanSubmissionFiles(rows)
}

func scanSubmissionFiles(rows *sql.Rows) ([]SubmissionFile, error) {
	out := make([]SubmissionFile, 0)
	for rows.Next() {
		var f SubmissionFile
		if err := rows.Scan(&f.ID, &f.AssignmentID, &f.UserID, &f.FileName, &f.MimeType, &f.FileSize, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("assignments: scan submission file: %w", err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("assignments: iterate submission files: %w", err)
	}
	return out, nil
}

func (r *repository) GetSubmissionFile(ctx context.Context, assignmentID, fileID string) (SubmissionFile, error) {
	var f SubmissionFile
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, assignment_id, user_id, file_name, mime_type, file_size, created_at
		 FROM assignment_files WHERE id = ? AND assignment_id = ?`), fileID, assignmentID).
		Scan(&f.ID, &f.AssignmentID, &f.UserID, &f.FileName, &f.MimeType, &f.FileSize, &f.CreatedAt)
	if database.IsNoRows(err) {
		return SubmissionFile{}, ErrSubmissionFileNotFound
	}
	if err != nil {
		return SubmissionFile{}, fmt.Errorf("assignments: get submission file: %w", err)
	}
	return f, nil
}

func (r *repository) CountSubmissionFiles(ctx context.Context, assignmentID, userID string) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT COUNT(*) FROM assignment_files WHERE assignment_id = ? AND user_id = ?`),
		assignmentID, userID).Scan(&count); err != nil {
		return 0, fmt.Errorf("assignments: count submission files: %w", err)
	}
	return count, nil
}

func (r *repository) InsertSubmissionFile(ctx context.Context, q database.Querier, f SubmissionFile) error {
	if _, err := q.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO assignment_files (id, assignment_id, user_id, file_name, mime_type, file_size, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`),
		f.ID, f.AssignmentID, f.UserID, f.FileName, f.MimeType, f.FileSize, f.CreatedAt); err != nil {
		return fmt.Errorf("assignments: insert submission file: %w", err)
	}
	return nil
}

func (r *repository) DeleteSubmissionFile(ctx context.Context, q database.Querier, assignmentID, fileID string) (bool, error) {
	res, err := q.ExecContext(ctx, r.db.Rebind(
		`DELETE FROM assignment_files WHERE id = ? AND assignment_id = ?`), fileID, assignmentID)
	if err != nil {
		return false, fmt.Errorf("assignments: delete submission file: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *repository) TouchSubmission(ctx context.Context, q database.Querier, assignmentID, userID, now string) error {
	_, err := q.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO assignment_submissions
		 (assignment_id, user_id, content, submitted_at, updated_at, grade, feedback, graded_at, graded_by)
		 VALUES (?, ?, '', ?, ?, NULL, '', '', '')
		 ON CONFLICT (assignment_id, user_id) DO UPDATE SET
		   updated_at = excluded.updated_at,
		   grade = NULL,
		   feedback = '',
		   graded_at = '',
		   graded_by = ''`),
		assignmentID, userID, now, now)
	if err != nil {
		return fmt.Errorf("assignments: touch submission: %w", err)
	}
	return nil
}
