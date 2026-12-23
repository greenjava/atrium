package app

import (
	"context"

	"github.com/jwaechter/atrium/internal/modules/assignments"
	"github.com/jwaechter/atrium/internal/modules/courses"
	"github.com/jwaechter/atrium/internal/modules/gradebook"
	"github.com/jwaechter/atrium/internal/modules/quizzes"
	"github.com/jwaechter/atrium/internal/modules/reports"
	"github.com/jwaechter/atrium/internal/platform/auth"
)

type courseReportSource struct {
	courses     *courses.Service
	gradebook   *gradebook.Service
	assignments *assignments.Service
	quizzes     *quizzes.Service
}

func (s courseReportSource) CourseData(ctx context.Context, p auth.Principal, courseID string) (reports.CourseData, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return reports.CourseData{}, err
	}
	book, err := s.gradebook.Get(ctx, p, courseID)
	if err != nil {
		return reports.CourseData{}, err
	}
	assignmentList, err := s.assignments.List(ctx, p, courseID)
	if err != nil {
		return reports.CourseData{}, err
	}
	quizList, err := s.quizzes.ListQuizzes(ctx, p, courseID)
	if err != nil {
		return reports.CourseData{}, err
	}
	data := reports.CourseData{
		CourseTitle: ref.Title,
		Items:       make([]reports.ItemColumn, 0, len(book.Items)),
		Students:    make([]reports.StudentData, 0, len(book.Rows)),
		Assignments: make([]reports.AssignmentData, 0, len(assignmentList)),
		Quizzes:     make([]reports.QuizData, 0, len(quizList)),
	}
	for _, item := range book.Items {
		data.Items = append(data.Items, reports.ItemColumn{Key: item.Key, Title: item.Title, MaxScore: item.MaxScore})
	}
	for _, row := range book.Rows {
		percentage := row.Percentage
		data.Students = append(data.Students, reports.StudentData{
			UserID: row.UserID, Email: row.Email, DisplayName: row.DisplayName, Scores: row.Scores,
			Percentage: &percentage,
		})
	}
	for _, a := range assignmentList {
		data.Assignments = append(data.Assignments, reports.AssignmentData{
			ID: a.ID, Title: a.Title, DueAt: a.DueAt, MaxScore: a.MaxScore,
			Submitted: a.SubmissionCount, Graded: a.GradedCount, EnrolledCount: len(book.Rows),
		})
	}
	for _, quiz := range quizList {
		attempts, err := s.quizzes.ListAttempts(ctx, p, quiz.ID)
		if err != nil {
			return reports.CourseData{}, err
		}
		totalScore := 0
		passed := 0
		for _, attempt := range attempts {
			totalScore += attempt.Score
			if attempt.Passed {
				passed++
			}
		}
		average := 0.0
		if len(attempts) > 0 {
			average = float64(totalScore) / float64(len(attempts))
		}
		data.Quizzes = append(data.Quizzes, reports.QuizData{
			ID: quiz.ID, Title: quiz.Title, DueAt: quiz.DueAt, MaxScore: quiz.MaxScore,
			Attempts: len(attempts), AverageScore: average, Passed: passed,
		})
	}
	return data, nil
}
