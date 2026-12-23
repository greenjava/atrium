package lti

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-jose/go-jose/v4"
	josejwt "github.com/go-jose/go-jose/v4/jwt"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
)

// ErrInvalidDeepLink indicates an invalid or expired Deep Linking response.
var ErrInvalidDeepLink = errors.New("lti: invalid deep linking response")

// ErrDeepLinkNotFound indicates a missing Deep Linking content item.
var ErrDeepLinkNotFound = errors.New("lti: deep link not found")

const deepLinkTimeout = 10 * time.Minute

// DeepLink is a content item selected through LTI Deep Linking.
type DeepLink struct {
	ID        string         `json:"id"`
	ToolID    string         `json:"tool_id"`
	ToolName  string         `json:"tool_name,omitempty"`
	CourseID  string         `json:"course_id"`
	Title     string         `json:"title"`
	URL       string         `json:"url"`
	Custom    map[string]any `json:"custom,omitempty"`
	CreatedBy string         `json:"created_by"`
	CreatedAt string         `json:"created_at"`
}

func (s *Service) buildInitiationURL(tool Tool, p auth.Principal, targetLinkURI, messageHint string) (string, error) {
	parsed, err := url.Parse(tool.InitiateLoginURL)
	if err != nil {
		return "", fmt.Errorf("lti: parse initiate url: %w", err)
	}
	query := parsed.Query()
	query.Set("iss", s.publicURL)
	query.Set("client_id", tool.ClientID)
	query.Set("login_hint", p.UserID)
	query.Set("target_link_uri", targetLinkURI)
	query.Set("lti_message_hint", messageHint)
	query.Set("lti_deployment_id", tool.DeploymentID)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// StartDeepLink creates a pending Deep Linking launch and returns the tool
// OIDC login initiation URL (course manager only).
func (s *Service) StartDeepLink(ctx context.Context, p auth.Principal, toolID, courseID string) (string, error) {
	tool, err := s.loadTool(ctx, p.OrgID, toolID)
	if err != nil {
		return "", err
	}
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return "", ErrForbidden
		}
		return "", err
	}
	if !ref.CanManage {
		return "", ErrForbidden
	}
	token, err := idgen.Token(32)
	if err != nil {
		return "", err
	}
	now := s.now().UTC()
	_, _ = s.db.ExecContext(ctx, s.db.Rebind(
		`DELETE FROM lti_deep_link_requests WHERE expires_at < ?`), now.Format(time.RFC3339Nano))
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO lti_deep_link_requests (token, tool_id, course_id, user_id, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`),
		token, tool.ID, courseID, p.UserID, now.Add(deepLinkTimeout).Format(time.RFC3339Nano),
		now.Format(time.RFC3339Nano))
	if err != nil {
		return "", fmt.Errorf("lti: create deep link request: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "lti.deep_link.started",
		TargetType: "lti_tool", TargetID: tool.ID, Metadata: map[string]any{"course_id": courseID},
	})
	return s.buildInitiationURL(tool, p, tool.LaunchURL, "deep:"+token)
}

// DeepLinks lists selected Deep Linking items for a course.
func (s *Service) DeepLinks(ctx context.Context, p auth.Principal, courseID string) ([]DeepLink, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return nil, ErrForbidden
		}
		return nil, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return nil, ErrForbidden
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT l.id, l.tool_id, t.name, l.course_id, l.title, l.url, l.custom, l.created_by, l.created_at
		 FROM lti_deep_links l JOIN lti_tools t ON t.id = l.tool_id
		 WHERE l.course_id = ? ORDER BY l.created_at DESC, l.id DESC`), courseID)
	if err != nil {
		return nil, fmt.Errorf("lti: list deep links: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]DeepLink, 0)
	for rows.Next() {
		var link DeepLink
		var customRaw string
		if err := rows.Scan(&link.ID, &link.ToolID, &link.ToolName, &link.CourseID, &link.Title,
			&link.URL, &customRaw, &link.CreatedBy, &link.CreatedAt); err != nil {
			return nil, fmt.Errorf("lti: scan deep link: %w", err)
		}
		if customRaw != "" && customRaw != "{}" {
			_ = json.Unmarshal([]byte(customRaw), &link.Custom)
		}
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lti: iterate deep links: %w", err)
	}
	return out, nil
}

// InitiateDeepLinkLaunch starts an OIDC launch for a selected Deep Linking item.
func (s *Service) InitiateDeepLinkLaunch(ctx context.Context, p auth.Principal, deepLinkID string) (string, error) {
	link, err := s.loadDeepLink(ctx, deepLinkID)
	if err != nil {
		return "", err
	}
	tool, err := s.loadTool(ctx, p.OrgID, link.ToolID)
	if err != nil {
		return "", err
	}
	ref, err := s.courses.CheckAccess(ctx, p, link.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return "", ErrForbidden
		}
		return "", err
	}
	if !ref.CanManage && !ref.Enrolled {
		return "", ErrForbidden
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "lti.launch.initiated",
		TargetType: "lti_tool", TargetID: tool.ID,
		Metadata: map[string]any{"course_id": link.CourseID, "deep_link_id": link.ID},
	})
	return s.buildInitiationURL(tool, p, link.URL, "link:"+link.ID)
}

