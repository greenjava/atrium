package quizzes

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/database"
)

type quizStats struct {
	questionCount int
	maxScore      int
}

type repository struct {
	db *database.DB
}

func newRepository(db *database.DB) *repository {
	return &repository{db: db}
}

func (r *repository) CreateQuestionWithOptions(ctx context.Context, q Question) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`INSERT INTO questions (id, course_id, prompt, points, type, multiple_answers, partial_credit, created_by, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			q.ID, q.CourseID, q.Prompt, q.Points, q.Type, toIntBool(q.MultipleAnswers), toIntBool(q.PartialCredit),
			q.CreatedBy, q.CreatedAt, q.UpdatedAt); err != nil {
			return fmt.Errorf("quizzes: insert question: %w", err)
		}
		return r.insertOptions(ctx, tx, q.ID, q.Options)
	})
}

func (r *repository) insertOptions(ctx context.Context, tx *sql.Tx, questionID string, options []QuestionOption) error {
	for _, opt := range options {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`INSERT INTO question_options (id, question_id, text, is_correct, position) VALUES (?, ?, ?, ?, ?)`),
			opt.ID, questionID, opt.Text, toIntBool(isCorrectOption(opt)), opt.Position); err != nil {
			return fmt.Errorf("quizzes: insert option: %w", err)
		}
	}
	return nil
}

func (r *repository) GetQuestion(ctx context.Context, id string) (Question, error) {
	var q Question
	var multiple, partial int
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, prompt, points, type, multiple_answers, partial_credit, created_by, created_at, updated_at
		 FROM questions WHERE id = ?`), id).
		Scan(&q.ID, &q.CourseID, &q.Prompt, &q.Points, &q.Type, &multiple, &partial,
			&q.CreatedBy, &q.CreatedAt, &q.UpdatedAt)
	if database.IsNoRows(err) {
		return Question{}, ErrQuestionNotFound
	}
	if err != nil {
		return Question{}, fmt.Errorf("quizzes: get question: %w", err)
	}
	q.MultipleAnswers = multiple != 0
	q.PartialCredit = partial != 0
	return q, nil
}

func (r *repository) ListQuestionsByCourse(ctx context.Context, courseID string) ([]Question, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, prompt, points, type, multiple_answers, partial_credit, created_by, created_at, updated_at
		 FROM questions WHERE course_id = ? ORDER BY created_at, id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list questions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Question, 0)
	for rows.Next() {
		var q Question
		var multiple, partial int
		if err := rows.Scan(&q.ID, &q.CourseID, &q.Prompt, &q.Points, &q.Type, &multiple, &partial,
			&q.CreatedBy, &q.CreatedAt, &q.UpdatedAt); err != nil {
			return nil, fmt.Errorf("quizzes: scan question: %w", err)
		}
		q.MultipleAnswers = multiple != 0
		q.PartialCredit = partial != 0
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate questions: %w", err)
	}
	return out, nil
}

func (r *repository) ListOptions(ctx context.Context, questionID string) ([]QuestionOption, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, text, is_correct, position FROM question_options
		 WHERE question_id = ? ORDER BY position, id`), questionID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list options: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]QuestionOption, 0)
	for rows.Next() {
		var opt QuestionOption
		var correct int
		if err := rows.Scan(&opt.ID, &opt.Text, &correct, &opt.Position); err != nil {
			return nil, fmt.Errorf("quizzes: scan option: %w", err)
		}
		opt.IsCorrect = boolPtr(correct != 0)
		out = append(out, opt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate options: %w", err)
	}
	return out, nil
}

func (r *repository) UpdateQuestionWithOptions(ctx context.Context, q Question) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, r.db.Rebind(
			`UPDATE questions SET prompt = ?, points = ?, type = ?, multiple_answers = ?, partial_credit = ?, updated_at = ? WHERE id = ?`),
			q.Prompt, q.Points, q.Type, toIntBool(q.MultipleAnswers), toIntBool(q.PartialCredit), q.UpdatedAt, q.ID)
		if err != nil {
			return fmt.Errorf("quizzes: update question: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrQuestionNotFound
		}
		if _, err := tx.ExecContext(ctx, r.db.Rebind(`DELETE FROM question_options WHERE question_id = ?`), q.ID); err != nil {
			return fmt.Errorf("quizzes: delete old options: %w", err)
		}
		return r.insertOptions(ctx, tx, q.ID, q.Options)
	})
}

func (r *repository) DeleteQuestion(ctx context.Context, id string) error {
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(`DELETE FROM questions WHERE id = ?`), id); err != nil {
		return fmt.Errorf("quizzes: delete question: %w", err)
	}
	return nil
}

func (r *repository) QuestionInUse(ctx context.Context, questionID string) (bool, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT COUNT(*) FROM quiz_questions WHERE question_id = ?`), questionID).Scan(&count); err != nil {
		return false, fmt.Errorf("quizzes: check question usage: %w", err)
	}
	return count > 0, nil
}

