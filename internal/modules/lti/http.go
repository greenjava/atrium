package lti

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

var launchFormTemplate = template.Must(template.New("lti-launch").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Launching tool</title></head>
<body>
<form method="post" action="{{.LaunchURL}}">
<input type="hidden" name="id_token" value="{{.IDToken}}">
<input type="hidden" name="state" value="{{.State}}">
<noscript><button type="submit">Continue</button></noscript>
</form>
<script>document.forms[0].submit();</script>
</body>
</html>`))

// Handler exposes LTI 1.3 endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns an LTI HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers LTI routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.HandleFunc("GET /api/v1/lti/jwks", h.jwks)
	mux.HandleFunc("POST /api/v1/lti/token", h.token)
	mux.HandleFunc("GET /api/v1/lti/nrps/memberships", h.memberships)
	mux.HandleFunc("GET /api/v1/lti/ags/lineitems", h.lineItems)
	mux.HandleFunc("POST /api/v1/lti/ags/lineitems/{lineItemID}/scores", h.submitScore)
	mux.HandleFunc("POST /api/v1/lti/deep-link/return", h.deepLinkReturn)
	mux.Handle("GET /api/v1/lti/tools/{id}/deep-link", mw(http.HandlerFunc(h.startDeepLink)))
	mux.Handle("GET /api/v1/courses/{courseId}/lti/deep-links", mw(http.HandlerFunc(h.deepLinks)))
	mux.Handle("GET /api/v1/lti/deep-links/{id}/launch", mw(http.HandlerFunc(h.launchDeepLink)))
	mux.Handle("GET /api/v1/admin/lti-tools", mw(http.HandlerFunc(h.listAdmin)))
	mux.Handle("POST /api/v1/admin/lti-tools", mw(http.HandlerFunc(h.create)))
	mux.Handle("DELETE /api/v1/admin/lti-tools/{id}", mw(http.HandlerFunc(h.delete)))
	mux.Handle("GET /api/v1/lti/tools", mw(http.HandlerFunc(h.listAvailable)))
	mux.Handle("GET /api/v1/lti/tools/{id}/launch", mw(http.HandlerFunc(h.launch)))
	mux.Handle("GET /api/v1/lti/authorize", mw(http.HandlerFunc(h.authorize)))
	mux.Handle("POST /api/v1/lti/authorize", mw(http.HandlerFunc(h.authorize)))
}

func (h *Handler) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
	}
	return p, ok
}

func (h *Handler) jwks(w http.ResponseWriter, r *http.Request) {
	raw, err := h.svc.JWKS(r.Context())
	if err != nil {
		httpapi.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (h *Handler) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, &OAuthError{Code: "invalid_request", Description: "Invalid form submission", Status: http.StatusBadRequest})
		return
	}
	if r.FormValue("grant_type") != "client_credentials" {
		writeOAuthError(w, &OAuthError{Code: "unsupported_grant_type", Description: "grant_type must be client_credentials", Status: http.StatusBadRequest})
		return
	}
	if r.FormValue("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" {
		writeOAuthError(w, &OAuthError{Code: "invalid_request", Description: "client_assertion_type must be jwt-bearer", Status: http.StatusBadRequest})
		return
	}
	grant, err := h.svc.IssueAccessToken(r.Context(), TokenRequest{
		ClientID: r.FormValue("client_id"), Scope: r.FormValue("scope"), Assertion: r.FormValue("client_assertion"),
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpapi.JSON(w, http.StatusOK, grant)
}

func bearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
}

func (h *Handler) memberships(w http.ResponseWriter, r *http.Request) {
	response, err := h.svc.CourseMemberships(r.Context(), bearerToken(r), r.URL.Query().Get("context_id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, response)
}

func (h *Handler) lineItems(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.LineItems(r.Context(), bearerToken(r), r.URL.Query().Get("course_id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, items)
}

func (h *Handler) submitScore(w http.ResponseWriter, r *http.Request) {
	var in ScoreInput
	if err := httpapi.DecodeJSON(w, r, &in); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return
	}
	response, err := h.svc.SubmitScore(r.Context(), bearerToken(r), r.PathValue("lineItemID"), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, response)
}

func writeOAuthError(w http.ResponseWriter, oauthErr *OAuthError) {
	status := oauthErr.Status
	if status == 0 {
		status = http.StatusUnauthorized
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer error="`+oauthErr.Code+`"`)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": oauthErr.Code, "error_description": oauthErr.Description,
	})
}

