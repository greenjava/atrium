// Package scim implements SCIM 2.0 user and group provisioning.
package scim

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/module"
)

// Sentinel errors.
var (
	ErrNotFound      = errors.New("scim: not found")
	ErrConflict      = errors.New("scim: conflict")
	ErrInvalidFilter = errors.New("scim: invalid filter")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "scim: validation failed" }

// User is a SCIM user resource.
type User struct {
	ID          string
	ExternalID  string
	UserName    string
	DisplayName string
	GivenName   string
	FamilyName  string
	Active      bool
	CreatedAt   string
	UpdatedAt   string
}

// Group is a SCIM group resource.
type Group struct {
	ID          string
	DisplayName string
	MemberIDs   []string
	CreatedAt   string
	UpdatedAt   string
}

// CreateUserInput creates a user.
type CreateUserInput struct {
	UserName    string
	ExternalID  string
	DisplayName string
	GivenName   string
	FamilyName  string
	Active      bool
}

// UpdateUserInput replaces user attributes.
type UpdateUserInput struct {
	UserName    string
	ExternalID  string
	DisplayName string
	GivenName   string
	FamilyName  string
	Active      bool
}

// CreateGroupInput creates a group.
type CreateGroupInput struct {
	DisplayName string
	MemberIDs   []string
}

// UpdateGroupInput replaces group attributes.
type UpdateGroupInput struct {
	DisplayName string
	MemberIDs   []string
}

// PatchOperation is a SCIM PATCH operation.
type PatchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

// Directory provides user provisioning operations.
type Directory interface {
	ListUsers(ctx context.Context) ([]User, error)
	GetUser(ctx context.Context, id string) (User, error)
	FindUserByEmail(ctx context.Context, email string) (User, error)
	CreateUser(ctx context.Context, in CreateUserInput) (User, error)
	UpdateUser(ctx context.Context, id string, in UpdateUserInput) (User, error)
}

// GroupDirectory provides group provisioning operations.
type GroupDirectory interface {
	ListGroups(ctx context.Context) ([]Group, error)
	GetGroup(ctx context.Context, id string) (Group, error)
	CreateGroup(ctx context.Context, in CreateGroupInput) (Group, error)
	UpdateGroup(ctx context.Context, id string, in UpdateGroupInput) (Group, error)
	DeleteGroup(ctx context.Context, id string) error
}

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "scim",
		Version:      "0.1.0",
		Description:  "SCIM 2.0 user and group provisioning",
		Dependencies: []string{"orgs", "identity", "groups"},
	}
}

// Service implements SCIM operations.
type Service struct {
	users  Directory
	groups GroupDirectory
	now    func() time.Time
}

// NewService returns a SCIM service.
func NewService(users Directory, groups GroupDirectory) *Service {
	return &Service{users: users, groups: groups, now: time.Now}
}

var filterPattern = regexp.MustCompile(`(?i)^\s*(userName|externalId|displayName)\s+eq\s+"((?:[^"\\]|\\.)*)"\s*$`)

// ListUsers lists SCIM users with optional basic filter and pagination.
func (s *Service) ListUsers(ctx context.Context, filter string, startIndex, count int) ([]User, int, error) {
	users, err := s.users.ListUsers(ctx)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(filter) != "" {
		match := filterPattern.FindStringSubmatch(filter)
		if match == nil {
			return nil, 0, ErrInvalidFilter
		}
		attr := strings.ToLower(match[1])
		value := strings.ReplaceAll(match[2], `\"`, `"`)
		filtered := make([]User, 0)
		for _, user := range users {
			switch attr {
			case "username":
				if strings.EqualFold(user.UserName, value) {
					filtered = append(filtered, user)
				}
			case "externalid":
				if user.ExternalID == value {
					filtered = append(filtered, user)
				}
			}
		}
		users = filtered
	}
	total := len(users)
	startIndex, count = normalizePage(startIndex, count)
	end := startIndex - 1 + count
	if end > len(users) {
		end = len(users)
	}
	if startIndex-1 >= len(users) {
		return []User{}, total, nil
	}
	return users[startIndex-1 : end], total, nil
}

// ListGroups lists SCIM groups with optional displayName filter and pagination.
func (s *Service) ListGroups(ctx context.Context, filter string, startIndex, count int) ([]Group, int, error) {
	groups, err := s.groups.ListGroups(ctx)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(filter) != "" {
		match := filterPattern.FindStringSubmatch(filter)
		if match == nil || strings.ToLower(match[1]) != "displayname" {
			return nil, 0, ErrInvalidFilter
		}
		value := strings.ReplaceAll(match[2], `\"`, `"`)
		filtered := make([]Group, 0)
		for _, group := range groups {
			if strings.EqualFold(group.DisplayName, value) {
				filtered = append(filtered, group)
			}
		}
		groups = filtered
	}
	total := len(groups)
	startIndex, count = normalizePage(startIndex, count)
	end := startIndex - 1 + count
	if end > len(groups) {
		end = len(groups)
	}
	if startIndex-1 >= len(groups) {
		return []Group{}, total, nil
	}
	return groups[startIndex-1 : end], total, nil
}

