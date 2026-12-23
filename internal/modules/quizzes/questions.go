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
		s.attachQuestionAttachment(ctx, &questions[i])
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
	prompt, points, qType, partialCredit, options, fields := validateQuestion(in)
	if len(fields) > 0 {
		return Question{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	q := Question{
		ID:              idgen.New(),
		CourseID:        courseID,
		Prompt:          prompt,
		Points:          points,
		Type:            qType,
		MultipleAnswers: qType != QuestionTypeShortAnswer && in.MultipleAnswers,
		PartialCredit:   partialCredit,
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
	prompt, points, qType, partialCredit, options, fields := validateQuestion(in)
	if len(fields) > 0 {
		return Question{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	q.Prompt = prompt
	q.Points = points
	q.Type = qType
	q.MultipleAnswers = qType != QuestionTypeShortAnswer && in.MultipleAnswers
	q.PartialCredit = partialCredit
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
	attachment, attachErr := s.repo.GetAttachment(ctx, questionID)
	if err := s.repo.DeleteQuestion(ctx, questionID); err != nil {
		if strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY") {
			return ErrQuestionInUse
		}
		return err
	}
	if attachErr == nil && s.files != nil {
		_ = s.files.Delete(ctx, attachment.ID)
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

func validateQuestion(in QuestionInput) (string, int, string, bool, []QuestionOption, map[string]string) {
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
	qType := strings.TrimSpace(in.Type)
	if qType == "" {
		qType = QuestionTypeMultipleChoice
	}
	if qType == QuestionTypeShortAnswer {
		options, optionErr := validateShortAnswerOptions(in.Options)
		if optionErr != "" {
			fields["options"] = optionErr
		}
		return prompt, points, qType, false, options, fields
	}
	if qType != QuestionTypeMultipleChoice {
		fields["type"] = "must be multiple_choice or short_answer"
		return prompt, points, qType, false, nil, fields
	}
	options, optionErr := validateChoiceOptions(in.Options, in.MultipleAnswers)
	if optionErr != "" {
		fields["options"] = optionErr
	}
	return prompt, points, qType, in.PartialCredit && in.MultipleAnswers, options, fields
}

func validateShortAnswerOptions(rawOptions []QuestionOptionInput) ([]QuestionOption, string) {
	if len(rawOptions) < 1 || len(rawOptions) > 20 {
		return nil, "must contain between 1 and 20 accepted answers"
	}
	options := make([]QuestionOption, 0, len(rawOptions))
	seenTexts := map[string]bool{}
	for _, raw := range rawOptions {
		text := strings.TrimSpace(raw.Text)
		if n := utf8.RuneCountInString(text); n < 1 || n > 500 {
			return nil, "each accepted answer must be between 1 and 500 characters"
		}
		key := strings.ToLower(text)
		if seenTexts[key] {
			return nil, "accepted answers must be unique"
		}
		seenTexts[key] = true
		options = append(options, QuestionOption{Text: text, IsCorrect: boolPtr(true)})
	}
	return options, ""
}

func validateChoiceOptions(rawOptions []QuestionOptionInput, multipleAnswers bool) ([]QuestionOption, string) {
	if len(rawOptions) < 2 || len(rawOptions) > 20 {
		return nil, "must contain between 2 and 20 options"
	}
	options := make([]QuestionOption, 0, len(rawOptions))
	seenTexts := map[string]bool{}
	correct := 0
	for _, raw := range rawOptions {
		text := strings.TrimSpace(raw.Text)
		if n := utf8.RuneCountInString(text); n < 1 || n > 500 {
			return nil, "each option must be between 1 and 500 characters"
		}
		key := strings.ToLower(text)
		if seenTexts[key] {
			return nil, "option texts must be unique"
		}
		seenTexts[key] = true
		if raw.IsCorrect {
			correct++
		}
		options = append(options, QuestionOption{Text: text, IsCorrect: boolPtr(raw.IsCorrect)})
	}
	if multipleAnswers {
		if correct < 1 {
			return nil, "at least one option must be correct"
		}
		return options, ""
	}
	if correct != 1 {
		return nil, "exactly one option must be correct"
	}
	return options, ""
}