func (h *Handler) startDeepLink(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	target, err := h.svc.StartDeepLink(r.Context(), p, r.PathValue("id"), r.URL.Query().Get("course_id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	http.Redirect(w, r, target, http.StatusFound) //nolint:gosec // URL is built from a validated registered tool URL
}

func (h *Handler) deepLinks(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	items, err := h.svc.DeepLinks(r.Context(), p, r.PathValue("courseId"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"deep_links": items})
}

func (h *Handler) launchDeepLink(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	target, err := h.svc.InitiateDeepLinkLaunch(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	http.Redirect(w, r, target, http.StatusFound) //nolint:gosec // URL is built from a validated registered tool URL
}

func (h *Handler) deepLinkReturn(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpapi.BadRequest(w, "invalid_request", "Invalid form submission", nil)
		return
	}
	links, courseID, err := h.svc.CompleteDeepLink(r.Context(), r.FormValue("JWT"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		httpapi.JSON(w, http.StatusCreated, map[string]any{"course_id": courseID, "deep_links": links})
		return
	}
	http.Redirect(w, r, "/courses/"+url.PathEscape(courseID)+"/lti", http.StatusSeeOther)
}

func (h *Handler) listAdmin(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	tools, err := h.svc.ListTools(r.Context(), p)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"tools": tools})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var in ToolInput
	if err := httpapi.DecodeJSON(w, r, &in); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return
	}
	tool, err := h.svc.CreateTool(r.Context(), p, in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, tool)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteTool(r.Context(), p, r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func (h *Handler) listAvailable(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	tools, err := h.svc.AvailableTools(r.Context(), p)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"tools": tools})
}

func (h *Handler) launch(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	target, err := h.svc.InitiateLaunch(r.Context(), p, r.PathValue("id"), r.URL.Query().Get("course_id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	http.Redirect(w, r, target, http.StatusFound) //nolint:gosec // URL is built from a validated registered tool URL
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		httpapi.BadRequest(w, "invalid_request", "Invalid form submission", nil)
		return
	}
	result, err := h.svc.Authorize(r.Context(), p, AuthorizeInput{
		ClientID:       r.FormValue("client_id"),
		RedirectURI:    r.FormValue("redirect_uri"),
		State:          r.FormValue("state"),
		Nonce:          r.FormValue("nonce"),
		LoginHint:      r.FormValue("login_hint"),
		MessageHint:    r.FormValue("lti_message_hint"),
		ResponseMode:   r.FormValue("response_mode"),
		ResponseType:   r.FormValue("response_type"),
		RequestedScope: r.FormValue("scope"),
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; form-action "+formOrigin(result.Tool.LaunchURL))
	if err := launchFormTemplate.Execute(w, map[string]any{
		"LaunchURL": result.Tool.LaunchURL, "IDToken": result.IDToken, "State": result.State,
	}); err != nil {
		httpapi.Internal(w)
	}
}

func formOrigin(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "'self'"
	}
	return "'self' " + parsed.Scheme + "://" + parsed.Host
}

func writeServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	var oauthErr *OAuthError
	if errors.As(err, &oauthErr) {
		writeOAuthError(w, oauthErr)
		return
	}
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrForbidden), errors.Is(err, courseaccess.ErrForbidden):
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
	case errors.Is(err, ErrToolNotFound):
		httpapi.NotFound(w, "lti_tool_not_found", "LTI tool not found")
	case errors.Is(err, ErrLineItemNotFound):
		httpapi.NotFound(w, "lti_line_item_not_found", "LTI line item not found")
	case errors.Is(err, ErrDeepLinkNotFound):
		httpapi.NotFound(w, "lti_deep_link_not_found", "LTI deep link not found")
	case errors.Is(err, ErrInvalidDeepLink):
		httpapi.Unauthorized(w, "lti_deep_link_invalid", "Invalid or expired LTI deep linking response")
	case errors.Is(err, courseaccess.ErrNotFound):
		httpapi.NotFound(w, "course_not_found", "Course not found")
	default:
		httpapi.Internal(w)
	}
}
