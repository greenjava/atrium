package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"github.com/jwaechter/atrium/internal/platform/audit"
)

const (
	maxOutputBytes = 1 << 20 // 1 MiB
	maxStderrBytes = 8 << 10 // 8 KiB
	maxInputBytes  = 512 << 10
	defaultMemory  = 1024 // 1024 WASM pages = 64 MiB per instance
)

// Status values for plugin listing.
const (
	StatusLoaded  = "loaded"
	StatusInvalid = "invalid"
)

// Sentinel errors returned by Runtime operations.
var (
	ErrNotFound       = errors.New("plugin: not found")
	ErrActionNotFound = errors.New("plugin: action not found")
	ErrInvalidOutput  = errors.New("plugin: invalid JSON output")
)

// Info describes a discovered plugin, valid or invalid.
type Info struct {
	Manifest
	Status    string         `json:"status"`
	Error     string         `json:"error,omitempty"`
	Signature *SignatureInfo `json:"signature,omitempty"`
}

// Options configures plugin loading.
type Options struct {
	Dir              string
	DataDir          string
	Timeout          time.Duration
	Logger           *slog.Logger
	TrustedKeys      string
	RequireSignature bool
}

// Runtime loads and executes WASM plugins in a sandboxed wazero runtime.
type Runtime struct {
	dir              string
	dataDir          string
	timeout          time.Duration
	logger           *slog.Logger
	wasm             wazero.Runtime
	http             *httpGateway
	remote           *http.Client
	trustedKeys      map[string]ed25519.PublicKey
	requireSignature bool
	mu               sync.RWMutex
	entries          []*entry
	loaded           map[string]*entry
	settings         map[string]map[string]any
}

type entry struct {
	info     Info
	compiled wazero.CompiledModule
	dir      string
	dataDir  string
	storage  bool
	http     bool
	runtime  string
	endpoint string
	token    string
	mu       sync.Mutex
}

// UserContext is the authenticated user passed to plugin actions.
type UserContext struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	OrgID       string `json:"org_id"`
	Role        string `json:"role"`
}

// ActionRequest is the HTTP context passed to a plugin action.
type ActionRequest struct {
	Method string
	Path   string
	Query  map[string]string
	Body   json.RawMessage
	Locale string
	User   UserContext
}

type actionRequestPayload struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query,omitempty"`
	Body   json.RawMessage   `json:"body,omitempty"`
}

type actionInput struct {
	Kind    string               `json:"kind"`
	Plugin  string               `json:"plugin"`
	Action  string               `json:"action"`
	Locale  string               `json:"locale,omitempty"`
	Request actionRequestPayload `json:"request"`
	User    UserContext          `json:"user"`
	Config  map[string]any       `json:"config,omitempty"`
}

