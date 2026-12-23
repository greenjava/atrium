package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

func silentLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func newTestService(t *testing.T) (*Service, *database.DB, *fakeClock) {
	t.Helper()
	db := testutil.DB(t, Migrations()...)
	svc := NewService(db, silentLogger())
	clock := &fakeClock{now: time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)}
	svc.now = clock.Now
	return svc, db, clock
}

func TestEnqueueRunAndRegisterValidation(t *testing.T) {
	svc, db, clock := newTestService(t)
	ctx := context.Background()

	if err := svc.Register("bad type!", func(context.Context, json.RawMessage) error { return nil }); !errors.Is(err, ErrInvalidJobType) {
		t.Fatalf("expected ErrInvalidJobType, got %v", err)
	}
	if err := svc.Register("test.echo", nil); err == nil {
		t.Fatal("expected nil handler error")
	}
	var payload map[string]string
	if err := svc.Register("test.echo", func(_ context.Context, raw json.RawMessage) error {
		return json.Unmarshal(raw, &payload)
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Register("test.echo", func(context.Context, json.RawMessage) error { return nil }); !errors.Is(err, ErrDuplicateJob) {
		t.Fatalf("expected ErrDuplicateJob, got %v", err)
	}
	if _, err := svc.Enqueue(ctx, "test.unknown", nil, time.Time{}); !errors.Is(err, ErrInvalidJobType) {
		t.Fatalf("expected ErrInvalidJobType for unknown job, got %v", err)
	}
	if _, err := svc.Enqueue(ctx, "test.echo", map[string]string{"x": "y"}, time.Time{}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	processed, err := svc.RunDue(ctx)
	if err != nil || processed != 1 {
		t.Fatalf("RunDue: processed=%d err=%v", processed, err)
	}
	if payload["x"] != "y" {
		t.Fatalf("payload = %v", payload)
	}
	var status, finished string
	if err := db.QueryRowContext(ctx, `SELECT status, finished_at FROM jobs`).Scan(&status, &finished); err != nil {
		t.Fatal(err)
	}
	if status != StatusSucceeded || finished != formatTime(clock.Now()) {
		t.Fatalf("job status=%q finished=%q", status, finished)
	}
	runs, err := svc.ListRuns(ctx, 10)
	if err != nil || len(runs) != 1 || runs[0].Status != StatusSucceeded || runs[0].JobType != "test.echo" {
		t.Fatalf("runs = %+v err=%v", runs, err)
	}
	// Future job is not executed yet.
	if _, err := svc.Enqueue(ctx, "test.echo", nil, clock.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if processed, err := svc.RunDue(ctx); err != nil || processed != 0 {
		t.Fatalf("future job should not run: processed=%d err=%v", processed, err)
	}
}

func TestRetriesFailureAndBackoff(t *testing.T) {
	svc, db, clock := newTestService(t)
	ctx := context.Background()
	if err := svc.Register("test.fail", func(context.Context, json.RawMessage) error {
		return errors.New("boom")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Enqueue(ctx, "test.fail", nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if processed, err := svc.RunDue(ctx); err != nil || processed != 1 {
		t.Fatalf("first run: %d %v", processed, err)
	}
	var status, lastError, finished string
	if err := db.QueryRowContext(ctx, `SELECT status, last_error, finished_at FROM jobs`).Scan(&status, &lastError, &finished); err != nil {
		t.Fatal(err)
	}
	if status != StatusPending || finished != "" || !strings.Contains(lastError, "boom") {
		t.Fatalf("expected pending retry, status=%q err=%q finished=%q", status, lastError, finished)
	}
	if processed, err := svc.RunDue(ctx); err != nil || processed != 0 {
		t.Fatalf("backoff should delay retry: %d %v", processed, err)
	}
	clock.Advance(2 * time.Minute)
	if processed, err := svc.RunDue(ctx); err != nil || processed != 1 {
		t.Fatalf("second run: %d %v", processed, err)
	}
	var attempts int
	if err := db.QueryRowContext(ctx, `SELECT attempts FROM jobs`).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d want 2", attempts)
	}
	// Force terminal failure on next attempt.
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET max_attempts = 2`); err != nil {
		t.Fatal(err)
	}
	clock.Advance(10 * time.Minute)
	if processed, err := svc.RunDue(ctx); err != nil || processed != 1 {
		t.Fatalf("terminal run: %d %v", processed, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT status, finished_at FROM jobs`).Scan(&status, &finished); err != nil {
		t.Fatal(err)
	}
	if status != StatusFailed || finished == "" {
		t.Fatalf("status=%q finished=%q want failed", status, finished)
	}
	runs, err := svc.ListRuns(ctx, 10)
	if err != nil || len(runs) != 3 || runs[0].Status != StatusFailed || runs[0].Error == "" {
		t.Fatalf("runs = %+v err=%v", runs, err)
	}
}

func TestSchedulesAndRecovery(t *testing.T) {
	svc, db, clock := newTestService(t)
	ctx := context.Background()
	var count int
	if err := svc.Register("test.schedule", func(context.Context, json.RawMessage) error {
		count++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Register("test.stale", func(context.Context, json.RawMessage) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureSchedule(ctx, "test.schedule", 500*time.Millisecond, true); !errors.Is(err, ErrInvalidSchedule) {
		t.Fatalf("expected ErrInvalidSchedule, got %v", err)
	}
	if err := svc.EnsureSchedule(ctx, "test.schedule", 10*time.Minute, true); err != nil {
		t.Fatal(err)
	}
	if processed, err := svc.RunDue(ctx); err != nil || processed != 0 {
		t.Fatalf("schedule should not run immediately: %d %v", processed, err)
	}
	clock.Advance(11 * time.Minute)
	if processed, err := svc.RunDue(ctx); err != nil || processed != 1 || count != 1 {
		t.Fatalf("due schedule: processed=%d count=%d err=%v", processed, count, err)
	}
	schedules, err := svc.ListSchedules(ctx)
	if err != nil || len(schedules) != 1 || !schedules[0].Enabled || schedules[0].LastRunAt == "" {
		t.Fatalf("schedules = %+v err=%v", schedules, err)
	}
	if processed, err := svc.RunDue(ctx); err != nil || processed != 0 {
		t.Fatalf("schedule ran twice: %d %v", processed, err)
	}
	if err := svc.EnsureSchedule(ctx, "test.schedule", 20*time.Minute, true); err != nil {
		t.Fatal(err)
	}
	schedules, _ = svc.ListSchedules(ctx)
	if schedules[0].IntervalSeconds != 1200 {
		t.Fatalf("interval not updated: %+v", schedules[0])
	}

	// A job left running after a crash is recovered once stale.
	staleID := "stale-job"
	oldLocked := formatTime(clock.now.Add(-time.Hour))
	if _, err := db.ExecContext(ctx, db.Rebind(
		`INSERT INTO jobs (id, type, payload, status, attempts, max_attempts, run_at, locked_at, last_error, created_at, updated_at, finished_at)
		 VALUES (?, 'test.stale', '{}', 'running', 1, 3, ?, ?, '', ?, ?, '')`),
		staleID, formatTime(clock.now), oldLocked, formatTime(clock.now), formatTime(clock.now)); err != nil {
		t.Fatal(err)
	}
	if processed, err := svc.RunDue(ctx); err != nil || processed != 1 {
		t.Fatalf("stale recovery run: %d %v", processed, err)
	}
	var status string
	if err := db.QueryRowContext(ctx, db.Rebind(`SELECT status FROM jobs WHERE id = ?`), staleID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != StatusSucceeded {
		t.Fatalf("stale job status = %q", status)
	}
}

func TestPanicRecoveryAndPruneRuns(t *testing.T) {
	svc, db, clock := newTestService(t)
	ctx := context.Background()
	if err := svc.Register("test.panic", func(context.Context, json.RawMessage) error {
		panic("kaboom")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Enqueue(ctx, "test.panic", nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET max_attempts = 1`); err != nil {
		t.Fatal(err)
	}
	if processed, err := svc.RunDue(ctx); err != nil || processed != 1 {
		t.Fatalf("panic job: %d %v", processed, err)
	}
	var lastError string
	if err := db.QueryRowContext(ctx, `SELECT last_error FROM jobs`).Scan(&lastError); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastError, "panic: kaboom") {
		t.Fatalf("last_error = %q", lastError)
	}
	clock.Advance(2 * time.Hour)
	deleted, err := svc.PruneRuns(ctx, time.Hour)
	if err != nil || deleted != 1 {
		t.Fatalf("PruneRuns: deleted=%d err=%v", deleted, err)
	}
	if _, err := svc.PruneRuns(ctx, 0); !errors.Is(err, ErrInvalidSchedule) {
		t.Fatalf("expected invalid retention error, got %v", err)
	}
}
