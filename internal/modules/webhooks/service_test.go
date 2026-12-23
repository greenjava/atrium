package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

func TestWebhookLifecycleAndDelivery(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	svc := NewService(db, nil)
	now := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	ctx := context.Background()
	owner := testutil.Principal("owner", "org1", authz.RoleOwner)
	student := testutil.Principal("student", "org1", authz.RoleStudent)

	var mu sync.Mutex
	var received []struct {
		event, delivery, signature string
		body                       []byte
	}
	failFirst := true
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		received = append(received, struct {
			event, delivery, signature string
			body                       []byte
		}{r.Header.Get("X-Atrium-Event"), r.Header.Get("X-Atrium-Delivery"), r.Header.Get("X-Atrium-Signature"), body})
		if failFirst {
			failFirst = false
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()

	if _, err := svc.Create(ctx, student, CreateInput{URL: receiver.URL, Events: []string{"*"}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student create: expected forbidden, got %v", err)
	}
	for _, in := range []CreateInput{
		{URL: "ftp://example.com", Events: []string{"*"}},
		{URL: receiver.URL, Events: nil},
		{URL: receiver.URL, Events: []string{"bad event"}},
	} {
		if _, err := svc.Create(ctx, owner, in); err == nil {
			t.Errorf("expected validation error for %+v", in)
		}
	}
	hook, err := svc.Create(ctx, owner, CreateInput{
		URL: receiver.URL, Description: "Events", Events: []string{"assignment.*", "course.created"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if hook.Secret == "" || !hook.Enabled || len(hook.Events) != 2 {
		t.Fatalf("unexpected webhook: %+v", hook)
	}
	list, err := svc.List(ctx, owner)
	if err != nil || len(list) != 1 || list[0].Secret != "" {
		t.Fatalf("List should hide secret: %+v err=%v", list, err)
	}
	if err := svc.HandleEvent(ctx, audit.Event{
		OrgID: "org1", ActorID: "u1", Action: "assignment.created", TargetType: "assignment", TargetID: "a1",
		Metadata: map[string]any{"title": "Lab"},
	}); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	// Non-matching event should not enqueue a delivery.
	if err := svc.HandleEvent(ctx, audit.Event{
		OrgID: "org1", ActorID: "u1", Action: "forum.created", TargetType: "forum", TargetID: "f1",
	}); err != nil {
		t.Fatal(err)
	}
	deliveries, err := svc.ListDeliveries(ctx, owner, 10)
	if err != nil || len(deliveries) != 1 || deliveries[0].Status != "pending" || deliveries[0].Event != "assignment.created" {
		t.Fatalf("unexpected deliveries: %+v err=%v", deliveries, err)
	}
	processed, err := svc.ProcessDue(ctx)
	if err != nil || processed != 1 {
		t.Fatalf("first ProcessDue: processed=%d err=%v", processed, err)
	}
	deliveries, _ = svc.ListDeliveries(ctx, owner, 10)
	if deliveries[0].Status != "retrying" || deliveries[0].Attempts != 1 || deliveries[0].LastStatus != 500 ||
		deliveries[0].LastError == "" {
		t.Fatalf("expected retrying delivery: %+v", deliveries[0])
	}
	if processed, err := svc.ProcessDue(ctx); err != nil || processed != 0 {
		t.Fatalf("delivery should be delayed: processed=%d err=%v", processed, err)
	}
	now = now.Add(2 * time.Minute)
	processed, err = svc.ProcessDue(ctx)
	if err != nil || processed != 1 {
		t.Fatalf("second ProcessDue: processed=%d err=%v", processed, err)
	}
	deliveries, _ = svc.ListDeliveries(ctx, owner, 10)
	if deliveries[0].Status != "succeeded" || deliveries[0].Attempts != 2 || deliveries[0].DeliveredAt == "" {
		t.Fatalf("expected succeeded delivery: %+v", deliveries[0])
	}
	mu.Lock()
	if len(received) != 2 || received[1].event != "assignment.created" || received[1].delivery != deliveries[0].ID {
		t.Fatalf("unexpected received deliveries: %+v", received)
	}
	body := received[1].body
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["event"] != "assignment.created" || payload["org_id"] != "org1" || payload["target_id"] != "a1" {
		t.Fatalf("unexpected payload: %s", body)
	}
	mac := hmac.New(sha256.New, []byte(hook.Secret))
	_, _ = mac.Write(body)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if received[1].signature != expectedSig {
		t.Fatalf("signature = %q want %q", received[1].signature, expectedSig)
	}
	mu.Unlock()

	disabled := false
	updated, err := svc.Update(ctx, owner, hook.ID, UpdateInput{Enabled: &disabled})
	if err != nil || updated.Enabled {
		t.Fatalf("Update: %+v err=%v", updated, err)
	}
	if err := svc.HandleEvent(ctx, audit.Event{OrgID: "org1", Action: "course.created"}); err != nil {
		t.Fatal(err)
	}
	deliveries, _ = svc.ListDeliveries(ctx, owner, 10)
	if len(deliveries) != 1 {
		t.Fatalf("disabled webhook should not enqueue: %+v", deliveries)
	}
	if err := svc.Delete(ctx, student, hook.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student delete: expected forbidden, got %v", err)
	}
	if err := svc.Delete(ctx, owner, hook.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := svc.Delete(ctx, owner, hook.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
