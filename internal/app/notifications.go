package app

import (
	"context"
	"fmt"
	"time"

	"github.com/jwaechter/atrium/internal/modules/courses"
	"github.com/jwaechter/atrium/internal/modules/notifications"
	"github.com/jwaechter/atrium/internal/modules/orgs"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

type notificationAdapter struct {
	svc     *notifications.Service
	courses *courses.Service
}

func (a notificationAdapter) Notify(ctx context.Context, n notify.Notification, userIDs ...string) error {
	return a.svc.Notify(ctx, n, userIDs...)
}

func (a notificationAdapter) NotifyCourse(ctx context.Context, n notify.Notification, courseID, excludeUserID string) error {
	ids, err := a.courses.CourseUserIDs(ctx, courseID)
	if err != nil {
		return err
	}
	filtered := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != excludeUserID {
			filtered = append(filtered, id)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return a.svc.Notify(ctx, n, filtered...)
}

func (a *App) sendDueReminders(ctx context.Context) error {
	adapter := notificationAdapter{svc: a.notificationsSvc, courses: a.coursesSvc}
	now := time.Now().UTC()
	until := now.Add(24 * time.Hour)
	assignmentsDue, err := a.assignmentsSvc.UpcomingDeadlines(ctx, now, until)
	if err != nil {
		return err
	}
	quizzesDue, err := a.quizzesSvc.UpcomingDeadlines(ctx, now, until)
	if err != nil {
		return err
	}
	for _, item := range assignmentsDue {
		if err := adapter.NotifyCourse(ctx, notify.Notification{
			OrgID: orgs.DefaultOrgID, Type: "deadline.reminder", Title: "Assignment due soon: " + item.Title,
			Body: "Due: " + item.DueAt, Link: "/courses/" + item.CourseID,
			DedupeKey: "deadline:assignment:" + item.ID + ":" + item.DueAt,
		}, item.CourseID, ""); err != nil {
			return fmt.Errorf("notifications: assignment reminder: %w", err)
		}
	}
	for _, item := range quizzesDue {
		if err := adapter.NotifyCourse(ctx, notify.Notification{
			OrgID: orgs.DefaultOrgID, Type: "deadline.reminder", Title: "Quiz due soon: " + item.Title,
			Body: "Due: " + item.DueAt, Link: "/courses/" + item.CourseID + "/quizzes",
			DedupeKey: "deadline:quiz:" + item.ID + ":" + item.DueAt,
		}, item.CourseID, ""); err != nil {
			return fmt.Errorf("notifications: quiz reminder: %w", err)
		}
	}
	return nil
}
