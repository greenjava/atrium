// Package lti implements LTI 1.3 tool registration and resource-link launches.
package lti

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

const ltiClaimPrefix = "https://purl.imsglobal.org/spec/lti/claim/"

// Sentinel errors.
var (
	ErrForbidden        = errors.New("lti: forbidden")
	ErrToolNotFound     = errors.New("lti: tool not found")
	ErrLineItemNotFound = errors.New("lti: line item not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "lti: validation failed" }

// Tool is an LTI 1.3 tool registration.
type Tool struct {
	ID               string `json:"id"`
	OrgID            string `json:"org_id"`
	Name             string `json:"name"`
	ClientID         string `json:"client_id"`
	DeploymentID     string `json:"deployment_id"`
	InitiateLoginURL string `json:"initiate_login_url"`
	LaunchURL        string `json:"launch_url"`
	JWKSURL          string `json:"jwks_url,omitempty"`
	CreatedBy        string `json:"created_by"`
	CreatedAt        string `json:"created_at"`
}

// ToolInput registers an LTI 1.3 tool.
type ToolInput struct {
	Name             string `json:"name"`
	ClientID         string `json:"client_id"`
	DeploymentID     string `json:"deployment_id"`
	InitiateLoginURL string `json:"initiate_login_url"`
	LaunchURL        string `json:"launch_url"`
	JWKSURL          string `json:"jwks_url"`
}

// AuthorizeInput contains the parameters returned by the tool during OIDC login.
type AuthorizeInput struct {
	ClientID       string
	RedirectURI    string
	State          string
	Nonce          string
	LoginHint      string
	MessageHint    string
	ResponseMode   string
	ResponseType   string
	RequestedScope string
}

// AuthorizeResult is the signed launch payload to POST back to the tool.
type AuthorizeResult struct {
	IDToken  string
	State    string
	Tool     Tool
	CourseID string
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "lti",
		Version:      "0.1.0",
		Description:  "LTI 1.3 tool registrations and launches",
		Dependencies: []string{"orgs", "courses", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("lti: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_advantage.sql")
	if err != nil {
		panic(fmt.Sprintf("lti: read migration 0002: %v", err))
	}
	third, err := migrationsFS.ReadFile("migrations/0003_deep_linking.sql")
	if err != nil {
		panic(fmt.Sprintf("lti: read migration 0003: %v", err))
	}
	return []database.Migration{
		{Module: "lti", Version: 1, Name: "init", SQL: string(first)},
		{Module: "lti", Version: 2, Name: "advantage", SQL: string(second)},
		{Module: "lti", Version: 3, Name: "deep_linking", SQL: string(third)},
	}
}

// Service implements LTI 1.3 tool management and launches.
type Service struct {
	db        *database.DB
	courses   courseaccess.Checker
	audit     audit.Recorder
	publicURL string
	now       func() time.Time
	members   MembershipSource
	lineItems LineItemSource

	keyMu   sync.Mutex
	key     *rsa.PrivateKey
	keyID   string
	keyLoad bool
}

// NewService returns an LTI service.
func NewService(db *database.DB, courses courseaccess.Checker, recorder audit.Recorder, publicURL string) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	publicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if publicURL == "" {
		publicURL = "http://localhost:8080"
	}
	return &Service{db: db, courses: courses, audit: recorder, publicURL: publicURL, now: time.Now}
}

// ListTools lists registered tools for owner administration.
func (s *Service) ListTools(ctx context.Context, p auth.Principal) ([]Tool, error) {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return nil, ErrForbidden
	}
	return s.listTools(ctx, p.OrgID)
}

// AvailableTools lists tools launchable from courses in the caller's org.
func (s *Service) AvailableTools(ctx context.Context, p auth.Principal) ([]Tool, error) {
	return s.listTools(ctx, p.OrgID)
}

func (s *Service) listTools(ctx context.Context, orgID string) ([]Tool, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, org_id, name, client_id, deployment_id, initiate_login_url, launch_url, jwks_url, created_by, created_at
		 FROM lti_tools WHERE org_id = ? ORDER BY name, id`), orgID)
	if err != nil {
		return nil, fmt.Errorf("lti: list tools: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Tool, 0)
	for rows.Next() {
		var t Tool
		if err := rows.Scan(&t.ID, &t.OrgID, &t.Name, &t.ClientID, &t.DeploymentID,
			&t.InitiateLoginURL, &t.LaunchURL, &t.JWKSURL, &t.CreatedBy, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("lti: scan tool: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lti: iterate tools: %w", err)
	}
	return out, nil
}

// CreateTool registers an LTI 1.3 tool (organization owner only).
func (s *Service) CreateTool(ctx context.Context, p auth.Principal, in ToolInput) (Tool, error) {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return Tool{}, ErrForbidden
	}
	tool, fields := validateTool(p.OrgID, p.UserID, in)
	if len(fields) > 0 {
		return Tool{}, &ValidationError{Fields: fields}
	}
	tool.ID = idgen.New()
	tool.CreatedAt = s.now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO lti_tools (id, org_id, name, client_id, deployment_id, initiate_login_url, launch_url, jwks_url, created_by, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		tool.ID, tool.OrgID, tool.Name, tool.ClientID, tool.DeploymentID,
		tool.InitiateLoginURL, tool.LaunchURL, tool.JWKSURL, tool.CreatedBy, tool.CreatedAt)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Tool{}, &ValidationError{Fields: map[string]string{"client_id": "must be unique in the organization"}}
		}
		return Tool{}, fmt.Errorf("lti: insert tool: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "lti.tool.created",
		TargetType: "lti_tool", TargetID: tool.ID,
		Metadata: map[string]any{"name": tool.Name, "client_id": tool.ClientID},
	})
	return tool, nil
}

// DeleteTool removes a tool registration (organization owner only).
func (s *Service) DeleteTool(ctx context.Context, p auth.Principal, toolID string) error {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return ErrForbidden
	}
	res, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM lti_tools WHERE id = ? AND org_id = ?`), toolID, p.OrgID)
	if err != nil {
		return fmt.Errorf("lti: delete tool: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrToolNotFound
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "lti.tool.deleted",
		TargetType: "lti_tool", TargetID: toolID,
	})
	return nil
}

