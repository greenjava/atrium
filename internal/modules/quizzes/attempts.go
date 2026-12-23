package quizzes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/idgen"
)

// SubmitAttempt grades and stores a quiz attempt.
func (s *Service) SubmitAttempt(ctx context.Context, p auth.Principal, quizID string, in SubmitAttemptInput) (Attempt, error) {
	quiz, ref, err := s.quizAccess(ctx, p, quizID)
	if err != nil {
		return Attempt{}, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return Attempt{}, ErrForbidden
	}
	questions, err := s.loadQuizQuestions(ctx, quizID)
	if err != nil {
		return Attempt{}, err
	}
	if len(questions) == 0 {
		return Attempt{}, ErrQuizEmpty
	}
	if err := checkQuizOpen(quiz, s.now()); err != nil {
		return Attempt{}, err
	}
	used, err := s.repo.CountAttemptsByUser(ctx, quizID, p.UserID)
	if err != nil {
		return Attempt{}, err
	}
	if used >= quiz.MaxAttempts {
		return Attempt{}, ErrAttemptsExhausted
	}

	deduped, fields := validateSubmittedAnswers(questions, in.Answers)
	if len(fields) > 0 {
		return Attempt{}, &ValidationError{Fields: fields}
	}
	answers, score, maxScore := gradeAnswers(questions, deduped)
	passed := quiz.PassScore > 0 && score >= quiz.PassScore

	attempt := Attempt{
		ID:          idgen.New(),
		QuizID:      quizID,
		UserID:      p.UserID,
		SubmittedAt: s.now().UTC().Format(time.RFC3339Nano),
		Score:       score,
		MaxScore:    maxScore,
		Passed:      passed,
		Email:       p.Email,
		DisplayName: p.DisplayName,
		Answers:     answers,
	}
	if err := s.repo.InsertAttemptWithAnswers(ctx, attempt, answers); err != nil {
		return Attempt{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "quiz.attempt.submitted",
		TargetType: "attempt", TargetID: attempt.ID,
		Metadata: map[string]any{
			"course_id": quiz.CourseID, "quiz_id": quizID, "score": score, "max_score": maxScore,
		},
	})
	if !s.reviewAllowed(quiz, ref.CanManage) {
		attempt.Answers = nil
	}
	return attempt, nil
}

func checkQuizOpen(quiz Quiz, now time.Time) error {
	if quiz.DueAt == "" {
		return nil
	}
	due, err := time.Parse(time.RFC3339, quiz.DueAt)
	if err != nil {
		return err
	}
	if now.After(due) {
		return ErrQuizClosed
	}
	return nil
}

func validateSubmittedAnswers(questions []QuizQuestion, answers map[string][]string) (map[string][]string, map[string]string) {
	byID := make(map[string]QuizQuestion, len(questions))
	for _, q := range questions {
		byID[q.ID] = q
	}
	fields := map[string]string{}
	deduped := make(map[string][]string, len(answers))
	for questionID, selected := range answers {
		q, ok := byID[questionID]
		if !ok {
			fields["answers"] = "contains a question that is not part of this quiz"
			continue
		}
		clean, ok := cleanSubmittedAnswers(q, selected)
		if !ok {
			fields["answers"] = "contains an invalid answer for the question"
			continue
		}
		deduped[questionID] = clean
	}
	return deduped, fields
}

func cleanSubmittedAnswers(q QuizQuestion, selected []string) ([]string, bool) {
	if q.Type != QuestionTypeShortAnswer {
		return cleanSelectedOptions(q, selected)
	}
	answer := ""
	for _, raw := range selected {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if utf8.RuneCountInString(trimmed) > 500 {
			return nil, false
		}
		if answer == "" {
			answer = trimmed
		}
	}
	if answer == "" {
		return []string{}, true
	}
	return []string{answer}, true
}

func cleanSelectedOptions(q QuizQuestion, selected []string) ([]string, bool) {
	validOptions := make(map[string]bool, len(q.Options))
	for _, opt := range q.Options {
		validOptions[opt.ID] = true
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(selected))
	for _, optionID := range selected {
		if !validOptions[optionID] {
			return nil, false
		}
		if !seen[optionID] {
			seen[optionID] = true
			clean = append(clean, optionID)
		}
	}
	return clean, true
}

func gradeAnswers(questions []QuizQuestion, selected map[string][]string) ([]AttemptAnswer, int, int) {
	answers := make([]AttemptAnswer, 0, len(questions))
	score, maxScore := 0, 0
	for _, q := range questions {
		chosen := selected[q.ID]
		if chosen == nil {
			chosen = []string{}
		}
		var answer AttemptAnswer
		if q.Type == QuestionTypeShortAnswer {
			accepted := make([]string, 0)
			for _, opt := range q.Options {
				if isCorrectOption(opt) {
					accepted = append(accepted, opt.Text)
				}
			}
			awarded := 0
			if len(chosen) > 0 && shortAnswerMatches(chosen[0], accepted) {
				awarded = q.Points
			}
			answer = AttemptAnswer{
				QuestionID: q.ID, SelectedOptionIDs: chosen, CorrectOptionIDs: accepted,
				Points: q.Points, AwardedPoints: awarded,
			}
		} else {
			correct := make([]string, 0)
			for _, opt := range q.Options {
				if isCorrectOption(opt) {
					correct = append(correct, opt.ID)
				}
			}
			sort.Strings(chosen)
			sort.Strings(correct)
			answer = AttemptAnswer{
				QuestionID: q.ID, SelectedOptionIDs: chosen, CorrectOptionIDs: correct,
				Points: q.Points, AwardedPoints: gradeMultipleChoice(q, chosen, correct),
			}
		}
		score += answer.AwardedPoints
		maxScore += q.Points
		answers = append(answers, answer)
	}
	return answers, score, maxScore
}