func (r *repository) InsertQuiz(ctx context.Context, quiz Quiz) error {
	_, err := r.db.ExecContext(ctx, r.db.Rebind(
		`INSERT INTO quizzes (id, course_id, title, description, due_at, max_attempts, review_mode, pass_score, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		quiz.ID, quiz.CourseID, quiz.Title, quiz.Description, quiz.DueAt, quiz.MaxAttempts,
		quiz.ReviewMode, quiz.PassScore, quiz.CreatedBy, quiz.CreatedAt, quiz.UpdatedAt)
	if err != nil {
		return fmt.Errorf("quizzes: insert quiz: %w", err)
	}
	return nil
}

func (r *repository) GetQuiz(ctx context.Context, id string) (Quiz, error) {
	var quiz Quiz
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, description, due_at, max_attempts, review_mode, pass_score, created_by, created_at, updated_at
		 FROM quizzes WHERE id = ?`), id).
		Scan(&quiz.ID, &quiz.CourseID, &quiz.Title, &quiz.Description, &quiz.DueAt, &quiz.MaxAttempts,
			&quiz.ReviewMode, &quiz.PassScore, &quiz.CreatedBy, &quiz.CreatedAt, &quiz.UpdatedAt)
	if database.IsNoRows(err) {
		return Quiz{}, ErrQuizNotFound
	}
	if err != nil {
		return Quiz{}, fmt.Errorf("quizzes: get quiz: %w", err)
	}
	return quiz, nil
}

func (r *repository) ListQuizzesByCourse(ctx context.Context, courseID string) ([]Quiz, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, course_id, title, description, due_at, max_attempts, review_mode, pass_score, created_by, created_at, updated_at
		 FROM quizzes WHERE course_id = ? ORDER BY created_at DESC, id DESC`), courseID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list quizzes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Quiz, 0)
	for rows.Next() {
		var quiz Quiz
		if err := rows.Scan(&quiz.ID, &quiz.CourseID, &quiz.Title, &quiz.Description, &quiz.DueAt,
			&quiz.MaxAttempts, &quiz.ReviewMode, &quiz.PassScore, &quiz.CreatedBy, &quiz.CreatedAt, &quiz.UpdatedAt); err != nil {
			return nil, fmt.Errorf("quizzes: scan quiz: %w", err)
		}
		out = append(out, quiz)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate quizzes: %w", err)
	}
	return out, nil
}

func (r *repository) UpdateQuiz(ctx context.Context, id, title, description, dueAt string, maxAttempts int, reviewMode string, passScore int, updatedAt string) error {
	res, err := r.db.ExecContext(ctx, r.db.Rebind(
		`UPDATE quizzes SET title = ?, description = ?, due_at = ?, max_attempts = ?, review_mode = ?, pass_score = ?, updated_at = ? WHERE id = ?`),
		title, description, dueAt, maxAttempts, reviewMode, passScore, updatedAt, id)
	if err != nil {
		return fmt.Errorf("quizzes: update quiz: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrQuizNotFound
	}
	return nil
}

func (r *repository) DeleteQuiz(ctx context.Context, id string) error {
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(`DELETE FROM quizzes WHERE id = ?`), id); err != nil {
		return fmt.Errorf("quizzes: delete quiz: %w", err)
	}
	return nil
}

func (r *repository) QuizStatsByCourse(ctx context.Context, courseID string) (map[string]quizStats, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT q.id, COUNT(qq.question_id), COALESCE(SUM(qu.points), 0)
		 FROM quizzes q
		 LEFT JOIN quiz_questions qq ON qq.quiz_id = q.id
		 LEFT JOIN questions qu ON qu.id = qq.question_id
		 WHERE q.course_id = ?
		 GROUP BY q.id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: quiz stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]quizStats{}
	for rows.Next() {
		var id string
		var st quizStats
		if err := rows.Scan(&id, &st.questionCount, &st.maxScore); err != nil {
			return nil, fmt.Errorf("quizzes: scan stats: %w", err)
		}
		out[id] = st
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate stats: %w", err)
	}
	return out, nil
}

func (r *repository) ListQuizQuestions(ctx context.Context, quizID string) ([]QuizQuestion, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT qu.id, qu.prompt, qu.points, qu.type, qu.multiple_answers, qu.partial_credit, qq.position
		 FROM quiz_questions qq
		 JOIN questions qu ON qu.id = qq.question_id
		 WHERE qq.quiz_id = ?
		 ORDER BY qq.position, qu.created_at`), quizID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list quiz questions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]QuizQuestion, 0)
	for rows.Next() {
		var q QuizQuestion
		var multiple, partial int
		if err := rows.Scan(&q.ID, &q.Prompt, &q.Points, &q.Type, &multiple, &partial, &q.Position); err != nil {
			return nil, fmt.Errorf("quizzes: scan quiz question: %w", err)
		}
		q.MultipleAnswers = multiple != 0
		q.PartialCredit = partial != 0
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate quiz questions: %w", err)
	}
	return out, nil
}

