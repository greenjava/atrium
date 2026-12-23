package quizzes

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

// ListQuizzes lists quizzes of a course visible to the caller.
func (s *Service) ListQuizzes(ctx context.Context, p auth.Principal, courseID string) ([]Quiz, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	quizzes, err := s.repo.ListQuizzesByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	stats, err := s.repo.QuizStatsByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	attempts, err := s.repo.CountAttemptsByQuizForUser(ctx, courseID, p.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]Quiz, 0, len(quizzes))
	for _, quiz := range quizzes {
		if !ref.CanManage && s.groupAccess != nil {
			allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, courseID, "quiz", quiz.ID)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
		}
		quiz.CanManage = ref.CanManage
		quiz.MyAttemptsUsed = attempts[quiz.ID]
		if st, ok := stats[quiz.ID]; ok {
			quiz.QuestionCount = st.questionCount
			quiz.MaxScore = st.maxScore
		}
		out = append(out, quiz)
	}
	return out, nil
}

// CreateQuiz creates a quiz in a course.
func (s *Service) CreateQuiz(ctx context.Context, p auth.Principal, courseID string, in CreateQuizInput) (Quiz, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Quiz{}, err
	}
	if !ref.CanManage {
		return Quiz{}, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	description := strings.TrimSpace(in.Description)
	maxAttempts := in.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 1
	}
	dueAt, reviewMode, fields := validateQuiz(title, description, maxAttempts, in.DueAt, in.ReviewMode, in.PassScore)
	if len(fields) > 0 {
		return Quiz{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	quiz := Quiz{
		ID:          idgen.New(),
		CourseID:    courseID,
		Title:       title,
		Description: description,
		DueAt:       dueAt,
		MaxAttempts: maxAttempts,
		ReviewMode:  reviewMode,
		PassScore:   in.PassScore,
		CanManage:   true,
		CreatedBy:   p.UserID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.repo.InsertQuiz(ctx, quiz); err != nil {
		return Quiz{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "quiz.created",
		TargetType: "quiz", TargetID: quiz.ID,
		Metadata: map[string]any{"course_id": courseID, "title": quiz.Title},
	})
	if s.notifier != nil {
		body := "New quiz available."
		if quiz.DueAt != "" {
			body = "New quiz available. Due: " + quiz.DueAt
		}
		_ = s.notifier.NotifyCourse(ctx, notify.Notification{
			OrgID: p.OrgID, Type: "quiz.created", Title: "New quiz: " + quiz.Title,
			Body: body, Link: "/courses/" + courseID + "/quizzes",
		}, courseID, p.UserID)
	}
	return quiz, nil
}

// GetQuiz returns a quiz detail. Students receive options without correctness
// flags; managers receive the full question bank view.
func (s *Service) GetQuiz(ctx context.Context, p auth.Principal, quizID string) (QuizDetail, error) {
	quiz, ref, err := s.quizAccess(ctx, p, quizID)
	if err != nil {
		return QuizDetail{}, err
	}
	questions, err := s.loadQuizQuestions(ctx, quizID)
	if err != nil {
		return QuizDetail{}, err
	}
	maxScore := 0
	for i := range questions {
		maxScore += questions[i].Points
		if !ref.CanManage {
			for j := range questions[i].Options {
				questions[i].Options[j].IsCorrect = nil
			}
		}
	}
	used, err := s.repo.CountAttemptsByUser(ctx, quizID, p.UserID)
	if err != nil {
		return QuizDetail{}, err
	}
	quiz.CanManage = ref.CanManage
	quiz.QuestionCount = len(questions)
	quiz.MaxScore = maxScore
	quiz.MyAttemptsUsed = used
	return QuizDetail{Quiz: quiz, Questions: questions}, nil
}

// UpdateQuiz updates quiz metadata.
func (s *Service) UpdateQuiz(ctx context.Context, p auth.Principal, quizID string, in UpdateQuizInput) (Quiz, error) {
	quiz, ref, err := s.quizAccess(ctx, p, quizID)
	if err != nil {
		return Quiz{}, err
	}
	if !ref.CanManage {
		return Quiz{}, ErrForbidden
	}
	title := quiz.Title
	description := quiz.Description
	dueAtRaw := quiz.DueAt
	maxAttempts := quiz.MaxAttempts
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Description != nil {
		description = strings.TrimSpace(*in.Description)
	}
	if in.DueAt != nil {
		dueAtRaw = *in.DueAt
	}
	if in.MaxAttempts != nil {
		maxAttempts = *in.MaxAttempts
	}
	reviewModeRaw := quiz.ReviewMode
	if in.ReviewMode != nil {
		reviewModeRaw = *in.ReviewMode
	}
	passScore := quiz.PassScore
	if in.PassScore != nil {
		passScore = *in.PassScore
	}
	dueAt, reviewMode, fields := validateQuiz(title, description, maxAttempts, dueAtRaw, reviewModeRaw, passScore)
	if len(fields) > 0 {
		return Quiz{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.UpdateQuiz(ctx, quizID, title, description, dueAt, maxAttempts, reviewMode, passScore, now); err != nil {
		return Quiz{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "quiz.updated",
		TargetType: "quiz", TargetID: quizID,
		Metadata: map[string]any{"course_id": quiz.CourseID, "title": title},
	})
	detail, err := s.GetQuiz(ctx, p, quizID)
	if err != nil {
		return Quiz{}, err
	}
	return detail.Quiz, nil
}

// DeleteQuiz deletes a quiz with its attempts.
func (s *Service) DeleteQuiz(ctx context.Context, p auth.Principal, quizID string) error {
	quiz, ref, err := s.quizAccess(ctx, p, quizID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if err := s.repo.DeleteQuiz(ctx, quizID); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "quiz.deleted",
		TargetType: "quiz", TargetID: quizID,
		Metadata: map[string]any{"course_id": quiz.CourseID, "title": quiz.Title},
	})
	return nil
}

// SetQuizQuestions replaces the ordered list of questions in a quiz.
func (s *Service) SetQuizQuestions(ctx context.Context, p auth.Principal, quizID string, in SetQuestionsInput) (QuizDetail, error) {
	quiz, ref, err := s.quizAccess(ctx, p, quizID)
	if err != nil {
		return QuizDetail{}, err
	}
	if !ref.CanManage {
		return QuizDetail{}, ErrForbidden
	}
	seen := map[string]bool{}
	for _, questionID := range in.QuestionIDs {
		if seen[questionID] {
			return QuizDetail{}, &ValidationError{Fields: map[string]string{"question_ids": "duplicate question id"}}
		}
		seen[questionID] = true
		q, err := s.repo.GetQuestion(ctx, questionID)
		if err != nil {
			if errors.Is(err, ErrQuestionNotFound) {
				return QuizDetail{}, &ValidationError{Fields: map[string]string{"question_ids": "unknown question"}}
			}
			return QuizDetail{}, err
		}
		if q.CourseID != quiz.CourseID {
			return QuizDetail{}, &ValidationError{Fields: map[string]string{"question_ids": "questions must belong to the same course"}}
		}
	}
	if err := s.repo.SetQuizQuestions(ctx, quizID, in.QuestionIDs); err != nil {
		return QuizDetail{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "quiz.questions.updated",
		TargetType: "quiz", TargetID: quizID,
		Metadata: map[string]any{"course_id": quiz.CourseID, "question_count": len(in.QuestionIDs)},
	})
	return s.GetQuiz(ctx, p, quizID)
}

func (s *Service) quizAccess(ctx context.Context, p auth.Principal, quizID string) (Quiz, courseaccess.CourseRef, error) {
	quiz, err := s.repo.GetQuiz(ctx, quizID)
	if err != nil {
		return Quiz{}, courseaccess.CourseRef{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, quiz.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Quiz{}, courseaccess.CourseRef{}, ErrQuizNotFound
		}
		return Quiz{}, courseaccess.CourseRef{}, err
	}
	if !ref.CanManage && s.groupAccess != nil {
		allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, quiz.CourseID, "quiz", quiz.ID)
		if err != nil {
			return Quiz{}, courseaccess.CourseRef{}, err
		}
		if !allowed {
			return Quiz{}, courseaccess.CourseRef{}, ErrQuizNotFound
		}
	}
	return quiz, ref, nil
}

func (s *Service) loadQuizQuestions(ctx context.Context, quizID string) ([]QuizQuestion, error) {
	questions, err := s.repo.ListQuizQuestions(ctx, quizID)
	if err != nil {
		return nil, err
	}
	for i := range questions {
		options, err := s.repo.ListOptions(ctx, questions[i].ID)
		if err != nil {
			return nil, err
		}
		questions[i].Options = options
		s.attachQuizQuestionAttachment(ctx, &questions[i])
	}
	return questions, nil
}

func validateQuiz(title, description string, maxAttempts int, dueRaw, reviewRaw string, passScore int) (string, string, map[string]string) {
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if utf8.RuneCountInString(description) > 5000 {
		fields["description"] = "must be at most 5000 characters"
	}
	if maxAttempts < 1 || maxAttempts > 20 {
		fields["max_attempts"] = "must be between 1 and 20"
	}
	dueAt, err := normalizeDueAt(dueRaw)
	if err != nil {
		fields["due_at"] = err.Error()
	}
	reviewMode := strings.TrimSpace(reviewRaw)
	if reviewMode == "" {
		reviewMode = ReviewImmediate
	}
	if reviewMode != ReviewImmediate && reviewMode != ReviewAfterClose && reviewMode != ReviewNever {
		fields["review_mode"] = "must be immediate, after_close or never"
	}
	if passScore < 0 || passScore > 1000 {
		fields["pass_score"] = "must be between 0 and 1000"
	}
	return dueAt, reviewMode, fields
}

func normalizeDueAt(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return "", errors.New("must be an RFC3339 date or empty")
	}
	return parsed.UTC().Format(time.RFC3339), nil
}
