// Package plugin implements a sandboxed WebAssembly plugin runtime.
package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// SupportedAPIVersion is the plugin host ABI version implemented by Atrium.
const SupportedAPIVersion = 1

const (
	maxManifestBytes = 64 << 10
	maxWasmBytes     = 32 << 20
	maxEntrypointLen = 255
	maxSettings      = 50
	maxSettingLength = 10_000
)

// Supported plugin runtimes.
const (
	RuntimeWASM = "wasm"
	RuntimeHTTP = "http"
)

// Supported setting types.
const (
	SettingTypeString  = "string"
	SettingTypeSecret  = "secret"
	SettingTypeBoolean = "boolean"
	SettingTypeNumber  = "number"
	SettingTypeSelect  = "select"
)

var (
	pluginIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	envNamePattern    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)
	actionPattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	eventPattern      = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)
	settingKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

	allowedCapabilities = map[string]bool{
		"events":  true,
		"storage": true,
		"http":    true,
		"widgets": true,
	}
	allowedWidgetSlots = map[string]bool{
		"dashboard": true,
		"course":    true,
		"admin":     true,
	}
	httpHostPattern = regexp.MustCompile(`^(\*\.)?[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// Action is an HTTP-invocable plugin action declared in the manifest.
type Action struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SettingOption is a choice for a select setting.
type SettingOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Setting describes an editable administrator-managed plugin setting.
type Setting struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	Type        string          `json:"type"`
	Required    bool            `json:"required,omitempty"`
	Default     any             `json:"default,omitempty"`
	Options     []SettingOption `json:"options,omitempty"`
	MaxLength   int             `json:"max_length,omitempty"`
}

// Widget declares a UI widget rendered by the host in a named slot.
type Widget struct {
	ID          string `json:"id"`
	Slot        string `json:"slot"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Action      string `json:"action"`
}

// Manifest describes a plugin and the capabilities it requests.
type Manifest struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Version       string         `json:"version"`
	APIVersion    int            `json:"api_version"`
	Runtime       string         `json:"runtime,omitempty"`
	Endpoint      string         `json:"endpoint,omitempty"`
	AuthTokenEnv  string         `json:"auth_token_env,omitempty"`
	Entrypoint    string         `json:"entrypoint,omitempty"`
	Capabilities  []string       `json:"capabilities,omitempty"`
	Events        []string       `json:"events,omitempty"`
	Actions       []Action       `json:"actions,omitempty"`
	Settings      []Setting      `json:"settings,omitempty"`
	Widgets       []Widget       `json:"widgets,omitempty"`
	HTTPAllowlist []string       `json:"http_allowlist,omitempty"`
	Config        map[string]any `json:"config,omitempty"`
}

// LoadManifest reads and validates plugin.json from dir.
func LoadManifest(dir string) (Manifest, error) {
	manifestPath := filepath.Join(dir, "plugin.json")
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return Manifest{}, fmt.Errorf("read plugin.json: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Manifest{}, errors.New("plugin.json must be a regular file")
	}
	if info.Size() > maxManifestBytes {
		return Manifest{}, fmt.Errorf("plugin.json exceeds %d bytes", maxManifestBytes)
	}
	raw, err := os.ReadFile(manifestPath) //nolint:gosec // path is validated to stay inside the plugin directory
	if err != nil {
		return Manifest{}, fmt.Errorf("read plugin.json: %w", err)
	}
	var manifest Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("parse plugin.json: %w", err)
	}
	if err := ensureEOF(dec); err != nil {
		return Manifest{}, fmt.Errorf("parse plugin.json: %w", err)
	}
	if manifest.Runtime == "" {
		manifest.Runtime = RuntimeWASM
	}
	if manifest.Runtime == RuntimeWASM && manifest.Entrypoint == "" {
		manifest.Entrypoint = "plugin.wasm"
	}
	if err := ValidateManifest(manifest, dir); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func ensureEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("must contain a single JSON object")
	}
	return nil
}

