package lti

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func newTestService(t *testing.T) (*Service, auth.Principal, auth.Principal, auth.Principal, auth.Principal) {
	t.Helper()
	db := testutil.DB(t, append([]database.Migration{
		{Module: "orgs", Version: 1, Name: "stub", SQL: `CREATE TABLE orgs (id TEXT PRIMARY KEY); INSERT INTO orgs (id) VALUES ('org1');`},
		{Module: "courses", Version: 1, Name: "stub", SQL: `CREATE TABLE courses (id TEXT PRIMARY KEY); INSERT INTO courses (id) VALUES ('course1');`},
	}, Migrations()...)...)
	checker := checkerFunc(func(_ context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
		if courseID != "course1" {
			return courseaccess.CourseRef{}, courseaccess.ErrNotFound
		}
		switch p.UserID {
		case "teacher":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Mathematics", CanManage: true}, nil
		case "student":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Mathematics", Enrolled: true}, nil
		default:
			return courseaccess.CourseRef{}, courseaccess.ErrForbidden
		}
	})
	rec := &captureAudit{}
	svc := NewService(db, checker, rec, "https://lms.example.com/")
	return svc,
		testutil.Principal("owner", "org1", authz.RoleOwner),
		testutil.Principal("teacher", "org1", authz.RoleTeacher),
		testutil.Principal("student", "org1", authz.RoleStudent),
		testutil.Principal("outsider", "org1", authz.RoleStudent)
}

