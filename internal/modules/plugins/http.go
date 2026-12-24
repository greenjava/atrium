package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
	"github.com/jwaechter/atrium/internal/platform/plugin"
)

const maxActionBody = 1 << 20

// Handler exposes plugin listing, action and administration endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a plugins HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers plugin routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/plugins", mw(http.HandlerFunc(h.list)))
	mux.Handle("GET /api/v1/plugins/{id}/actions/{action}", mw(http.HandlerFunc(h.action)))
	mux.Handle("POST /api/v1/plugins/{id}/actions/{action}", mw(http.HandlerFunc(h.action)))
	mux.Handle("POST /api/v1/admin/plugins/reload", mw(http.HandlerFunc(h.reload)))
	mux.Handle("GET /api/v1/admin/plugins/{id}/settings", mw(http.HandlerFunc(h.getSettings)))
	mux.Handle("PUT /api/v1/admin/plugins/{id}/settings", mw(http.HandlerFunc(h.updateSettings)))
	mux.Handle("GET /api/v1/widgets/dashboard", mw(http.HandlerFunc(h.dashboardWidgets)))
	mux.Handle("GET /api/v1/widgets/admin", mw(http.HandlerFunc(h.adminWidgets)))
	mux.Handle("GET /api/v1/courses/{courseId}/widgets", mw(http.HandlerFunc(h.courseWidgets)))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	httpapi.JSON(w, http.StatusOK, map[string]any{"plugins": h.svc.runtime.List()})
}

func (h *Handler) dashboardWidgets(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	widgets := h.svc.DashboardWidgets(r.Context(), p, parseLocale(r.Header.Get("Accept-Language")))
	httpapi.JSON(w, http.StatusOK, map[string]any{"widgets": widgets})
}

func (h *Handler) adminWidgets(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	widgets, err := h.svc.AdminWidgets(r.Context(), p, parseLocale(r.Header.Get("Accept-Language")))
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"widgets": widgets})
}

func (h *Handler) courseWidgets(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	widgets, err := h.svc.CourseWidgets(r.Context(), p, r.PathValue("courseId"), parseLocale(r.Header.Get("Accept-Language")))
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"widgets": widgets})
}

func (h *Handler) reload(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	plugins, err := h.svc.Reload(r.Context(), p)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"plugins": plugins})
}

func (h *Handler) getSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	view, err := h.svc.Settings(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, view)
}

func (h *Handler) updateSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	var in struct {
		Values map[string]any `json:"values"`
	}
	if err := httpapi.DecodeJSON(w, r, &in); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return
	}
	view, err := h.svc.UpdateSettings(r.Context(), p, r.PathValue("id"), in.Values)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, view)
}

func writeSettingsError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden), errors.Is(err, courseaccess.ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, ErrNotFound):
		httpapi.NotFound(w, "plugin.not_found", "Plugin not found")
	case errors.Is(err, courseaccess.ErrNotFound):
		httpapi.NotFound(w, "course_not_found", "Course not found")
	case errors.Is(err, ErrInvalidPlugin):
		httpapi.BadRequest(w, "plugin.invalid", "Plugin is invalid and cannot be configured", nil)
	default:
		httpapi.Internal(w)
	}
}

func (h *Handler) action(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	pluginID := r.PathValue("id")
	actionName := r.PathValue("action")
	if h.svc.ActionRequiresOwner(pluginID, actionName) && !authz.Can(principal.Role, authz.CapOrgManage) {
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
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

	output, err := h.svc.runtime.InvokeAction(r.Context(), pluginID, actionName, plugin.ActionRequest{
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
