package lti

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
)

// LTI Advantage scopes.
const (
	ScopeNRPS        = "https://purl.imsglobal.org/spec/lti-nrps/scope/contextmembership.readonly"
	ScopeAGSLineItem = "https://purl.imsglobal.org/spec/lti-ags/scope/lineitem"
	ScopeAGSScore    = "https://purl.imsglobal.org/spec/lti-ags/scope/score"
)

const (
	roleInstructor = "http://purl.imsglobal.org/vocab/lis/v2/membership#Instructor"
	roleLearner    = "http://purl.imsglobal.org/vocab/lis/v2/membership#Learner"
)

var allowedScopes = map[string]bool{
	ScopeNRPS: true, ScopeAGSLineItem: true, ScopeAGSScore: true,
}

// Member is a course membership row for NRPS.
type Member struct {
	UserID     string
	Email      string
	Name       string
	Instructor bool
}

// MembershipSource provides course members for NRPS.
type MembershipSource interface {
	CourseMembers(ctx context.Context, orgID, courseID string) (title string, members []Member, err error)
}

// LineItem is a gradebook line item for AGS.
type LineItem struct {
	ID         string
	Label      string
	ResourceID string
	Tag        string
	MaxScore   float64
}

// LineItemSource provides line items and accepts score updates for AGS.
type LineItemSource interface {
	ListLineItems(ctx context.Context, orgID, courseID string) ([]LineItem, error)
	SubmitScore(ctx context.Context, orgID, lineItemID, userID string, score float64, comment string) error
}

// SetAdvantageSources configures NRPS and AGS data sources.
func (s *Service) SetAdvantageSources(members MembershipSource, lineItems LineItemSource) {
	if members != nil {
		s.members = members
	}
	if lineItems != nil {
		s.lineItems = lineItems
	}
}

// OAuthError is an OAuth2/AGS error response.
type OAuthError struct {
	Code        string
	Description string
	Status      int
}

func (e *OAuthError) Error() string { return e.Code + ": " + e.Description }

// TokenRequest is an OAuth2 client_credentials token request.
type TokenRequest struct {
	ClientID  string
	Scope     string
	Assertion string
}

// TokenGrant is an OAuth2 access token response.
type TokenGrant struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
}

// TokenInfo is a validated access token.
type TokenInfo struct {
	ToolID string
	OrgID  string
	Scopes []string
}

func oauthError(status int, code, description string) error {
	return &OAuthError{Code: code, Description: description, Status: status}
}

// IssueAccessToken validates a tool JWT client assertion and issues an access
// token for LTI Advantage services.
func (s *Service) IssueAccessToken(ctx context.Context, req TokenRequest) (TokenGrant, error) {
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" || strings.TrimSpace(req.Assertion) == "" {
		return TokenGrant{}, oauthError(http.StatusBadRequest, "invalid_request", "client_id and client_assertion are required")
	}
	tool, err := s.toolByClientIDGlobal(ctx, clientID)
	if err != nil {
		return TokenGrant{}, oauthError(http.StatusUnauthorized, "invalid_client", "Unknown or ambiguous client")
	}
	if tool.JWKSURL == "" {
		return TokenGrant{}, oauthError(http.StatusUnauthorized, "invalid_client", "Tool has no JWKS URL configured")
	}
	if err := s.verifyClientAssertion(ctx, tool, req.Assertion); err != nil {
		return TokenGrant{}, oauthError(http.StatusUnauthorized, "invalid_client", err.Error())
	}
	requested := strings.Fields(req.Scope)
	if len(requested) == 0 {
		return TokenGrant{}, oauthError(http.StatusBadRequest, "invalid_scope", "scope is required")
	}
	scopes := make([]string, 0, len(requested))
	seen := map[string]bool{}
	for _, scope := range requested {
		if !allowedScopes[scope] {
			return TokenGrant{}, oauthError(http.StatusBadRequest, "invalid_scope", "Unsupported scope: "+scope)
		}
		if !seen[scope] {
			seen[scope] = true
			scopes = append(scopes, scope)
		}
	}
	token, err := idgen.Token(32)
	if err != nil {
		return TokenGrant{}, err
	}
	now := s.now().UTC()
	expires := now.Add(time.Hour)
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO lti_access_tokens (token_hash, tool_id, org_id, scopes, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`),
		sha256Hex(token), tool.ID, tool.OrgID, strings.Join(scopes, " "),
		expires.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	if err != nil {
		return TokenGrant{}, fmt.Errorf("lti: store access token: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: tool.OrgID, ActorID: "lti:" + tool.ID, Action: "lti.token.issued",
		TargetType: "lti_tool", TargetID: tool.ID,
		Metadata: map[string]any{"scopes": scopes},
	})
	return TokenGrant{
		AccessToken: token, TokenType: "Bearer", ExpiresIn: 3600, Scope: strings.Join(scopes, " "),
	}, nil
}

func (s *Service) toolByClientIDGlobal(ctx context.Context, clientID string) (Tool, error) {
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, org_id, name, client_id, deployment_id, initiate_login_url, launch_url, jwks_url, created_by, created_at
		 FROM lti_tools WHERE client_id = ? LIMIT 2`), clientID)
	if err != nil {
		return Tool{}, err
	}
	defer func() { _ = rows.Close() }()
	var tools []Tool
	for rows.Next() {
		var t Tool
		if err := rows.Scan(&t.ID, &t.OrgID, &t.Name, &t.ClientID, &t.DeploymentID,
			&t.InitiateLoginURL, &t.LaunchURL, &t.JWKSURL, &t.CreatedBy, &t.CreatedAt); err != nil {
			return Tool{}, err
		}
		tools = append(tools, t)
	}
	if err := rows.Err(); err != nil {
		return Tool{}, err
	}
	if len(tools) != 1 {
		return Tool{}, ErrToolNotFound
	}
	return tools[0], nil
}