func TestToolManagementAndLaunchFlow(t *testing.T) {
	svc, owner, teacher, student, outsider := newTestService(t)
	ctx := context.Background()
	input := ToolInput{
		Name: "External Quiz", ClientID: "client-1", DeploymentID: "deploy-1",
		InitiateLoginURL: "https://tool.example.com/lti/login",
		LaunchURL:        "https://tool.example.com/lti/launch",
	}

	if _, err := svc.CreateTool(ctx, teacher, input); !errors.Is(err, ErrForbidden) {
		t.Fatalf("teacher create: expected forbidden, got %v", err)
	}
	if _, err := svc.CreateTool(ctx, owner, ToolInput{Name: "Bad", ClientID: "c", InitiateLoginURL: "ftp://x", LaunchURL: "nope"}); err == nil {
		t.Fatal("expected validation error")
	}
	tool, err := svc.CreateTool(ctx, owner, input)
	if err != nil {
		t.Fatalf("CreateTool: %v", err)
	}
	if tool.DeploymentID != "deploy-1" || tool.OrgID != "org1" || tool.CreatedBy != "owner" {
		t.Fatalf("unexpected tool: %+v", tool)
	}
	if _, err := svc.CreateTool(ctx, owner, input); err == nil {
		t.Fatal("expected duplicate client_id error")
	}
	tools, err := svc.AvailableTools(ctx, student)
	if err != nil || len(tools) != 1 || tools[0].ID != tool.ID {
		t.Fatalf("AvailableTools: %+v err=%v", tools, err)
	}
	if _, err := svc.ListTools(ctx, student); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student admin list: expected forbidden, got %v", err)
	}

	target, err := svc.InitiateLaunch(ctx, student, tool.ID, "course1")
	if err != nil {
		t.Fatalf("InitiateLaunch: %v", err)
	}
	parsed, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Host != "tool.example.com" || parsed.Path != "/lti/login" {
		t.Fatalf("unexpected launch URL: %s", target)
	}
	query := parsed.Query()
	if query.Get("iss") != "https://lms.example.com" || query.Get("client_id") != "client-1" ||
		query.Get("login_hint") != "student" || query.Get("lti_message_hint") != "course1" ||
		query.Get("lti_deployment_id") != "deploy-1" || query.Get("target_link_uri") != input.LaunchURL {
		t.Fatalf("unexpected launch query: %v", query)
	}
	if _, err := svc.InitiateLaunch(ctx, outsider, tool.ID, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider launch: expected forbidden, got %v", err)
	}
	if _, err := svc.InitiateLaunch(ctx, student, tool.ID, ""); err == nil {
		t.Fatal("expected missing course error")
	}

	authInput := AuthorizeInput{
		ClientID: "client-1", RedirectURI: input.LaunchURL, State: "state-1", Nonce: "nonce-1",
		LoginHint: "student", MessageHint: "course1", ResponseMode: "form_post", ResponseType: "id_token",
	}
	result, err := svc.Authorize(ctx, student, authInput)
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if result.IDToken == "" || result.State != "state-1" || result.CourseID != "course1" {
		t.Fatalf("unexpected authorize result: %+v", result)
	}
	rawJWKS, err := svc.JWKS(ctx)
	if err != nil {
		t.Fatalf("JWKS: %v", err)
	}
	var keySet struct {
		Keys []jose.JSONWebKey `json:"keys"`
	}
	if err := json.Unmarshal(rawJWKS, &keySet); err != nil || len(keySet.Keys) != 1 {
		t.Fatalf("unexpected JWKS: %s err=%v", rawJWKS, err)
	}
	parsedToken, err := jwt.ParseSigned(result.IDToken, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatalf("ParseSigned: %v", err)
	}
	if len(parsedToken.Headers) != 1 || parsedToken.Headers[0].KeyID != keySet.Keys[0].KeyID {
		t.Fatalf("unexpected JWT header: %+v", parsedToken.Headers)
	}
	var claims map[string]any
	if err := parsedToken.Claims(keySet.Keys[0].Key, &claims); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims["iss"] != "https://lms.example.com" || claims["sub"] != "student" || claims["aud"] != "client-1" ||
		claims["nonce"] != "nonce-1" || claims[ltiClaimPrefix+"message_type"] != "LtiResourceLinkRequest" ||
		claims[ltiClaimPrefix+"deployment_id"] != "deploy-1" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	contextClaim, _ := claims[ltiClaimPrefix+"context"].(map[string]any)
	if contextClaim["id"] != "course1" || contextClaim["title"] != "Mathematics" {
		t.Fatalf("unexpected context claim: %+v", contextClaim)
	}
	nrpsClaim, _ := claims["https://purl.imsglobal.org/spec/lti-nrps/claim/namesroleservice"].(map[string]any)
	if !strings.Contains(nrpsClaim["context_memberships_url"].(string), "context_id=course1") {
		t.Fatalf("unexpected NRPS claim: %+v", nrpsClaim)
	}
	agsClaim, _ := claims["https://purl.imsglobal.org/spec/lti-ags/claim/endpoint"].(map[string]any)
	if !strings.Contains(agsClaim["lineitems"].(string), "course_id=course1") {
		t.Fatalf("unexpected AGS claim: %+v", agsClaim)
	}
	roles, _ := claims[ltiClaimPrefix+"roles"].([]any)
	if len(roles) != 1 || roles[0] != "http://purl.imsglobal.org/vocab/lis/v2/membership#Learner" {
		t.Fatalf("unexpected roles: %+v", roles)
	}
	// Teacher receives instructor role.
	teacherResult, err := svc.Authorize(ctx, teacher, AuthorizeInput{
		ClientID: "client-1", RedirectURI: input.LaunchURL, State: "s2", Nonce: "n2", MessageHint: "course1",
	})
	if err != nil {
		t.Fatal(err)
	}
	teacherToken, err := jwt.ParseSigned(teacherResult.IDToken, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatal(err)
	}
	var teacherClaims map[string]any
	if err := teacherToken.Claims(keySet.Keys[0].Key, &teacherClaims); err != nil {
		t.Fatal(err)
	}
	teacherRoles, _ := teacherClaims[ltiClaimPrefix+"roles"].([]any)
	if len(teacherRoles) != 1 || teacherRoles[0] != "http://purl.imsglobal.org/vocab/lis/v2/membership#Instructor" {
		t.Fatalf("unexpected teacher roles: %+v", teacherRoles)
	}

	badCases := []AuthorizeInput{
		{ClientID: "client-1", RedirectURI: "https://evil.example/launch", Nonce: "n", MessageHint: "course1"},
		{ClientID: "client-1", RedirectURI: input.LaunchURL, Nonce: "", MessageHint: "course1"},
		{ClientID: "client-1", RedirectURI: input.LaunchURL, Nonce: "n", MessageHint: "course1", ResponseMode: "query"},
		{ClientID: "client-1", RedirectURI: input.LaunchURL, Nonce: "n", MessageHint: "course1", ResponseType: "code"},
		{ClientID: "client-1", RedirectURI: input.LaunchURL, Nonce: "n", MessageHint: ""},
		{ClientID: "client-1", RedirectURI: input.LaunchURL, Nonce: "n", MessageHint: "course1", LoginHint: "other"},
		{ClientID: "unknown", RedirectURI: input.LaunchURL, Nonce: "n", MessageHint: "course1"},
	}
	for i, bad := range badCases {
		if _, err := svc.Authorize(ctx, student, bad); err == nil {
			t.Errorf("case %d: expected authorization error", i)
		}
	}
	if err := svc.DeleteTool(ctx, owner, tool.ID); err != nil {
		t.Fatalf("DeleteTool: %v", err)
	}
	if err := svc.DeleteTool(ctx, owner, tool.ID); !errors.Is(err, ErrToolNotFound) {
		t.Fatalf("expected ErrToolNotFound, got %v", err)
	}
}
