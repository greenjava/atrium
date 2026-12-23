// Package jobs implements persistent background jobs and recurring schedules.
package jobs

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

const (
	jobTimeout     = 2 * time.Minute
	maxJobsPerRun  = 100
	maxPayloadSize = 64 << 10
	maxErrorLength = 2000
)

var jobTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

// Status values for jobs and runs.
const (
	StatusPending   = "pending"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
)

// Sentinel errors.
var (
	ErrInvalidJobType  = errors.New("jobs: invalid job type")
	ErrDuplicateJob    = errors.New("jobs: job type already registered")
	ErrInvalidPayload  = errors.New("jobs: invalid payload")
	ErrInvalidSchedule = errors.New("jobs: invalid schedule")
)

// Handler executes a job payload.
type JobHandler func(ctx context.Context, payload json.RawMessage) error

// Job is a queued job row.
type Job struct {
	ID          string
	Type        string
	Payload     json.RawMessage
	Status      string
	Attempts    int
	MaxAttempts int
	RunAt       string
	LockedAt    string
	LastError   string
	CreatedAt   string
	UpdatedAt   string
	FinishedAt  string
}

// Schedule describes a recurring job.
type Schedule struct {
	ID              string `json:"id"`
	Type            string `json:"type"`
	IntervalSeconds int64  `json:"interval_seconds"`
	Enabled         bool   `json:"enabled"`
	NextRunAt       string `json:"next_run_at"`
	LastRunAt       string `json:"last_run_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// Run records one execution attempt.
type Run struct {
	ID         string `json:"id"`
	JobType    string `json:"job_type"`
	Status     string `json:"status"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
	Error      string `json:"error,omitempty"`
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:          "jobs",
		Version:     "0.1.0",
		Description: "Persistent background jobs and recurring schedules",
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	raw, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("jobs: read migration 0001: %v", err))
	}
	return []database.Migration{{
		Module: "jobs", Version: 1, Name: "init", SQL: string(raw),
	}}
}

// Service enqueues, schedules and executes jobs.
type Service struct {
	db       *database.DB
	logger   *slog.Logger
	now      func() time.Time
	timeout  time.Duration
	runMu    sync.Mutex
	handlers map[string]JobHandler
	mu       sync.RWMutex
}

// NewService returns a jobs service.
func NewService(db *database.DB, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		db:       db,
		logger:   logger,
		now:      time.Now,
		timeout:  jobTimeout,
		handlers: map[string]JobHandler{},
	}
}

// Register binds a handler to a job type.
func (s *Service) Register(jobType string, handler JobHandler) error {
	if !jobTypePattern.MatchString(jobType) {
		return fmt.Errorf("%w: %q", ErrInvalidJobType, jobType)
	}
	if handler == nil {
		return errors.New("jobs: handler must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.handlers[jobType]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateJob, jobType)
	}
	s.handlers[jobType] = handler
	return nil
}

func (s *Service) handler(jobType string) (JobHandler, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.handlers[jobType]
	return h, ok
}

// Enqueue inserts a one-shot job due at runAt (immediately when zero).
func (s *Service) Enqueue(ctx context.Context, jobType string, payload any, runAt time.Time) (Job, error) {
	if !jobTypePattern.MatchString(jobType) {
		return Job{}, fmt.Errorf("%w: %q", ErrInvalidJobType, jobType)
	}
	if _, ok := s.handler(jobType); !ok {
		return Job{}, fmt.Errorf("%w: no handler for %q", ErrInvalidJobType, jobType)
	}
	raw := []byte("{}")
	if payload != nil {
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			return Job{}, fmt.Errorf("%w: %w", ErrInvalidPayload, err)
		}
	}
	if len(raw) > maxPayloadSize {
		return Job{}, fmt.Errorf("%w: payload exceeds %d bytes", ErrInvalidPayload, maxPayloadSize)
	}
	now := s.now().UTC()
	if runAt.IsZero() {
		runAt = now
	}
	return s.insertJob(ctx, jobType, string(raw), runAt.UTC(), 3, now)
}

