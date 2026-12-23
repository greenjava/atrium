package files

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes course file endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a files HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers file routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/courses/{courseId}/files", mw(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/courses/{courseId}/files", mw(http.HandlerFunc(h.upload)))
	mux.Handle("GET /api/v1/files/{id}/download", mw(http.HandlerFunc(h.download)))
	mux.Handle("DELETE /api/v1/files/{id}", mw(http.HandlerFunc(h.delete)))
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
	items, err := h.svc.List(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"files": items})
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFileBytes+(1<<20))
	if err := r.ParseMultipartForm(maxFileBytes + (1 << 20)); err != nil { //nolint:gosec // body is bounded with MaxBytesReader above
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "must be a valid file up to 25 MiB"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "is required"})
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "could not be read"})
		return
	}
	item, err := h.svc.Upload(r.Context(), p, r.PathValue("courseId"), UploadInput{
		FileName: header.Filename, Title: r.FormValue("title"), Description: r.FormValue("description"), Data: data,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, item)
}

func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	file, reader, err := h.svc.Download(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = reader.Close() }()
	w.Header().Set("Content-Type", file.MimeType)
	w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(file.FileName))
	w.Header().Set("Content-Length", strconv.Itoa(file.FileSize))
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, reader)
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

func writeServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden), errors.Is(err, courseaccess.ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, courseaccess.ErrNotFound):
		httpapi.NotFound(w, "course_not_found", "Course not found")
	case errors.Is(err, ErrFileNotFound):
		httpapi.NotFound(w, "file_not_found", "File not found")
	case errors.Is(err, ErrFileContentMissing):
		httpapi.NotFound(w, "file_not_found", "File content not found")
	default:
		httpapi.Internal(w)
	}
}
