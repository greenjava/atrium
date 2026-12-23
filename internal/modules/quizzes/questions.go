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
)

// ListQuestions lists the question bank of a course (managers only).
func (s *Service) ListQuestions(ctx context.Context, p auth.Principal, courseID string) ([]Question, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	if !ref.CanManage {
		return nil, ErrForbidden
	}
	questions, err := s.repo.ListQuestionsByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	for i := range questions {
		options, err := s.repo.ListOptions(ctx, questions[i].ID)
		if err != nil {
			return nil, err
		}
		questions[i].Options = options
	}
	return questions, nil
}

// CreateQuestion adds a multiple-choice question to a course question bank.
func (s *Service) CreateQuestion(ctx context.Context, p auth.Principal, courseID string, in QuestionInput) (Question, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Question{}, err
	}
	if !ref.CanManage {
		return Question{}, ErrForbidden
	}
	prompt, points, options, fields := validateQuestion(in)
	if len(fields) > 0 {
		return Question{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	q := Question{
		ID:              idgen.New(),
		CourseID:        courseID,
		Prompt:          prompt,
		Points:          points,
		MultipleAnswers: in.MultipleAnswers,
		Options:         options,
		CreatedBy:       p.UserID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	for i := range q.Options {
		q.Options[i].ID = idgen.New()
		q.Options[i].Position = i + 1
	}
	if err := s.repo.CreateQuestionWithOptions(ctx, q); err != nil {
		return Question{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "question.created",
		TargetType: "question", TargetID: q.ID,
		Metadata: map[string]any{"course_id": courseID},
	})
	return q, nil
}

// UpdateQuestion replaces a question and its options.
func (s *Service) UpdateQuestion(ctx context.Context, p auth.Principal, questionID string, in QuestionInput) (Question, error) {
	q, ref, err := s.questionAccess(ctx, p, questionID)
	if err != nil {
		return Question{}, err
	}
	if !ref.CanManage {
		return Question{}, ErrForbidden
	}
	prompt, points, options, fields := validateQuestion(in)
	if len(fields) > 0 {
		return Question{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	q.Prompt = prompt
	q.Points = points
	q.MultipleAnswers = in.MultipleAnswers
	q.Options = options
	q.UpdatedAt = now
	for i := range q.Options {
		q.Options[i].ID = idgen.New()
		q.Options[i].Position = i + 1
	}
	if err := s.repo.UpdateQuestionWithOptions(ctx, q); err != nil {
		return Question{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "question.updated",
		TargetType: "question", TargetID: q.ID,
		Metadata: map[string]any{"course_id": q.CourseID},
	})
	return q, nil
}

// DeleteQuestion deletes an unused question from the bank.
func (s *Service) DeleteQuestion(ctx context.Context, p auth.Principal, questionID string) error {
	q, ref, err := s.questionAccess(ctx, p, questionID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	used, err := s.repo.QuestionInUse(ctx, questionID)
	if err != nil {
		return err
	}
	if used {
		return ErrQuestionInUse
	}
	if err := s.repo.DeleteQuestion(ctx, questionID); err != nil {
		if strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY") {
			return ErrQuestionInUse
		}
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "question.deleted",
		TargetType: "question", TargetID: questionID,
		Metadata: map[string]any{"course_id": q.CourseID},
	})
	return nil
}

func (s *Service) questionAccess(ctx context.Context, p auth.Principal, questionID string) (Question, courseaccess.CourseRef, error) {
	q, err := s.repo.GetQuestion(ctx, questionID)
	if err != nil {
		return Question{}, courseaccess.CourseRef{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, q.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Question{}, courseaccess.CourseRef{}, ErrQuestionNotFound
		}
		return Question{}, courseaccess.CourseRef{}, err
	}
	return q, ref, nil
}

func validateQuestion(in QuestionInput) (string, int, []QuestionOption, map[string]string) {
	fields := map[string]string{}
	prompt := strings.TrimSpace(in.Prompt)
	if n := utf8.RuneCountInString(prompt); n < 1 || n > 1000 {
		fields["prompt"] = "must be between 1 and 1000 characters"
	}
	points := in.Points
	if points == 0 {
		points = 1
	}
	if points < 1 || points > 100 {
		fields["points"] = "must be between 1 and 100"
	}
	if len(in.Options) < 2 || len(in.Options) > 20 {
		fields["options"] = "must contain between 2 and 20 options"
	}
	options := make([]QuestionOption, 0, len(in.Options))
	correct := 0
	seenTexts := map[string]bool{}
	for _, raw := range in.Options {
		text := strings.TrimSpace(raw.Text)
		if n := utf8.RuneCountInString(text); n < 1 || n > 500 {
			fields["options"] = "each option must be between 1 and 500 characters"
			continue
		}
		key := strings.ToLower(text)
		if seenTexts[key] {
			fields["options"] = "option texts must be unique"
			continue
		}
		seenTexts[key] = true
		if raw.IsCorrect {
			correct++
		}
		options = append(options, QuestionOption{
			Text:      text,
			IsCorrect: boolPtr(raw.IsCorrect),
		})
	}
	if _, ok := fields["options"]; !ok {
		if in.MultipleAnswers {
			if correct < 1 {
				fields["options"] = "at least one option must be correct"
			}
		} else {
			if correct != 1 {
				fields["options"] = "exactly one option must be correct"
			}
		}
	}
	return prompt, points, options, fields
}
