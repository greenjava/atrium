package orgs

import (
	"errors"
	"net/http"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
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
	svc   *Service
	users directory.Users
}

// NewHandler returns an orgs HTTP handler with user lookup for member views.
func NewHandler(svc *Service, users directory.Users) *Handler {
	return &Handler{svc: svc, users: users}
}

// RegisterRoutes registers organization admin routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/admin/members", mw(http.HandlerFunc(h.listMembers)))
	mux.Handle("PATCH /api/v1/admin/members/{userID}", mw(http.HandlerFunc(h.updateMemberRole)))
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
