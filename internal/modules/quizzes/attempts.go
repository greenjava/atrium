package quizzes

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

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

	attempt := Attempt{
		ID:          idgen.New(),
		QuizID:      quizID,
		UserID:      p.UserID,
		SubmittedAt: s.now().UTC().Format(time.RFC3339Nano),
		Score:       score,
		MaxScore:    maxScore,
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
		clean, ok := cleanSelectedOptions(q, selected)
		if !ok {
			fields["answers"] = "contains an option that does not belong to the question"
			continue
		}
		deduped[questionID] = clean
	}
	return deduped, fields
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
		correct := make([]string, 0)
		for _, opt := range q.Options {
			if isCorrectOption(opt) {
				correct = append(correct, opt.ID)
			}
		}
		sort.Strings(chosen)
		sort.Strings(correct)
		awarded := 0
		if len(chosen) > 0 && equalSlices(chosen, correct) {
			awarded = q.Points
		}
		score += awarded
		maxScore += q.Points
		answers = append(answers, AttemptAnswer{
			QuestionID:        q.ID,
			SelectedOptionIDs: chosen,
			CorrectOptionIDs:  correct,
			Points:            q.Points,
			AwardedPoints:     awarded,
		})
	}
	return answers, score, maxScore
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
	attempt.Answers = answers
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