func validateTool(orgID, actorID string, in ToolInput) (Tool, map[string]string) {
	fields := map[string]string{}
	name := strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 200 {
		fields["name"] = "must be between 1 and 200 characters"
	}
	clientID := strings.TrimSpace(in.ClientID)
	if n := utf8.RuneCountInString(clientID); n < 1 || n > 200 {
		fields["client_id"] = "must be between 1 and 200 characters"
	}
	deploymentID := strings.TrimSpace(in.DeploymentID)
	if deploymentID == "" {
		deploymentID = clientID
	}
	if n := utf8.RuneCountInString(deploymentID); n < 1 || n > 200 {
		fields["deployment_id"] = "must be between 1 and 200 characters"
	}
	initiateURL := strings.TrimSpace(in.InitiateLoginURL)
	if !validHTTPURL(initiateURL) {
		fields["initiate_login_url"] = "must be an http(s) URL"
	}
	launchURL := strings.TrimSpace(in.LaunchURL)
	if !validHTTPURL(launchURL) {
		fields["launch_url"] = "must be an http(s) URL"
	}
	jwksURL := strings.TrimSpace(in.JWKSURL)
	if jwksURL != "" && !validHTTPURL(jwksURL) {
		fields["jwks_url"] = "must be an http(s) URL"
	}
	return Tool{
		OrgID: orgID, Name: name, ClientID: clientID, DeploymentID: deploymentID,
		InitiateLoginURL: initiateURL, LaunchURL: launchURL, JWKSURL: jwksURL, CreatedBy: actorID,
	}, fields
}

func validHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func (s *Service) loadTool(ctx context.Context, orgID, toolID string) (Tool, error) {
	var t Tool
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, org_id, name, client_id, deployment_id, initiate_login_url, launch_url, jwks_url, created_by, created_at
		 FROM lti_tools WHERE id = ? AND org_id = ?`), toolID, orgID).
		Scan(&t.ID, &t.OrgID, &t.Name, &t.ClientID, &t.DeploymentID,
			&t.InitiateLoginURL, &t.LaunchURL, &t.JWKSURL, &t.CreatedBy, &t.CreatedAt)
	if database.IsNoRows(err) {
		return Tool{}, ErrToolNotFound
	}
	if err != nil {
		return Tool{}, fmt.Errorf("lti: load tool: %w", err)
	}
	return t, nil
}

func (s *Service) toolByClientID(ctx context.Context, orgID, clientID string) (Tool, error) {
	var t Tool
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, org_id, name, client_id, deployment_id, initiate_login_url, launch_url, jwks_url, created_by, created_at
		 FROM lti_tools WHERE org_id = ? AND client_id = ?`), orgID, clientID).
		Scan(&t.ID, &t.OrgID, &t.Name, &t.ClientID, &t.DeploymentID,
			&t.InitiateLoginURL, &t.LaunchURL, &t.JWKSURL, &t.CreatedBy, &t.CreatedAt)
	if database.IsNoRows(err) {
		return Tool{}, ErrToolNotFound
	}
	if err != nil {
		return Tool{}, fmt.Errorf("lti: load tool: %w", err)
	}
	return t, nil
}

