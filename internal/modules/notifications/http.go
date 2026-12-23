package notifications

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes notification HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a notifications HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers notification routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/notifications", mw(http.HandlerFunc(h.list)))
	mux.Handle("GET /api/v1/notifications/unread-count", mw(http.HandlerFunc(h.unreadCount)))
	mux.Handle("POST /api/v1/notifications/{id}/read", mw(http.HandlerFunc(h.markRead)))
	mux.Handle("POST /api/v1/notifications/read-all", mw(http.HandlerFunc(h.markAllRead)))
	mux.Handle("DELETE /api/v1/notifications/{id}", mw(http.HandlerFunc(h.delete)))
	mux.Handle("GET /api/v1/notifications/preferences", mw(http.HandlerFunc(h.getPreferences)))
	mux.Handle("PUT /api/v1/notifications/preferences", mw(http.HandlerFunc(h.updatePreferences)))
}

func (h *Handler) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
	}
	return p, ok
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			httpapi.BadRequest(w, "validation_error", "Invalid limit", map[string]string{"limit": "must be between 1 and 200"})
			return
		}
		limit = parsed
	}
	items, unread, err := h.svc.List(r.Context(), p, limit)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"notifications": items, "unread": unread})
}

func (h *Handler) unreadCount(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	count, err := h.svc.UnreadCount(r.Context(), p)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"count": count})
}

func (h *Handler) markRead(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.MarkRead(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) markAllRead(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if _, err := h.svc.MarkAllRead(r.Context(), p); err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) getPreferences(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	prefs, err := h.svc.GetPreferences(r.Context(), p)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, prefs)
}

func (h *Handler) updatePreferences(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var prefs Preferences
	if err := httpapi.DecodeJSON(w, r, &prefs); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return
	}
	updated, err := h.svc.UpdatePreferences(r.Context(), p, prefs)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, updated)
}

func writeServiceError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		httpapi.NotFound(w, "notification_not_found", "Notification not found")
		return
	}
	httpapi.Internal(w)
}
