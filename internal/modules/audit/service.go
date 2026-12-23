// Package audit stores audit events and exposes them to organization owners.
package audit

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:          "audit",
		Version:     "0.1.0",
		Description: "Audit trail for domain actions",
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	sql, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("audit: read migration: %v", err))
	}
	return []database.Migration{{
		Module:  "audit",
		Version: 1,
		Name:    "init",
		SQL:     string(sql),
	}}
}

// Entry is a stored audit event.
type Entry struct {
	ID         string          `json:"id"`
	OrgID      string          `json:"org_id"`
	ActorID    string          `json:"actor_id"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Metadata   json.RawMessage `json:"metadata"`
	CreatedAt  string          `json:"created_at"`
}

// Service stores and lists audit events.
type Service struct {
	db *database.DB
}

// NewService returns an audit service.
func NewService(db *database.DB) *Service {
	return &Service{db: db}
}

// Record implements audit.Recorder.
func (s *Service) Record(ctx context.Context, event audit.Event) error {
	metadata := []byte("{}")
	if event.Metadata != nil {
		var err error
		metadata, err = json.Marshal(event.Metadata)
		if err != nil {
			return fmt.Errorf("audit: marshal metadata: %w", err)
		}
	}
	_, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO audit_events (id, org_id, actor_id, action, target_type, target_id, metadata, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
		idgen.New(), event.OrgID, event.ActorID, event.Action, event.TargetType, event.TargetID,
		string(metadata), time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("audit: insert event: %w", err)
	}
	return nil
}

// List returns audit entries for an organization ordered newest first.
func (s *Service) List(ctx context.Context, orgID string, limit, offset int) ([]Entry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, org_id, actor_id, action, target_type, target_id, metadata, created_at
		 FROM audit_events WHERE org_id = ? ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`),
		orgID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("audit: list events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	entries := make([]Entry, 0)
	for rows.Next() {
		var e Entry
		var metadata string
		if err := rows.Scan(&e.ID, &e.OrgID, &e.ActorID, &e.Action, &e.TargetType, &e.TargetID, &metadata, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("audit: scan event: %w", err)
		}
		e.Metadata = json.RawMessage(metadata)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("audit: iterate events: %w", err)
	}
	return entries, nil
}

// Count returns the number of audit events stored for an organization.
func (s *Service) Count(ctx context.Context, orgID string) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT COUNT(*) FROM audit_events WHERE org_id = ?`), orgID).Scan(&count); err != nil {
		return 0, fmt.Errorf("audit: count events: %w", err)
	}
	return count, nil
}