func shortAnswerMatches(given string, accepted []string) bool {
	normalized := strings.ToLower(strings.TrimSpace(given))
	for _, option := range accepted {
		if strings.ToLower(strings.TrimSpace(option)) == normalized {
			return true
		}
	}
	return false
}

func gradeMultipleChoice(q QuizQuestion, chosen, correct []string) int {
	if len(chosen) > 0 && equalSlices(chosen, correct) {
		return q.Points
	}
	if !q.PartialCredit || !q.MultipleAnswers || len(correct) == 0 || len(chosen) == 0 {
		return 0
	}
	correctSet := make(map[string]bool, len(correct))
	for _, id := range correct {
		correctSet[id] = true
	}
	right, wrong := 0, 0
	for _, id := range chosen {
		if correctSet[id] {
			right++
		} else {
			wrong++
		}
	}
	net := right - wrong
	if net <= 0 {
		return 0
	}
	awarded := q.Points * net / len(correct)
	if awarded > q.Points {
		awarded = q.Points
	}
	return awarded
}

func (s *Service) reviewAllowed(quiz Quiz, canManage bool) bool {
	if canManage {
		return true
	}
	switch quiz.ReviewMode {
	case ReviewNever:
		return false
	case ReviewAfterClose:
		if quiz.DueAt == "" {
			return false
		}
		due, err := time.Parse(time.RFC3339, quiz.DueAt)
		if err != nil {
			return false
		}
		return !s.now().Before(due)
	default:
		return true
	}
}

// ListAttempts lists attempts of a quiz: all for managers, own for students.
func (s *Service) ListAttempts(ctx context.Context, p auth.Principal, quizID string) ([]Attempt, error) {
	_, ref, err := s.quizAccess(ctx, p, quizID)
	if err != nil {
		return nil, err
	}
	var attempts []Attempt
	if ref.CanManage {
		attempts, err = s.repo.ListAttemptsByQuiz(ctx, quizID)
	} else {
		attempts, err = s.repo.ListAttemptsByQuizAndUser(ctx, quizID, p.UserID)
	}
	if err != nil {
		return nil, err
	}
	if ref.CanManage {
		attempts = s.enrichAttempts(ctx, attempts)
	}
	return attempts, nil
}

// GetAttempt returns an attempt with its graded answers for the owner or a
// course manager.
func (s *Service) GetAttempt(ctx context.Context, p auth.Principal, attemptID string) (Attempt, error) {
	attempt, err := s.repo.GetAttempt(ctx, attemptID)
	if err != nil {
		return Attempt{}, err
	}
	quiz, err := s.repo.GetQuiz(ctx, attempt.QuizID)
	if err != nil {
		if errors.Is(err, ErrQuizNotFound) {
			return Attempt{}, ErrAttemptNotFound
		}
		return Attempt{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, quiz.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Attempt{}, ErrAttemptNotFound
		}
		return Attempt{}, err
	}
	if !ref.CanManage && attempt.UserID != p.UserID {
		return Attempt{}, ErrForbidden
	}
	answers, err := s.repo.ListAttemptAnswers(ctx, attemptID)
	if err != nil {
		return Attempt{}, err
	}
	if s.reviewAllowed(quiz, ref.CanManage) {
		attempt.Answers = answers
	}
	attempt = s.enrichAttempts(ctx, []Attempt{attempt})[0]
	return attempt, nil
}

func (s *Service) enrichAttempts(ctx context.Context, attempts []Attempt) []Attempt {
	ids := make([]string, 0, len(attempts))
	for _, a := range attempts {
		ids = append(ids, a.UserID)
	}
	users, err := s.users.ByIDs(ctx, ids)
	if err == nil {
		for i := range attempts {
			if u, ok := users[attempts[i].UserID]; ok {
				attempts[i].Email = u.Email
				attempts[i].DisplayName = u.DisplayName
			}
		}
	}
	return attempts
}

// DeadlineItem is a quiz deadline for the calendar.
type DeadlineItem struct {
	ID    string
	Title string
	DueAt string
}

// Deadlines returns quiz deadlines for a course.
func (s *Service) Deadlines(ctx context.Context, courseID string) ([]DeadlineItem, error) {
	quizzes, err := s.repo.ListQuizzesByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]DeadlineItem, 0, len(quizzes))
	for _, quiz := range quizzes {
		out = append(out, DeadlineItem{ID: quiz.ID, Title: quiz.Title, DueAt: quiz.DueAt})
	}
	return out, nil
}

