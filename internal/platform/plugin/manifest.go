// Package plugin implements a sandboxed WebAssembly plugin runtime.
package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// SupportedAPIVersion is the plugin host ABI version implemented by Atrium.
const SupportedAPIVersion = 1

const (
	maxManifestBytes = 64 << 10
	maxWasmBytes     = 32 << 20
	maxEntrypointLen = 255
)

var (
	pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	actionPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	eventPattern    = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)

	allowedCapabilities = map[string]bool{
		"events":  true,
		"storage": true,
	}
)

// Action is an HTTP-invocable plugin action declared in the manifest.
type Action struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Manifest describes a plugin and the capabilities it requests.
type Manifest struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Version      string         `json:"version"`
	APIVersion   int            `json:"api_version"`
	Entrypoint   string         `json:"entrypoint,omitempty"`
	Capabilities []string       `json:"capabilities,omitempty"`
	Events       []string       `json:"events,omitempty"`
	Actions      []Action       `json:"actions,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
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
	if manifest.Entrypoint == "" {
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
	if err := validateEntrypoint(m.Entrypoint, dir); err != nil {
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

	if len(m.Events) > 0 && !capSet["events"] {
		return errors.New("events declared without the \"events\" capability")
	}
	seenEvents := map[string]bool{}
	for _, event := range m.Events {
		if !eventPattern.MatchString(event) {
			return fmt.Errorf("invalid event name %q", event)
		}
		if seenEvents[event] {
			return fmt.Errorf("duplicate event %q", event)
		}
		seenEvents[event] = true
	}

	if len(m.Actions) > 100 {
		return errors.New("too many actions (max 100)")
	}
	seenActions := map[string]bool{}
	for _, action := range m.Actions {
		if !actionPattern.MatchString(action.Name) {
			return fmt.Errorf("invalid action name %q", action.Name)
		}
		if len([]rune(action.Description)) > 300 {
			return fmt.Errorf("action %q description is too long", action.Name)
		}
		if seenActions[action.Name] {
			return fmt.Errorf("duplicate action %q", action.Name)
		}
		seenActions[action.Name] = true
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
