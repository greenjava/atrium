package quizzes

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

// Handler exposes question bank, quiz and attempt HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a quizzes HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers quiz routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/courses/{courseId}/questions", mw(http.HandlerFunc(h.listQuestions)))
	mux.Handle("POST /api/v1/courses/{courseId}/questions", mw(http.HandlerFunc(h.createQuestion)))
	mux.Handle("PUT /api/v1/questions/{id}", mw(http.HandlerFunc(h.updateQuestion)))
	mux.Handle("DELETE /api/v1/questions/{id}", mw(http.HandlerFunc(h.deleteQuestion)))
	mux.Handle("POST /api/v1/questions/{id}/attachment", mw(http.HandlerFunc(h.uploadAttachment)))
	mux.Handle("GET /api/v1/questions/{id}/attachment", mw(http.HandlerFunc(h.getAttachment)))
	mux.Handle("DELETE /api/v1/questions/{id}/attachment", mw(http.HandlerFunc(h.deleteAttachment)))
	mux.Handle("GET /api/v1/courses/{courseId}/quizzes", mw(http.HandlerFunc(h.listQuizzes)))
	mux.Handle("POST /api/v1/courses/{courseId}/quizzes", mw(http.HandlerFunc(h.createQuiz)))
	mux.Handle("GET /api/v1/quizzes/{id}", mw(http.HandlerFunc(h.getQuiz)))
	mux.Handle("PATCH /api/v1/quizzes/{id}", mw(http.HandlerFunc(h.updateQuiz)))
	mux.Handle("DELETE /api/v1/quizzes/{id}", mw(http.HandlerFunc(h.deleteQuiz)))
	mux.Handle("PUT /api/v1/quizzes/{id}/questions", mw(http.HandlerFunc(h.setQuizQuestions)))
	mux.Handle("POST /api/v1/quizzes/{id}/attempts", mw(http.HandlerFunc(h.submitAttempt)))
	mux.Handle("GET /api/v1/quizzes/{id}/attempts", mw(http.HandlerFunc(h.listAttempts)))
	mux.Handle("GET /api/v1/quiz-attempts/{id}", mw(http.HandlerFunc(h.getAttempt)))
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

func (h *Handler) listQuestions(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	items, err := h.svc.ListQuestions(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"questions": items})
}

func (h *Handler) createQuestion(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in QuestionInput
	if !decodeBody(w, r, &in) {
		return
	}
	q, err := h.svc.CreateQuestion(r.Context(), p, r.PathValue("courseId"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, q)
}

func (h *Handler) updateQuestion(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in QuestionInput
	if !decodeBody(w, r, &in) {
		return
	}
	q, err := h.svc.UpdateQuestion(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, q)
}

func (h *Handler) deleteQuestion(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteQuestion(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAttachmentBytes+(1<<20))
	if err := r.ParseMultipartForm(maxAttachmentBytes + (1 << 20)); err != nil { //nolint:gosec // body is bounded with MaxBytesReader above
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "must be an image up to 5 MiB"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "is required"})
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxAttachmentBytes+1))
	if err != nil {
		httpapi.BadRequest(w, "validation_error", "Invalid upload", map[string]string{"file": "could not be read"})
		return
	}
	attachment, err := h.svc.UploadQuestionAttachment(r.Context(), p, r.PathValue("id"), header.Filename, data)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, attachment)
}

func (h *Handler) getAttachment(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	attachment, reader, err := h.svc.GetQuestionAttachment(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = reader.Close() }()
	w.Header().Set("Content-Type", attachment.MimeType)
	w.Header().Set("Content-Disposition", `inline; filename*=UTF-8''`+url.PathEscape(attachment.FileName))
	w.Header().Set("Content-Length", strconv.Itoa(attachment.FileSize))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, reader)
}

func (h *Handler) deleteAttachment(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteQuestionAttachment(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) listQuizzes(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	items, err := h.svc.ListQuizzes(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"quizzes": items})
}

func (h *Handler) createQuiz(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in CreateQuizInput
	if !decodeBody(w, r, &in) {
		return
	}
	quiz, err := h.svc.CreateQuiz(r.Context(), p, r.PathValue("courseId"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, quiz)
}

func (h *Handler) getQuiz(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	detail, err := h.svc.GetQuiz(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, detail)
}

func (h *Handler) updateQuiz(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in UpdateQuizInput
	if !decodeBody(w, r, &in) {
		return
	}
	quiz, err := h.svc.UpdateQuiz(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, quiz)
}

func (h *Handler) deleteQuiz(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteQuiz(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) setQuizQuestions(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in SetQuestionsInput
	if !decodeBody(w, r, &in) {
		return
	}
	detail, err := h.svc.SetQuizQuestions(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, detail)
}

func (h *Handler) submitAttempt(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in SubmitAttemptInput
	if !decodeBody(w, r, &in) {
		return
	}
	attempt, err := h.svc.SubmitAttempt(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, attempt)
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

func writeServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden), errors.Is(err, courseaccess.ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, courseaccess.ErrNotFound):
		httpapi.NotFound(w, "course.not_found", "Course not found")
	case errors.Is(err, ErrQuestionNotFound):
		httpapi.NotFound(w, "question.not_found", "Question not found")
	case errors.Is(err, ErrAttachmentNotFound):
		httpapi.NotFound(w, "question_attachment_not_found", "Question attachment not found")
	case errors.Is(err, ErrQuizNotFound):
		httpapi.NotFound(w, "quiz.not_found", "Quiz not found")
	case errors.Is(err, ErrAttemptNotFound):
		httpapi.NotFound(w, "attempt.not_found", "Attempt not found")
	case errors.Is(err, ErrQuestionInUse):
		httpapi.Conflict(w, "question.in_use", "Question is used by a quiz", nil)
	case errors.Is(err, ErrAttemptsExhausted):
		httpapi.Conflict(w, "quiz.attempts_exhausted", "No attempts remaining for this quiz", nil)
	case errors.Is(err, ErrQuizClosed):
		httpapi.Conflict(w, "quiz.closed", "This quiz is closed", nil)
	case errors.Is(err, ErrQuizEmpty):
		httpapi.Conflict(w, "quiz.empty", "This quiz has no questions", nil)
	default:
		httpapi.Internal(w)
	}
}
