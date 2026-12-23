package gradebook

import (
	"errors"
	"net/http"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes gradebook HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a gradebook HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers gradebook routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/courses/{courseId}/gradebook", mw(http.HandlerFunc(h.get)))
	mux.Handle("POST /api/v1/courses/{courseId}/gradebook/items", mw(http.HandlerFunc(h.createItem)))
	mux.Handle("PATCH /api/v1/gradebook/items/{id}", mw(http.HandlerFunc(h.updateItem)))
	mux.Handle("DELETE /api/v1/gradebook/items/{id}", mw(http.HandlerFunc(h.deleteItem)))
	mux.Handle("PUT /api/v1/gradebook/items/{id}/grades/{userID}", mw(http.HandlerFunc(h.setGrade)))
	mux.Handle("POST /api/v1/courses/{courseId}/gradebook/categories", mw(http.HandlerFunc(h.createCategory)))
	mux.Handle("PATCH /api/v1/gradebook/categories/{id}", mw(http.HandlerFunc(h.updateCategory)))
	mux.Handle("DELETE /api/v1/gradebook/categories/{id}", mw(http.HandlerFunc(h.deleteCategory)))
	mux.Handle("PUT /api/v1/gradebook/categories/{id}/items", mw(http.HandlerFunc(h.setCategoryItems)))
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

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	book, err := h.svc.Get(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, book)
}

func (h *Handler) createItem(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateItemInput
	if !decodeBody(w, r, &in) {
		return
	}
	item, err := h.svc.CreateItem(r.Context(), p, r.PathValue("courseId"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, item)
}

func (h *Handler) updateItem(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateItemInput
	if !decodeBody(w, r, &in) {
		return
	}
	item, err := h.svc.UpdateItem(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, item)
}

func (h *Handler) deleteItem(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteItem(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) setGrade(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in SetGradeInput
	if !decodeBody(w, r, &in) {
		return
	}
	grade, err := h.svc.SetGrade(r.Context(), p, r.PathValue("id"), r.PathValue("userID"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, grade)
}

func (h *Handler) createCategory(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CategoryInput
	if !decodeBody(w, r, &in) {
		return
	}
	category, err := h.svc.CreateCategory(r.Context(), p, r.PathValue("courseId"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, category)
}

func (h *Handler) updateCategory(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateCategoryInput
	if !decodeBody(w, r, &in) {
		return
	}
	category, err := h.svc.UpdateCategory(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, category)
}

func (h *Handler) deleteCategory(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteCategory(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) setCategoryItems(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in SetCategoryItemsInput
	if !decodeBody(w, r, &in) {
		return
	}
	category, err := h.svc.SetCategoryItems(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, category)
}

func writeServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden), errors.Is(err, courseaccess.ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, courseaccess.ErrNotFound):
		httpapi.NotFound(w, "course.not_found", "Course not found")
	case errors.Is(err, ErrItemNotFound):
		httpapi.NotFound(w, "grade_item.not_found", "Grade item not found")
	case errors.Is(err, ErrStudentNotFound):
		httpapi.NotFound(w, "student.not_found", "Student not found")
	case errors.Is(err, ErrCategoryNotFound):
		httpapi.NotFound(w, "grade_category.not_found", "Gradebook category not found")
	default:
		httpapi.Internal(w)
	}
}
