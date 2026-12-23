package webhooks

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes webhook administration endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a webhooks HTTP handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterRoutes registers webhook routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/admin/webhooks", mw(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/admin/webhooks", mw(http.HandlerFunc(h.create)))
	mux.Handle("PATCH /api/v1/admin/webhooks/{id}", mw(http.HandlerFunc(h.update)))
	mux.Handle("DELETE /api/v1/admin/webhooks/{id}", mw(http.HandlerFunc(h.delete)))
	mux.Handle("GET /api/v1/admin/webhooks/deliveries", mw(http.HandlerFunc(h.deliveries)))
}

func (h *Handler) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
	}
	return p, ok
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := httpapi.DecodeJSON(w, r, dst); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return false
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return false
	}
	return true
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	items, err := h.svc.List(r.Context(), p)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"webhooks": items})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	webhook, err := h.svc.Create(r.Context(), p, in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, webhook)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateInput
	if !decodeJSON(w, r, &in) {
		return
	}
	webhook, err := h.svc.Update(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, webhook)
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

func (h *Handler) deliveries(w http.ResponseWriter, r *http.Request) {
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
	items, err := h.svc.ListDeliveries(r.Context(), p, limit)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"deliveries": items})
}

func writeServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, ErrNotFound):
		httpapi.NotFound(w, "webhook_not_found", "Webhook not found")
	default:
		httpapi.Internal(w)
	}
}