// QuizGradeItem is a quiz with best attempt scores for a course gradebook.
type QuizGradeItem struct {
	QuizID   string
	Title    string
	MaxScore int
	Scores   map[string]int
}

// GradebookItems returns quiz gradebook entries for a course.
func (s *Service) GradebookItems(ctx context.Context, courseID string) ([]QuizGradeItem, error) {
	quizzes, err := s.repo.ListQuizzesByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	stats, err := s.repo.QuizStatsByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	scores, err := s.repo.BestAttemptScoresByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	items := make([]QuizGradeItem, 0, len(quizzes))
	for _, quiz := range quizzes {
		st := stats[quiz.ID]
		item := QuizGradeItem{
			QuizID: quiz.ID, Title: quiz.Title, MaxScore: st.maxScore, Scores: scoreMap(scores, quiz.ID),
		}
		items = append(items, item)
	}
	return items, nil
}

func scoreMap(scores map[string]map[string]int, quizID string) map[string]int {
	if m, ok := scores[quizID]; ok {
		return m
	}
	return map[string]int{}
}

func equalSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func marshalIDs(ids []string) string {
	if ids == nil {
		ids = []string{}
	}
	raw, _ := json.Marshal(ids)
	return string(raw)
}

func unmarshalIDs(raw string) ([]string, error) {
	ids := []string{}
	if strings.TrimSpace(raw) == "" {
		return ids, nil
	}
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil, err
	}
	return ids, nil
}

// UpcomingDeadline is a quiz deadline exposed for reminder jobs.
type UpcomingDeadline struct {
	ID       string
	CourseID string
	Title    string
	DueAt    string
}

// UpcomingDeadlines returns quizzes due between from and to.
func (s *Service) UpcomingDeadlines(ctx context.Context, from, to time.Time) ([]UpcomingDeadline, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, due_at FROM quizzes WHERE due_at <> '' ORDER BY due_at`))
	if err != nil {
		return nil, fmt.Errorf("quizzes: upcoming deadlines: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []UpcomingDeadline
	for rows.Next() {
		var item UpcomingDeadline
		if err := rows.Scan(&item.ID, &item.CourseID, &item.Title, &item.DueAt); err != nil {
			return nil, fmt.Errorf("quizzes: scan deadline: %w", err)
		}
		due, err := time.Parse(time.RFC3339Nano, item.DueAt)
		if err != nil || due.Before(from) || due.After(to) {
			continue
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quizzes: iterate deadlines: %w", err)
	}
	return out, nil
}

// CourseProgress reports quiz attempt and pass counts per student.
type CourseProgress struct {
	Total     int
	Attempted map[string]int
	Passed    map[string]int
}

// CourseProgress returns quiz attempt/pass counts per user for a course.
func (s *Service) CourseProgress(ctx context.Context, courseID string) (CourseProgress, error) {
	type quizInfo struct {
		id        string
		passScore int
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, pass_score FROM quizzes WHERE course_id = ?`), courseID)
	if err != nil {
		return CourseProgress{}, fmt.Errorf("quizzes: list progress quizzes: %w", err)
	}
	quizzes := make([]quizInfo, 0)
	for rows.Next() {
		var q quizInfo
		if err := rows.Scan(&q.id, &q.passScore); err != nil {
			_ = rows.Close()
			return CourseProgress{}, fmt.Errorf("quizzes: scan progress quiz: %w", err)
		}
		quizzes = append(quizzes, q)
	}
	if err := rows.Close(); err != nil {
		return CourseProgress{}, fmt.Errorf("quizzes: close progress quizzes: %w", err)
	}
	// Best score per quiz and user.
	scoreRows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT a.quiz_id, a.user_id, MAX(a.score)
		 FROM quiz_attempts a
		 JOIN quizzes q ON q.id = a.quiz_id
		 WHERE q.course_id = ?
		 GROUP BY a.quiz_id, a.user_id`), courseID)
	if err != nil {
		return CourseProgress{}, fmt.Errorf("quizzes: best attempt progress: %w", err)
	}
	best := map[string]map[string]int{}
	for scoreRows.Next() {
		var quizID, userID string
		var score int
		if err := scoreRows.Scan(&quizID, &userID, &score); err != nil {
			_ = scoreRows.Close()
			return CourseProgress{}, fmt.Errorf("quizzes: scan best progress: %w", err)
		}
		if _, ok := best[quizID]; !ok {
			best[quizID] = map[string]int{}
		}
		best[quizID][userID] = score
	}
	if err := scoreRows.Close(); err != nil {
		return CourseProgress{}, fmt.Errorf("quizzes: close best progress: %w", err)
	}
	progress := CourseProgress{Total: len(quizzes), Attempted: map[string]int{}, Passed: map[string]int{}}
	for _, quiz := range quizzes {
		for userID, score := range best[quiz.id] {
			progress.Attempted[userID]++
			if quiz.passScore == 0 || score >= quiz.passScore {
				progress.Passed[userID]++
			}
		}
	}
	return progress, nil
}
