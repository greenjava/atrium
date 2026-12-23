// Package webhooks delivers signed HTTP callbacks for domain events.
package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

const (
	maxAttempts    = 5
	requestTimeout = 10 * time.Second
	deliveryBatch  = 50
)

// Sentinel errors.
var (
	ErrForbidden = errors.New("webhooks: forbidden")
	ErrNotFound  = errors.New("webhooks: not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "webhooks: validation failed" }

// Webhook is an event subscription.
type Webhook struct {
	ID          string   `json:"id"`
	OrgID       string   `json:"org_id"`
	URL         string   `json:"url"`
	Secret      string   `json:"secret,omitempty"`
	Events      []string `json:"events"`
	Description string   `json:"description"`
	Enabled     bool     `json:"enabled"`
	CreatedBy   string   `json:"created_by"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// CreateInput creates a webhook subscription.
type CreateInput struct {
	URL         string   `json:"url"`
	Description string   `json:"description"`
	Events      []string `json:"events"`
	Enabled     *bool    `json:"enabled"`
}

// UpdateInput updates a webhook subscription.
type UpdateInput struct {
	URL         *string   `json:"url"`
	Description *string   `json:"description"`
	Events      *[]string `json:"events"`
	Enabled     *bool     `json:"enabled"`
}

// Delivery is a webhook delivery attempt record.
type Delivery struct {
	ID          string `json:"id"`
	WebhookID   string `json:"webhook_id"`
	Event       string `json:"event"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	LastStatus  int    `json:"last_status"`
	LastError   string `json:"last_error,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	DeliveredAt string `json:"delivered_at,omitempty"`
}

type eventEnvelope struct {
	ID         string         `json:"id"`
	Event      string         `json:"event"`
	OrgID      string         `json:"org_id"`
	ActorID    string         `json:"actor_id"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Data       map[string]any `json:"data,omitempty"`
	OccurredAt string         `json:"occurred_at"`
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

var eventPattern = regexp.MustCompile(`^(\*|[a-z][a-z0-9_]*(\.[a-z0-9_]+)*(\.\*)?)$`)

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "webhooks",
		Version:      "0.1.0",
		Description:  "Signed HTTP webhooks with retries and delivery log",
		Dependencies: []string{"identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	raw, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("webhooks: read migration 0001: %v", err))
	}
	return []database.Migration{{Module: "webhooks", Version: 1, Name: "init", SQL: string(raw)}}
}

// Service manages webhook subscriptions and deliveries.
type Service struct {
	db     *database.DB
	audit  audit.Recorder
	client *http.Client
	now    func() time.Time
	mu     sync.Mutex
}

// NewService returns a webhooks service.
func NewService(db *database.DB, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{
		db: db, audit: recorder,
		client: &http.Client{Timeout: requestTimeout},
		now:    time.Now,
	}
}

func (s *Service) requireOwner(p auth.Principal) error {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return ErrForbidden
	}
	return nil
}

// List returns webhook subscriptions for the caller organization.
func (s *Service) List(ctx context.Context, p auth.Principal) ([]Webhook, error) {
	if err := s.requireOwner(p); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, org_id, url, events, description, enabled, created_by, created_at, updated_at
		 FROM webhooks WHERE org_id = ? ORDER BY created_at DESC, id DESC`), p.OrgID)
	if err != nil {
		return nil, fmt.Errorf("webhooks: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Webhook, 0)
	for rows.Next() {
		var w Webhook
		var eventsRaw string
		var enabled int
		if err := rows.Scan(&w.ID, &w.OrgID, &w.URL, &eventsRaw, &w.Description, &enabled,
			&w.CreatedBy, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, fmt.Errorf("webhooks: scan: %w", err)
		}
		w.Enabled = enabled != 0
		_ = json.Unmarshal([]byte(eventsRaw), &w.Events)
		if w.Events == nil {
			w.Events = []string{}
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("webhooks: iterate: %w", err)
	}
	return out, nil
}

// Create registers a webhook subscription and returns its signing secret.
func (s *Service) Create(ctx context.Context, p auth.Principal, in CreateInput) (Webhook, error) {
	if err := s.requireOwner(p); err != nil {
		return Webhook{}, err
	}
	clean, fields := validateInput(in.URL, in.Description, in.Events)
	if len(fields) > 0 {
		return Webhook{}, &ValidationError{Fields: fields}
	}
	secret, err := idgen.Token(32)
	if err != nil {
		return Webhook{}, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	eventsRaw, err := json.Marshal(clean.Events)
	if err != nil {
		return Webhook{}, err
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	w := Webhook{
		ID: idgen.New(), OrgID: p.OrgID, URL: clean.URL, Secret: secret, Events: clean.Events,
		Description: clean.Description, Enabled: enabled, CreatedBy: p.UserID,
		CreatedAt: now, UpdatedAt: now,
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO webhooks (id, org_id, url, secret, events, description, enabled, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		w.ID, w.OrgID, w.URL, w.Secret, string(eventsRaw), w.Description, boolInt(w.Enabled),
		w.CreatedBy, w.CreatedAt, w.UpdatedAt)
	if err != nil {
		return Webhook{}, fmt.Errorf("webhooks: insert: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "webhook.created",
		TargetType: "webhook", TargetID: w.ID,
		Metadata: map[string]any{"url": w.URL, "events": w.Events},
	})
	return w, nil
}

// Update modifies an existing webhook subscription.
func (s *Service) Update(ctx context.Context, p auth.Principal, id string, in UpdateInput) (Webhook, error) {
	if err := s.requireOwner(p); err != nil {
		return Webhook{}, err
	}
	current, err := s.load(ctx, p.OrgID, id)
	if err != nil {
		return Webhook{}, err
	}
	rawURL, description, events := current.URL, current.Description, current.Events
	if in.URL != nil {
		rawURL = *in.URL
	}
	if in.Description != nil {
		description = *in.Description
	}
	if in.Events != nil {
		events = *in.Events
	}
	clean, fields := validateInput(rawURL, description, events)
	if len(fields) > 0 {
		return Webhook{}, &ValidationError{Fields: fields}
	}
	enabled := current.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	eventsRaw, _ := json.Marshal(clean.Events)
	now := s.now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`UPDATE webhooks SET url = ?, events = ?, description = ?, enabled = ?, updated_at = ? WHERE id = ? AND org_id = ?`),
		clean.URL, string(eventsRaw), clean.Description, boolInt(enabled), now, id, p.OrgID)
	if err != nil {
		return Webhook{}, fmt.Errorf("webhooks: update: %w", err)
	}
	current.URL, current.Events, current.Description, current.Enabled, current.UpdatedAt =
		clean.URL, clean.Events, clean.Description, enabled, now
	current.Secret = ""
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "webhook.updated",
		TargetType: "webhook", TargetID: id,
		Metadata: map[string]any{"url": current.URL, "enabled": current.Enabled},
	})
	return current, nil
}

// Delete removes a webhook subscription (deliveries cascade).
func (s *Service) Delete(ctx context.Context, p auth.Principal, id string) error {
	if err := s.requireOwner(p); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM webhooks WHERE id = ? AND org_id = ?`), id, p.OrgID)
	if err != nil {
		return fmt.Errorf("webhooks: delete: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "webhook.deleted",
		TargetType: "webhook", TargetID: id,
	})
	return nil
}

