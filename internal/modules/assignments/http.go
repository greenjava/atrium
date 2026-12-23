package assignments

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

const maxSubmissionRequestBytes = maxSubmissionFileBytes + (1 << 20)

// Handler exposes assignment HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns an assignments HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers assignment routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/courses/{courseId}/assignments", mw(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/courses/{courseId}/assignments", mw(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/v1/assignments/{id}", mw(http.HandlerFunc(h.get)))
	mux.Handle("PATCH /api/v1/assignments/{id}", mw(http.HandlerFunc(h.update)))
	mux.Handle("DELETE /api/v1/assignments/{id}", mw(http.HandlerFunc(h.remove)))
	mux.Handle("PUT /api/v1/assignments/{id}/submission", mw(http.HandlerFunc(h.submit)))
	mux.Handle("POST /api/v1/assignments/{id}/submission/files", mw(http.HandlerFunc(h.uploadFile)))
	mux.Handle("DELETE /api/v1/assignments/{id}/submission/files/{fileID}", mw(http.HandlerFunc(h.deleteFile)))
	mux.Handle("GET /api/v1/assignments/{id}/submission/files/{fileID}", mw(http.HandlerFunc(h.downloadFile)))
	mux.Handle("POST /api/v1/assignments/{id}/submissions/{userID}/grade", mw(http.HandlerFunc(h.grade)))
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
	items, err := h.svc.List(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"assignments": items})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateInput
	if !decodeBody(w, r, &in) {
		return
	}
	a, err := h.svc.Create(r.Context(), p, r.PathValue("courseId"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, a)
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
	var in UpdateInput
	if !decodeBody(w, r, &in) {
		return
	}
	a, err := h.svc.Update(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, a)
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

func (h *Handler) submit(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in SubmitInput
	if !decodeBody(w, r, &in) {
		return
	}
	sub, err := h.svc.Submit(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, sub)
}

func (h *Handler) uploadFile(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSubmissionRequestBytes)
	if err := r.ParseMultipartForm(1 << 20); err != nil { //nolint:gosec // body size is bounded by MaxBytesReader above
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "validation_error", "Validation failed",
			map[string]string{"file": "multipart form with a file field is required"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"file": "is required"})
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxSubmissionFileBytes+1))
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"file": "could not be read"})
		return
	}
	if len(data) > maxSubmissionFileBytes {
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"file": "must be at most 10 MiB"})
		return
	}
	saved, err := h.svc.UploadSubmissionFile(r.Context(), p, r.PathValue("id"), header.Filename, data)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, saved)
}

func (h *Handler) deleteFile(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteSubmissionFile(r.Context(), p, r.PathValue("id"), r.PathValue("fileID")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) downloadFile(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	file, reader, err := h.svc.GetSubmissionFile(r.Context(), p, r.PathValue("id"), r.PathValue("fileID"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = reader.Close() }()
	w.Header().Set("Content-Type", file.MimeType)
	w.Header().Set("Content-Length", strconv.Itoa(file.FileSize))
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": file.FileName})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, reader) //nolint:gosec // attachment download with Content-Disposition and nosniff
}

func (h *Handler) grade(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in GradeInput
	if !decodeBody(w, r, &in) {
		return
	}
	sub, err := h.svc.Grade(r.Context(), p, r.PathValue("id"), r.PathValue("userID"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, sub)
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
	case errors.Is(err, ErrAssignmentNotFound):
		httpapi.NotFound(w, "assignment.not_found", "Assignment not found")
	case errors.Is(err, ErrSubmissionNotFound):
		httpapi.NotFound(w, "submission.not_found", "Submission not found")
	case errors.Is(err, ErrSubmissionFileNotFound):
		httpapi.NotFound(w, "submission_file.not_found", "Submission file not found")
	default:
		httpapi.Internal(w)
	}
}
