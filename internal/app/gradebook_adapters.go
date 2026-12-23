package app

import (
	"context"

	"github.com/jwaechter/atrium/internal/modules/assignments"
	"github.com/jwaechter/atrium/internal/modules/courses"
	"github.com/jwaechter/atrium/internal/modules/gradebook"
	"github.com/jwaechter/atrium/internal/modules/quizzes"
	"github.com/jwaechter/atrium/internal/platform/auth"
)

type gradebookRoster struct {
	svc *courses.Service
}

func (r gradebookRoster) ListStudents(ctx context.Context, p auth.Principal, courseID string) ([]gradebook.StudentRef, error) {
	detail, err := r.svc.Get(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]gradebook.StudentRef, 0)
	for _, enr := range detail.Enrolments {
		if enr.Role == courses.CourseRoleStudent {
			out = append(out, gradebook.StudentRef{
				UserID: enr.UserID, Email: enr.Email, DisplayName: enr.DisplayName,
			})
		}
	}
	return out, nil
}

type assignmentGradeSource struct {
	svc *assignments.Service
}

func (s assignmentGradeSource) CourseItems(ctx context.Context, courseID string) ([]gradebook.SourceItem, error) {
	items, err := s.svc.GradebookItems(ctx, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]gradebook.SourceItem, 0, len(items))
	for _, item := range items {
		out = append(out, gradebook.SourceItem{
			Key: "assignment:" + item.AssignmentID, Type: "assignment", Title: item.Title,
			MaxScore: item.MaxScore, Grades: item.Grades,
		})
	}
	return out, nil
}

type quizGradeSource struct {
	svc *quizzes.Service
}

func (s quizGradeSource) CourseItems(ctx context.Context, courseID string) ([]gradebook.SourceItem, error) {
	items, err := s.svc.GradebookItems(ctx, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]gradebook.SourceItem, 0, len(items))
	for _, item := range items {
		out = append(out, gradebook.SourceItem{
			Key: "quiz:" + item.QuizID, Type: "quiz", Title: item.Title,
			MaxScore: item.MaxScore, Grades: item.Scores,
		})
	}
	return out, nil
}
