package scim

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

const (
	userSchema       = "urn:ietf:params:scim:schemas:core:2.0:User"
	groupSchema      = "urn:ietf:params:scim:schemas:core:2.0:Group"
	listSchema       = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	errorSchema      = "urn:ietf:params:scim:api:messages:2.0:Error"
	patchSchema      = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	contentTypeSCIM  = "application/scim+json; charset=utf-8"
	maxSCIMBodyBytes = 1 << 20
)

// Handler exposes SCIM 2.0 HTTP endpoints.
type Handler struct {
	svc *Service
}

// NewHandler returns a SCIM HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterRoutes registers SCIM routes with bearer token authentication. An
// empty token disables provisioning endpoints.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, token string) {
	mux.HandleFunc("GET /scim/v2/Users", h.auth(token, h.listUsers))
	mux.HandleFunc("POST /scim/v2/Users", h.auth(token, h.createUser))
	mux.HandleFunc("GET /scim/v2/Users/{id}", h.auth(token, h.getUser))
	mux.HandleFunc("PUT /scim/v2/Users/{id}", h.auth(token, h.replaceUser))
	mux.HandleFunc("PATCH /scim/v2/Users/{id}", h.auth(token, h.patchUser))
	mux.HandleFunc("DELETE /scim/v2/Users/{id}", h.auth(token, h.deleteUser))
	mux.HandleFunc("GET /scim/v2/Groups", h.auth(token, h.listGroups))
	mux.HandleFunc("POST /scim/v2/Groups", h.auth(token, h.createGroup))
	mux.HandleFunc("GET /scim/v2/Groups/{id}", h.auth(token, h.getGroup))
	mux.HandleFunc("PUT /scim/v2/Groups/{id}", h.auth(token, h.replaceGroup))
	mux.HandleFunc("PATCH /scim/v2/Groups/{id}", h.auth(token, h.patchGroup))
	mux.HandleFunc("DELETE /scim/v2/Groups/{id}", h.auth(token, h.deleteGroup))
}

func (h *Handler) auth(token string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if token == "" {
			httpapi.NotFound(w, "not_found", "Endpoint not found")
			return
		}
		header := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(header, prefix) ||
			subtle.ConstantTimeCompare([]byte(strings.TrimSpace(strings.TrimPrefix(header, prefix))), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
			writeSCIMError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		next(w, r)
	}
}

type scimName struct {
	Formatted  string `json:"formatted,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
}

type scimEmail struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

type scimMeta struct {
	ResourceType string `json:"resourceType"`
	Created      string `json:"created,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
	Location     string `json:"location,omitempty"`
}

type userResource struct {
	Schemas     []string    `json:"schemas"`
	ID          string      `json:"id"`
	ExternalID  string      `json:"externalId,omitempty"`
	UserName    string      `json:"userName"`
	Name        scimName    `json:"name"`
	DisplayName string      `json:"displayName"`
	Active      bool        `json:"active"`
	Emails      []scimEmail `json:"emails"`
	Meta        scimMeta    `json:"meta"`
}

type groupMember struct {
	Value string `json:"value"`
	Ref   string `json:"$ref,omitempty"`
}

type groupResource struct {
	Schemas     []string      `json:"schemas"`
	ID          string        `json:"id"`
	DisplayName string        `json:"displayName"`
	Members     []groupMember `json:"members"`
	Meta        scimMeta      `json:"meta"`
}

func toUserResource(user User) userResource {
	return userResource{
		Schemas: []string{userSchema}, ID: user.ID, ExternalID: user.ExternalID,
		UserName: user.UserName, Name: scimName{Formatted: user.DisplayName, GivenName: user.GivenName, FamilyName: user.FamilyName},
		DisplayName: user.DisplayName, Active: user.Active,
		Emails: []scimEmail{{Value: user.UserName, Type: "work", Primary: true}},
		Meta:   scimMeta{ResourceType: "User", Created: user.CreatedAt, LastModified: user.UpdatedAt, Location: "/scim/v2/Users/" + user.ID},
	}
}

