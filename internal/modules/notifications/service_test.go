package notifications

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/mailer"
	"github.com/jwaechter/atrium/internal/platform/notify"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type fakeUsers map[string]directory.UserRef

func (f fakeUsers) FindByEmail(context.Context, string) (directory.UserRef, error) {
	return directory.UserRef{}, directory.ErrUserNotFound
}

func (f fakeUsers) ByIDs(_ context.Context, ids []string) (map[string]directory.UserRef, error) {
	out := map[string]directory.UserRef{}
	for _, id := range ids {
		if user, ok := f[id]; ok {
			out[id] = user
		}
	}
	return out, nil
}

type fakeMailer struct{ messages []mailer.Message }

func (m *fakeMailer) Send(_ context.Context, msg mailer.Message) error {
	m.messages = append(m.messages, msg)
	return nil
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func TestNotifyListReadAndPreferences(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	users := fakeUsers{
		"u1": {ID: "u1", Email: "u1@example.com", DisplayName: "User One"},
		"u2": {ID: "u2", Email: "u2@example.com", DisplayName: "User Two"},
	}
	mail := &fakeMailer{}
	rec := &captureAudit{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewService(db, users, mail, rec, logger)
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	ctx := context.Background()
	u1 := testutil.Principal("u1", "org1", authz.RoleStudent)
	u2 := testutil.Principal("u2", "org1", authz.RoleStudent)

	if err := svc.Notify(ctx, notify.Notification{Type: "", Title: "No"}, "u1"); err == nil {
		t.Fatal("expected validation error")
	}
	n := notify.Notification{
		OrgID: "org1", Type: "assignment.created", Title: "New assignment",
		Body: "Due tomorrow", Link: "/courses/c1", DedupeKey: "key-1",
	}
	if err := svc.Notify(ctx, n, "u1", "u1", "missing"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	// Deduplicated notification should not be created or emailed again.
	if err := svc.Notify(ctx, n, "u1"); err != nil {
		t.Fatalf("Notify dedupe: %v", err)
	}
	if len(mail.messages) != 1 || mail.messages[0].To != "u1@example.com" || mail.messages[0].Subject != "New assignment" {
		t.Fatalf("unexpected emails: %+v", mail.messages)
	}
	items, unread, err := svc.List(ctx, u1, 10)
	if err != nil || unread != 1 || len(items) != 1 || items[0].ReadAt != "" || items[0].Link != "/courses/c1" {
		t.Fatalf("List: items=%+v unread=%d err=%v", items, unread, err)
	}
	if other, unread, err := svc.List(ctx, u2, 10); err != nil || unread != 0 || len(other) != 0 {
		t.Fatalf("u2 should have no notifications: %+v %d %v", other, unread, err)
	}
	if err := svc.MarkRead(ctx, u2, items[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user mark read: expected ErrNotFound, got %v", err)
	}
	if err := svc.MarkRead(ctx, u1, items[0].ID); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if count, err := svc.UnreadCount(ctx, u1); err != nil || count != 0 {
		t.Fatalf("UnreadCount: %d %v", count, err)
	}
	if err := svc.Notify(ctx, notify.Notification{OrgID: "org1", Type: "quiz.created", Title: "Quiz"}, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Notify(ctx, notify.Notification{OrgID: "org1", Type: "quiz.created", Title: "Quiz 2"}, "u1"); err != nil {
		t.Fatal(err)
	}
	if count, err := svc.MarkAllRead(ctx, u1); err != nil || count != 2 {
		t.Fatalf("MarkAllRead: count=%d err=%v", count, err)
	}
	items, unread, _ = svc.List(ctx, u1, 10)
	if unread != 0 || len(items) != 3 {
		t.Fatalf("after read all: %+v unread=%d", items, unread)
	}
	if err := svc.Delete(ctx, u1, items[0].ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := svc.Delete(ctx, u1, items[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Disabling email preferences stops new emails but keeps in-app rows.
	prefs, err := svc.UpdatePreferences(ctx, u1, Preferences{EmailEnabled: false})
	if err != nil || prefs.EmailEnabled {
		t.Fatalf("UpdatePreferences: %+v err=%v", prefs, err)
	}
	got, err := svc.GetPreferences(ctx, u1)
	if err != nil || got.EmailEnabled {
		t.Fatalf("GetPreferences: %+v err=%v", got, err)
	}
	mailCount := len(mail.messages)
	if err := svc.Notify(ctx, notify.Notification{OrgID: "org1", Type: "quiz.created", Title: "Quiz 3"}, "u1"); err != nil {
		t.Fatal(err)
	}
	if len(mail.messages) != mailCount {
		t.Fatalf("email should be skipped when disabled: %+v", mail.messages)
	}
	if len(rec.events) == 0 || rec.events[0].Action != "notification.preferences.updated" {
		t.Fatalf("expected audit event: %+v", rec.events)
	}
	// Default preferences enable email for new users.
	if def, err := svc.GetPreferences(ctx, u2); err != nil || !def.EmailEnabled {
		t.Fatalf("default preferences: %+v err=%v", def, err)
	}
}