// ListDeliveries returns recent delivery records for the caller organization.
func (s *Service) ListDeliveries(ctx context.Context, p auth.Principal, limit int) ([]Delivery, error) {
	if err := s.requireOwner(p); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, webhook_id, event, status, attempts, last_status, last_error, created_at, updated_at, delivered_at
		 FROM webhook_deliveries WHERE org_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`), p.OrgID, limit)
	if err != nil {
		return nil, fmt.Errorf("webhooks: list deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Delivery, 0)
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.WebhookID, &d.Event, &d.Status, &d.Attempts, &d.LastStatus,
			&d.LastError, &d.CreatedAt, &d.UpdatedAt, &d.DeliveredAt); err != nil {
			return nil, fmt.Errorf("webhooks: scan delivery: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("webhooks: iterate deliveries: %w", err)
	}
	return out, nil
}

func (s *Service) load(ctx context.Context, orgID, id string) (Webhook, error) {
	var w Webhook
	var eventsRaw string
	var enabled int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, org_id, url, secret, events, description, enabled, created_by, created_at, updated_at
		 FROM webhooks WHERE id = ? AND org_id = ?`), id, orgID).
		Scan(&w.ID, &w.OrgID, &w.URL, &w.Secret, &eventsRaw, &w.Description, &enabled,
			&w.CreatedBy, &w.CreatedAt, &w.UpdatedAt)
	if database.IsNoRows(err) {
		return Webhook{}, ErrNotFound
	}
	if err != nil {
		return Webhook{}, fmt.Errorf("webhooks: load: %w", err)
	}
	w.Enabled = enabled != 0
	_ = json.Unmarshal([]byte(eventsRaw), &w.Events)
	return w, nil
}

