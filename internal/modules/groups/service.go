// Package groups manages organization cohorts and course groups.
package groups

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/cohortdir"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// Sentinel errors.
var (
	ErrForbidden          = errors.New("groups: forbidden")
	ErrCohortNotFound     = errors.New("groups: cohort not found")
	ErrGroupNotFound      = errors.New("groups: group not found")
	ErrInvalidContentType = errors.New("groups: invalid content type")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "groups: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "groups",
		Version:      "0.1.0",
		Description:  "Organization cohorts and course groups",
		Dependencies: []string{"courses", "orgs", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("groups: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_restrictions.sql")
	if err != nil {
		panic(fmt.Sprintf("groups: read migration 0002: %v", err))
	}
	return []database.Migration{
		{Module: "groups", Version: 1, Name: "init", SQL: string(first)},
		{Module: "groups", Version: 2, Name: "restrictions", SQL: string(second)},
	}
}

// Cohort is an organization-wide user group.
type Cohort struct {
	ID          string   `json:"id"`
	OrgID       string   `json:"org_id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	MemberIDs   []string `json:"member_ids"`
	MemberCount int      `json:"member_count"`
	CreatedBy   string   `json:"created_by"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// Group is a course-scoped group of enrolled users.
type Group struct {
	ID          string   `json:"id"`
	CourseID    string   `json:"course_id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	MemberIDs   []string `json:"member_ids"`
	MemberCount int      `json:"member_count"`
	CreatedBy   string   `json:"created_by"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// Input payloads.
type CreateInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UpdateInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

type SetMembersInput struct {
	UserIDs []string `json:"user_ids"`
}

// OrgMembership checks org membership.
type OrgMembership interface {
	IsMember(ctx context.Context, orgID, userID string) (bool, error)
}

// CourseEnrolment checks course enrolment.
type CourseEnrolment interface {
	IsEnrolled(ctx context.Context, courseID, userID string) (bool, error)
}

// Service implements cohort and course group operations.
type Service struct {
	db         *database.DB
	courses    courseaccess.Checker
	orgs       OrgMembership
	enrolments CourseEnrolment
	audit      audit.Recorder
	now        func() time.Time
}

// NewService returns a groups service.
func NewService(db *database.DB, courses courseaccess.Checker, orgs OrgMembership, enrolments CourseEnrolment, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{db: db, courses: courses, orgs: orgs, enrolments: enrolments, audit: recorder, now: time.Now}
}

// ListCohorts lists organization cohorts for staff members.
func (s *Service) ListCohorts(ctx context.Context, p auth.Principal) ([]Cohort, error) {
	if !authz.Can(p.Role, authz.CapCoursesManage) {
		return nil, ErrForbidden
	}
	cohorts, err := s.listCohorts(ctx, p.OrgID)
	if err != nil {
		return nil, err
	}
	for i := range cohorts {
		ids, err := s.cohortMemberIDs(ctx, cohorts[i].ID)
		if err != nil {
			return nil, err
		}
		cohorts[i].MemberIDs = ids
		cohorts[i].MemberCount = len(ids)
	}
	return cohorts, nil
}

func (s *Service) listCohorts(ctx context.Context, orgID string) ([]Cohort, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, org_id, name, description, created_by, created_at, updated_at
		 FROM cohorts WHERE org_id = ? ORDER BY name, id`), orgID)
	if err != nil {
		return nil, fmt.Errorf("groups: list cohorts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Cohort, 0)
	for rows.Next() {
		var c Cohort
		if err := rows.Scan(&c.ID, &c.OrgID, &c.Name, &c.Description, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("groups: scan cohort: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CreateCohort creates an organization cohort (owner only).
func (s *Service) CreateCohort(ctx context.Context, p auth.Principal, in CreateInput) (Cohort, error) {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return Cohort{}, ErrForbidden
	}
	name, desc, fields := validateNameDesc(in.Name, in.Description)
	if len(fields) > 0 {
		return Cohort{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	c := Cohort{ID: idgen.New(), OrgID: p.OrgID, Name: name, Description: desc, MemberIDs: []string{}, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO cohorts (id, org_id, name, description, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`),
		c.ID, c.OrgID, c.Name, c.Description, c.CreatedBy, c.CreatedAt, c.UpdatedAt); err != nil {
		return Cohort{}, fmt.Errorf("groups: insert cohort: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "cohort.created", TargetType: "cohort", TargetID: c.ID, Metadata: map[string]any{"name": c.Name}})
	return c, nil
}

// UpdateCohort updates a cohort (owner only).
func (s *Service) UpdateCohort(ctx context.Context, p auth.Principal, cohortID string, in UpdateInput) (Cohort, error) {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return Cohort{}, ErrForbidden
	}
	c, err := s.getCohort(ctx, p.OrgID, cohortID)
	if err != nil {
		return Cohort{}, err
	}
	name, desc := c.Name, c.Description
	if in.Name != nil {
		name = *in.Name
	}
	if in.Description != nil {
		desc = *in.Description
	}
	name, desc, fields := validateNameDesc(name, desc)
	if len(fields) > 0 {
		return Cohort{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`UPDATE cohorts SET name = ?, description = ?, updated_at = ? WHERE id = ?`), name, desc, now, cohortID); err != nil {
		return Cohort{}, fmt.Errorf("groups: update cohort: %w", err)
	}
	c.Name, c.Description, c.UpdatedAt = name, desc, now
	ids, err := s.cohortMemberIDs(ctx, c.ID)
	if err != nil {
		return Cohort{}, err
	}
	c.MemberIDs, c.MemberCount = ids, len(ids)
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "cohort.updated", TargetType: "cohort", TargetID: c.ID, Metadata: map[string]any{"name": c.Name}})
	return c, nil
}