func normalizePage(startIndex, count int) (int, int) {
	if startIndex < 1 {
		startIndex = 1
	}
	if count <= 0 {
		count = 100
	}
	if count > 200 {
		count = 200
	}
	return startIndex, count
}

// GetUser returns one user.
func (s *Service) GetUser(ctx context.Context, id string) (User, error) {
	return s.users.GetUser(ctx, id)
}

// CreateUser creates a user (conflicting emails return ErrConflict).
func (s *Service) CreateUser(ctx context.Context, in CreateUserInput) (User, error) {
	in.UserName = strings.ToLower(strings.TrimSpace(in.UserName))
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.ExternalID = strings.TrimSpace(in.ExternalID)
	in.GivenName = strings.TrimSpace(in.GivenName)
	in.FamilyName = strings.TrimSpace(in.FamilyName)
	if in.DisplayName == "" {
		in.DisplayName = strings.TrimSpace(in.GivenName + " " + in.FamilyName)
	}
	if in.DisplayName == "" {
		in.DisplayName = in.UserName
	}
	fields := validateUser(in.UserName, in.DisplayName)
	if len(fields) > 0 {
		return User{}, &ValidationError{Fields: fields}
	}
	if _, err := s.users.FindUserByEmail(ctx, in.UserName); err == nil {
		return User{}, ErrConflict
	} else if !errors.Is(err, ErrNotFound) {
		return User{}, err
	}
	return s.users.CreateUser(ctx, in)
}

// UpdateUser replaces a user.
func (s *Service) UpdateUser(ctx context.Context, id string, in UpdateUserInput) (User, error) {
	in.UserName = strings.ToLower(strings.TrimSpace(in.UserName))
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.ExternalID = strings.TrimSpace(in.ExternalID)
	in.GivenName = strings.TrimSpace(in.GivenName)
	in.FamilyName = strings.TrimSpace(in.FamilyName)
	if in.DisplayName == "" {
		in.DisplayName = strings.TrimSpace(in.GivenName + " " + in.FamilyName)
	}
	if in.DisplayName == "" {
		in.DisplayName = in.UserName
	}
	fields := validateUser(in.UserName, in.DisplayName)
	if len(fields) > 0 {
		return User{}, &ValidationError{Fields: fields}
	}
	return s.users.UpdateUser(ctx, id, in)
}

func validateUser(userName, displayName string) map[string]string {
	fields := map[string]string{}
	if n := utf8.RuneCountInString(userName); n < 3 || n > 254 || !strings.Contains(userName, "@") {
		fields["userName"] = "must be a valid email address"
	}
	if n := utf8.RuneCountInString(displayName); n < 1 || n > 100 {
		fields["displayName"] = "must be between 1 and 100 characters"
	}
	return fields
}

// PatchUser applies SCIM PATCH operations to a user.
func (s *Service) PatchUser(ctx context.Context, id string, ops []PatchOperation) (User, error) {
	user, err := s.users.GetUser(ctx, id)
	if err != nil {
		return User{}, err
	}
	update := UpdateUserInput{
		UserName: user.UserName, ExternalID: user.ExternalID, DisplayName: user.DisplayName,
		GivenName: user.GivenName, FamilyName: user.FamilyName, Active: user.Active,
	}
	for _, op := range ops {
		if err := applyUserPatch(&update, op); err != nil {
			return User{}, err
		}
	}
	return s.UpdateUser(ctx, id, update)
}

func applyUserPatch(update *UpdateUserInput, op PatchOperation) error {
	kind := strings.ToLower(strings.TrimSpace(op.Op))
	path := strings.ToLower(strings.TrimSpace(op.Path))
	if kind == "remove" {
		if path == "externalid" {
			update.ExternalID = ""
		}
		return nil
	}
	if kind != "add" && kind != "replace" {
		return &ValidationError{Fields: map[string]string{"Operations": "unsupported op " + op.Op}}
	}
	switch path {
	case "active":
		var active bool
		if err := json.Unmarshal(op.Value, &active); err != nil {
			return &ValidationError{Fields: map[string]string{"active": "must be a boolean"}}
		}
		update.Active = active
	case "displayname", "name.formatted":
		value, err := stringValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"displayName": "must be a string"}}
		}
		update.DisplayName = value
	case "username":
		value, err := stringValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"userName": "must be a string"}}
		}
		update.UserName = value
	case "name.givenname":
		value, err := stringValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"name.givenName": "must be a string"}}
		}
		update.GivenName = value
	case "name.familyname":
		value, err := stringValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"name.familyName": "must be a string"}}
		}
		update.FamilyName = value
	case "externalid":
		value, err := stringValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"externalId": "must be a string"}}
		}
		update.ExternalID = value
	case "emails", `emails[type eq "work"].value`, `emails[primary eq true].value`:
		value, err := emailFromSCIMValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"emails": "contains an invalid email"}}
		}
		update.UserName = value
	default:
		return &ValidationError{Fields: map[string]string{"path": "unsupported attribute " + op.Path}}
	}
	return nil
}