func toGroupResource(group Group) groupResource {
	members := make([]groupMember, 0, len(group.MemberIDs))
	for _, id := range group.MemberIDs {
		members = append(members, groupMember{Value: id, Ref: "/scim/v2/Users/" + id})
	}
	return groupResource{
		Schemas: []string{groupSchema}, ID: group.ID, DisplayName: group.DisplayName, Members: members,
		Meta: scimMeta{ResourceType: "Group", Created: group.CreatedAt, LastModified: group.UpdatedAt, Location: "/scim/v2/Groups/" + group.ID},
	}
}

func writeSCIM(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", contentTypeSCIM)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeSCIMError(w http.ResponseWriter, status int, detail string) {
	writeSCIM(w, status, map[string]any{
		"schemas": []string{errorSchema},
		"status":  strconv.Itoa(status),
		"detail":  detail,
	})
}

func pageParams(r *http.Request) (int, int, error) {
	startIndex := 1
	count := 100
	if raw := r.URL.Query().Get("startIndex"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			return 0, 0, errors.New("startIndex must be a positive integer")
		}
		startIndex = parsed
	}
	if raw := r.URL.Query().Get("count"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return 0, 0, errors.New("count must be a positive integer")
		}
		count = parsed
	}
	return startIndex, count, nil
}

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	start, count, err := pageParams(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	users, total, err := h.svc.ListUsers(r.Context(), r.URL.Query().Get("filter"), start, count)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	resources := make([]userResource, 0, len(users))
	for _, user := range users {
		resources = append(resources, toUserResource(user))
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas": []string{listSchema}, "totalResults": total, "startIndex": start,
		"itemsPerPage": len(resources), "Resources": resources,
	})
}

type userPayload struct {
	UserName    string      `json:"userName"`
	ExternalID  string      `json:"externalId"`
	DisplayName string      `json:"displayName"`
	Name        scimName    `json:"name"`
	Active      *bool       `json:"active"`
	Emails      []scimEmail `json:"emails"`
}

func decodeUserPayload(r *http.Request) (userPayload, error) {
	var payload userPayload
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxSCIMBodyBytes+1))
	if err != nil {
		return payload, errors.New("cannot read request body")
	}
	if len(raw) > maxSCIMBodyBytes {
		return payload, errors.New("request body is too large")
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return payload, errors.New("request body must be valid JSON")
	}
	if payload.UserName == "" {
		payload.UserName = payload.DisplayName
	}
	if payload.UserName == "" && len(payload.Emails) > 0 {
		payload.UserName = payload.Emails[0].Value
	}
	if payload.UserName == "" && payload.ExternalID != "" {
		payload.UserName = payload.ExternalID
	}
	if len(payload.Emails) > 0 && payload.Emails[0].Value != "" {
		payload.UserName = payload.Emails[0].Value
	}
	if payload.DisplayName == "" {
		payload.DisplayName = payload.Name.Formatted
	}
	if payload.DisplayName == "" {
		payload.DisplayName = strings.TrimSpace(payload.Name.GivenName + " " + payload.Name.FamilyName)
	}
	return payload, nil
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeUserPayload(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	active := true
	if payload.Active != nil {
		active = *payload.Active
	}
	user, err := h.svc.CreateUser(r.Context(), CreateUserInput{
		UserName: payload.UserName, ExternalID: payload.ExternalID, DisplayName: payload.DisplayName,
		GivenName: payload.Name.GivenName, FamilyName: payload.Name.FamilyName, Active: active,
	})
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	w.Header().Set("Location", "/scim/v2/Users/"+user.ID)
	writeSCIM(w, http.StatusCreated, toUserResource(user))
}

func (h *Handler) getUser(w http.ResponseWriter, r *http.Request) {
	user, err := h.svc.GetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIM(w, http.StatusOK, toUserResource(user))
}

func (h *Handler) replaceUser(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeUserPayload(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	active := true
	if payload.Active != nil {
		active = *payload.Active
	}
	user, err := h.svc.UpdateUser(r.Context(), r.PathValue("id"), UpdateUserInput{
		UserName: payload.UserName, ExternalID: payload.ExternalID, DisplayName: payload.DisplayName,
		GivenName: payload.Name.GivenName, FamilyName: payload.Name.FamilyName, Active: active,
	})
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIM(w, http.StatusOK, toUserResource(user))
}

type patchPayload struct {
	Schemas    []string         `json:"schemas"`
	Operations []PatchOperation `json:"Operations"`
}

func decodePatch(r *http.Request) ([]PatchOperation, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxSCIMBodyBytes+1))
	if err != nil {
		return nil, errors.New("cannot read request body")
	}
	if len(raw) > maxSCIMBodyBytes {
		return nil, errors.New("request body is too large")
	}
	var payload patchPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("request body must be valid JSON")
	}
	if len(payload.Operations) == 0 {
		return nil, errors.New("operations must not be empty")
	}
	return payload.Operations, nil
}

