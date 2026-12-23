package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/plugin"
)

// Sentinel errors returned by the plugins service.
var (
	ErrForbidden     = errors.New("plugins: forbidden")
	ErrNotFound      = errors.New("plugins: plugin not found")
	ErrInvalidPlugin = errors.New("plugins: plugin is invalid")
)

// ValidationError reports invalid setting values by field key.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "plugins: validation failed" }

// SettingsView is the effective configuration view for a plugin. Secret
// values are never returned; SecretsSet reports which ones are configured.
type SettingsView struct {
	PluginID   string           `json:"plugin_id"`
	Schema     []plugin.Setting `json:"schema"`
	Values     map[string]any   `json:"values"`
	SecretsSet map[string]bool  `json:"secrets_set,omitempty"`
}

// Service manages persisted plugin settings and administrative runtime actions.
type Service struct {
	db      *database.DB
	runtime *plugin.Runtime
	audit   audit.Recorder
	courses courseaccess.Checker
	logger  *slog.Logger
	now     func() time.Time
	mu      sync.Mutex
}

// NewService returns a plugins service.
func NewService(db *database.DB, runtime *plugin.Runtime, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{
		db: db, runtime: runtime, audit: recorder, logger: slog.Default(),
		now: func() time.Time { return time.Now().UTC() },
	}
}

// Load restores persisted settings overrides into the plugin runtime.
func (s *Service) Load(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(`SELECT plugin_id, settings FROM plugin_settings`))
	if err != nil {
		return fmt.Errorf("plugins: load settings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pluginID, raw string
		if err := rows.Scan(&pluginID, &raw); err != nil {
			return fmt.Errorf("plugins: scan settings: %w", err)
		}
		var values map[string]any
		if err := json.Unmarshal([]byte(raw), &values); err != nil {
			return fmt.Errorf("plugins: decode settings for %s: %w", pluginID, err)
		}
		s.runtime.SetSettings(pluginID, values)
	}
	return rows.Err()
}

func requireOwner(p auth.Principal) error {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return ErrForbidden
	}
	return nil
}

