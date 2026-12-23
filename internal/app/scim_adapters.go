package app

import (
	"context"
	"errors"

	"github.com/jwaechter/atrium/internal/modules/groups"
	"github.com/jwaechter/atrium/internal/modules/identity"
	"github.com/jwaechter/atrium/internal/modules/orgs"
	"github.com/jwaechter/atrium/internal/modules/scim"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/idgen"
)

type scimDirectory struct {
	identity *identity.Service
	orgs     *orgs.Service
}

func (d scimDirectory) ListUsers(ctx context.Context) ([]scim.User, error) {
	members, err := d.orgs.ListMembers(ctx, orgs.DefaultOrgID)
	if err != nil {
		return nil, err
	}
	users, err := d.identity.ListManagedUsers(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]identity.ManagedUser, len(users))
	for _, user := range users {
		byID[user.ID] = user
	}
	out := make([]scim.User, 0, len(members))
	for _, member := range members {
		if user, ok := byID[member.UserID]; ok {
			out = append(out, toSCIMUser(user))
		}
	}
	return out, nil
}

func (d scimDirectory) GetUser(ctx context.Context, id string) (scim.User, error) {
	member, err := d.orgs.IsMember(ctx, orgs.DefaultOrgID, id)
	if err != nil {
		return scim.User{}, err
	}
	if !member {
		return scim.User{}, scim.ErrNotFound
	}
	user, err := d.identity.GetManagedUser(ctx, id)
	if err != nil {
		if errors.Is(err, directory.ErrUserNotFound) {
			return scim.User{}, scim.ErrNotFound
		}
		return scim.User{}, err
	}
	return toSCIMUser(user), nil
}

func (d scimDirectory) FindUserByEmail(ctx context.Context, email string) (scim.User, error) {
	ref, err := d.identity.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, directory.ErrUserNotFound) {
			return scim.User{}, scim.ErrNotFound
		}
		return scim.User{}, err
	}
	return d.GetUser(ctx, ref.ID)
}

func (d scimDirectory) CreateUser(ctx context.Context, in scim.CreateUserInput) (scim.User, error) {
	password, err := idgen.Token(24)
	if err != nil {
		return scim.User{}, err
	}
	session, err := d.identity.Register(ctx, identity.RegisterInput{
		Email: in.UserName, Password: password, DisplayName: in.DisplayName,
	})
	if err != nil {
		var validation *identity.ValidationError
		if errors.As(err, &validation) {
			return scim.User{}, &scim.ValidationError{Fields: validation.Fields}
		}
		if errors.Is(err, identity.ErrEmailTaken) {
			return scim.User{}, scim.ErrConflict
		}
		return scim.User{}, err
	}
	_ = d.identity.Logout(ctx, session.Token)
	_, err = d.identity.UpdateManagedUser(ctx, session.User.ID, in.UserName, in.DisplayName, in.ExternalID, in.Active)
	if err != nil {
		return scim.User{}, mapIdentitySCIMError(err)
	}
	return d.GetUser(ctx, session.User.ID)
}

func (d scimDirectory) UpdateUser(ctx context.Context, id string, in scim.UpdateUserInput) (scim.User, error) {
	if _, err := d.GetUser(ctx, id); err != nil {
		return scim.User{}, err
	}
	if _, err := d.identity.UpdateManagedUser(ctx, id, in.UserName, in.DisplayName, in.ExternalID, in.Active); err != nil {
		return scim.User{}, mapIdentitySCIMError(err)
	}
	return d.GetUser(ctx, id)
}

func mapIdentitySCIMError(err error) error {
	var validation *identity.ValidationError
	if errors.As(err, &validation) {
		return &scim.ValidationError{Fields: validation.Fields}
	}
	if errors.Is(err, identity.ErrEmailTaken) {
		return scim.ErrConflict
	}
	if errors.Is(err, directory.ErrUserNotFound) {
		return scim.ErrNotFound
	}
	return err
}

