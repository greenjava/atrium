package audit

import (
	"net/http"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes audit HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns an audit HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers the module routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/audit/events", mw(http.HandlerFunc(h.list)))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	if !authz.Can(p.Role, authz.CapAuditRead) {
		httpapi.Forbidden(w, "forbidden", "You are not allowed to read audit events")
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
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			httpapi.BadRequest(w, "validation_error", "Invalid offset", map[string]string{"offset": "must be a positive integer"})
			return
		}
		offset = parsed
	}
	entries, err := h.svc.List(r.Context(), p.OrgID, limit, offset)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	total, err := h.svc.Count(r.Context(), p.OrgID)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"events": entries,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}