// ValidateManifest checks manifest consistency and local file constraints.
func ValidateManifest(m Manifest, dir string) error {
	if !pluginIDPattern.MatchString(m.ID) {
		return fmt.Errorf("invalid plugin id %q (lowercase letters, digits and dashes, max 64)", m.ID)
	}
	if n := len([]rune(strings.TrimSpace(m.Name))); n < 1 || n > 100 {
		return errors.New("name must be between 1 and 100 characters")
	}
	if len([]rune(m.Description)) > 500 {
		return errors.New("description must be at most 500 characters")
	}
	if strings.TrimSpace(m.Version) == "" || len(m.Version) > 32 {
		return errors.New("version must be between 1 and 32 characters")
	}
	if m.APIVersion != SupportedAPIVersion {
		return fmt.Errorf("unsupported api_version %d (host supports %d)", m.APIVersion, SupportedAPIVersion)
	}
	if err := validateManifestRuntime(m, dir); err != nil {
		return err
	}

	capSet := map[string]bool{}
	for _, cap := range m.Capabilities {
		if !allowedCapabilities[cap] {
			return fmt.Errorf("unsupported capability %q", cap)
		}
		if capSet[cap] {
			return fmt.Errorf("duplicate capability %q", cap)
		}
		capSet[cap] = true
	}
	if err := validateHTTPAllowlist(m.HTTPAllowlist, capSet["http"]); err != nil {
		return err
	}
	if err := validateRuntimeCapabilities(m.Runtime, capSet); err != nil {
		return err
	}

	if err := validateEvents(m.Events, capSet["events"]); err != nil {
		return err
	}
	if err := validateActions(m.Actions); err != nil {
		return err
	}
	if err := validateSettings(m.Settings); err != nil {
		return err
	}
	return validateWidgets(m.Widgets, m.Actions, capSet["widgets"])
}

func validateEvents(events []string, capability bool) error {
	if len(events) > 0 && !capability {
		return errors.New("events declared without the \"events\" capability")
	}
	seen := map[string]bool{}
	for _, event := range events {
		if !eventPattern.MatchString(event) {
			return fmt.Errorf("invalid event name %q", event)
		}
		if seen[event] {
			return fmt.Errorf("duplicate event %q", event)
		}
		seen[event] = true
	}
	return nil
}

func validateActions(actions []Action) error {
	if len(actions) > 100 {
		return errors.New("too many actions (max 100)")
	}
	seen := map[string]bool{}
	for _, action := range actions {
		if !actionPattern.MatchString(action.Name) {
			return fmt.Errorf("invalid action name %q", action.Name)
		}
		if len([]rune(action.Description)) > 300 {
			return fmt.Errorf("action %q description is too long", action.Name)
		}
		if seen[action.Name] {
			return fmt.Errorf("duplicate action %q", action.Name)
		}
		seen[action.Name] = true
	}
	return nil
}

func validateWidgets(widgets []Widget, actions []Action, capability bool) error {
	if len(widgets) > 20 {
		return errors.New("too many widgets (max 20)")
	}
	if len(widgets) > 0 && !capability {
		return errors.New("widgets declared without the \"widgets\" capability")
	}
	if capability && len(widgets) == 0 {
		return errors.New("widgets capability requires at least one widget")
	}
	declaredActions := make(map[string]bool, len(actions))
	for _, action := range actions {
		declaredActions[action.Name] = true
	}
	seen := map[string]bool{}
	for _, widget := range widgets {
		if !actionPattern.MatchString(widget.ID) {
			return fmt.Errorf("invalid widget id %q", widget.ID)
		}
		if seen[widget.ID] {
			return fmt.Errorf("duplicate widget %q", widget.ID)
		}
		seen[widget.ID] = true
		if !allowedWidgetSlots[widget.Slot] {
			return fmt.Errorf("widget %q has unsupported slot %q", widget.ID, widget.Slot)
		}
		if utf8.RuneCountInString(strings.TrimSpace(widget.Title)) > 100 {
			return fmt.Errorf("widget %q title is too long", widget.ID)
		}
		if utf8.RuneCountInString(widget.Description) > 300 {
			return fmt.Errorf("widget %q description is too long", widget.ID)
		}
		if strings.TrimSpace(widget.Action) == "" {
			return fmt.Errorf("widget %q action is required", widget.ID)
		}
		if !declaredActions[widget.Action] {
			return fmt.Errorf("widget %q references undeclared action %q", widget.ID, widget.Action)
		}
	}
	return nil
}