// InitiateLaunch builds the OIDC login initiation URL to send the browser to
// the external tool.
func (s *Service) InitiateLaunch(ctx context.Context, p auth.Principal, toolID, courseID string) (string, error) {
	tool, err := s.loadTool(ctx, p.OrgID, toolID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(courseID) == "" {
		return "", &ValidationError{Fields: map[string]string{"course_id": "is required"}}
	}
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return "", ErrForbidden
		}
		return "", err
	}
	if !ref.CanManage && !ref.Enrolled {
		return "", ErrForbidden
	}
	parsed, err := url.Parse(tool.InitiateLoginURL)
	if err != nil {
		return "", fmt.Errorf("lti: parse initiate url: %w", err)
	}
	query := parsed.Query()
	query.Set("iss", s.publicURL)
	query.Set("client_id", tool.ClientID)
	query.Set("login_hint", p.UserID)
	query.Set("target_link_uri", tool.LaunchURL)
	query.Set("lti_message_hint", courseID)
	query.Set("lti_deployment_id", tool.DeploymentID)
	parsed.RawQuery = query.Encode()
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "lti.launch.initiated",
		TargetType: "lti_tool", TargetID: tool.ID,
		Metadata: map[string]any{"course_id": courseID, "client_id": tool.ClientID},
	})
	return parsed.String(), nil
}

// Authorize validates the tool's OIDC request and produces a signed LTI 1.3
// id_token for the current user.
func (s *Service) Authorize(ctx context.Context, p auth.Principal, in AuthorizeInput) (AuthorizeResult, error) {
	tool, err := s.toolByClientID(ctx, p.OrgID, strings.TrimSpace(in.ClientID))
	if err != nil {
		return AuthorizeResult{}, err
	}
	if in.ResponseMode != "" && in.ResponseMode != "form_post" {
		return AuthorizeResult{}, &ValidationError{Fields: map[string]string{"response_mode": "must be form_post"}}
	}
	if in.ResponseType != "" && in.ResponseType != "id_token" {
		return AuthorizeResult{}, &ValidationError{Fields: map[string]string{"response_type": "must be id_token"}}
	}
	if strings.TrimSpace(in.Nonce) == "" {
		return AuthorizeResult{}, &ValidationError{Fields: map[string]string{"nonce": "is required"}}
	}
	if in.LoginHint != "" && in.LoginHint != p.UserID {
		return AuthorizeResult{}, ErrForbidden
	}
	target, err := s.resolveAuthorizeTarget(ctx, p, tool, in.MessageHint)
	if err != nil {
		return AuthorizeResult{}, err
	}
	if !target.allowsRedirect(in.RedirectURI) {
		return AuthorizeResult{}, &ValidationError{Fields: map[string]string{"redirect_uri": "does not match the registered launch URL"}}
	}
	key, kid, err := s.signingKey(ctx)
	if err != nil {
		return AuthorizeResult{}, err
	}
	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.RS256,
		Key:       jose.JSONWebKey{Key: key, KeyID: kid, Algorithm: string(jose.RS256)},
	}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return AuthorizeResult{}, fmt.Errorf("lti: create signer: %w", err)
	}
	now := s.now().UTC()
	role := roleLearner
	if target.canManage {
		role = roleInstructor
	}
	claims := map[string]any{
		"iss":                              s.publicURL,
		"sub":                              p.UserID,
		"aud":                              tool.ClientID,
		"iat":                              now.Unix(),
		"exp":                              now.Add(5 * time.Minute).Unix(),
		"nonce":                            in.Nonce,
		"email":                            p.Email,
		"name":                             p.DisplayName,
		ltiClaimPrefix + "message_type":    target.messageType,
		ltiClaimPrefix + "version":         "1.3.0",
		ltiClaimPrefix + "deployment_id":   tool.DeploymentID,
		ltiClaimPrefix + "target_link_uri": target.targetLinkURI,
		ltiClaimPrefix + "resource_link": map[string]any{
			"id": target.resourceID, "title": target.resourceTitle,
		},
		ltiClaimPrefix + "context": map[string]any{
			"id": target.courseID, "title": target.courseTitle, "type": []string{"CourseSection"},
		},
		ltiClaimPrefix + "roles": []string{role},
	}
	if len(target.custom) > 0 {
		claims[ltiClaimPrefix+"custom"] = target.custom
	}
	if target.messageType == "LtiDeepLinkingRequest" {
		claims["https://purl.imsglobal.org/spec/lti-dl/claim/deep_linking_settings"] = map[string]any{
			"deep_link_return_url":                 s.publicURL + "/api/v1/lti/deep-link/return",
			"accept_types":                         []string{"ltiResourceLink"},
			"accept_presentation_document_targets": []string{"window", "iframe"},
			"accept_multiple":                      true,
			"auto_create":                          true,
			"data":                                 target.deepLinkData,
			"title":                                "Select content",
			"text":                                 "Select content to add to this course",
		}
	} else {
		claims["https://purl.imsglobal.org/spec/lti-nrps/claim/namesroleservice"] = map[string]any{
			"context_memberships_url": s.publicURL + "/api/v1/lti/nrps/memberships?context_id=" + url.QueryEscape(target.courseID),
			"service_versions":        []string{"2.0"},
		}
		claims["https://purl.imsglobal.org/spec/lti-ags/claim/endpoint"] = map[string]any{
			"scope":     []string{ScopeAGSLineItem, ScopeAGSScore},
			"lineitems": s.publicURL + "/api/v1/lti/ags/lineitems?course_id=" + url.QueryEscape(target.courseID),
		}
	}
	idToken, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		return AuthorizeResult{}, fmt.Errorf("lti: sign launch token: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "lti.launch.authorized",
		TargetType: "lti_tool", TargetID: tool.ID,
		Metadata: map[string]any{"course_id": target.courseID, "client_id": tool.ClientID, "message_type": target.messageType},
	})
	return AuthorizeResult{IDToken: idToken, State: in.State, Tool: tool, CourseID: target.courseID}, nil
}