func (s *Service) stored(ctx context.Context, pluginID string) (map[string]any, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT settings FROM plugin_settings WHERE plugin_id = ?`), pluginID).Scan(&raw)
	if database.IsNoRows(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("plugins: read settings: %w", err)
	}
	values := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("plugins: decode stored settings: %w", err)
	}
	if values == nil {
		values = map[string]any{}
	}
	return values, nil
}

// Settings returns the schema and effective non-secret values for a plugin.
func (s *Service) Settings(ctx context.Context, p auth.Principal, pluginID string) (SettingsView, error) {
	if err := requireOwner(p); err != nil {
		return SettingsView{}, err
	}
	info, ok := s.runtime.Get(pluginID)
	if !ok {
		return SettingsView{}, ErrNotFound
	}
	if info.Status != plugin.StatusLoaded {
		return SettingsView{}, ErrInvalidPlugin
	}
	stored, err := s.stored(ctx, pluginID)
	if err != nil {
		return SettingsView{}, err
	}
	return buildSettingsView(info, stored), nil
}

func buildSettingsView(info plugin.Info, stored map[string]any) SettingsView {
	view := SettingsView{
		PluginID: info.ID,
		Schema:   info.Settings,
		Values:   map[string]any{},
	}
	if view.Schema == nil {
		view.Schema = []plugin.Setting{}
	}
	secrets := map[string]bool{}
	for _, setting := range info.Settings {
		raw, configured := stored[setting.Key]
		if setting.Type == plugin.SettingTypeSecret {
			if configured {
				if text, ok := raw.(string); ok && text != "" {
					secrets[setting.Key] = true
				}
			}
			continue
		}
		if configured {
			view.Values[setting.Key] = raw
		} else if setting.Default != nil {
			view.Values[setting.Key] = setting.Default
		}
	}
	if len(secrets) > 0 {
		view.SecretsSet = secrets
	}
	return view
}

// UpdateSettings validates and persists plugin settings overrides. Omitted
// non-secret settings fall back to manifest defaults. Omitted or null secret
// settings keep their stored value; an empty string clears the stored secret.
func (s *Service) UpdateSettings(ctx context.Context, p auth.Principal, pluginID string, input map[string]any) (SettingsView, error) {
	if err := requireOwner(p); err != nil {
		return SettingsView{}, err
	}
	info, ok := s.runtime.Get(pluginID)
	if !ok {
		return SettingsView{}, ErrNotFound
	}
	if info.Status != plugin.StatusLoaded {
		return SettingsView{}, ErrInvalidPlugin
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.stored(ctx, pluginID)
	if err != nil {
		return SettingsView{}, err
	}
	next, fields := resolveSettings(info.Settings, input, existing)
	if len(fields) > 0 {
		return SettingsView{}, &ValidationError{Fields: fields}
	}
	return s.persistSettings(ctx, p, info, next)
}

func resolveSettings(settings []plugin.Setting, input, existing map[string]any) (map[string]any, map[string]string) {
	declared := make(map[string]plugin.Setting, len(settings))
	for _, setting := range settings {
		declared[setting.Key] = setting
	}
	fields := map[string]string{}
	for key := range input {
		if _, ok := declared[key]; !ok {
			fields[key] = "is not a declared setting"
		}
	}
	next := map[string]any{}
	for _, setting := range settings {
		if value, ok := resolveSettingValue(setting, input, existing, fields); ok {
			next[setting.Key] = value
		}
	}
	for _, setting := range settings {
		checkRequiredSetting(setting, next, fields)
	}
	return next, fields
}

func resolveSettingValue(setting plugin.Setting, input, existing map[string]any, fields map[string]string) (any, bool) {
	raw, present := input[setting.Key]
	if setting.Type == plugin.SettingTypeSecret && (!present || raw == nil) {
		if text, ok := existing[setting.Key].(string); ok && text != "" {
			return text, true
		}
		return nil, false
	}
	if !present || raw == nil {
		return nil, false
	}
	normalized, err := plugin.NormalizeSettingValue(setting, raw)
	if err != nil {
		fields[setting.Key] = err.Error()
		return nil, false
	}
	if text, ok := normalized.(string); ok && text == "" && setting.Type == plugin.SettingTypeSecret {
		return nil, false
	}
	return normalized, true
}

func checkRequiredSetting(setting plugin.Setting, next map[string]any, fields map[string]string) {
	if _, hasError := fields[setting.Key]; hasError || !setting.Required {
		return
	}
	effective, has := next[setting.Key]
	if !has && setting.Default != nil {
		effective, has = setting.Default, true
	}
	if !has || plugin.IsBlankSettingValue(effective) {
		fields[setting.Key] = "is required"
	}
}

func (s *Service) persistSettings(ctx context.Context, p auth.Principal, info plugin.Info, next map[string]any) (SettingsView, error) {
	payload, err := json.Marshal(next)
	if err != nil {
		return SettingsView{}, fmt.Errorf("plugins: encode settings: %w", err)
	}
	if len(next) == 0 {
		_, err = s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM plugin_settings WHERE plugin_id = ?`), info.ID)
	} else {
		now := s.now().UTC().Format(time.RFC3339Nano)
		_, err = s.db.ExecContext(ctx, s.db.Rebind(
			`INSERT INTO plugin_settings (plugin_id, settings, updated_by, updated_at)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT (plugin_id) DO UPDATE SET
			   settings = excluded.settings,
			   updated_by = excluded.updated_by,
			   updated_at = excluded.updated_at`),
			info.ID, string(payload), p.UserID, now)
	}
	if err != nil {
		return SettingsView{}, fmt.Errorf("plugins: save settings: %w", err)
	}
	s.runtime.SetSettings(info.ID, next)
	keys := make([]string, 0, len(next))
	for key := range next {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "plugin.settings.updated",
		TargetType: "plugin", TargetID: info.ID,
		Metadata: map[string]any{"keys": keys},
	})
	return buildSettingsView(info, next), nil
}

// Reload rescans the plugin directory and swaps the active plugin set.
func (s *Service) Reload(ctx context.Context, p auth.Principal) ([]plugin.Info, error) {
	if err := requireOwner(p); err != nil {
		return nil, err
	}
	if err := s.runtime.Reload(ctx); err != nil {
		return nil, fmt.Errorf("plugins: reload: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "plugin.runtime.reloaded",
		TargetType: "plugin", TargetID: "runtime",
	})
	return s.runtime.List(), nil
}