func (s *Service) loadDeepLink(ctx context.Context, id string) (DeepLink, error) {
	var link DeepLink
	var customRaw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT l.id, l.tool_id, t.name, l.course_id, l.title, l.url, l.custom, l.created_by, l.created_at
		 FROM lti_deep_links l JOIN lti_tools t ON t.id = l.tool_id WHERE l.id = ?`), id).
		Scan(&link.ID, &link.ToolID, &link.ToolName, &link.CourseID, &link.Title,
			&link.URL, &customRaw, &link.CreatedBy, &link.CreatedAt)
	if database.IsNoRows(err) {
		return DeepLink{}, ErrDeepLinkNotFound
	}
	if err != nil {
		return DeepLink{}, fmt.Errorf("lti: load deep link: %w", err)
	}
	if customRaw != "" && customRaw != "{}" {
		_ = json.Unmarshal([]byte(customRaw), &link.Custom)
	}
	return link, nil
}

type deepLinkPending struct {
	token    string
	toolID   string
	courseID string
	userID   string
	expires  time.Time
}

func (s *Service) loadDeepLinkRequest(ctx context.Context, token string) (deepLinkPending, error) {
	var pending deepLinkPending
	var expiresRaw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT token, tool_id, course_id, user_id, expires_at FROM lti_deep_link_requests WHERE token = ?`), token).
		Scan(&pending.token, &pending.toolID, &pending.courseID, &pending.userID, &expiresRaw)
	if database.IsNoRows(err) {
		return deepLinkPending{}, ErrInvalidDeepLink
	}
	if err != nil {
		return deepLinkPending{}, fmt.Errorf("lti: load deep link request: %w", err)
	}
	expires, err := time.Parse(time.RFC3339Nano, expiresRaw)
	if err != nil || !s.now().UTC().Before(expires) {
		return deepLinkPending{}, ErrInvalidDeepLink
	}
	pending.expires = expires
	return pending, nil
}

