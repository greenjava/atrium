package app

import (
	"context"

	"github.com/jwaechter/atrium/internal/modules/assignments"
	"github.com/jwaechter/atrium/internal/modules/completion"
	"github.com/jwaechter/atrium/internal/modules/courses"
	"github.com/jwaechter/atrium/internal/modules/gradebook"
	"github.com/jwaechter/atrium/internal/modules/quizzes"
	"github.com/jwaechter/atrium/internal/platform/auth"
)

type courseCompletionSource struct {
	courses     *courses.Service
	assignments *assignments.Service
	quizzes     *quizzes.Service
	gradebook   *gradebook.Service
}

func (s courseCompletionSource) CourseProgress(ctx context.Context, p auth.Principal, courseID string) (completion.ProgressData, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return completion.ProgressData{}, err
	}
	book, err := s.gradebook.Get(ctx, p, courseID)
	if err != nil {
		return completion.ProgressData{}, err
	}
	assignmentProgress, err := s.assignments.CourseProgress(ctx, courseID)
	if err != nil {
		return completion.ProgressData{}, err
	}
	quizProgress, err := s.quizzes.CourseProgress(ctx, courseID)
	if err != nil {
		return completion.ProgressData{}, err
	}
	data := completion.ProgressData{
		CourseTitle: ref.Title, AssignmentTotal: assignmentProgress.Total,
		AssignmentsSubmitted: assignmentProgress.Submitted,
		QuizTotal:            quizProgress.Total, QuizzesAttempted: quizProgress.Attempted,
		QuizzesPassed: quizProgress.Passed,
	}
	for _, row := range book.Rows {
		data.Students = append(data.Students, completion.StudentData{
			UserID: row.UserID, Email: row.Email, DisplayName: row.DisplayName,
			GradePercentage: row.Percentage,
		})
	}
	return data, nil
}
