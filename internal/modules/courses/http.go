package courses

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

const maxImageRequestBytes = maxImageBytes + (1 << 20)

// Handler exposes course HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a courses HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers course routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/courses", mw(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/courses", mw(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/courses/{id}", mw(http.HandlerFunc(h.get)))
	mux.Handle("PATCH /api/v1/courses/{id}", mw(http.HandlerFunc(h.update)))
	mux.Handle("DELETE /api/v1/courses/{id}", mw(http.HandlerFunc(h.remove)))
	mux.Handle("POST /api/v1/courses/{id}/sections", mw(http.HandlerFunc(h.createSection)))
	mux.Handle("POST /api/v1/courses/{id}/resources", mw(http.HandlerFunc(h.createResource)))
	mux.Handle("POST /api/v1/courses/{id}/resources/image", mw(http.HandlerFunc(h.uploadImage)))
	mux.Handle("GET /api/v1/courses/{id}/resources/{resourceID}/image", mw(http.HandlerFunc(h.image)))
	mux.Handle("DELETE /api/v1/courses/{id}/resources/{resourceID}", mw(http.HandlerFunc(h.removeResource)))
	mux.Handle("POST /api/v1/courses/{id}/enrolments", mw(http.HandlerFunc(h.enrol)))
	mux.Handle("POST /api/v1/courses/{id}/enrolments/cohort", mw(http.HandlerFunc(h.enrolCohort)))
	mux.Handle("DELETE /api/v1/courses/{id}/enrolments/{userID}", mw(http.HandlerFunc(h.unenrol)))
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

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	courses, err := h.svc.List(r.Context(), p)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"courses": courses})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateCourseInput
	if !decodeBody(w, r, &in) {
		return
	}
	detail, err := h.svc.Create(r.Context(), p, in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, detail)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	detail, err := h.svc.Get(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, detail)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateCourseInput
	if !decodeBody(w, r, &in) {
		return
	}
	course, err := h.svc.Update(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, course)
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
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

func (h *Handler) createSection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateSectionInput
	if !decodeBody(w, r, &in) {
		return
	}
	section, err := h.svc.CreateSection(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, section)
}

func (h *Handler) createResource(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateResourceInput
	if !decodeBody(w, r, &in) {
		return
	}
	resource, err := h.svc.AddResource(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, resource)
}

func (h *Handler) uploadImage(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImageRequestBytes)
	if err := r.ParseMultipartForm(1 << 20); err != nil { //nolint:gosec // body size is bounded by MaxBytesReader above
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "validation_error", "Validation failed",
			map[string]string{"file": "multipart form with section_id, title and file is required"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"file": "is required"})
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"file": "could not be read"})
		return
	}
	if len(data) > maxImageBytes {
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"file": "must be at most 5 MiB"})
		return
	}
	resource, err := h.svc.UploadImageResource(r.Context(), p, r.PathValue("id"), UploadImageInput{
		SectionID: r.FormValue("section_id"),
		Title:     r.FormValue("title"),
		FileName:  header.Filename,
		Data:      data,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, resource)
}

func (h *Handler) image(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	res, reader, err := h.svc.GetImage(r.Context(), p, r.PathValue("id"), r.PathValue("resourceID"), r.URL.Query().Get("size"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = reader.Close() }()
	w.Header().Set("Content-Type", res.MimeType)
	w.Header().Set("Content-Length", strconv.Itoa(res.FileSize))
	disposition := mime.FormatMediaType("inline", map[string]string{"filename": res.FileName})
	if disposition == "" {
		disposition = "inline"
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, reader)
}

func (h *Handler) removeResource(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteResource(r.Context(), p, r.PathValue("id"), r.PathValue("resourceID")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) enrol(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in EnrolInput
	if !decodeBody(w, r, &in) {
		return
	}
	enrolment, err := h.svc.Enrol(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, enrolment)
}

func (h *Handler) enrolCohort(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CohortEnrolInput
	if !decodeBody(w, r, &in) {
		return
	}
	result, err := h.svc.EnrolCohort(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, result)
}

func (h *Handler) unenrol(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.Unenrol(r.Context(), p, r.PathValue("id"), r.PathValue("userID")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func writeServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, ErrCourseNotFound):
		httpapi.NotFound(w, "course.not_found", "Course not found")
	case errors.Is(err, ErrSectionNotFound):
		httpapi.NotFound(w, "section.not_found", "Section not found")
	case errors.Is(err, ErrResourceNotFound):
		httpapi.NotFound(w, "resource.not_found", "Resource not found")
	case errors.Is(err, ErrUserNotFound):
		httpapi.NotFound(w, "user.not_found", "User not found")
	case errors.Is(err, ErrUserNotInOrg):
		httpapi.BadRequest(w, "validation_error", "Validation failed",
			map[string]string{"email": "user is not a member of the organization"})
	case errors.Is(err, ErrCohortNotFound):
		httpapi.NotFound(w, "cohort.not_found", "Cohort not found")
	default:
		httpapi.Internal(w)
	}
}