func (s *Service) insertJob(ctx context.Context, jobType, payload string, runAt time.Time, maxAttempts int, now time.Time) (Job, error) {
	job := Job{
		ID:          idgen.New(),
		Type:        jobType,
		Payload:     json.RawMessage(payload),
		Status:      StatusPending,
		MaxAttempts: maxAttempts,
		RunAt:       formatTime(runAt),
		CreatedAt:   formatTime(now),
		UpdatedAt:   formatTime(now),
	}
	_, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO jobs (id, type, payload, status, attempts, max_attempts, run_at, locked_at, last_error, created_at, updated_at, finished_at)
		 VALUES (?, ?, ?, ?, 0, ?, ?, '', '', ?, ?, '')`),
		job.ID, job.Type, string(job.Payload), job.Status, job.MaxAttempts, job.RunAt, job.CreatedAt, job.UpdatedAt)
	if err != nil {
		return Job{}, fmt.Errorf("jobs: insert job: %w", err)
	}
	return job, nil
}

// EnsureSchedule creates or updates a recurring schedule. New schedules first
// run after one full interval.
func (s *Service) EnsureSchedule(ctx context.Context, jobType string, interval time.Duration, enabled bool) error {
	if !jobTypePattern.MatchString(jobType) {
		return fmt.Errorf("%w: %q", ErrInvalidJobType, jobType)
	}
	if interval < time.Second {
		return fmt.Errorf("%w: interval must be at least one second", ErrInvalidSchedule)
	}
	if _, ok := s.handler(jobType); !ok {
		return fmt.Errorf("%w: no handler for %q", ErrInvalidJobType, jobType)
	}
	now := s.now().UTC()
	seconds := int64(interval / time.Second)
	var id, existingNext string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, next_run_at FROM scheduled_jobs WHERE type = ?`), jobType).Scan(&id, &existingNext)
	if database.IsNoRows(err) {
		_, err = s.db.ExecContext(ctx, s.db.Rebind(
			`INSERT INTO scheduled_jobs (id, type, interval_seconds, enabled, next_run_at, last_run_at, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, '', ?, ?)`),
			idgen.New(), jobType, seconds, boolInt(enabled), formatTime(now.Add(interval)), formatTime(now), formatTime(now))
		if err != nil {
			return fmt.Errorf("jobs: insert schedule: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("jobs: lookup schedule: %w", err)
	}
	next := existingNext
	if parsed, parseErr := time.Parse(time.RFC3339Nano, existingNext); parseErr != nil || !parsed.After(now) {
		if enabled {
			next = formatTime(now.Add(interval))
		}
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`UPDATE scheduled_jobs SET interval_seconds = ?, enabled = ?, next_run_at = ?, updated_at = ? WHERE id = ?`),
		seconds, boolInt(enabled), next, formatTime(now), id)
	if err != nil {
		return fmt.Errorf("jobs: update schedule: %w", err)
	}
	return nil
}