func validateHTTPAllowlist(allowlist []string, capability bool) error {
	if len(allowlist) > 50 {
		return errors.New("too many http_allowlist entries (max 50)")
	}
	seen := map[string]bool{}
	for _, pattern := range allowlist {
		if len(pattern) > 253 || !httpHostPattern.MatchString(pattern) {
			return fmt.Errorf("invalid http_allowlist entry %q", pattern)
		}
		if seen[pattern] {
			return fmt.Errorf("duplicate http_allowlist entry %q", pattern)
		}
		seen[pattern] = true
	}
	if len(allowlist) > 0 && !capability {
		return errors.New("http_allowlist declared without the \"http\" capability")
	}
	if capability && len(allowlist) == 0 {
		return errors.New("http capability requires a non-empty \"http_allowlist\"")
	}
	return nil
}

func validateSettings(settings []Setting) error {
	if len(settings) > maxSettings {
		return fmt.Errorf("too many settings (max %d)", maxSettings)
	}
	seen := map[string]bool{}
	for _, setting := range settings {
		if err := validateSetting(setting, seen); err != nil {
			return err
		}
	}
	return nil
}

func validateSetting(setting Setting, seen map[string]bool) error {
	if !settingKeyPattern.MatchString(setting.Key) {
		return fmt.Errorf("invalid setting key %q", setting.Key)
	}
	if seen[setting.Key] {
		return fmt.Errorf("duplicate setting %q", setting.Key)
	}
	seen[setting.Key] = true
	label := strings.TrimSpace(setting.Label)
	if n := utf8.RuneCountInString(label); n < 1 || n > 100 {
		return fmt.Errorf("setting %q label must be between 1 and 100 characters", setting.Key)
	}
	if utf8.RuneCountInString(setting.Description) > 300 {
		return fmt.Errorf("setting %q description is too long", setting.Key)
	}
	switch setting.Type {
	case SettingTypeString, SettingTypeSecret, SettingTypeBoolean, SettingTypeNumber:
		if len(setting.Options) > 0 {
			return fmt.Errorf("setting %q options are only allowed for select settings", setting.Key)
		}
	case SettingTypeSelect:
		if err := validateSettingOptions(setting); err != nil {
			return err
		}
	default:
		return fmt.Errorf("setting %q has unsupported type %q", setting.Key, setting.Type)
	}
	if err := validateSettingMaxLength(setting); err != nil {
		return err
	}
	return validateSettingDefault(setting)
}

func validateSettingMaxLength(setting Setting) error {
	if setting.MaxLength == 0 {
		return nil
	}
	if setting.Type != SettingTypeString && setting.Type != SettingTypeSecret {
		return fmt.Errorf("setting %q max_length is only allowed for string and secret settings", setting.Key)
	}
	if setting.MaxLength < 1 || setting.MaxLength > maxSettingLength {
		return fmt.Errorf("setting %q max_length must be between 1 and %d", setting.Key, maxSettingLength)
	}
	return nil
}

func validateSettingDefault(setting Setting) error {
	if setting.Default == nil {
		return nil
	}
	normalized, err := NormalizeSettingValue(setting, setting.Default)
	if err != nil {
		return fmt.Errorf("setting %q default %s", setting.Key, err.Error())
	}
	if setting.Required && isBlankSettingValue(normalized) {
		return fmt.Errorf("setting %q required default must not be empty", setting.Key)
	}
	return nil
}

func validateSettingOptions(setting Setting) error {
	if n := len(setting.Options); n < 1 || n > 50 {
		return fmt.Errorf("setting %q select options must contain between 1 and 50 entries", setting.Key)
	}
	seen := map[string]bool{}
	for _, option := range setting.Options {
		if strings.TrimSpace(option.Value) == "" || utf8.RuneCountInString(option.Value) > 100 {
			return fmt.Errorf("setting %q has an invalid option value", setting.Key)
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(option.Label)); n < 1 || n > 100 {
			return fmt.Errorf("setting %q option %q label must be between 1 and 100 characters", setting.Key, option.Value)
		}
		if seen[option.Value] {
			return fmt.Errorf("setting %q has duplicate option %q", setting.Key, option.Value)
		}
		seen[option.Value] = true
	}
	return nil
}

