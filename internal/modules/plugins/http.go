package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
	"github.com/jwaechter/atrium/internal/platform/plugin"
)

const maxActionBody = 1 << 20

// Handler exposes plugin listing and action endpoints.
type Handler struct {
	runtime *plugin.Runtime
}

// NewHandler returns a plugins HTTP handler.
func NewHandler(runtime *plugin.Runtime) *Handler {
	return &Handler{runtime: runtime}
}

// RegisterRoutes registers plugin routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/plugins", mw(http.HandlerFunc(h.list)))
	mux.Handle("GET /api/v1/plugins/{id}/actions/{action}", mw(http.HandlerFunc(h.action)))
	mux.Handle("POST /api/v1/plugins/{id}/actions/{action}", mw(http.HandlerFunc(h.action)))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	httpapi.JSON(w, http.StatusOK, map[string]any{"plugins": h.runtime.List()})
}

func (h *Handler) action(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}

	var body json.RawMessage
	if r.Method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxActionBody+1))
		if err != nil {
			httpapi.BadRequest(w, "invalid_json", "Request body could not be read", nil)
			return
		}
		if len(raw) > maxActionBody {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 {
			if !json.Valid(trimmed) {
				httpapi.BadRequest(w, "invalid_json", "Request body must be valid JSON", nil)
				return
			}
			body = json.RawMessage(trimmed)
		}
	}

	query := make(map[string]string)
	for key, values := range r.URL.Query() {
		if len(values) > 0 {
			query[key] = values[0]
		}
	}

	output, err := h.runtime.InvokeAction(r.Context(), r.PathValue("id"), r.PathValue("action"), plugin.ActionRequest{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  query,
		Body:   body,
		Locale: parseLocale(r.Header.Get("Accept-Language")),
		User: plugin.UserContext{
			ID:          principal.UserID,
			Email:       principal.Email,
			DisplayName: principal.DisplayName,
			OrgID:       principal.OrgID,
			Role:        string(principal.Role),
		},
	})
	if err != nil {
		switch {
		case errors.Is(err, plugin.ErrNotFound):
			httpapi.NotFound(w, "plugin.not_found", "Plugin not found")
		case errors.Is(err, plugin.ErrActionNotFound):
			httpapi.NotFound(w, "plugin.action_not_found", "Plugin action not found")
		case errors.Is(err, plugin.ErrInvalidOutput):
			httpapi.WriteError(w, http.StatusBadGateway, "plugin.invalid_output", "Plugin returned invalid JSON", nil)
		default:
			httpapi.WriteError(w, http.StatusBadGateway, "plugin.execution_failed", "Plugin execution failed", nil)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(output) //nolint:gosec // output is JSON validated by the plugin runtime
	_, _ = w.Write([]byte("\n"))
}

func parseLocale(header string) string {
	if header == "" {
		return ""
	}
	first := strings.Split(header, ",")[0]
	first = strings.Split(first, ";")[0]
	first = strings.TrimSpace(first)
	if len(first) > 10 {
		first = first[:10]
	}
	return first
}