func (r *repository) SetQuizQuestions(ctx context.Context, quizID string, questionIDs []string) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(`DELETE FROM quiz_questions WHERE quiz_id = ?`), quizID); err != nil {
			return fmt.Errorf("quizzes: clear quiz questions: %w", err)
		}
		for i, questionID := range questionIDs {
			if _, err := tx.ExecContext(ctx, r.db.Rebind(
				`INSERT INTO quiz_questions (quiz_id, question_id, position) VALUES (?, ?, ?)`),
				quizID, questionID, i+1); err != nil {
				return fmt.Errorf("quizzes: insert quiz question: %w", err)
			}
		}
		return nil
	})
}

func (r *repository) CountAttemptsByUser(ctx context.Context, quizID, userID string) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT COUNT(*) FROM quiz_attempts WHERE quiz_id = ? AND user_id = ?`), quizID, userID).Scan(&count); err != nil {
		return 0, fmt.Errorf("quizzes: count attempts: %w", err)
	}
	return count, nil
}

func (r *repository) CountAttemptsByQuizForUser(ctx context.Context, courseID, userID string) (map[string]int, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT a.quiz_id, COUNT(*)
		 FROM quiz_attempts a
		 JOIN quizzes q ON q.id = a.quiz_id
		 WHERE q.course_id = ? AND a.user_id = ?
		 GROUP BY a.quiz_id`), courseID, userID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: count quiz attempts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var quizID string
		var count int
		if err := rows.Scan(&quizID, &count); err != nil {
			return nil, fmt.Errorf("quizzes: scan attempt count: %w", err)
		}
		out[quizID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate attempt counts: %w", err)
	}
	return out, nil
}

func (r *repository) InsertAttemptWithAnswers(ctx context.Context, attempt Attempt, answers []AttemptAnswer) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`INSERT INTO quiz_attempts (id, quiz_id, user_id, submitted_at, score, max_score, passed)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`),
			attempt.ID, attempt.QuizID, attempt.UserID, attempt.SubmittedAt, attempt.Score, attempt.MaxScore,
			toIntBool(attempt.Passed)); err != nil {
			return fmt.Errorf("quizzes: insert attempt: %w", err)
		}
		for _, answer := range answers {
			if _, err := tx.ExecContext(ctx, r.db.Rebind(
				`INSERT INTO quiz_attempt_answers (attempt_id, question_id, selected_options, correct_options, points, awarded_points)
				 VALUES (?, ?, ?, ?, ?, ?)`),
				attempt.ID, answer.QuestionID, marshalIDs(answer.SelectedOptionIDs), marshalIDs(answer.CorrectOptionIDs),
				answer.Points, answer.AwardedPoints); err != nil {
				return fmt.Errorf("quizzes: insert attempt answer: %w", err)
			}
		}
		return nil
	})
}

func (r *repository) GetAttempt(ctx context.Context, id string) (Attempt, error) {
	var a Attempt
	var passed int
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, quiz_id, user_id, submitted_at, score, max_score, passed FROM quiz_attempts WHERE id = ?`), id).
		Scan(&a.ID, &a.QuizID, &a.UserID, &a.SubmittedAt, &a.Score, &a.MaxScore, &passed)
	if database.IsNoRows(err) {
		return Attempt{}, ErrAttemptNotFound
	}
	if err != nil {
		return Attempt{}, fmt.Errorf("quizzes: get attempt: %w", err)
	}
	a.Passed = passed != 0
	return a, nil
}

func (r *repository) ListAttemptsByQuiz(ctx context.Context, quizID string) ([]Attempt, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, quiz_id, user_id, submitted_at, score, max_score, passed
		 FROM quiz_attempts WHERE quiz_id = ? ORDER BY submitted_at DESC, id DESC`), quizID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list attempts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanAttempts(rows)
}

