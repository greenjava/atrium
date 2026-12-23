package groups

import (
	"errors"
	"net/http"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes cohort and course group endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a groups HTTP handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterRoutes registers cohort and group routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/cohorts", mw(http.HandlerFunc(h.listCohorts)))
	mux.Handle("POST /api/v1/cohorts", mw(http.HandlerFunc(h.createCohort)))
	mux.Handle("PATCH /api/v1/cohorts/{id}", mw(http.HandlerFunc(h.updateCohort)))
	mux.Handle("DELETE /api/v1/cohorts/{id}", mw(http.HandlerFunc(h.deleteCohort)))
	mux.Handle("PUT /api/v1/cohorts/{id}/members", mw(http.HandlerFunc(h.setCohortMembers)))
	mux.Handle("GET /api/v1/courses/{courseId}/groups", mw(http.HandlerFunc(h.listGroups)))
	mux.Handle("POST /api/v1/courses/{courseId}/groups", mw(http.HandlerFunc(h.createGroup)))
	mux.Handle("PATCH /api/v1/groups/{id}", mw(http.HandlerFunc(h.updateGroup)))
	mux.Handle("DELETE /api/v1/groups/{id}", mw(http.HandlerFunc(h.deleteGroup)))
	mux.Handle("PUT /api/v1/groups/{id}/members", mw(http.HandlerFunc(h.setGroupMembers)))
	mux.Handle("GET /api/v1/courses/{courseId}/group-restrictions", mw(http.HandlerFunc(h.getRestrictions)))
	mux.Handle("PUT /api/v1/courses/{courseId}/group-restrictions", mw(http.HandlerFunc(h.setRestrictions)))
}

func (h *Handler) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
	}
	return p, ok
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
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

func (h *Handler) listCohorts(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	items, err := h.svc.ListCohorts(r.Context(), p)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"cohorts": items})
}

func (h *Handler) createCohort(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateInput
	if !decodeBody(w, r, &in) {
		return
	}
	c, err := h.svc.CreateCohort(r.Context(), p, in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, c)
}

func (h *Handler) updateCohort(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateInput
	if !decodeBody(w, r, &in) {
		return
	}
	c, err := h.svc.UpdateCohort(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, c)
}

func (h *Handler) deleteCohort(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteCohort(r.Context(), p, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) setCohortMembers(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in SetMembersInput
	if !decodeBody(w, r, &in) {
		return
	}
	c, err := h.svc.SetCohortMembers(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, c)
}

func (h *Handler) listGroups(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	items, err := h.svc.ListGroups(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"groups": items})
}

func (h *Handler) createGroup(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateInput
	if !decodeBody(w, r, &in) {
		return
	}
	g, err := h.svc.CreateGroup(r.Context(), p, r.PathValue("courseId"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, g)
}

func (h *Handler) updateGroup(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateInput
	if !decodeBody(w, r, &in) {
		return
	}
	g, err := h.svc.UpdateGroup(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, g)
}

func (h *Handler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteGroup(r.Context(), p, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) setGroupMembers(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in SetMembersInput
	if !decodeBody(w, r, &in) {
		return
	}
	g, err := h.svc.SetGroupMembers(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, g)
}

func (h *Handler) getRestrictions(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	groupIDs, err := h.svc.GetRestrictions(r.Context(), p, r.PathValue("courseId"),
		r.URL.Query().Get("content_type"), r.URL.Query().Get("content_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"group_ids": groupIDs})
}

func (h *Handler) setRestrictions(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in struct {
		ContentType string   `json:"content_type"`
		ContentID   string   `json:"content_id"`
		GroupIDs    []string `json:"group_ids"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	groupIDs, err := h.svc.SetRestrictions(r.Context(), p, r.PathValue("courseId"), in.ContentType, in.ContentID, in.GroupIDs)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"group_ids": groupIDs})
}

func writeError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden), errors.Is(err, courseaccess.ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, courseaccess.ErrNotFound):
		httpapi.NotFound(w, "course.not_found", "Course not found")
	case errors.Is(err, ErrCohortNotFound):
		httpapi.NotFound(w, "cohort.not_found", "Cohort not found")
	case errors.Is(err, ErrGroupNotFound):
		httpapi.NotFound(w, "group.not_found", "Group not found")
	case errors.Is(err, ErrInvalidContentType):
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"content_type": "is not supported"})
	default:
		httpapi.Internal(w)
	}
}