func stringValue(raw json.RawMessage) (string, error) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

func emailFromSCIMValue(raw json.RawMessage) (string, error) {
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single, nil
	}
	var list []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &list); err == nil && len(list) > 0 && list[0].Value != "" {
		return list[0].Value, nil
	}
	var object struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &object); err == nil && object.Value != "" {
		return object.Value, nil
	}
	return "", errors.New("invalid email")
}

// DeleteUser deactivates a user (SCIM DELETE).
func (s *Service) DeleteUser(ctx context.Context, id string) error {
	user, err := s.users.GetUser(ctx, id)
	if err != nil {
		return err
	}
	_, err = s.users.UpdateUser(ctx, id, UpdateUserInput{
		UserName: user.UserName, ExternalID: user.ExternalID, DisplayName: user.DisplayName,
		GivenName: user.GivenName, FamilyName: user.FamilyName, Active: false,
	})
	return err
}

// GetGroup returns one group.
func (s *Service) GetGroup(ctx context.Context, id string) (Group, error) {
	return s.groups.GetGroup(ctx, id)
}

// CreateGroup creates a group.
func (s *Service) CreateGroup(ctx context.Context, in CreateGroupInput) (Group, error) {
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(in.DisplayName); n < 1 || n > 150 {
		fields["displayName"] = "must be between 1 and 150 characters"
	}
	if len(fields) > 0 {
		return Group{}, &ValidationError{Fields: fields}
	}
	in.MemberIDs = uniqueStrings(in.MemberIDs)
	return s.groups.CreateGroup(ctx, in)
}

// UpdateGroup replaces group attributes.
func (s *Service) UpdateGroup(ctx context.Context, id string, in UpdateGroupInput) (Group, error) {
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if n := utf8.RuneCountInString(in.DisplayName); n < 1 || n > 150 {
		return Group{}, &ValidationError{Fields: map[string]string{"displayName": "must be between 1 and 150 characters"}}
	}
	in.MemberIDs = uniqueStrings(in.MemberIDs)
	return s.groups.UpdateGroup(ctx, id, in)
}

// PatchGroup applies SCIM PATCH operations to a group.
func (s *Service) PatchGroup(ctx context.Context, id string, ops []PatchOperation) (Group, error) {
	group, err := s.groups.GetGroup(ctx, id)
	if err != nil {
		return Group{}, err
	}
	update := UpdateGroupInput{DisplayName: group.DisplayName, MemberIDs: append([]string(nil), group.MemberIDs...)}
	for _, op := range ops {
		if err := applyGroupPatch(&update, op); err != nil {
			return Group{}, err
		}
	}
	return s.UpdateGroup(ctx, id, update)
}

func applyGroupPatch(update *UpdateGroupInput, op PatchOperation) error {
	kind := strings.ToLower(strings.TrimSpace(op.Op))
	path := strings.ToLower(strings.TrimSpace(op.Path))
	switch path {
	case "displayname":
		if kind != "add" && kind != "replace" {
			return &ValidationError{Fields: map[string]string{"Operations": "unsupported op " + op.Op}}
		}
		value, err := stringValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"displayName": "must be a string"}}
		}
		update.DisplayName = value
	case "members":
		return applyGroupMembersPatch(update, kind, op)
	default:
		return &ValidationError{Fields: map[string]string{"path": "unsupported attribute " + op.Path}}
	}
	return nil
}

func applyGroupMembersPatch(update *UpdateGroupInput, kind string, op PatchOperation) error {
	switch kind {
	case "add":
		ids, err := memberIDsFromValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"members": "invalid member list"}}
		}
		update.MemberIDs = uniqueStrings(append(update.MemberIDs, ids...))
	case "replace":
		ids, err := memberIDsFromValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"members": "invalid member list"}}
		}
		update.MemberIDs = uniqueStrings(ids)
	case "remove":
		ids, err := memberIDsFromValue(op.Value)
		if err != nil {
			return &ValidationError{Fields: map[string]string{"members": "invalid member list"}}
		}
		if len(ids) == 0 {
			update.MemberIDs = []string{}
			return nil
		}
		removeSet := map[string]bool{}
		for _, memberID := range ids {
			removeSet[memberID] = true
		}
		filtered := make([]string, 0, len(update.MemberIDs))
		for _, memberID := range update.MemberIDs {
			if !removeSet[memberID] {
				filtered = append(filtered, memberID)
			}
		}
		update.MemberIDs = filtered
	default:
		return &ValidationError{Fields: map[string]string{"Operations": "unsupported op " + op.Op}}
	}
	return nil
}

func memberIDsFromValue(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var members []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &members); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(members))
	for _, member := range members {
		if strings.TrimSpace(member.Value) != "" {
			ids = append(ids, strings.TrimSpace(member.Value))
		}
	}
	return ids, nil
}

// DeleteGroup deletes a group.
func (s *Service) DeleteGroup(ctx context.Context, id string) error {
	if err := s.groups.DeleteGroup(ctx, id); err != nil {
		return err
	}
	return nil
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