// NormalizeSettingValue validates raw against the setting definition and
// returns its canonical JSON-compatible value.
func NormalizeSettingValue(setting Setting, raw any) (any, error) {
	switch setting.Type {
	case SettingTypeString, SettingTypeSecret:
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("must be a string")
		}
		maxLength := setting.MaxLength
		if maxLength == 0 {
			maxLength = 1000
		}
		if utf8.RuneCountInString(value) > maxLength {
			return nil, fmt.Errorf("must be at most %d characters", maxLength)
		}
		return value, nil
	case SettingTypeBoolean:
		value, ok := raw.(bool)
		if !ok {
			return nil, errors.New("must be a boolean")
		}
		return value, nil
	case SettingTypeNumber:
		value, ok := numberValue(raw)
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, errors.New("must be a finite number")
		}
		return value, nil
	case SettingTypeSelect:
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("must be a string")
		}
		for _, option := range setting.Options {
			if option.Value == value {
				return value, nil
			}
		}
		return nil, errors.New("must be one of the declared options")
	default:
		return nil, fmt.Errorf("unsupported setting type %q", setting.Type)
	}
}

func numberValue(raw any) (float64, bool) {
	switch value := raw.(type) {
	case float64:
		return value, true
	case float32:
		return float64(value), true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	case json.Number:
		parsed, err := value.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func isBlankSettingValue(value any) bool {
	if value == nil {
		return true
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text) == ""
	}
	return false
}

// IsBlankSettingValue reports whether a normalized value is considered empty
// for required-setting validation.
func IsBlankSettingValue(value any) bool { return isBlankSettingValue(value) }

func validateManifestRuntime(m Manifest, dir string) error {
	runtime := m.Runtime
	if runtime == "" {
		runtime = RuntimeWASM
	}
	switch runtime {
	case RuntimeWASM:
		if m.Endpoint != "" {
			return errors.New("endpoint is only allowed for the http runtime")
		}
		if m.AuthTokenEnv != "" {
			return errors.New("auth_token_env is only allowed for the http runtime")
		}
		return validateEntrypoint(m.Entrypoint, dir)
	case RuntimeHTTP:
		if m.Entrypoint != "" {
			return errors.New("http runtime plugins must not declare an entrypoint")
		}
		if err := validateHTTPPluginEndpoint(m.Endpoint); err != nil {
			return err
		}
		if m.AuthTokenEnv != "" && !envNamePattern.MatchString(m.AuthTokenEnv) {
			return fmt.Errorf("invalid auth_token_env %q", m.AuthTokenEnv)
		}
		return nil
	default:
		return fmt.Errorf("unsupported runtime %q (want wasm or http)", runtime)
	}
}

func validateRuntimeCapabilities(runtime string, caps map[string]bool) error {
	if runtime != RuntimeHTTP {
		return nil
	}
	if caps["storage"] {
		return errors.New("storage capability is not supported by the http runtime")
	}
	if caps["http"] {
		return errors.New("http capability is not supported by the http runtime")
	}
	return nil
}

func validateHTTPPluginEndpoint(raw string) error {
	endpoint := strings.TrimSpace(raw)
	if endpoint == "" {
		return errors.New("http runtime requires an endpoint URL")
	}
	if len(endpoint) > 1000 {
		return errors.New("endpoint URL must be at most 1000 characters")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || strings.ContainsAny(endpoint, " \t\r\n") {
		return errors.New("endpoint must be an http(s) URL without credentials")
	}
	return nil
}

func validateEntrypoint(entrypoint, dir string) error {
	if entrypoint == "" || len(entrypoint) > maxEntrypointLen {
		return errors.New("entrypoint must be a non-empty relative path")
	}
	if strings.Contains(entrypoint, "\\") {
		return errors.New("entrypoint must use forward slashes")
	}
	clean := filepath.ToSlash(filepath.Clean(entrypoint))
	if filepath.IsAbs(entrypoint) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return errors.New("entrypoint must stay inside the plugin directory")
	}
	full := filepath.Join(dir, filepath.FromSlash(clean))
	info, err := os.Lstat(full)
	if err != nil {
		return fmt.Errorf("entrypoint %q not found: %w", entrypoint, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("entrypoint %q must be a regular file", entrypoint)
	}
	if info.Size() == 0 {
		return fmt.Errorf("entrypoint %q is empty", entrypoint)
	}
	if info.Size() > maxWasmBytes {
		return fmt.Errorf("entrypoint %q exceeds %d bytes", entrypoint, maxWasmBytes)
	}
	return nil
}
