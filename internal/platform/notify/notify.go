// Package notify defines the cross-module notification contract.
package notify

import "context"

// Notification is a user-facing notification payload.
type Notification struct {
	OrgID     string
	Type      string
	Title     string
	Body      string
	Link      string
	DedupeKey string
}

// Notifier delivers notifications to explicit users or all course members.
type Notifier interface {
	Notify(ctx context.Context, notification Notification, userIDs ...string) error
	NotifyCourse(ctx context.Context, notification Notification, courseID, excludeUserID string) error
}

// NopNotifier discards notifications; useful in unit tests.
type NopNotifier struct{}

// Notify implements Notifier.
func (NopNotifier) Notify(context.Context, Notification, ...string) error { return nil }

// NotifyCourse implements Notifier.
func (NopNotifier) NotifyCourse(context.Context, Notification, string, string) error { return nil }
