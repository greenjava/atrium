// Package audit defines the platform interface used by modules to record
// audit events.
package audit

import "context"

// Event describes an auditable action.
type Event struct {
	OrgID      string         `json:"org_id"`
	ActorID    string         `json:"actor_id"`
	Action     string         `json:"action"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

// Recorder stores audit events.
type Recorder interface {
	Record(ctx context.Context, event Event) error
}

// NopRecorder discards events; useful in unit tests.
type NopRecorder struct{}

// Record implements Recorder.
func (NopRecorder) Record(context.Context, Event) error { return nil }