// DeleteCohort deletes a cohort (owner only).
func (s *Service) DeleteCohort(ctx context.Context, p auth.Principal, cohortID string) error {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return ErrForbidden
	}
	c, err := s.getCohort(ctx, p.OrgID, cohortID)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM cohorts WHERE id = ?`), c.ID); err != nil {
		return fmt.Errorf("groups: delete cohort: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "cohort.deleted", TargetType: "cohort", TargetID: c.ID, Metadata: map[string]any{"name": c.Name}})
	return nil
}

// SetCohortMembers replaces cohort membership (owner only).
func (s *Service) SetCohortMembers(ctx context.Context, p auth.Principal, cohortID string, in SetMembersInput) (Cohort, error) {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return Cohort{}, ErrForbidden
	}
	c, err := s.getCohort(ctx, p.OrgID, cohortID)
	if err != nil {
		return Cohort{}, err
	}
	ids, err := uniqueIDs(in.UserIDs)
	if err != nil {
		return Cohort{}, &ValidationError{Fields: map[string]string{"user_ids": err.Error()}}
	}
	for _, userID := range ids {
		member, err := s.orgs.IsMember(ctx, p.OrgID, userID)
		if err != nil {
			return Cohort{}, err
		}
		if !member {
			return Cohort{}, &ValidationError{Fields: map[string]string{"user_ids": "contains a user outside the organization"}}
		}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, s.db.Rebind(`DELETE FROM cohort_members WHERE cohort_id = ?`), cohortID); err != nil {
			return err
		}
		for _, userID := range ids {
			if _, err := tx.ExecContext(ctx, s.db.Rebind(`INSERT INTO cohort_members (cohort_id, user_id, added_at) VALUES (?, ?, ?)`), cohortID, userID, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return Cohort{}, fmt.Errorf("groups: set cohort members: %w", err)
	}
	c.MemberIDs, c.MemberCount = ids, len(ids)
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "cohort.members.updated", TargetType: "cohort", TargetID: c.ID, Metadata: map[string]any{"count": len(ids)}})
	return c, nil
}

// MemberIDs implements cohortdir.Directory.
func (s *Service) MemberIDs(ctx context.Context, orgID, cohortID string) ([]string, error) {
	if _, err := s.getCohort(ctx, orgID, cohortID); err != nil {
		if errors.Is(err, ErrCohortNotFound) {
			return nil, cohortdir.ErrNotFound
		}
		return nil, err
	}
	return s.cohortMemberIDs(ctx, cohortID)
}

func (s *Service) getCohort(ctx context.Context, orgID, cohortID string) (Cohort, error) {
	var c Cohort
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, org_id, name, description, created_by, created_at, updated_at FROM cohorts WHERE id = ? AND org_id = ?`),
		cohortID, orgID).Scan(&c.ID, &c.OrgID, &c.Name, &c.Description, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt)
	if database.IsNoRows(err) {
		return Cohort{}, ErrCohortNotFound
	}
	if err != nil {
		return Cohort{}, fmt.Errorf("groups: get cohort: %w", err)
	}
	return c, nil
}