func (s *Service) verifyClientAssertion(ctx context.Context, tool Tool, assertion string) error {
	claims, err := s.verifySignedJWT(ctx, tool, assertion)
	if err != nil {
		return err
	}
	now := s.now().Unix()
	iss, _ := claims["iss"].(string)
	sub, _ := claims["sub"].(string)
	if iss != tool.ClientID || sub != tool.ClientID {
		return errors.New("client assertion iss/sub mismatch")
	}
	if !audienceMatches(claims["aud"], s.publicURL, s.publicURL+"/api/v1/lti/token") {
		return errors.New("client assertion audience mismatch")
	}
	exp, ok := numericClaim(claims["exp"])
	if !ok || exp <= float64(now-60) {
		return errors.New("client assertion is expired")
	}
	if iat, ok := numericClaim(claims["iat"]); ok && iat > float64(now+60) {
		return errors.New("client assertion iat is in the future")
	}
	if jti, _ := claims["jti"].(string); strings.TrimSpace(jti) == "" {
		return errors.New("client assertion jti is required")
	}
	return nil
}

func (s *Service) verifySignedJWT(ctx context.Context, tool Tool, rawJWT string) (map[string]any, error) {
	if strings.TrimSpace(tool.JWKSURL) == "" {
		return nil, errors.New("tool has no JWKS URL configured")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, tool.JWKSURL, nil)
	if err != nil {
		return nil, errors.New("invalid tool JWKS URL")
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, errors.New("could not fetch tool JWKS")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tool JWKS returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, errors.New("could not read tool JWKS")
	}
	var keySet struct {
		Keys []jose.JSONWebKey `json:"keys"`
	}
	if err := json.Unmarshal(raw, &keySet); err != nil || len(keySet.Keys) == 0 {
		return nil, errors.New("tool JWKS is invalid")
	}
	parsed, err := jwt.ParseSigned(rawJWT, []jose.SignatureAlgorithm{
		jose.RS256, jose.RS384, jose.RS512, jose.ES256, jose.ES384, jose.ES512,
	})
	if err != nil || len(parsed.Headers) == 0 {
		return nil, errors.New("JWT is not a valid signed token")
	}
	kid := parsed.Headers[0].KeyID
	for _, key := range keySet.Keys {
		if kid != "" && key.KeyID != "" && key.KeyID != kid {
			continue
		}
		var candidate map[string]any
		if err := parsed.Claims(key.Key, &candidate); err == nil {
			return candidate, nil
		}
	}
	return nil, errors.New("JWT signature is invalid")
}