func validateInput(rawURL, description string, events []string) (CreateInput, map[string]string) {
	fields := map[string]string{}
	rawURL = strings.TrimSpace(rawURL)
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || len(rawURL) > 500 {
		fields["url"] = "must be an http(s) URL of at most 500 characters"
	}
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > 500 {
		fields["description"] = "must be at most 500 characters"
	}
	cleanEvents := make([]string, 0, len(events))
	seen := map[string]bool{}
	for _, event := range events {
		event = strings.TrimSpace(event)
		if !eventPattern.MatchString(event) {
			fields["events"] = "contains an invalid event pattern"
			continue
		}
		if !seen[event] {
			seen[event] = true
			cleanEvents = append(cleanEvents, event)
		}
	}
	if len(cleanEvents) == 0 || len(cleanEvents) > 50 {
		fields["events"] = "must contain between 1 and 50 event patterns"
	}
	return CreateInput{URL: rawURL, Description: description, Events: cleanEvents}, fields
}

func eventMatches(patterns []string, action string) bool {
	for _, pattern := range patterns {
		if pattern == "*" || pattern == action {
			return true
		}
		if strings.HasSuffix(pattern, ".*") && strings.HasPrefix(action, strings.TrimSuffix(pattern, "*")) {
			return true
		}
	}
	return false
}

