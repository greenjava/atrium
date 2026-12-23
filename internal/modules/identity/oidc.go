package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/jwaechter/atrium/internal/platform/httpapi"
	"github.com/jwaechter/atrium/internal/platform/idgen"
)

// OIDCOptions configures the OpenID Connect provider.
type OIDCOptions struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

// OIDCHandler handles OIDC login and callback.
type OIDCHandler struct {
	svc       *Service
	oauth     oauth2.Config
	verifier  *oidc.IDTokenVerifier
	publicURL string
	secure    bool
	ttl       time.Duration
}

// NewOIDCHandler performs OIDC discovery and builds the handler.
func NewOIDCHandler(ctx context.Context, svc *Service, opts OIDCOptions, publicURL string, secure bool, ttl time.Duration) (*OIDCHandler, error) {
	if strings.TrimSpace(opts.Issuer) == "" || strings.TrimSpace(opts.ClientID) == "" {
		return nil, fmt.Errorf("identity: OIDC issuer and client id are required")
	}
	provider, err := oidc.NewProvider(ctx, opts.Issuer)
	if err != nil {
		return nil, fmt.Errorf("identity: OIDC discovery: %w", err)
	}
	publicURL = strings.TrimRight(publicURL, "/")
	redirect := strings.TrimSpace(opts.RedirectURL)
	if redirect == "" {
		redirect = publicURL + "/api/v1/auth/oidc/callback"
	}
	cfg := oauth2.Config{
		ClientID:     opts.ClientID,
		ClientSecret: opts.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  redirect,
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
	}
	return &OIDCHandler{
		svc:       svc,
		oauth:     cfg,
		verifier:  provider.Verifier(&oidc.Config{ClientID: opts.ClientID}),
		publicURL: publicURL,
		secure:    secure,
		ttl:       ttl,
	}, nil
}

// ProviderInfo is exposed by the public providers endpoint.
type ProviderInfo struct {
	OIDCEnabled bool   `json:"oidc_enabled"`
	OIDCLabel   string `json:"oidc_label,omitempty"`
	OIDCLogin   string `json:"oidc_login_url,omitempty"`
	SAMLEnabled bool   `json:"saml_enabled"`
	SAMLLabel   string `json:"saml_label,omitempty"`
	SAMLLogin   string `json:"saml_login_url,omitempty"`
}

// RegisterProviderRoute exposes configured login providers.
func RegisterProviderRoute(mux *http.ServeMux, info ProviderInfo) {
	mux.HandleFunc("GET /api/v1/auth/providers", func(w http.ResponseWriter, _ *http.Request) {
		httpapi.JSON(w, http.StatusOK, info)
	})
}

// RegisterRoutes registers OIDC login and callback routes.
func (h *OIDCHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/auth/oidc/login", h.login)
	mux.HandleFunc("GET /api/v1/auth/oidc/callback", h.callback)
}

func (h *OIDCHandler) login(w http.ResponseWriter, r *http.Request) {
	state, err := idgen.Token(24)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	nonce, err := idgen.Token(24)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	h.setStateCookie(w, "atrium_oidc_state", state)
	h.setStateCookie(w, "atrium_oidc_nonce", nonce)
	http.Redirect(w, r, h.oauth.AuthCodeURL(state, oidc.Nonce(nonce)), http.StatusFound)
}

func (h *OIDCHandler) callback(w http.ResponseWriter, r *http.Request) {
	stateCookie, err := r.Cookie("atrium_oidc_state")
	if err != nil || stateCookie.Value == "" || r.URL.Query().Get("state") != stateCookie.Value {
		httpapi.BadRequest(w, "auth.oidc_state_invalid", "Invalid OIDC state", nil)
		return
	}
	nonceCookie, err := r.Cookie("atrium_oidc_nonce")
	if err != nil || nonceCookie.Value == "" {
		httpapi.BadRequest(w, "auth.oidc_state_invalid", "Invalid OIDC state", nil)
		return
	}
	h.clearStateCookies(w)
	code := r.URL.Query().Get("code")
	if code == "" {
		httpapi.BadRequest(w, "auth.oidc_code_missing", "Missing authorization code", nil)
		return
	}
	token, err := h.oauth.Exchange(r.Context(), code)
	if err != nil {
		httpapi.WriteError(w, http.StatusBadGateway, "auth.oidc_exchange_failed", "Could not exchange authorization code", nil)
		return
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		httpapi.WriteError(w, http.StatusBadGateway, "auth.oidc_token_missing", "Missing ID token", nil)
		return
	}
	idToken, err := h.verifier.Verify(r.Context(), rawIDToken)
	if err != nil {
		httpapi.WriteError(w, http.StatusUnauthorized, "auth.oidc_token_invalid", "Invalid ID token", nil)
		return
	}
	var claims struct {
		Nonce             string `json:"nonce"`
		Email             string `json:"email"`
		EmailVerified     bool   `json:"email_verified"`
		Name              string `json:"name"`
		PreferredUsername string `json:"preferred_username"`
	}
	if err := idToken.Claims(&claims); err != nil {
		httpapi.WriteError(w, http.StatusUnauthorized, "auth.oidc_token_invalid", "Invalid ID token claims", nil)
		return
	}
	if claims.Nonce != nonceCookie.Value {
		httpapi.WriteError(w, http.StatusUnauthorized, "auth.oidc_nonce_invalid", "Invalid OIDC nonce", nil)
		return
	}
	email := claims.Email
	if email == "" && strings.Contains(claims.PreferredUsername, "@") {
		email = claims.PreferredUsername
	}
	session, err := h.svc.LoginWithExternalIdentity(r.Context(), "oidc", idToken.Subject, email, claims.Name, claims.EmailVerified)
	if err != nil {
		if errors.Is(err, ErrExternalEmail) {
			httpapi.BadRequest(w, "auth.oidc_email_unverified", "OIDC provider did not supply a verified email", nil)
			return
		}
		httpapi.Internal(w)
		return
	}
	setSessionCookie(w, session, h.ttl, h.secure)
	http.Redirect(w, r, h.publicURL+"/", http.StatusSeeOther)
}

func (h *OIDCHandler) setStateCookie(w http.ResponseWriter, name, value string) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is configurable for local HTTP development
		Name: name, Value: value, Path: "/api/v1/auth/oidc/", HttpOnly: true,
		Secure: h.secure, SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
}

func (h *OIDCHandler) clearStateCookies(w http.ResponseWriter) {
	for _, name := range []string{"atrium_oidc_state", "atrium_oidc_nonce"} {
		http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is configurable for local HTTP development
			Name: name, Value: "", Path: "/api/v1/auth/oidc/", MaxAge: -1,
			HttpOnly: true, Secure: h.secure, SameSite: http.SameSiteLaxMode,
		})
	}
}