// CompleteDeepLink validates a Deep Linking response JWT and stores selected
// content items.
func (s *Service) CompleteDeepLink(ctx context.Context, rawJWT string) ([]DeepLink, string, error) {
	rawJWT = strings.TrimSpace(rawJWT)
	if rawJWT == "" {
		return nil, "", ErrInvalidDeepLink
	}
	parsed, err := josejwt.ParseSigned(rawJWT, []jose.SignatureAlgorithm{
		jose.RS256, jose.RS384, jose.RS512, jose.ES256, jose.ES384, jose.ES512,
	})
	if err != nil {
		return nil, "", ErrInvalidDeepLink
	}
	var unverified map[string]any
	if err := parsed.UnsafeClaimsWithoutVerification(&unverified); err != nil {
		return nil, "", ErrInvalidDeepLink
	}
	clientID, _ := unverified["iss"].(string)
	tool, err := s.toolByClientIDGlobal(ctx, clientID)
	if err != nil {
		return nil, "", ErrInvalidDeepLink
	}
	claims, err := s.verifySignedJWT(ctx, tool, rawJWT)
	if err != nil {
		return nil, "", ErrInvalidDeepLink
	}
	if err := s.validateDeepLinkClaims(tool, claims); err != nil {
		return nil, "", err
	}
	data, _ := claims["https://purl.imsglobal.org/spec/lti-dl/claim/data"].(string)
	if data == "" {
		data, _ = claims["data"].(string)
	}
	pending, err := s.loadDeepLinkRequest(ctx, data)
	if err != nil {
		return nil, "", err
	}
	if pending.toolID != tool.ID {
		return nil, "", ErrInvalidDeepLink
	}
	items, err := parseDeepLinkItems(claims["https://purl.imsglobal.org/spec/lti-dl/claim/content_items"])
	if err != nil {
		return nil, "", err
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	created := make([]DeepLink, 0, len(items))
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			customRaw := []byte("{}")
			if item.Custom != nil {
				customRaw, _ = json.Marshal(item.Custom)
			}
			link := DeepLink{
				ID: idgen.New(), ToolID: tool.ID, ToolName: tool.Name, CourseID: pending.courseID,
				Title: item.Title, URL: item.URL, Custom: item.Custom, CreatedBy: pending.userID, CreatedAt: now,
			}
			if _, err := tx.ExecContext(ctx, s.db.Rebind(
				`INSERT INTO lti_deep_links (id, tool_id, course_id, title, url, custom, created_by, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
				link.ID, link.ToolID, link.CourseID, link.Title, link.URL, string(customRaw),
				link.CreatedBy, link.CreatedAt); err != nil {
				return fmt.Errorf("lti: insert deep link: %w", err)
			}
			created = append(created, link)
		}
		if _, err := tx.ExecContext(ctx, s.db.Rebind(
			`DELETE FROM lti_deep_link_requests WHERE token = ?`), pending.token); err != nil {
			return fmt.Errorf("lti: delete deep link request: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: tool.OrgID, ActorID: pending.userID, Action: "lti.deep_link.created",
		TargetType: "lti_tool", TargetID: tool.ID,
		Metadata: map[string]any{"course_id": pending.courseID, "count": len(created)},
	})
	return created, pending.courseID, nil
}

func (s *Service) validateDeepLinkClaims(tool Tool, claims map[string]any) error {
	iss, _ := claims["iss"].(string)
	if iss != tool.ClientID {
		return ErrInvalidDeepLink
	}
	if claims[ltiClaimPrefix+"message_type"] != "LtiDeepLinkingResponse" {
		return ErrInvalidDeepLink
	}
	if version, _ := claims[ltiClaimPrefix+"version"].(string); version != "1.3.0" {
		return ErrInvalidDeepLink
	}
	if deployment, _ := claims[ltiClaimPrefix+"deployment_id"].(string); deployment != tool.DeploymentID {
		return ErrInvalidDeepLink
	}
	if !audienceMatches(claims["aud"], s.publicURL, s.publicURL+"/api/v1/lti/token") {
		return ErrInvalidDeepLink
	}
	now := s.now().Unix()
	if exp, ok := numericClaim(claims["exp"]); !ok || exp <= float64(now-60) {
		return ErrInvalidDeepLink
	}
	return nil
}

type deepLinkItem struct {
	Title  string
	URL    string
	Custom map[string]any
}

func parseDeepLinkItems(raw any) ([]deepLinkItem, error) {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 || len(list) > 20 {
		return nil, &ValidationError{Fields: map[string]string{"content_items": "must contain between 1 and 20 items"}}
	}
	out := make([]deepLinkItem, 0, len(list))
	for _, entry := range list {
		item, ok := entry.(map[string]any)
		if !ok {
			return nil, &ValidationError{Fields: map[string]string{"content_items": "contains an invalid item"}}
		}
		if itemType, _ := item["type"].(string); itemType != "ltiResourceLink" {
			return nil, &ValidationError{Fields: map[string]string{"content_items": "only ltiResourceLink items are supported"}}
		}
		title, _ := item["title"].(string)
		title = strings.TrimSpace(title)
		if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
			return nil, &ValidationError{Fields: map[string]string{"title": "must be between 1 and 200 characters"}}
		}
		rawURL, _ := item["url"].(string)
		parsed, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || len(rawURL) > 1000 {
			return nil, &ValidationError{Fields: map[string]string{"url": "must be an http(s) URL"}}
		}
		var custom map[string]any
		if rawCustom, ok := item["custom"].(map[string]any); ok {
			custom = rawCustom
		}
		out = append(out, deepLinkItem{Title: title, URL: strings.TrimSpace(rawURL), Custom: custom})
	}
	return out, nil
}

type authorizingTarget struct {
	courseID        string
	courseTitle     string
	messageType     string
	targetLinkURI   string
	allowedRedirect string
	resourceID      string
	resourceTitle   string
	canManage       bool
	custom          map[string]any
	deepLinkData    string
}

func (s *Service) resolveAuthorizeTarget(ctx context.Context, p auth.Principal, tool Tool, messageHint string) (authorizingTarget, error) {
	messageHint = strings.TrimSpace(messageHint)
	if messageHint == "" {
		return authorizingTarget{}, &ValidationError{Fields: map[string]string{"lti_message_hint": "is required"}}
	}
	switch {
	case strings.HasPrefix(messageHint, "deep:"):
		return s.resolveDeepLinkTarget(ctx, p, tool, strings.TrimPrefix(messageHint, "deep:"))
	case strings.HasPrefix(messageHint, "link:"):
		return s.resolveLinkedContentTarget(ctx, p, tool, strings.TrimPrefix(messageHint, "link:"))
	default:
		return s.resolveCourseTarget(ctx, p, tool, messageHint)
	}
}

func (s *Service) resolveDeepLinkTarget(ctx context.Context, p auth.Principal, tool Tool, token string) (authorizingTarget, error) {
	pending, err := s.loadDeepLinkRequest(ctx, token)
	if err != nil {
		return authorizingTarget{}, err
	}
	if pending.toolID != tool.ID || pending.userID != p.UserID {
		return authorizingTarget{}, ErrForbidden
	}
	ref, err := s.checkCourseAccess(ctx, p, pending.courseID, true)
	if err != nil {
		return authorizingTarget{}, err
	}
	return authorizingTarget{
		courseID: pending.courseID, courseTitle: ref.Title,
		messageType: "LtiDeepLinkingRequest", targetLinkURI: tool.LaunchURL,
		allowedRedirect: tool.LaunchURL, resourceID: tool.ID, resourceTitle: tool.Name,
		canManage: true, deepLinkData: token,
	}, nil
}

func (s *Service) resolveLinkedContentTarget(ctx context.Context, p auth.Principal, tool Tool, deepLinkID string) (authorizingTarget, error) {
	link, err := s.loadDeepLink(ctx, deepLinkID)
	if err != nil {
		return authorizingTarget{}, err
	}
	if link.ToolID != tool.ID {
		return authorizingTarget{}, ErrForbidden
	}
	ref, err := s.checkCourseAccess(ctx, p, link.CourseID, false)
	if err != nil {
		return authorizingTarget{}, err
	}
	return authorizingTarget{
		courseID: link.CourseID, courseTitle: ref.Title,
		messageType: "LtiResourceLinkRequest", targetLinkURI: link.URL,
		allowedRedirect: link.URL, resourceID: link.ID, resourceTitle: link.Title,
		canManage: ref.CanManage, custom: link.Custom,
	}, nil
}

func (s *Service) resolveCourseTarget(ctx context.Context, p auth.Principal, tool Tool, courseID string) (authorizingTarget, error) {
	ref, err := s.checkCourseAccess(ctx, p, courseID, false)
	if err != nil {
		return authorizingTarget{}, err
	}
	return authorizingTarget{
		courseID: courseID, courseTitle: ref.Title,
		messageType: "LtiResourceLinkRequest", targetLinkURI: tool.LaunchURL,
		allowedRedirect: tool.LaunchURL, resourceID: tool.ID, resourceTitle: tool.Name,
		canManage: ref.CanManage,
	}, nil
}

func (s *Service) checkCourseAccess(ctx context.Context, p auth.Principal, courseID string, manageOnly bool) (courseaccess.CourseRef, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return courseaccess.CourseRef{}, ErrForbidden
		}
		return courseaccess.CourseRef{}, err
	}
	if manageOnly {
		if !ref.CanManage {
			return courseaccess.CourseRef{}, ErrForbidden
		}
		return ref, nil
	}
	if !ref.CanManage && !ref.Enrolled {
		return courseaccess.CourseRef{}, ErrForbidden
	}
	return ref, nil
}

func (t authorizingTarget) allowsRedirect(redirectURI string) bool {
	redirectURI = strings.TrimSpace(redirectURI)
	return redirectURI == "" || redirectURI == t.allowedRedirect || redirectURI == t.targetLinkURI
}