type eventPayload struct {
	OrgID      string         `json:"org_id"`
	ActorID    string         `json:"actor_id"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Data       map[string]any `json:"data,omitempty"`
}

type eventInput struct {
	Kind    string         `json:"kind"`
	Plugin  string         `json:"plugin"`
	Event   string         `json:"event"`
	Payload eventPayload   `json:"payload"`
	Config  map[string]any `json:"config,omitempty"`
}

// Load discovers plugins in opts.Dir and compiles valid ones. Invalid plugins
// are reported in List() but do not prevent the application from starting.
func Load(ctx context.Context, opts Options) (*Runtime, error) {
	if opts.Dir == "" {
		return nil, errors.New("plugin: directory must not be empty")
	}
	if opts.DataDir == "" {
		return nil, errors.New("plugin: data directory must not be empty")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 3 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	trustedKeys, err := ParseTrustedKeys(opts.TrustedKeys)
	if err != nil {
		return nil, fmt.Errorf("plugin: trusted keys: %w", err)
	}
	if opts.RequireSignature && len(trustedKeys) == 0 {
		return nil, errors.New("plugin: signature required but no trusted keys are configured")
	}
	wasmRuntime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(defaultMemory).
		WithDebugInfoEnabled(false))
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, wasmRuntime); err != nil {
		_ = wasmRuntime.Close(ctx)
		return nil, fmt.Errorf("plugin: initialize WASI: %w", err)
	}

	rt := &Runtime{
		dir:              opts.Dir,
		dataDir:          opts.DataDir,
		timeout:          opts.Timeout,
		logger:           opts.Logger,
		wasm:             wasmRuntime,
		http:             newHTTPGateway(),
		remote:           newRemotePluginClient(),
		trustedKeys:      trustedKeys,
		requireSignature: opts.RequireSignature,
		settings:         map[string]map[string]any{},
	}
	if err := rt.registerHostFunctions(ctx); err != nil {
		_ = wasmRuntime.Close(ctx)
		return nil, err
	}

	entries, loaded, err := rt.scan(ctx)
	if err != nil {
		_ = wasmRuntime.Close(ctx)
		return nil, err
	}
	rt.entries = entries
	rt.loaded = loaded
	return rt, nil
}

func (r *Runtime) scan(ctx context.Context) ([]*entry, map[string]*entry, error) {
	entries := make([]*entry, 0)
	loaded := map[string]*entry{}
	dirEntries, err := os.ReadDir(r.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return entries, loaded, nil
		}
		return nil, nil, fmt.Errorf("plugin: read plugin directory: %w", err)
	}
	for _, dirEntry := range dirEntries {
		if !dirEntry.IsDir() {
			continue
		}
		pluginDir := filepath.Join(r.dir, dirEntry.Name())
		if info, err := os.Lstat(pluginDir); err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		r.loadOne(ctx, &entries, loaded, dirEntry.Name(), pluginDir)
	}
	return entries, loaded, nil
}

func (r *Runtime) loadOne(ctx context.Context, entries *[]*entry, loaded map[string]*entry, dirName, pluginDir string) {
	failWithSignature := func(id string, err error, signature *SignatureInfo) {
		if id == "" {
			id = dirName
		}
		info := Info{
			Manifest:  Manifest{ID: id, Name: id},
			Status:    StatusInvalid,
			Error:     err.Error(),
			Signature: signature,
		}
		*entries = append(*entries, &entry{info: info, dir: pluginDir})
		r.logger.Warn("invalid plugin", "plugin", id, "error", err)
	}
	fail := func(id string, err error) {
		failWithSignature(id, err, nil)
	}

	manifest, err := LoadManifest(pluginDir)
	if err != nil {
		fail(dirName, err)
		return
	}
	if _, exists := loaded[manifest.ID]; exists {
		fail(manifest.ID, errors.New("duplicate plugin id"))
		return
	}
	signature, err := VerifyBundle(pluginDir, r.trustedKeys, r.requireSignature)
	if err != nil {
		failWithSignature(manifest.ID, err, signature)
		return
	}
	if manifest.Runtime == RuntimeHTTP {
		token := ""
		if manifest.AuthTokenEnv != "" {
			token = os.Getenv(manifest.AuthTokenEnv)
			if token == "" {
				failWithSignature(manifest.ID, fmt.Errorf("auth_token_env %q is not set", manifest.AuthTokenEnv), signature)
				return
			}
		}
		e := &entry{
			info: Info{
				Manifest:  manifest,
				Status:    StatusLoaded,
				Signature: signature,
			},
			dir: pluginDir, runtime: RuntimeHTTP, endpoint: manifest.Endpoint, token: token,
		}
		*entries = append(*entries, e)
		loaded[manifest.ID] = e
		return
	}
	wasmPath := filepath.Join(pluginDir, filepath.FromSlash(filepath.ToSlash(filepath.Clean(manifest.Entrypoint))))
	wasmBytes, err := os.ReadFile(wasmPath) //nolint:gosec // entrypoint path is validated to stay inside the plugin directory
	if err != nil {
		fail(manifest.ID, fmt.Errorf("read entrypoint: %w", err))
		return
	}
	compileCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	compiled, err := r.wasm.CompileModule(compileCtx, wasmBytes)
	if err != nil {
		fail(manifest.ID, fmt.Errorf("compile wasm: %w", err))
		return
	}

	storage := false
	outboundHTTP := false
	for _, cap := range manifest.Capabilities {
		switch cap {
		case "storage":
			storage = true
		case "http":
			outboundHTTP = true
		}
	}
	dataDir := filepath.Join(r.dataDir, manifest.ID)
	if storage {
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			_ = compiled.Close(ctx)
			fail(manifest.ID, fmt.Errorf("create plugin data directory: %w", err))
			return
		}
	}
	e := &entry{
		info: Info{
			Manifest:  manifest,
			Status:    StatusLoaded,
			Signature: signature,
		},
		compiled: compiled,
		dir:      pluginDir,
		dataDir:  dataDir,
		storage:  storage,
		http:     outboundHTTP,
		runtime:  RuntimeWASM,
	}
	*entries = append(*entries, e)
	loaded[manifest.ID] = e
}

// Reload rescans the plugin directory, compiles newly discovered plugins and
// swaps the active plugin set. Active settings overrides are preserved.
func (r *Runtime) Reload(ctx context.Context) error {
	entries, loaded, err := r.scan(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	oldEntries := r.entries
	r.entries = entries
	r.loaded = loaded
	r.mu.Unlock()

	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for _, e := range oldEntries {
		if e.compiled != nil {
			_ = e.compiled.Close(closeCtx)
		}
	}
	return nil
}

// SetSettings replaces the runtime overrides for a plugin. Defaults declared
// in the manifest are applied when building the resolved config.
func (r *Runtime) SetSettings(pluginID string, values map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(values) == 0 {
		delete(r.settings, pluginID)
		return
	}
	copied := make(map[string]any, len(values))
	for key, value := range values {
		copied[key] = value
	}
	r.settings[pluginID] = copied
}

// List returns information about all discovered plugins in stable order.
func (r *Runtime) List() []Info {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Info, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.info)
	}
	return out
}

// Get returns a discovered plugin's information by id.
func (r *Runtime) Get(pluginID string) (Info, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e, ok := r.loaded[pluginID]; ok {
		return e.info, true
	}
	for _, e := range r.entries {
		if e.info.ID == pluginID {
			return e.info, true
		}
	}
	return Info{}, false
}

func (r *Runtime) configLocked(e *entry) map[string]any {
	size := len(e.info.Config) + len(e.info.Settings)
	overrides := r.settings[e.info.ID]
	cfg := make(map[string]any, size+len(overrides))
	for key, value := range e.info.Config {
		cfg[key] = value
	}
	for _, setting := range e.info.Settings {
		if setting.Default != nil {
			cfg[setting.Key] = setting.Default
		}
	}
	for key, value := range overrides {
		cfg[key] = value
	}
	if len(cfg) == 0 {
		return nil
	}
	return cfg
}

// Close releases the WebAssembly runtime.
func (r *Runtime) Close(ctx context.Context) error {
	if r.remote != nil {
		r.remote.CloseIdleConnections()
	}
	return r.wasm.Close(ctx)
}

// InvokeAction executes a declared plugin action and returns its JSON output.
func (r *Runtime) InvokeAction(ctx context.Context, pluginID, action string, req ActionRequest) (json.RawMessage, error) {
	return r.InvokeActionAuthorized(ctx, pluginID, action, req, nil)
}

// InvokeActionAuthorized executes a declared plugin action while holding the
// runtime read lock across authorization and invocation, so a concurrent reload
// cannot swap the plugin manifest between the two steps.
func (r *Runtime) InvokeActionAuthorized(ctx context.Context, pluginID, action string, req ActionRequest, authorize func(Info) error) (json.RawMessage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.loaded[pluginID]
	if !ok {
		return nil, ErrNotFound
	}
	if !hasAction(e.info.Manifest, action) {
		return nil, ErrActionNotFound
	}
	if authorize != nil {
		if err := authorize(e.info); err != nil {
			return nil, err
		}
	}
	query := req.Query
	if query == nil {
		query = map[string]string{}
	}
	payload, err := json.Marshal(actionInput{
		Kind:   "action",
		Plugin: pluginID,
		Action: action,
		Locale: req.Locale,
		Request: actionRequestPayload{
			Method: req.Method,
			Path:   req.Path,
			Query:  query,
			Body:   req.Body,
		},
		User:   req.User,
		Config: r.configLocked(e),
	})
	if err != nil {
		return nil, fmt.Errorf("plugin: encode action input: %w", err)
	}
	out, err := r.invoke(ctx, e, payload, "action", action)
	if err != nil {
		r.logger.Warn("plugin action failed", "plugin", pluginID, "action", action, "error", err)
		return nil, err
	}
	trimmed := bytes.TrimSpace(out)
	return validateActionOutput(trimmed)
}

func validateActionOutput(trimmed []byte) (json.RawMessage, error) {
	if len(trimmed) == 0 {
		return json.RawMessage("{}"), nil
	}
	if !json.Valid(trimmed) {
		return nil, ErrInvalidOutput
	}
	return json.RawMessage(trimmed), nil
}

// DispatchEvent sends a domain event to every subscribed plugin. Errors are
// joined so callers can log them; one failing plugin does not block others.
func (r *Runtime) DispatchEvent(ctx context.Context, event audit.Event) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var errs []error
	for _, e := range r.entries {
		if e.info.Status != StatusLoaded || !hasEvent(e.info.Manifest, event.Action) {
			continue
		}
		payload, err := json.Marshal(eventInput{
			Kind:   "event",
			Plugin: e.info.ID,
			Event:  event.Action,
			Payload: eventPayload{
				OrgID:      event.OrgID,
				ActorID:    event.ActorID,
				TargetType: event.TargetType,
				TargetID:   event.TargetID,
				Data:       event.Metadata,
			},
			Config: r.configLocked(e),
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("plugin %s: encode event: %w", e.info.ID, err))
			continue
		}
		if _, err := r.invoke(ctx, e, payload, "event", event.Action); err != nil {
			errs = append(errs, fmt.Errorf("plugin %s: event %s: %w", e.info.ID, event.Action, err))
			continue
		}
		r.logger.Debug("plugin event handled", "plugin", e.info.ID, "event", event.Action)
	}
	return errors.Join(errs...)
}

func (r *Runtime) invoke(ctx context.Context, e *entry, input []byte, args ...string) ([]byte, error) {
	if len(input) > maxInputBytes {
		return nil, errors.New("plugin input exceeds size limit")
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if e.runtime == RuntimeHTTP {
		return r.invokeHTTP(callCtx, e, input)
	}
	if e.http {
		callCtx = context.WithValue(callCtx, httpPolicyKey{}, e.info.HTTPAllowlist)
	}

	stdout := newLimitBuffer(maxOutputBytes)
	stderr := newLimitBuffer(maxStderrBytes)
	argv := append([]string{"plugin.wasm"}, args...)
	modCfg := wazero.NewModuleConfig().
		WithName("").
		WithArgs(argv...).
		WithStdin(bytes.NewReader(input)).
		WithStdout(stdout).
		WithStderr(stderr).
		WithSysWalltime().
		WithSysNanotime()
	if e.storage {
		modCfg = modCfg.WithFSConfig(wazero.NewFSConfig().WithDirMount(e.dataDir, "/data"))
	}
	mod, err := r.wasm.InstantiateModule(callCtx, e.compiled, modCfg)
	if mod != nil {
		defer func() {
			closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(callCtx), time.Second)
			defer cancelClose()
			_ = mod.Close(closeCtx)
		}()
	}
	if err != nil {
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("plugin execution timed out after %s", r.timeout)
		}
		detail := stderr.String()
		if detail != "" {
			return nil, fmt.Errorf("plugin execution failed: %w: %s", err, detail)
		}
		return nil, fmt.Errorf("plugin execution failed: %w", err)
	}
	if stdout.exceeded {
		return nil, fmt.Errorf("plugin output exceeds %d bytes", maxOutputBytes)
	}
	return stdout.Bytes(), nil
}

func hasAction(m Manifest, name string) bool {
	for _, action := range m.Actions {
		if action.Name == name {
			return true
		}
	}
	return false
}

func hasEvent(m Manifest, name string) bool {
	for _, event := range m.Events {
		if event == name {
			return true
		}
	}
	return false
}

type limitBuffer struct {
	buf      bytes.Buffer
	max      int
	exceeded bool
}

func newLimitBuffer(max int) *limitBuffer {
	return &limitBuffer{max: max}
}

func (b *limitBuffer) Write(p []byte) (int, error) {
	remaining := b.max - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
			b.exceeded = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else if len(p) > 0 {
		b.exceeded = true
	}
	return len(p), nil
}

func (b *limitBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitBuffer) String() string { return b.buf.String() }
