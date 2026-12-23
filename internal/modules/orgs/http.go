package orgs

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
	"github.com/jwaechter/atrium/internal/platform/mailer"
)

// MemberView is a member with resolved user information.
type MemberView struct {
	UserID      string     `json:"user_id"`
	Email       string     `json:"email"`
	DisplayName string     `json:"display_name"`
	Role        authz.Role `json:"role"`
	JoinedAt    string     `json:"joined_at"`
}

// Handler exposes organization administration endpoints.
type Handler struct {
	svc       *Service
	users     directory.Users
	mail      mailer.Mailer
	publicURL string
}

// NewHandler returns an orgs HTTP handler.
func NewHandler(svc *Service, users directory.Users, mailClient mailer.Mailer, publicURL string) *Handler {
	if mailClient == nil {
		mailClient = mailer.NewLog(nil)
	}
	if publicURL == "" {
		publicURL = "http://localhost:8080"
	}
	return &Handler{svc: svc, users: users, mail: mailClient, publicURL: strings.TrimRight(publicURL, "/")}
}

// RegisterRoutes registers organization admin routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/admin/members", mw(http.HandlerFunc(h.listMembers)))
	mux.Handle("PATCH /api/v1/admin/members/{userID}", mw(http.HandlerFunc(h.updateMemberRole)))
	mux.Handle("GET /api/v1/admin/invitations", mw(http.HandlerFunc(h.listInvitations)))
	mux.Handle("POST /api/v1/admin/invitations", mw(http.HandlerFunc(h.createInvitation)))
	mux.Handle("DELETE /api/v1/admin/invitations/{id}", mw(http.HandlerFunc(h.revokeInvitation)))
}

func (h *Handler) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return auth.Principal{}, false
	}
	if !authz.Can(p.Role, authz.CapOrgManage) {
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
		return auth.Principal{}, false
	}
	return p, true
}

func (h *Handler) listMembers(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	members, err := h.svc.ListMembers(r.Context(), p.OrgID)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	views := h.enrich(r, members)
	httpapi.JSON(w, http.StatusOK, map[string]any{"members": views})
}

func (h *Handler) updateMemberRole(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return
	}
	role := authz.Role(req.Role)
	if err := h.svc.UpdateMemberRole(r.Context(), p.OrgID, p.UserID, r.PathValue("userID"), role); err != nil {
		switch {
		case errors.Is(err, ErrInvalidRole):
			httpapi.BadRequest(w, "validation_error", "Validation failed",
				map[string]string{"role": "must be owner, teacher or student"})
		case errors.Is(err, ErrNotMember):
			httpapi.NotFound(w, "member.not_found", "Member not found")
		case errors.Is(err, ErrLastOwner):
			httpapi.Conflict(w, "org.last_owner", "Cannot demote the last organization owner", nil)
		default:
			httpapi.Internal(w)
		}
		return
	}
	members, err := h.svc.ListMembers(r.Context(), p.OrgID)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	for _, view := range h.enrich(r, members) {
		if view.UserID == r.PathValue("userID") {
			httpapi.JSON(w, http.StatusOK, view)
			return
		}
	}
	httpapi.Internal(w)
}

func (h *Handler) listInvitations(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	invitations, err := h.svc.ListInvitations(r.Context(), p.OrgID)
	if err != nil {
		httpapi.Internal(w)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"invitations": invitations})
}

func (h *Handler) createInvitation(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := httpapi.DecodeJSON(w, r, &req); err != nil {
		if httpapi.IsTooLarge(err) {
			httpapi.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Request body is too large", nil)
			return
		}
		httpapi.BadRequest(w, "invalid_json", "Request body must be a valid JSON object", nil)
		return
	}
	inv, token, err := h.svc.CreateInvitation(r.Context(), p.OrgID, p.UserID, req.Email, authz.Role(req.Role))
	if err != nil {
		writeOrgError(w, err)
		return
	}
	link := h.publicURL + "/register?invite=" + url.QueryEscape(token) + "&email=" + url.QueryEscape(inv.Email)
	msg := mailer.Message{
		To:      inv.Email,
		Subject: "You are invited to Atrium",
		Text: "You have been invited to join Atrium as " + string(inv.Role) + ".\n\n" +
			"Create your account with this link (valid for 7 days):\n" + link + "\n",
	}
	if err := h.mail.Send(r.Context(), msg); err != nil {
		_ = h.svc.RevokeInvitation(r.Context(), p.OrgID, p.UserID, inv.ID)
		httpapi.WriteError(w, http.StatusBadGateway, "email.failed", "Could not send invitation email", nil)
		return
	}
	httpapi.JSON(w, http.StatusCreated, inv)
}

func (h *Handler) revokeInvitation(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	if err := h.svc.RevokeInvitation(r.Context(), p.OrgID, p.UserID, r.PathValue("id")); err != nil {
		writeOrgError(w, err)
		return
	}
	httpapi.NoContent(w)
}

func writeOrgError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		httpapi.BadRequest(w, "validation_error", "Validation failed", validation.Fields)
	case errors.Is(err, ErrInvalidRole):
		httpapi.BadRequest(w, "validation_error", "Validation failed",
			map[string]string{"role": "must be owner, teacher or student"})
	case errors.Is(err, ErrNotMember):
		httpapi.NotFound(w, "member.not_found", "Member not found")
	case errors.Is(err, ErrInvitationNotFound):
		httpapi.NotFound(w, "invitation.not_found", "Invitation not found")
	case errors.Is(err, ErrLastOwner):
		httpapi.Conflict(w, "org.last_owner", "Cannot demote the last organization owner", nil)
	default:
		httpapi.Internal(w)
	}
}

func (h *Handler) enrich(r *http.Request, members []Member) []MemberView {
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.UserID)
	}
	users, err := h.users.ByIDs(r.Context(), ids)
	if err != nil {
		users = map[string]directory.UserRef{}
	}
	views := make([]MemberView, 0, len(members))
	for _, m := range members {
		ref := users[m.UserID]
		views = append(views, MemberView{
			UserID:      m.UserID,
			Email:       ref.Email,
			DisplayName: ref.DisplayName,
			Role:        m.Role,
			JoinedAt:    m.JoinedAt,
		})
	}
	return views
}