func (r *repository) ListAttemptsByQuizAndUser(ctx context.Context, quizID, userID string) ([]Attempt, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT id, quiz_id, user_id, submitted_at, score, max_score, passed
		 FROM quiz_attempts WHERE quiz_id = ? AND user_id = ? ORDER BY submitted_at DESC, id DESC`), quizID, userID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list user attempts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanAttempts(rows)
}

func scanAttempts(rows *sql.Rows) ([]Attempt, error) {
	out := make([]Attempt, 0)
	for rows.Next() {
		var a Attempt
		var passed int
		if err := rows.Scan(&a.ID, &a.QuizID, &a.UserID, &a.SubmittedAt, &a.Score, &a.MaxScore, &passed); err != nil {
			return nil, fmt.Errorf("quizzes: scan attempt: %w", err)
		}
		a.Passed = passed != 0
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate attempts: %w", err)
	}
	return out, nil
}

func (r *repository) BestAttemptScoresByCourse(ctx context.Context, courseID string) (map[string]map[string]int, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT a.quiz_id, a.user_id, MAX(a.score)
		 FROM quiz_attempts a
		 JOIN quizzes q ON q.id = a.quiz_id
		 WHERE q.course_id = ?
		 GROUP BY a.quiz_id, a.user_id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: best attempt scores: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]int{}
	for rows.Next() {
		var quizID, userID string
		var score int
		if err := rows.Scan(&quizID, &userID, &score); err != nil {
			return nil, fmt.Errorf("quizzes: scan best score: %w", err)
		}
		if _, ok := out[quizID]; !ok {
			out[quizID] = map[string]int{}
		}
		out[quizID][userID] = score
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate best scores: %w", err)
	}
	return out, nil
}

func (r *repository) ListAttemptAnswers(ctx context.Context, attemptID string) ([]AttemptAnswer, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT question_id, selected_options, correct_options, points, awarded_points
		 FROM quiz_attempt_answers WHERE attempt_id = ? ORDER BY question_id`), attemptID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list answers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]AttemptAnswer, 0)
	for rows.Next() {
		var answer AttemptAnswer
		var selectedRaw, correctRaw string
		if err := rows.Scan(&answer.QuestionID, &selectedRaw, &correctRaw, &answer.Points, &answer.AwardedPoints); err != nil {
			return nil, fmt.Errorf("quizzes: scan answer: %w", err)
		}
		selected, err := unmarshalIDs(selectedRaw)
		if err != nil {
			return nil, fmt.Errorf("quizzes: decode selected options: %w", err)
		}
		correct, err := unmarshalIDs(correctRaw)
		if err != nil {
			return nil, fmt.Errorf("quizzes: decode correct options: %w", err)
		}
		answer.SelectedOptionIDs = selected
		answer.CorrectOptionIDs = correct
		out = append(out, answer)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate answers: %w", err)
	}
	return out, nil
}

func (r *repository) GetAttachment(ctx context.Context, questionID string) (Attachment, error) {
	var a Attachment
	err := r.db.QueryRowContext(ctx, r.db.Rebind(
		`SELECT id, file_name, mime_type, file_size, created_at
		 FROM question_attachments WHERE question_id = ?`), questionID).
		Scan(&a.ID, &a.FileName, &a.MimeType, &a.FileSize, &a.CreatedAt)
	if database.IsNoRows(err) {
		return Attachment{}, ErrAttachmentNotFound
	}
	if err != nil {
		return Attachment{}, fmt.Errorf("quizzes: get attachment: %w", err)
	}
	return a, nil
}

func (r *repository) UpsertAttachment(ctx context.Context, questionID string, a Attachment) error {
	return r.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`DELETE FROM question_attachments WHERE question_id = ?`), questionID); err != nil {
			return fmt.Errorf("quizzes: clear attachment: %w", err)
		}
		if _, err := tx.ExecContext(ctx, r.db.Rebind(
			`INSERT INTO question_attachments (question_id, id, file_name, mime_type, file_size, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)`),
			questionID, a.ID, a.FileName, a.MimeType, a.FileSize, a.CreatedAt); err != nil {
			return fmt.Errorf("quizzes: insert attachment: %w", err)
		}
		return nil
	})
}

func (r *repository) DeleteAttachment(ctx context.Context, questionID string) error {
	if _, err := r.db.ExecContext(ctx, r.db.Rebind(
		`DELETE FROM question_attachments WHERE question_id = ?`), questionID); err != nil {
		return fmt.Errorf("quizzes: delete attachment: %w", err)
	}
	return nil
}

func (r *repository) ListAttachmentIDsByCourse(ctx context.Context, courseID string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(
		`SELECT a.id FROM question_attachments a
		 JOIN questions q ON q.id = a.question_id
		 WHERE q.course_id = ? ORDER BY a.id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("quizzes: list attachment ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("quizzes: scan attachment id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate attachment ids: %w", err)
	}
	return ids, nil
}

func (r *repository) ListAllAttachmentIDs(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, r.db.Rebind(`SELECT id FROM question_attachments ORDER BY id`))
	if err != nil {
		return nil, fmt.Errorf("quizzes: list all attachment ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("quizzes: scan attachment id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate attachment ids: %w", err)
	}
	return ids, nil
}
