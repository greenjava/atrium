package search

import (
	"net/http"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
)

// Handler exposes the search HTTP endpoint.
type Handler struct {
	svc *Service
}

// NewHandler returns a search HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers search routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/search", mw(http.HandlerFunc(h.query)))
}

func (h *Handler) query(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	query, valid := platformsearch.NormalizeQuery(r.URL.Query().Get("q"))
	if !valid {
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{
			"q": "must be between 2 and 100 characters",
		})
		return
	}
	limit := platformsearch.DefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > platformsearch.MaxLimit {
			httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{
				"limit": "must be between 1 and 50",
			})
			return
		}
		limit = parsed
	}
	results, err := h.svc.Query(r.Context(), p, query, limit)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"query":   query,
		"results": results,
		"count":   len(results),
	})
}
