package forums

import (
	"errors"
	"net/http"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes forum HTTP endpoints.
type Handler struct{ svc *Service }

// NewHandler returns a forums HTTP handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterRoutes registers forum routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/courses/{courseId}/forums", mw(http.HandlerFunc(h.listForums)))
	mux.Handle("POST /api/v1/courses/{courseId}/forums", mw(http.HandlerFunc(h.createForum)))
	mux.Handle("GET /api/v1/forums/{id}", mw(http.HandlerFunc(h.getForum)))
	mux.Handle("PATCH /api/v1/forums/{id}", mw(http.HandlerFunc(h.updateForum)))
	mux.Handle("DELETE /api/v1/forums/{id}", mw(http.HandlerFunc(h.deleteForum)))
	mux.Handle("POST /api/v1/forums/{id}/discussions", mw(http.HandlerFunc(h.createDiscussion)))
	mux.Handle("GET /api/v1/discussions/{id}", mw(http.HandlerFunc(h.getDiscussion)))
	mux.Handle("DELETE /api/v1/discussions/{id}", mw(http.HandlerFunc(h.deleteDiscussion)))
	mux.Handle("POST /api/v1/discussions/{id}/posts", mw(http.HandlerFunc(h.createPost)))
	mux.Handle("DELETE /api/v1/posts/{id}", mw(http.HandlerFunc(h.deletePost)))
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

func (h *Handler) listForums(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	items, err := h.svc.ListForums(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"forums": items})
}

func (h *Handler) createForum(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in ForumInput
	if !decodeBody(w, r, &in) {
		return
	}
	f, err := h.svc.CreateForum(r.Context(), p, r.PathValue("courseId"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, f)
}

func (h *Handler) getForum(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	d, err := h.svc.GetForum(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, d)
}

func (h *Handler) updateForum(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateForumInput
	if !decodeBody(w, r, &in) {
		return
	}
	f, err := h.svc.UpdateForum(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, f)
}

func (h *Handler) deleteForum(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteForum(r.Context(), p, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) createDiscussion(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in DiscussionInput
	if !decodeBody(w, r, &in) {
		return
	}
	d, err := h.svc.CreateDiscussion(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, d)
}

func (h *Handler) getDiscussion(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	d, err := h.svc.GetDiscussion(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, d)
}

func (h *Handler) deleteDiscussion(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteDiscussion(r.Context(), p, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) createPost(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in PostInput
	if !decodeBody(w, r, &in) {
		return
	}
	post, err := h.svc.CreatePost(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, post)
}

func (h *Handler) deletePost(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeletePost(r.Context(), p, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	httpapi.NoContent(w)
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
	case errors.Is(err, ErrForumNotFound):
		httpapi.NotFound(w, "forum.not_found", "Forum not found")
	case errors.Is(err, ErrDiscussionNotFound):
		httpapi.NotFound(w, "discussion.not_found", "Discussion not found")
	case errors.Is(err, ErrPostNotFound):
		httpapi.NotFound(w, "post.not_found", "Post not found")
	default:
		httpapi.Internal(w)
	}
}
