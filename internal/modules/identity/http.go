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
	mux.HandleFunc("POST /api/v1/auth/mfa/verify", h.verifyMFA)
}

// RegisterProtectedRoutes registers authenticated auth routes wrapped with mw.
func (h *Handler) RegisterProtectedRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("POST /api/v1/auth/logout", mw(http.HandlerFunc(h.logout)))
	mux.Handle("GET /api/v1/auth/me", mw(http.HandlerFunc(h.me)))
	mux.Handle("GET /api/v1/auth/mfa", mw(http.HandlerFunc(h.mfaStatus)))
	mux.Handle("POST /api/v1/auth/mfa/setup", mw(http.HandlerFunc(h.mfaSetup)))
	mux.Handle("POST /api/v1/auth/mfa/enable", mw(http.HandlerFunc(h.mfaEnable)))
	mux.Handle("POST /api/v1/auth/mfa/disable", mw(http.HandlerFunc(h.mfaDisable)))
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
	session, challenge, err := h.svc.LoginWithChallenge(r.Context(), req.Email, req.Password)
	if err != nil {
		h.serviceError(w, err)
		return
	}
	if challenge != "" {
		httpapi.JSON(w, http.StatusOK, map[string]any{
			"mfa_required":    true,
			"challenge_token": challenge,
		})
		return
	}
	h.setSessionCookie(w, session)
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"user":       session.User,
		"csrf_token": session.CSRFToken,
	})
}

func (h *Handler) verifyMFA(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChallengeToken string `json:"challenge_token"`
		Code           string `json:"code"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		h.decodeError(w, err)
		return
	}
	session, err := h.svc.VerifyMFA(r.Context(), req.ChallengeToken, req.Code)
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

func (h *Handler) mfaStatus(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	enabled, err := h.svc.MFAEnabled(r.Context(), p.UserID)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"enabled": enabled})
}

func (h *Handler) mfaSetup(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	secret, uri, err := h.svc.SetupMFA(r.Context(), p.UserID, p.Email)
	if err != nil {
		h.serviceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"secret": secret, "otpauth_url": uri})
}

func (h *Handler) mfaEnable(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		h.decodeError(w, err)
		return
	}
	if err := h.svc.EnableMFA(r.Context(), p.UserID, req.Code); err != nil {
		h.serviceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) mfaDisable(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		h.decodeError(w, err)
		return
	}
	if err := h.svc.DisableMFA(r.Context(), p.UserID, req.Password, req.Code); err != nil {
		h.serviceError(w, err)
		return
	}
	httpapi.NoContent(w)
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
	setSessionCookie(w, session, h.sessionTTL, h.secure)
}

func setSessionCookie(w http.ResponseWriter, session Session, ttl time.Duration, secure bool) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is configurable for local HTTP development
		Name:     SessionCookieName,
		Value:    session.Token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(ttl.Seconds()),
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
	case errors.Is(err, ErrInvalidMFACode):
		httpapi.Unauthorized(w, "auth.invalid_mfa_code", "Invalid authentication code")
	case errors.Is(err, ErrInvalidMFAChallenge):
		httpapi.Unauthorized(w, "auth.mfa_challenge_invalid", "MFA challenge is invalid or expired")
	case errors.Is(err, ErrMFANotSetup):
		httpapi.BadRequest(w, "auth.mfa_not_setup", "MFA is not set up", nil)
	case errors.Is(err, ErrMFAAlreadyEnabled):
		httpapi.Conflict(w, "auth.mfa_already_enabled", "MFA is already enabled", nil)
	case errors.Is(err, ErrMFARequired):
		httpapi.Unauthorized(w, "auth.mfa_required", "Multi-factor authentication required")
	default:
		httpapi.Internal(w)
	}
}