func (h *Handler) patchUser(w http.ResponseWriter, r *http.Request) {
	ops, err := decodePatch(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := h.svc.PatchUser(r.Context(), r.PathValue("id"), ops)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIM(w, http.StatusOK, toUserResource(user))
}

func (h *Handler) deleteUser(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteUser(r.Context(), r.PathValue("id")); err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listGroups(w http.ResponseWriter, r *http.Request) {
	start, count, err := pageParams(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	groups, total, err := h.svc.ListGroups(r.Context(), r.URL.Query().Get("filter"), start, count)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	resources := make([]groupResource, 0, len(groups))
	for _, group := range groups {
		resources = append(resources, toGroupResource(group))
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas": []string{listSchema}, "totalResults": total, "startIndex": start,
		"itemsPerPage": len(resources), "Resources": resources,
	})
}

type groupPayload struct {
	DisplayName string        `json:"displayName"`
	Members     []groupMember `json:"members"`
}

func decodeGroupPayload(r *http.Request) (groupPayload, error) {
	var payload groupPayload
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxSCIMBodyBytes+1))
	if err != nil {
		return payload, errors.New("cannot read request body")
	}
	if len(raw) > maxSCIMBodyBytes {
		return payload, errors.New("request body is too large")
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return payload, errors.New("request body must be valid JSON")
	}
	return payload, nil
}

func memberIDs(members []groupMember) []string {
	ids := make([]string, 0, len(members))
	for _, member := range members {
		if strings.TrimSpace(member.Value) != "" {
			ids = append(ids, member.Value)
		}
	}
	return ids
}

func (h *Handler) createGroup(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeGroupPayload(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	group, err := h.svc.CreateGroup(r.Context(), CreateGroupInput{
		DisplayName: payload.DisplayName, MemberIDs: memberIDs(payload.Members),
	})
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	w.Header().Set("Location", "/scim/v2/Groups/"+group.ID)
	writeSCIM(w, http.StatusCreated, toGroupResource(group))
}

func (h *Handler) getGroup(w http.ResponseWriter, r *http.Request) {
	group, err := h.svc.GetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIM(w, http.StatusOK, toGroupResource(group))
}

func (h *Handler) replaceGroup(w http.ResponseWriter, r *http.Request) {
	payload, err := decodeGroupPayload(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	group, err := h.svc.UpdateGroup(r.Context(), r.PathValue("id"), UpdateGroupInput{
		DisplayName: payload.DisplayName, MemberIDs: memberIDs(payload.Members),
	})
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIM(w, http.StatusOK, toGroupResource(group))
}

func (h *Handler) patchGroup(w http.ResponseWriter, r *http.Request) {
	ops, err := decodePatch(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, err.Error())
		return
	}
	group, err := h.svc.PatchGroup(r.Context(), r.PathValue("id"), ops)
	if err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	writeSCIM(w, http.StatusOK, toGroupResource(group))
}

func (h *Handler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteGroup(r.Context(), r.PathValue("id")); err != nil {
		writeSCIMServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeSCIMServiceError(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		detail := "Validation failed"
		for field, message := range validation.Fields {
			detail = field + ": " + message
			break
		}
		writeSCIMError(w, http.StatusBadRequest, detail)
	case errors.Is(err, ErrInvalidFilter):
		writeSCIMError(w, http.StatusBadRequest, "Invalid filter")
	case errors.Is(err, ErrConflict):
		writeSCIMError(w, http.StatusConflict, "Resource already exists")
	case errors.Is(err, ErrNotFound):
		writeSCIMError(w, http.StatusNotFound, "Resource not found")
	default:
		writeSCIMError(w, http.StatusInternalServerError, "Internal server error")
	}
}

var _ = patchSchema