func numericClaim(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

func audienceMatches(value any, allowed ...string) bool {
	switch v := value.(type) {
	case string:
		for _, candidate := range allowed {
			if v == candidate {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				for _, candidate := range allowed {
					if s == candidate {
						return true
					}
				}
			}
		}
	}
	return false
}

// AuthenticateAccessToken validates a raw bearer token and returns its scopes.
func (s *Service) AuthenticateAccessToken(ctx context.Context, raw string) (TokenInfo, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return TokenInfo{}, oauthError(http.StatusUnauthorized, "invalid_token", "Missing access token")
	}
	var info TokenInfo
	var scopesRaw, expiresRaw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT tool_id, org_id, scopes, expires_at FROM lti_access_tokens WHERE token_hash = ?`),
		sha256Hex(raw)).Scan(&info.ToolID, &info.OrgID, &scopesRaw, &expiresRaw)
	if database.IsNoRows(err) {
		return TokenInfo{}, oauthError(http.StatusUnauthorized, "invalid_token", "Invalid access token")
	}
	if err != nil {
		return TokenInfo{}, fmt.Errorf("lti: lookup access token: %w", err)
	}
	expires, err := time.Parse(time.RFC3339Nano, expiresRaw)
	if err != nil || !s.now().UTC().Before(expires) {
		return TokenInfo{}, oauthError(http.StatusUnauthorized, "invalid_token", "Access token is expired")
	}
	info.Scopes = strings.Fields(scopesRaw)
	return info, nil
}

func requireScope(info TokenInfo, scope string) error {
	for _, granted := range info.Scopes {
		if granted == scope {
			return nil
		}
	}
	return oauthError(http.StatusForbidden, "insufficient_scope", "Missing required scope")
}

// MembershipMember is one NRPS membership.
type MembershipMember struct {
	Status     string   `json:"status"`
	Name       string   `json:"name"`
	GivenName  string   `json:"given_name,omitempty"`
	FamilyName string   `json:"family_name,omitempty"`
	Email      string   `json:"email,omitempty"`
	UserID     string   `json:"user_id"`
	Roles      []string `json:"roles"`
}

// MembershipResponse is the NRPS context membership payload.
type MembershipResponse struct {
	ID          string             `json:"id"`
	Context     map[string]any     `json:"context"`
	Members     []MembershipMember `json:"members"`
	ContextSpec []string           `json:"@context"`
}

// CourseMemberships implements NRPS.
func (s *Service) CourseMemberships(ctx context.Context, rawToken, contextID string) (MembershipResponse, error) {
	info, err := s.AuthenticateAccessToken(ctx, rawToken)
	if err != nil {
		return MembershipResponse{}, err
	}
	if err := requireScope(info, ScopeNRPS); err != nil {
		return MembershipResponse{}, err
	}
	if strings.TrimSpace(contextID) == "" {
		return MembershipResponse{}, &ValidationError{Fields: map[string]string{"context_id": "is required"}}
	}
	if s.members == nil {
		return MembershipResponse{}, errors.New("lti: NRPS service is not configured")
	}
	title, members, err := s.members.CourseMembers(ctx, info.OrgID, contextID)
	if err != nil {
		return MembershipResponse{}, err
	}
	resp := MembershipResponse{
		ID:          s.publicURL + "/api/v1/lti/nrps/memberships?context_id=" + url.QueryEscape(contextID),
		Context:     map[string]any{"id": contextID, "title": title},
		Members:     make([]MembershipMember, 0, len(members)),
		ContextSpec: []string{"https://purl.imsglobal.org/spec/lti-nrps/contextmembership/v2.0"},
	}
	for _, member := range members {
		role := roleLearner
		if member.Instructor {
			role = roleInstructor
		}
		name := strings.TrimSpace(member.Name)
		if name == "" {
			name = member.Email
		}
		resp.Members = append(resp.Members, MembershipMember{
			Status: "Active", Name: name, Email: member.Email, UserID: member.UserID,
			Roles: []string{role},
		})
	}
	return resp, nil
}

// AGSLineItem is an assignment and grade service line item response.
type AGSLineItem struct {
	ID             string  `json:"id"`
	ScoreMaximum   float64 `json:"scoreMaximum"`
	Label          string  `json:"label"`
	ResourceID     string  `json:"resourceId,omitempty"`
	Tag            string  `json:"tag,omitempty"`
	GradesReleased bool    `json:"gradesReleased"`
}

// LineItems lists AGS line items for a course.
func (s *Service) LineItems(ctx context.Context, rawToken, courseID string) ([]AGSLineItem, error) {
	info, err := s.AuthenticateAccessToken(ctx, rawToken)
	if err != nil {
		return nil, err
	}
	if err := requireScope(info, ScopeAGSLineItem); err != nil {
		return nil, err
	}
	if strings.TrimSpace(courseID) == "" {
		return nil, &ValidationError{Fields: map[string]string{"course_id": "is required"}}
	}
	if s.lineItems == nil {
		return nil, errors.New("lti: AGS service is not configured")
	}
	items, err := s.lineItems.ListLineItems(ctx, info.OrgID, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]AGSLineItem, 0, len(items))
	for _, item := range items {
		out = append(out, AGSLineItem{
			ID:           s.publicURL + "/api/v1/lti/ags/lineitems/" + url.PathEscape(item.ID),
			ScoreMaximum: item.MaxScore, Label: item.Label, ResourceID: item.ResourceID,
			Tag: item.Tag, GradesReleased: true,
		})
	}
	return out, nil
}

// ScoreInput is an AGS score submission.
type ScoreInput struct {
	UserID           string   `json:"userId"`
	ScoreGiven       *float64 `json:"scoreGiven"`
	ScoreMaximum     float64  `json:"scoreMaximum"`
	Comment          string   `json:"comment,omitempty"`
	Timestamp        string   `json:"timestamp,omitempty"`
	ActivityProgress string   `json:"activityProgress,omitempty"`
	GradingProgress  string   `json:"gradingProgress,omitempty"`
}

// ScoreResponse is an AGS score response.
type ScoreResponse struct {
	ID           string  `json:"id"`
	UserID       string  `json:"userId"`
	ScoreGiven   float64 `json:"scoreGiven"`
	ScoreMaximum float64 `json:"scoreMaximum"`
	Comment      string  `json:"comment,omitempty"`
	Timestamp    string  `json:"timestamp"`
}

// SubmitScore implements AGS score passback to a line item.
func (s *Service) SubmitScore(ctx context.Context, rawToken, lineItemID string, in ScoreInput) (ScoreResponse, error) {
	info, err := s.AuthenticateAccessToken(ctx, rawToken)
	if err != nil {
		return ScoreResponse{}, err
	}
	if err := requireScope(info, ScopeAGSScore); err != nil {
		return ScoreResponse{}, err
	}
	if s.lineItems == nil {
		return ScoreResponse{}, errors.New("lti: AGS service is not configured")
	}
	fields := map[string]string{}
	if strings.TrimSpace(in.UserID) == "" {
		fields["userId"] = "is required"
	}
	if in.ScoreGiven == nil {
		fields["scoreGiven"] = "is required"
	} else if *in.ScoreGiven < 0 {
		fields["scoreGiven"] = "must be positive"
	}
	if in.ScoreMaximum <= 0 {
		fields["scoreMaximum"] = "must be positive"
	}
	if in.ScoreGiven != nil && in.ScoreMaximum > 0 && *in.ScoreGiven > in.ScoreMaximum {
		fields["scoreGiven"] = "must not exceed scoreMaximum"
	}
	if len(fields) > 0 {
		return ScoreResponse{}, &ValidationError{Fields: fields}
	}
	score := *in.ScoreGiven
	if err := s.lineItems.SubmitScore(ctx, info.OrgID, lineItemID, in.UserID, score, in.Comment); err != nil {
		return ScoreResponse{}, err
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: info.OrgID, ActorID: "lti-ags", Action: "lti.score.submitted",
		TargetType: "line_item", TargetID: lineItemID,
		Metadata: map[string]any{"user_id": in.UserID, "score": score, "max_score": in.ScoreMaximum},
	})
	return ScoreResponse{
		ID:     s.publicURL + "/api/v1/lti/ags/lineitems/" + url.PathEscape(lineItemID) + "/scores/" + url.PathEscape(in.UserID),
		UserID: in.UserID, ScoreGiven: score, ScoreMaximum: in.ScoreMaximum,
		Comment: in.Comment, Timestamp: now,
	}, nil
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
