package app

import (
	"context"

	"github.com/jwaechter/atrium/internal/modules/assignments"
	"github.com/jwaechter/atrium/internal/modules/calendar"
	"github.com/jwaechter/atrium/internal/modules/quizzes"
)

type assignmentDeadlineSource struct {
	svc *assignments.Service
}

func (s assignmentDeadlineSource) CourseDeadlines(ctx context.Context, courseID string) ([]calendar.SourceItem, error) {
	items, err := s.svc.Deadlines(ctx, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]calendar.SourceItem, 0, len(items))
	for _, item := range items {
		if item.DueAt == "" {
			continue
		}
		out = append(out, calendar.SourceItem{
			ID: item.ID, Type: "assignment", Title: item.Title, StartsAt: item.DueAt,
		})
	}
	return out, nil
}

type quizDeadlineSource struct {
	svc *quizzes.Service
}

func (s quizDeadlineSource) CourseDeadlines(ctx context.Context, courseID string) ([]calendar.SourceItem, error) {
	items, err := s.svc.Deadlines(ctx, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]calendar.SourceItem, 0, len(items))
	for _, item := range items {
		if item.DueAt == "" {
			continue
		}
		out = append(out, calendar.SourceItem{
			ID: item.ID, Type: "quiz", Title: item.Title, StartsAt: item.DueAt,
		})
	}
	return out, nil
}
