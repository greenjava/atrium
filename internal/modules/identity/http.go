package identity

import (
	"errors"
	"net/http"
	"time"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

// Handler exposes authentication endpoints.
type Handler struct {
	svc        *Service
	sessionTTL time.Duration
	secure     bool
}

// NewHandler returns an identity HTTP handler.
func NewHandler(svc *Service, sessionTTL time.Duration, cookieSecure bool) *Handler {
	return &Handler{svc: svc, sessionTTL: sessionTTL, secure: cookieSecure}
}

// RegisterPublicRoutes registers unauthenticated auth routes.
func (h *Handler) RegisterPublicRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/register", h.register)
	mux.HandleFunc("POST /api/v1/auth/login", h.login)
	mux.HandleFunc("POST /api/v1/auth/password/forgot", h.forgotPassword)
	mux.HandleFunc("POST /api/v1/auth/password/reset", h.resetPassword)
}

// RegisterProtectedRoutes registers authenticated auth routes wrapped with mw.
func (h *Handler) RegisterProtectedRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("POST /api/v1/auth/logout", mw(http.HandlerFunc(h.logout)))
	mux.Handle("GET /api/v1/auth/me", mw(http.HandlerFunc(h.me)))
}

type credentialsRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
		InviteToken string `json:"invite_token"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		h.decodeError(w, err)
		return
	}
	session, err := h.svc.Register(r.Context(), RegisterInput{
		Email: req.Email, Password: req.Password, DisplayName: req.DisplayName, InviteToken: req.InviteToken,
	})
	if err != nil {
		h.serviceError(w, err)
		return
	}
	h.setSessionCookie(w, session)
	httpapi.JSON(w, http.StatusCreated, map[string]any{
		"user":       session.User,
		"csrf_token": session.CSRFToken,
	})
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		h.decodeError(w, err)
		return
	}
	session, err := h.svc.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		h.serviceError(w, err)
		return
	}
	h.setSessionCookie(w, session)
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"user":       session.User,
		"csrf_token": session.CSRFToken,
	})
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookieName); err == nil {
		if err := h.svc.Logout(r.Context(), cookie.Value); err != nil {
			httpapi.Internal(w)
			return
		}
	}
	h.clearSessionCookie(w)
	httpapi.NoContent(w)
}

func (h *Handler) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		h.decodeError(w, err)
		return
	}
	if err := h.svc.RequestPasswordReset(r.Context(), req.Email); err != nil {
		h.serviceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		h.decodeError(w, err)
		return
	}
	if err := h.svc.ResetPassword(r.Context(), req.Token, req.Password); err != nil {
		h.serviceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id":           p.UserID,
			"email":        p.Email,
			"display_name": p.DisplayName,
		},
		"role":       p.Role,
		"org_id":     p.OrgID,
		"csrf_token": p.CSRFToken,
	})
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, session Session) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is configurable for local HTTP development
		Name:     SessionCookieName,
		Value:    session.Token,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(h.sessionTTL.Seconds()),
	})
}

func (h *Handler) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is configurable for local HTTP development
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   h.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (h *Handler) decodeError(w http.ResponseWriter, err error) {
	if httpapi.IsTooLarge(err) {
		httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
		return
	}
	httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
}

func (h *Handler) serviceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrEmailTaken):
		httpapi.Conflict(w, "auth.email_taken", "Email is already registered", map[string]string{"email": "already registered"})
	case errors.Is(err, ErrInvalidCredentials):
		httpapi.Unauthorized(w, "auth.invalid_credentials", "Invalid email or password")
	case errors.Is(err, ErrInvalidSession):
		httpapi.Unauthorized(w, "auth.invalid_session", "Session is invalid or expired")
	default:
		httpapi.Internal(w)
	}
}