// HandleEvent enqueues deliveries for active webhooks subscribed to an event.
func (s *Service) HandleEvent(ctx context.Context, event audit.Event) error {
	if strings.TrimSpace(event.OrgID) == "" || strings.TrimSpace(event.Action) == "" {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, url, secret, events FROM webhooks WHERE org_id = ? AND enabled = 1`), event.OrgID)
	if err != nil {
		return fmt.Errorf("webhooks: list matching webhooks: %w", err)
	}
	type subscriber struct {
		id     string
		secret string
	}
	var targets []subscriber
	for rows.Next() {
		var id, rawURL, secret, eventsRaw string
		if err := rows.Scan(&id, &rawURL, &secret, &eventsRaw); err != nil {
			_ = rows.Close()
			return fmt.Errorf("webhooks: scan subscriber: %w", err)
		}
		_ = rawURL
		var patterns []string
		_ = json.Unmarshal([]byte(eventsRaw), &patterns)
		if eventMatches(patterns, event.Action) {
			targets = append(targets, subscriber{id: id, secret: secret})
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("webhooks: close subscribers: %w", err)
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	for _, target := range targets {
		deliveryID := idgen.New()
		payload, err := json.Marshal(eventEnvelope{
			ID: deliveryID, Event: event.Action, OrgID: event.OrgID, ActorID: event.ActorID,
			TargetType: event.TargetType, TargetID: event.TargetID, Data: event.Metadata, OccurredAt: now,
		})
		if err != nil {
			return fmt.Errorf("webhooks: encode payload: %w", err)
		}
		_, err = s.db.ExecContext(ctx, s.db.Rebind(
			`INSERT INTO webhook_deliveries
			 (id, webhook_id, org_id, event, payload, status, attempts, next_attempt_at, last_status, last_error, created_at, updated_at, delivered_at)
			 VALUES (?, ?, ?, ?, ?, 'pending', 0, ?, 0, '', ?, ?, '')`),
			deliveryID, target.id, event.OrgID, event.Action, string(payload), now, now, now)
		if err != nil {
			return fmt.Errorf("webhooks: insert delivery: %w", err)
		}
	}
	return nil
}

// ProcessDue delivers pending/retrying webhooks that are due.
func (s *Service) ProcessDue(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT d.id, d.webhook_id, d.event, d.payload, d.attempts, d.next_attempt_at, w.url, w.secret
		 FROM webhook_deliveries d
		 JOIN webhooks w ON w.id = d.webhook_id
		 WHERE d.status IN ('pending', 'retrying')
		 ORDER BY d.created_at, d.id LIMIT ?`), deliveryBatch)
	if err != nil {
		return 0, fmt.Errorf("webhooks: list due deliveries: %w", err)
	}
	type candidate struct {
		id, webhookID, event, payload, url, secret string
		attempts                                   int
		nextAttemptAt                              time.Time
	}
	var due []candidate
	for rows.Next() {
		var c candidate
		var nextRaw string
		if err := rows.Scan(&c.id, &c.webhookID, &c.event, &c.payload, &c.attempts, &nextRaw, &c.url, &c.secret); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("webhooks: scan due delivery: %w", err)
		}
		nextAt, parseErr := time.Parse(time.RFC3339Nano, nextRaw)
		if parseErr != nil {
			nextAt = now
		}
		c.nextAttemptAt = nextAt
		if now.Before(nextAt) {
			continue
		}
		due = append(due, c)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("webhooks: close due deliveries: %w", err)
	}
	processed := 0
	for _, c := range due {
		processed++
		statusCode, err := s.send(ctx, c.url, c.secret, c.id, c.event, []byte(c.payload))
		attempts := c.attempts + 1
		nowText := now.Format(time.RFC3339Nano)
		if err == nil {
			_, dbErr := s.db.ExecContext(ctx, s.db.Rebind(
				`UPDATE webhook_deliveries SET status = 'succeeded', attempts = ?, last_status = ?, last_error = '',
				 next_attempt_at = ?, updated_at = ?, delivered_at = ? WHERE id = ?`),
				attempts, statusCode, nowText, nowText, nowText, c.id)
			if dbErr != nil {
				return processed, fmt.Errorf("webhooks: mark delivered: %w", dbErr)
			}
			continue
		}
		errorText := truncate(err.Error(), 500)
		if attempts >= maxAttempts {
			if _, dbErr := s.db.ExecContext(ctx, s.db.Rebind(
				`UPDATE webhook_deliveries SET status = 'failed', attempts = ?, last_status = ?, last_error = ?, updated_at = ? WHERE id = ?`),
				attempts, statusCode, errorText, nowText, c.id); dbErr != nil {
				return processed, fmt.Errorf("webhooks: mark failed: %w", dbErr)
			}
			continue
		}
		nextAt := now.Add(webhookBackoff(attempts)).Format(time.RFC3339Nano)
		if _, dbErr := s.db.ExecContext(ctx, s.db.Rebind(
			`UPDATE webhook_deliveries SET status = 'retrying', attempts = ?, last_status = ?, last_error = ?,
			 next_attempt_at = ?, updated_at = ? WHERE id = ?`),
			attempts, statusCode, errorText, nextAt, nowText, c.id); dbErr != nil {
			return processed, fmt.Errorf("webhooks: schedule retry: %w", dbErr)
		}
	}
	return processed, nil
}

func (s *Service) send(ctx context.Context, targetURL, secret, deliveryID, event string, body []byte) (int, error) {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Atrium-Webhook/1.0")
	req.Header.Set("X-Atrium-Event", event)
	req.Header.Set("X-Atrium-Delivery", deliveryID)
	req.Header.Set("X-Atrium-Signature", signature)
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("webhook endpoint returned HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func webhookBackoff(attempt int) time.Duration {
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 6 {
		shift = 6
	}
	return time.Duration(1<<shift) * time.Minute
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