func (s *Service) cohortMemberIDs(ctx context.Context, cohortID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(`SELECT user_id FROM cohort_members WHERE cohort_id = ? ORDER BY added_at, user_id`), cohortID)
	if err != nil {
		return nil, fmt.Errorf("groups: cohort members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListGroups lists course groups (course manager only).
func (s *Service) ListGroups(ctx context.Context, p auth.Principal, courseID string) ([]Group, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	if !ref.CanManage {
		return nil, ErrForbidden
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, course_id, name, description, created_by, created_at, updated_at
		 FROM course_groups WHERE course_id = ? ORDER BY name, id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("groups: list groups: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Group, 0)
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.CourseID, &g.Name, &g.Description, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range out {
		ids, err := s.groupMemberIDs(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].MemberIDs, out[i].MemberCount = ids, len(ids)
	}
	return out, nil
}

// CreateGroup creates a course group.
func (s *Service) CreateGroup(ctx context.Context, p auth.Principal, courseID string, in CreateInput) (Group, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Group{}, err
	}
	if !ref.CanManage {
		return Group{}, ErrForbidden
	}
	name, desc, fields := validateNameDesc(in.Name, in.Description)
	if len(fields) > 0 {
		return Group{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	g := Group{ID: idgen.New(), CourseID: courseID, Name: name, Description: desc, MemberIDs: []string{}, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO course_groups (id, course_id, name, description, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`),
		g.ID, g.CourseID, g.Name, g.Description, g.CreatedBy, g.CreatedAt, g.UpdatedAt); err != nil {
		return Group{}, fmt.Errorf("groups: insert group: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "group.created", TargetType: "group", TargetID: g.ID, Metadata: map[string]any{"course_id": courseID, "name": g.Name}})
	return g, nil
}

// UpdateGroup updates a course group.
func (s *Service) UpdateGroup(ctx context.Context, p auth.Principal, groupID string, in UpdateInput) (Group, error) {
	g, err := s.getGroup(ctx, groupID)
	if err != nil {
		return Group{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, g.CourseID)
	if err != nil {
		return Group{}, err
	}
	if !ref.CanManage {
		return Group{}, ErrForbidden
	}
	name, desc := g.Name, g.Description
	if in.Name != nil {
		name = *in.Name
	}
	if in.Description != nil {
		desc = *in.Description
	}
	name, desc, fields := validateNameDesc(name, desc)
	if len(fields) > 0 {
		return Group{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`UPDATE course_groups SET name = ?, description = ?, updated_at = ? WHERE id = ?`), name, desc, now, groupID); err != nil {
		return Group{}, fmt.Errorf("groups: update group: %w", err)
	}
	ids, err := s.groupMemberIDs(ctx, groupID)
	if err != nil {
		return Group{}, err
	}
	g.Name, g.Description, g.UpdatedAt, g.MemberIDs, g.MemberCount = name, desc, now, ids, len(ids)
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "group.updated", TargetType: "group", TargetID: g.ID, Metadata: map[string]any{"course_id": g.CourseID, "name": g.Name}})
	return g, nil
}

// DeleteGroup deletes a course group.
func (s *Service) DeleteGroup(ctx context.Context, p auth.Principal, groupID string) error {
	g, err := s.getGroup(ctx, groupID)
	if err != nil {
		return err
	}
	ref, err := s.courses.CheckAccess(ctx, p, g.CourseID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM course_groups WHERE id = ?`), groupID); err != nil {
		return fmt.Errorf("groups: delete group: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "group.deleted", TargetType: "group", TargetID: g.ID, Metadata: map[string]any{"course_id": g.CourseID, "name": g.Name}})
	return nil
}

// SetGroupMembers replaces course group membership with enrolled users.
func (s *Service) SetGroupMembers(ctx context.Context, p auth.Principal, groupID string, in SetMembersInput) (Group, error) {
	g, err := s.getGroup(ctx, groupID)
	if err != nil {
		return Group{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, g.CourseID)
	if err != nil {
		return Group{}, err
	}
	if !ref.CanManage {
		return Group{}, ErrForbidden
	}
	ids, err := uniqueIDs(in.UserIDs)
	if err != nil {
		return Group{}, &ValidationError{Fields: map[string]string{"user_ids": err.Error()}}
	}
	for _, userID := range ids {
		ok, err := s.enrolments.IsEnrolled(ctx, g.CourseID, userID)
		if err != nil {
			return Group{}, err
		}
		if !ok {
			return Group{}, &ValidationError{Fields: map[string]string{"user_ids": "contains a user who is not enrolled in the course"}}
		}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, s.db.Rebind(`DELETE FROM group_members WHERE group_id = ?`), groupID); err != nil {
			return err
		}
		for _, userID := range ids {
			if _, err := tx.ExecContext(ctx, s.db.Rebind(`INSERT INTO group_members (group_id, user_id, added_at) VALUES (?, ?, ?)`), groupID, userID, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return Group{}, fmt.Errorf("groups: set group members: %w", err)
	}
	g.MemberIDs, g.MemberCount = ids, len(ids)
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "group.members.updated", TargetType: "group", TargetID: g.ID, Metadata: map[string]any{"course_id": g.CourseID, "count": len(ids)}})
	return g, nil
}

func (s *Service) getGroup(ctx context.Context, groupID string) (Group, error) {
	var g Group
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, course_id, name, description, created_by, created_at, updated_at FROM course_groups WHERE id = ?`), groupID).
		Scan(&g.ID, &g.CourseID, &g.Name, &g.Description, &g.CreatedBy, &g.CreatedAt, &g.UpdatedAt)
	if database.IsNoRows(err) {
		return Group{}, ErrGroupNotFound
	}
	if err != nil {
		return Group{}, fmt.Errorf("groups: get group: %w", err)
	}
	return g, nil
}

func (s *Service) groupMemberIDs(ctx context.Context, groupID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(`SELECT user_id FROM group_members WHERE group_id = ? ORDER BY added_at, user_id`), groupID)
	if err != nil {
		return nil, fmt.Errorf("groups: group members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func validateNameDesc(rawName, rawDesc string) (string, string, map[string]string) {
	name := strings.TrimSpace(rawName)
	desc := strings.TrimSpace(rawDesc)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(name); n < 1 || n > 150 {
		fields["name"] = "must be between 1 and 150 characters"
	}
	if utf8.RuneCountInString(desc) > 1000 {
		fields["description"] = "must be at most 1000 characters"
	}
	return name, desc, fields
}

func uniqueIDs(ids []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, errors.New("contains an empty user id")
		}
		if seen[id] {
			return nil, errors.New("contains duplicate user ids")
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

var restrictionContentTypes = map[string]bool{
	"assignment": true,
	"quiz":       true,
	"forum":      true,
}

// RegisterContentTypes adds content types that can be restricted to groups.
// It is intended for wiring in the composition root.
func RegisterContentTypes(types ...string) {
	for _, contentType := range types {
		if contentType != "" {
			restrictionContentTypes[contentType] = true
		}
	}
}

// SetRestrictions replaces the groups allowed to access a piece of content.
func (s *Service) SetRestrictions(ctx context.Context, p auth.Principal, courseID, contentType, contentID string, groupIDs []string) ([]string, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	if !ref.CanManage {
		return nil, ErrForbidden
	}
	contentType = strings.TrimSpace(contentType)
	contentID = strings.TrimSpace(contentID)
	fields := map[string]string{}
	if !restrictionContentTypes[contentType] {
		fields["content_type"] = "is not supported"
	}
	if contentID == "" || len(contentID) > 100 {
		fields["content_id"] = "must be between 1 and 100 characters"
	}
	cleanIDs, err := uniqueIDs(groupIDs)
	if err != nil {
		fields["group_ids"] = err.Error()
	}
	if len(fields) > 0 {
		return nil, &ValidationError{Fields: fields}
	}
	for _, groupID := range cleanIDs {
		var groupCourse string
		err := s.db.QueryRowContext(ctx, s.db.Rebind(
			`SELECT course_id FROM course_groups WHERE id = ?`), groupID).Scan(&groupCourse)
		if database.IsNoRows(err) || (err == nil && groupCourse != courseID) {
			return nil, &ValidationError{Fields: map[string]string{"group_ids": "contains a group outside this course"}}
		}
		if err != nil {
			return nil, fmt.Errorf("groups: validate restriction group: %w", err)
		}
	}
	if err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, s.db.Rebind(
			`DELETE FROM group_restrictions WHERE course_id = ? AND content_type = ? AND content_id = ?`),
			courseID, contentType, contentID); err != nil {
			return err
		}
		for _, groupID := range cleanIDs {
			if _, err := tx.ExecContext(ctx, s.db.Rebind(
				`INSERT INTO group_restrictions (course_id, content_type, content_id, group_id) VALUES (?, ?, ?, ?)`),
				courseID, contentType, contentID, groupID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("groups: set restrictions: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "groups.restrictions.updated",
		TargetType: contentType, TargetID: contentID,
		Metadata: map[string]any{"course_id": courseID, "group_count": len(cleanIDs)},
	})
	return cleanIDs, nil
}

// GetRestrictions returns the group IDs allowed to access content.
func (s *Service) GetRestrictions(ctx context.Context, p auth.Principal, courseID, contentType, contentID string) ([]string, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	if !ref.CanManage {
		return nil, ErrForbidden
	}
	if !restrictionContentTypes[contentType] {
		return nil, ErrInvalidContentType
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT group_id FROM group_restrictions
		 WHERE course_id = ? AND content_type = ? AND content_id = ? ORDER BY group_id`),
		courseID, contentType, contentID)
	if err != nil {
		return nil, fmt.Errorf("groups: list restrictions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("groups: scan restriction: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("groups: iterate restrictions: %w", err)
	}
	return out, nil
}

// CanAccessContent implements groupaccess.Checker: content without
// restrictions is visible to all course readers; restricted content is visible
// to members of at least one allowed group.
func (s *Service) CanAccessContent(ctx context.Context, userID, courseID, contentType, contentID string) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT COUNT(*) FROM group_restrictions WHERE course_id = ? AND content_type = ? AND content_id = ?`),
		courseID, contentType, contentID).Scan(&count); err != nil {
		return false, fmt.Errorf("groups: count restrictions: %w", err)
	}
	if count == 0 {
		return true, nil
	}
	var allowed int
	if err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT COUNT(*) FROM group_restrictions r
		 JOIN group_members m ON m.group_id = r.group_id
		 WHERE r.course_id = ? AND r.content_type = ? AND r.content_id = ? AND m.user_id = ?`),
		courseID, contentType, contentID, userID).Scan(&allowed); err != nil {
		return false, fmt.Errorf("groups: check restriction membership: %w", err)
	}
	return allowed > 0, nil
}
