package scorm

import (
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

const contentCSP = "default-src 'self' data: blob:; script-src 'self' 'unsafe-inline' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'self'"

const runtimeJS = `(function () {
  var script = document.currentScript;
  var pkg = script.getAttribute('data-package');
  var csrf = script.getAttribute('data-csrf');
  var values = {};
  function persist() {
    var rawStatus = String(values['cmi.core.lesson_status'] || values['cmi.completion_status'] || 'incomplete').toLowerCase();
    var status = 'incomplete';
    if (rawStatus === 'passed' || rawStatus === 'failed' || rawStatus === 'completed') { status = rawStatus; }
    if (String(values['cmi.success_status'] || '').toLowerCase() === 'passed' && status === 'incomplete') { status = 'passed'; }
    if (String(values['cmi.success_status'] || '').toLowerCase() === 'failed' && status === 'incomplete') { status = 'failed'; }
    var score = parseInt(values['cmi.core.score.raw'] || values['cmi.score.raw'] || '0', 10);
    var max = parseInt(values['cmi.core.score.max'] || values['cmi.score.max'] || '0', 10);
    if (!isFinite(score) || score < 0) { score = 0; }
    if (!isFinite(max) || max < 0) { max = 0; }
    fetch('/api/v1/scorm/' + encodeURIComponent(pkg) + '/attempt', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
      body: JSON.stringify({ status: status, score: score, max_score: max })
    }).catch(function () {});
  }
  window.API = {
    LMSInitialize: function () { return 'true'; },
    LMSFinish: function () { persist(); return 'true'; },
    LMSGetValue: function (key) { return values[key] !== undefined ? String(values[key]) : ''; },
    LMSSetValue: function (key, value) { values[key] = value; return 'true'; },
    LMSCommit: function () { persist(); return 'true'; },
    LMSGetLastError: function () { return '0'; },
    LMSGetErrorString: function () { return ''; },
    LMSGetDiagnostic: function () { return ''; }
  };
  window.API_1484_11 = {
    Initialize: function () { return 'true'; },
    Terminate: function () { persist(); return 'true'; },
    GetValue: function (key) { return values[key] !== undefined ? String(values[key]) : ''; },
    SetValue: function (key, value) { values[key] = value; return 'true'; },
    Commit: function () { persist(); return 'true'; },
    GetLastError: function () { return '0'; },
    GetErrorString: function () { return ''; },
    GetDiagnostic: function () { return ''; }
  };
})();`

var launchTemplate = template.Must(template.New("scorm-launch").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
</head>
<body style="margin:0">
<script src="/api/v1/scorm/runtime.js" data-package="{{.PackageID}}" data-csrf="{{.CSRF}}"></script>
<iframe src="{{.LaunchURL}}" title="{{.Title}}" style="border:0;width:100vw;height:100vh"></iframe>
</body>
</html>`))

// Handler exposes SCORM package HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a SCORM HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers SCORM routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.HandleFunc("GET /api/v1/scorm/runtime.js", h.runtime)
	mux.Handle("GET /api/v1/courses/{courseId}/scorm", mw(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/v1/courses/{courseId}/scorm", mw(http.HandlerFunc(h.upload)))
	mux.Handle("GET /api/v1/scorm/{id}", mw(http.HandlerFunc(h.get)))
	mux.Handle("DELETE /api/v1/scorm/{id}", mw(http.HandlerFunc(h.delete)))
	mux.Handle("GET /api/v1/scorm/{id}/launch", mw(http.HandlerFunc(h.launch)))
	mux.Handle("GET /api/v1/scorm/{id}/content/{path...}", mw(http.HandlerFunc(h.content)))
	mux.Handle("GET /api/v1/scorm/{id}/attempt", mw(http.HandlerFunc(h.getAttempt)))
	mux.Handle("POST /api/v1/scorm/{id}/attempt", mw(http.HandlerFunc(h.saveAttempt)))
	mux.Handle("GET /api/v1/scorm/{id}/attempts", mw(http.HandlerFunc(h.listAttempts)))
}

func (h *Handler) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
	}
	return p, ok
}

func (h *Handler) runtime(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	_, _ = io.WriteString(w, runtimeJS)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	packages, err := h.svc.List(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"packages": packages})
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPackageBytes+(1<<20))
	if err := r.ParseMultipartForm(maxPackageBytes + (1 << 20)); err != nil { //nolint:gosec // body is bounded with MaxBytesReader above
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "must be a valid SCORM zip archive up to 20 MiB"})
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "is required"})
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxPackageBytes+1))
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "could not be read"})
		return
	}
	pkg, err := h.svc.Upload(r.Context(), p, r.PathValue("courseId"), r.FormValue("title"), data)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, pkg)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	pkg, err := h.svc.Get(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, pkg)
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

func (h *Handler) launch(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	pkg, err := h.svc.Get(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	segments := strings.Split(pkg.LaunchPath, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	launchURL := "/api/v1/scorm/" + url.PathEscape(pkg.ID) + "/content/" + strings.Join(segments, "/")
	setContentHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := launchTemplate.Execute(w, map[string]any{
		"Title": pkg.Title, "PackageID": pkg.ID, "CSRF": p.CSRFToken, "LaunchURL": launchURL,
	}); err != nil {
		httpapi.Internal(w)
	}
}

func (h *Handler) content(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	content, err := h.svc.OpenContent(r.Context(), p, r.PathValue("id"), r.PathValue("path"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	setContentHeaders(w)
	w.Header().Set("Content-Type", content.MimeType)
	w.Header().Set("Content-Length", strconv.Itoa(len(content.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content.Data)
}

func setContentHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Security-Policy", contentCSP)
}

func (h *Handler) getAttempt(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	attempt, err := h.svc.GetAttempt(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, attempt)
}

func (h *Handler) saveAttempt(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in AttemptInput
	if err := httpapi.DecodeJSON(w, r, &in); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return
	}
	attempt, err := h.svc.UpsertAttempt(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, attempt)
}

func (h *Handler) listAttempts(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	attempts, err := h.svc.ListAttempts(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"attempts": attempts})
}

func writeServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrInvalidPackage):
		httpapi.BadRequest(w, "scorm_invalid_package", "Invalid SCORM package", map[string]string{"file": err.Error()})
	case errors.Is(err, ErrInvalidStatus):
		httpapi.BadRequest(w, "validation_error", "Validation failed", map[string]string{"status": "must be incomplete, completed, passed or failed"})
	case errors.Is(err, ErrForbidden), errors.Is(err, courseaccess.ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, courseaccess.ErrNotFound):
		httpapi.NotFound(w, "course_not_found", "Course not found")
	case errors.Is(err, ErrPackageNotFound):
		httpapi.NotFound(w, "scorm_package_not_found", "SCORM package not found")
	case errors.Is(err, ErrContentNotFound):
		httpapi.NotFound(w, "scorm_content_not_found", "SCORM content not found")
	default:
		httpapi.Internal(w)
	}
}
