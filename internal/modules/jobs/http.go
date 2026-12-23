package jobs

import (
	"net/http"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes jobs administration endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a jobs HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers jobs routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/admin/jobs", mw(http.HandlerFunc(h.list)))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	if !authz.Can(p.Role, authz.CapOrgManage) {
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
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
	schedules, err := h.svc.ListSchedules(r.Context())
	if err != nil {
		httpapi.Internal(w)
		return
	}
	runs, err := h.svc.ListRuns(r.Context(), limit)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"schedules": schedules,
		"runs":      runs,
	})
}