// RunDue executes due schedules and pending jobs synchronously. It returns the
// number of job executions attempted.
func (s *Service) RunDue(ctx context.Context) (int, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	now := s.now().UTC()
	if err := s.recoverStale(ctx, now); err != nil {
		return 0, err
	}
	if err := s.enqueueDueSchedules(ctx, now); err != nil {
		return 0, err
	}
	processed := 0
	for processed < maxJobsPerRun {
		job, ok, err := s.claimNext(ctx, now)
		if err != nil {
			return processed, err
		}
		if !ok {
			break
		}
		if err := s.execute(ctx, job); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

func (s *Service) recoverStale(ctx context.Context, now time.Time) error {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, locked_at FROM jobs WHERE status = ?`), StatusRunning)
	if err != nil {
		return fmt.Errorf("jobs: list running jobs: %w", err)
	}
	type staleCandidate struct {
		id       string
		lockedAt time.Time
	}
	var candidates []staleCandidate
	for rows.Next() {
		var id, lockedRaw string
		if err := rows.Scan(&id, &lockedRaw); err != nil {
			_ = rows.Close()
			return fmt.Errorf("jobs: scan running job: %w", err)
		}
		lockedAt, err := time.Parse(time.RFC3339Nano, lockedRaw)
		if err == nil {
			candidates = append(candidates, staleCandidate{id: id, lockedAt: lockedAt})
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("jobs: close running jobs: %w", err)
	}
	staleAfter := s.timeout * 2
	for _, c := range candidates {
		if now.Sub(c.lockedAt) < staleAfter {
			continue
		}
		if _, err := s.db.ExecContext(ctx, s.db.Rebind(
			`UPDATE jobs SET status = ?, locked_at = '', run_at = ?, last_error = ?, updated_at = ? WHERE id = ? AND status = ?`),
			StatusPending, formatTime(now), "recovered after interrupted run", formatTime(now), c.id, StatusRunning); err != nil {
			return fmt.Errorf("jobs: recover stale job: %w", err)
		}
	}
	return nil
}

type scheduleRow struct {
	id       string
	jobType  string
	interval int64
	nextRaw  string
}

func (s *Service) enqueueDueSchedules(ctx context.Context, now time.Time) error {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, type, interval_seconds, next_run_at FROM scheduled_jobs WHERE enabled = 1`))
	if err != nil {
		return fmt.Errorf("jobs: list schedules: %w", err)
	}
	var schedules []scheduleRow
	for rows.Next() {
		var row scheduleRow
		if err := rows.Scan(&row.id, &row.jobType, &row.interval, &row.nextRaw); err != nil {
			_ = rows.Close()
			return fmt.Errorf("jobs: scan schedule: %w", err)
		}
		schedules = append(schedules, row)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("jobs: close schedules: %w", err)
	}
	for _, row := range schedules {
		nextAt, err := time.Parse(time.RFC3339Nano, row.nextRaw)
		if err != nil || now.Before(nextAt) {
			continue
		}
		advanced := now.Add(time.Duration(row.interval) * time.Second)
		res, err := s.db.ExecContext(ctx, s.db.Rebind(
			`UPDATE scheduled_jobs SET next_run_at = ?, last_run_at = ?, updated_at = ?
			 WHERE id = ? AND next_run_at = ? AND enabled = 1`),
			formatTime(advanced), formatTime(now), formatTime(now), row.id, row.nextRaw)
		if err != nil {
			return fmt.Errorf("jobs: advance schedule %s: %w", row.jobType, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		if _, err := s.insertJob(ctx, row.jobType, "{}", now, 3, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) claimNext(ctx context.Context, now time.Time) (Job, bool, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, type, payload, attempts, max_attempts, run_at FROM jobs WHERE status = ? ORDER BY run_at ASC, created_at ASC`),
		StatusPending)
	if err != nil {
		return Job{}, false, fmt.Errorf("jobs: list pending jobs: %w", err)
	}
	var candidate *Job
	for rows.Next() {
		var job Job
		var payload string
		if err := rows.Scan(&job.ID, &job.Type, &payload, &job.Attempts, &job.MaxAttempts, &job.RunAt); err != nil {
			_ = rows.Close()
			return Job{}, false, fmt.Errorf("jobs: scan pending job: %w", err)
		}
		job.Payload = json.RawMessage(payload)
		runAt, err := time.Parse(time.RFC3339Nano, job.RunAt)
		if err != nil || now.Before(runAt) {
			continue
		}
		candidate = &job
		break
	}
	if err := rows.Close(); err != nil {
		return Job{}, false, fmt.Errorf("jobs: close pending jobs: %w", err)
	}
	if candidate == nil {
		return Job{}, false, nil
	}
	nowText := formatTime(now)
	res, err := s.db.ExecContext(ctx, s.db.Rebind(
		`UPDATE jobs SET status = ?, attempts = attempts + 1, locked_at = ?, updated_at = ?
		 WHERE id = ? AND status = ?`),
		StatusRunning, nowText, nowText, candidate.ID, StatusPending)
	if err != nil {
		return Job{}, false, fmt.Errorf("jobs: claim job: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Job{}, false, nil
	}
	candidate.Status = StatusRunning
	candidate.Attempts++
	candidate.LockedAt = nowText
	return *candidate, true, nil
}

func (s *Service) execute(ctx context.Context, job Job) error {
	handler, ok := s.handler(job.Type)
	if !ok {
		handler = func(context.Context, json.RawMessage) error {
			return fmt.Errorf("no handler registered for %q", job.Type)
		}
	}
	started := s.now().UTC()
	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	err := callHandler(runCtx, handler, job.Payload)
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)
	cancel()
	finished := s.now().UTC()
	updateCtx, updateCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer updateCancel()
	if ctx.Err() != nil && !timedOut {
		// Shutdown interrupted the job; make it runnable again without burning an attempt.
		if _, dbErr := s.db.ExecContext(updateCtx, s.db.Rebind(
			`UPDATE jobs SET status = ?, attempts = ?, locked_at = '', run_at = ?, last_error = ?, updated_at = ? WHERE id = ?`),
			StatusPending, job.Attempts-1, formatTime(s.now().UTC()), "interrupted by shutdown", formatTime(finished), job.ID); dbErr != nil {
			return fmt.Errorf("jobs: release interrupted job: %w", dbErr)
		}
		return nil
	}
	runStatus := StatusSucceeded
	errorText := ""
	if err != nil {
		runStatus = StatusFailed
		errorText = truncate(err.Error(), maxErrorLength)
	}
	if _, dbErr := s.db.ExecContext(updateCtx, s.db.Rebind(
		`INSERT INTO job_runs (id, job_type, status, started_at, finished_at, error) VALUES (?, ?, ?, ?, ?, ?)`),
		idgen.New(), job.Type, runStatus, formatTime(started), formatTime(finished), errorText); dbErr != nil {
		return fmt.Errorf("jobs: record job run: %w", dbErr)
	}
	if err == nil {
		return s.finishJob(updateCtx, job.ID, StatusSucceeded, "", finished, finished)
	}
	if job.Attempts >= job.MaxAttempts {
		return s.finishJob(updateCtx, job.ID, StatusFailed, errorText, finished, finished)
	}
	return s.finishJob(updateCtx, job.ID, StatusPending, errorText, finished.Add(backoff(job.Attempts)), time.Time{})
}

func (s *Service) finishJob(ctx context.Context, jobID, status, lastError string, runAt, finishedAt time.Time) error {
	finishedText := ""
	if !finishedAt.IsZero() {
		finishedText = formatTime(finishedAt)
	}
	_, err := s.db.ExecContext(ctx, s.db.Rebind(
		`UPDATE jobs SET status = ?, locked_at = '', run_at = ?, last_error = ?, updated_at = ?, finished_at = ? WHERE id = ?`),
		status, formatTime(runAt), lastError, formatTime(s.now().UTC()), finishedText, jobID)
	if err != nil {
		return fmt.Errorf("jobs: update job: %w", err)
	}
	return nil
}

func callHandler(ctx context.Context, handler JobHandler, payload json.RawMessage) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return handler(ctx, payload)
}

func backoff(attempt int) time.Duration {
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 6 {
		shift = 6
	}
	return time.Duration(1<<shift) * time.Minute
}

// ListSchedules returns all recurring schedules ordered by type.
func (s *Service) ListSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, type, interval_seconds, enabled, next_run_at, last_run_at, created_at, updated_at
		 FROM scheduled_jobs ORDER BY type`))
	if err != nil {
		return nil, fmt.Errorf("jobs: list schedules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Schedule, 0)
	for rows.Next() {
		var item Schedule
		var enabled int
		if err := rows.Scan(&item.ID, &item.Type, &item.IntervalSeconds, &enabled,
			&item.NextRunAt, &item.LastRunAt, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("jobs: scan schedule: %w", err)
		}
		item.Enabled = enabled != 0
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobs: iterate schedules: %w", err)
	}
	return out, nil
}

// ListRuns returns recent job runs ordered newest first.
func (s *Service) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, job_type, status, started_at, finished_at, error
		 FROM job_runs ORDER BY finished_at DESC, id DESC LIMIT ?`), limit)
	if err != nil {
		return nil, fmt.Errorf("jobs: list runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Run, 0)
	for rows.Next() {
		var run Run
		if err := rows.Scan(&run.ID, &run.JobType, &run.Status, &run.StartedAt, &run.FinishedAt, &run.Error); err != nil {
			return nil, fmt.Errorf("jobs: scan run: %w", err)
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobs: iterate runs: %w", err)
	}
	return out, nil
}

// PruneRuns deletes job runs older than olderThan.
func (s *Service) PruneRuns(ctx context.Context, olderThan time.Duration) (int64, error) {
	if olderThan <= 0 {
		return 0, fmt.Errorf("%w: retention must be positive", ErrInvalidSchedule)
	}
	cutoff := s.now().UTC().Add(-olderThan).Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM job_runs WHERE finished_at < ?`), cutoff)
	if err != nil {
		return 0, fmt.Errorf("jobs: prune runs: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// Start launches a background worker ticking at interval. The returned stop
// function cancels and waits for the worker.
func (s *Service) Start(ctx context.Context, interval time.Duration) func() {
	if interval <= 0 {
		return func() {}
	}
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-ticker.C:
				runCtx, runCancel := context.WithTimeout(workerCtx, 10*time.Minute)
				processed, err := s.RunDue(runCtx)
				runCancel()
				if err != nil && workerCtx.Err() == nil {
					s.logger.Warn("job worker tick failed", "error", err)
				} else if processed > 0 {
					s.logger.Debug("jobs processed", "count", processed)
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max]
}
