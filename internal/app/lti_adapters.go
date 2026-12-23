package app

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/jwaechter/atrium/internal/modules/assignments"
	"github.com/jwaechter/atrium/internal/modules/courses"
	"github.com/jwaechter/atrium/internal/modules/lti"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
)

type ltiMembershipSource struct {
	courses *courses.Service
}

func (s ltiMembershipSource) CourseMembers(ctx context.Context, orgID, courseID string) (string, []lti.Member, error) {
	p := auth.Principal{UserID: "lti-nrps", OrgID: orgID, DisplayName: "LTI NRPS", Role: authz.RoleOwner}
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return "", nil, err
	}
	enrolments, err := s.courses.CourseMembersForOrg(ctx, orgID, courseID)
	if err != nil {
		return "", nil, err
	}
	members := make([]lti.Member, 0, len(enrolments))
	for _, enrolment := range enrolments {
		members = append(members, lti.Member{
			UserID: enrolment.UserID, Email: enrolment.Email, Name: enrolment.DisplayName,
			Instructor: enrolment.Role == courses.CourseRoleTeacher,
		})
	}
	return ref.Title, members, nil
}

type ltiLineItemSource struct {
	courses     *courses.Service
	assignments *assignments.Service
}

func ltiTeacher(orgID string) auth.Principal {
	return auth.Principal{UserID: "lti-ags", OrgID: orgID, DisplayName: "LTI AGS", Role: authz.RoleTeacher}
}

func (s ltiLineItemSource) ListLineItems(ctx context.Context, orgID, courseID string) ([]lti.LineItem, error) {
	items, err := s.assignments.List(ctx, ltiTeacher(orgID), courseID)
	if err != nil {
		return nil, err
	}
	out := make([]lti.LineItem, 0, len(items))
	for _, assignment := range items {
		out = append(out, lti.LineItem{
			ID: "assignment:" + assignment.ID, Label: assignment.Title,
			ResourceID: assignment.ID, Tag: "assignment", MaxScore: float64(assignment.MaxScore),
		})
	}
	return out, nil
}

func (s ltiLineItemSource) SubmitScore(ctx context.Context, orgID, lineItemID, userID string, score float64, comment string) error {
	if !strings.HasPrefix(lineItemID, "assignment:") {
		return lti.ErrLineItemNotFound
	}
	assignmentID := strings.TrimPrefix(lineItemID, "assignment:")
	if strings.TrimSpace(assignmentID) == "" {
		return lti.ErrLineItemNotFound
	}
	grade := int(math.Round(score))
	_, err := s.assignments.Grade(ctx, ltiTeacher(orgID), assignmentID, userID, assignments.GradeInput{
		Grade: grade, Feedback: comment,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return lti.ErrLineItemNotFound
		}
		return fmt.Errorf("lti: submit score: %w", err)
	}
	return nil
}