func toSCIMUser(user identity.ManagedUser) scim.User {
	return scim.User{
		ID: user.ID, ExternalID: user.ExternalID, UserName: user.Email,
		DisplayName: user.DisplayName, Active: user.Active,
		CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt,
	}
}

type scimGroupDirectory struct {
	groups *groups.Service
}

func scimPrincipal() auth.Principal {
	return auth.Principal{
		UserID: "scim", OrgID: orgs.DefaultOrgID, Email: "scim@system.local",
		DisplayName: "SCIM", Role: authz.RoleOwner,
	}
}

func mapGroupsSCIMError(err error) error {
	var validation *groups.ValidationError
	if errors.As(err, &validation) {
		return &scim.ValidationError{Fields: validation.Fields}
	}
	if errors.Is(err, groups.ErrCohortNotFound) || errors.Is(err, groups.ErrGroupNotFound) {
		return scim.ErrNotFound
	}
	return err
}

func toSCIMGroup(cohort groups.Cohort) scim.Group {
	return scim.Group{
		ID: cohort.ID, DisplayName: cohort.Name, MemberIDs: cohort.MemberIDs,
		CreatedAt: cohort.CreatedAt, UpdatedAt: cohort.UpdatedAt,
	}
}

func (d scimGroupDirectory) ListGroups(ctx context.Context) ([]scim.Group, error) {
	cohorts, err := d.groups.ListCohorts(ctx, scimPrincipal())
	if err != nil {
		return nil, mapGroupsSCIMError(err)
	}
	out := make([]scim.Group, 0, len(cohorts))
	for _, cohort := range cohorts {
		out = append(out, toSCIMGroup(cohort))
	}
	return out, nil
}

func (d scimGroupDirectory) GetGroup(ctx context.Context, id string) (scim.Group, error) {
	cohorts, err := d.groups.ListCohorts(ctx, scimPrincipal())
	if err != nil {
		return scim.Group{}, mapGroupsSCIMError(err)
	}
	for _, cohort := range cohorts {
		if cohort.ID == id {
			return toSCIMGroup(cohort), nil
		}
	}
	return scim.Group{}, scim.ErrNotFound
}

func (d scimGroupDirectory) CreateGroup(ctx context.Context, in scim.CreateGroupInput) (scim.Group, error) {
	cohort, err := d.groups.CreateCohort(ctx, scimPrincipal(), groups.CreateInput{Name: in.DisplayName})
	if err != nil {
		return scim.Group{}, mapGroupsSCIMError(err)
	}
	if len(in.MemberIDs) > 0 {
		if _, err := d.groups.SetCohortMembers(ctx, scimPrincipal(), cohort.ID, groups.SetMembersInput{UserIDs: in.MemberIDs}); err != nil {
			return scim.Group{}, mapGroupsSCIMError(err)
		}
	}
	return d.GetGroup(ctx, cohort.ID)
}

func (d scimGroupDirectory) UpdateGroup(ctx context.Context, id string, in scim.UpdateGroupInput) (scim.Group, error) {
	if _, err := d.GetGroup(ctx, id); err != nil {
		return scim.Group{}, err
	}
	name := in.DisplayName
	if _, err := d.groups.UpdateCohort(ctx, scimPrincipal(), id, groups.UpdateInput{Name: &name}); err != nil {
		return scim.Group{}, mapGroupsSCIMError(err)
	}
	if _, err := d.groups.SetCohortMembers(ctx, scimPrincipal(), id, groups.SetMembersInput{UserIDs: in.MemberIDs}); err != nil {
		return scim.Group{}, mapGroupsSCIMError(err)
	}
	return d.GetGroup(ctx, id)
}

func (d scimGroupDirectory) DeleteGroup(ctx context.Context, id string) error {
	if _, err := d.GetGroup(ctx, id); err != nil {
		return err
	}
	if err := d.groups.DeleteCohort(ctx, scimPrincipal(), id); err != nil {
		return mapGroupsSCIMError(err)
	}
	return nil
}