// JWKS returns the platform public key set used by tools to verify launches.
func (s *Service) JWKS(ctx context.Context) ([]byte, error) {
	key, kid, err := s.signingKey(ctx)
	if err != nil {
		return nil, err
	}
	jwk := jose.JSONWebKey{
		Key: &key.PublicKey, KeyID: kid, Algorithm: string(jose.RS256), Use: "sig",
	}
	return json.Marshal(map[string]any{"keys": []jose.JSONWebKey{jwk}})
}

func (s *Service) signingKey(ctx context.Context) (*rsa.PrivateKey, string, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if s.keyLoad {
		return s.key, s.keyID, nil
	}
	var kid, privatePEM string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT kid, private_key_pem FROM lti_platform_keys ORDER BY created_at LIMIT 1`)).Scan(&kid, &privatePEM)
	if err == nil {
		key, parseErr := parsePrivateKey([]byte(privatePEM))
		if parseErr != nil {
			return nil, "", parseErr
		}
		s.key, s.keyID, s.keyLoad = key, kid, true
		return s.key, s.keyID, nil
	}
	if !database.IsNoRows(err) {
		return nil, "", fmt.Errorf("lti: load platform key: %w", err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, "", fmt.Errorf("lti: generate platform key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, "", fmt.Errorf("lti: marshal platform key: %w", err)
	}
	privatePEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	kid = idgen.New()
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO lti_platform_keys (id, kid, private_key_pem, created_at) VALUES (?, ?, ?, ?)`),
		idgen.New(), kid, privatePEM, s.now().UTC().Format(time.RFC3339Nano)); err != nil {
		return nil, "", fmt.Errorf("lti: store platform key: %w", err)
	}
	s.key, s.keyID, s.keyLoad = key, kid, true
	return s.key, s.keyID, nil
}

func parsePrivateKey(raw []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(bytes.TrimSpace(raw))
	if block == nil {
		return nil, errors.New("lti: invalid platform key PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("lti: parse platform key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("lti: platform key is not RSA")
	}
	return key, nil
}
