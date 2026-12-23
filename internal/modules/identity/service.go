// Package identity handles user accounts, password authentication and sessions.
package identity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/jwaechter/atrium/internal/platform/accounts"
	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/mailer"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/totp"
)

// SessionCookieName is the name of the session cookie.
const SessionCookieName = "atrium_session"

// Sentinel errors.
var (
	ErrInvalidCredentials  = errors.New("identity: invalid credentials")
	ErrInvalidSession      = errors.New("identity: invalid session")
	ErrEmailTaken          = errors.New("identity: email already registered")
	ErrMFARequired         = errors.New("identity: MFA required")
	ErrInvalidMFACode      = errors.New("identity: invalid MFA code")
	ErrInvalidMFAChallenge = errors.New("identity: invalid MFA challenge")
	ErrMFANotSetup         = errors.New("identity: MFA not set up")
	ErrMFAAlreadyEnabled   = errors.New("identity: MFA already enabled")
	ErrExternalEmail       = errors.New("identity: external identity has no verified email")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "identity: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "identity",
		Version:      "0.1.0",
		Description:  "Users, password authentication and sessions",
		Dependencies: []string{"orgs"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("identity: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_password_resets.sql")
	if err != nil {
		panic(fmt.Sprintf("identity: read migration 0002: %v", err))
	}
	third, err := migrationsFS.ReadFile("migrations/0003_mfa_sso.sql")
	if err != nil {
		panic(fmt.Sprintf("identity: read migration 0003: %v", err))
	}
	fourth, err := migrationsFS.ReadFile("migrations/0004_scim.sql")
	if err != nil {
		panic(fmt.Sprintf("identity: read migration 0004: %v", err))
	}
	return []database.Migration{
		{Module: "identity", Version: 1, Name: "init", SQL: string(first)},
		{Module: "identity", Version: 2, Name: "password_resets", SQL: string(second)},
		{Module: "identity", Version: 3, Name: "mfa_sso", SQL: string(third)},
		{Module: "identity", Version: 4, Name: "scim", SQL: string(fourth)},
	}
}

// Provisioner assigns a newly registered user to an organization.
type Provisioner interface {
	JoinDefaultOrg(ctx context.Context, userID string) (orgID string, role authz.Role, err error)
	AcceptInvitation(ctx context.Context, token, userID, email string) (orgID string, role authz.Role, err error)
}

// User is a user account.
type User struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	CreatedAt   string `json:"created_at"`
}

// Session is an authenticated session with the raw token returned to the client.
type Session struct {
	Token     string
	CSRFToken string
	User      User
	ExpiresAt time.Time
}

// RegisterInput is the payload for account registration.
type RegisterInput struct {
	Email       string
	Password    string
	DisplayName string
	InviteToken string
}

// Service implements authentication and user lookups.
type Service struct {
	db          *database.DB
	provisioner Provisioner
	bcryptCost  int
	sessionTTL  time.Duration
	dummyHash   []byte
	now         func() time.Time
	audit       audit.Recorder
	mail        mailer.Mailer
	publicURL   string
}

// NewService returns an identity service.
func NewService(db *database.DB, provisioner Provisioner, bcryptCost int, sessionTTL time.Duration, recorder audit.Recorder, mailClient mailer.Mailer, publicURL string) *Service {
	dummy, err := bcrypt.GenerateFromPassword([]byte("atrium-dummy-password"), bcryptCost)
	if err != nil {
		panic(fmt.Sprintf("identity: invalid bcrypt cost %d: %v", bcryptCost, err))
	}
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	if mailClient == nil {
		mailClient = mailer.NewLog(nil)
	}
	if publicURL == "" {
		publicURL = "http://localhost:8080"
	}
	return &Service{
		db:          db,
		provisioner: provisioner,
		bcryptCost:  bcryptCost,
		sessionTTL:  sessionTTL,
		dummyHash:   dummy,
		now:         time.Now,
		audit:       recorder,
		mail:        mailClient,
		publicURL:   strings.TrimRight(publicURL, "/"),
	}
}

// Register creates a user account and starts a session.
func (s *Service) Register(ctx context.Context, in RegisterInput) (Session, error) {
	email := normalizeEmail(in.Email)
	displayName := strings.TrimSpace(in.DisplayName)
	fields := map[string]string{}
	if err := validateEmail(email); err != nil {
		fields["email"] = err.Error()
	}
	if len(in.Password) < 8 {
		fields["password"] = "must be at least 8 characters"
	} else if len(in.Password) > 72 {
		fields["password"] = "must be at most 72 bytes"
	}
	if displayName == "" || len(displayName) > 100 {
		fields["display_name"] = "must be between 1 and 100 characters"
	}
	if len(fields) > 0 {
		return Session{}, &ValidationError{Fields: fields}
	}

	var exists int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT 1 FROM users WHERE email = ?`), email).Scan(&exists)
	if err == nil {
		return Session{}, ErrEmailTaken
	}
	if !database.IsNoRows(err) {
		return Session{}, fmt.Errorf("identity: check email: %w", err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), s.bcryptCost)
	if err != nil {
		return Session{}, fmt.Errorf("identity: hash password: %w", err)
	}
	user := User{
		ID:          idgen.New(),
		Email:       email,
		DisplayName: displayName,
		CreatedAt:   s.now().UTC().Format(time.RFC3339Nano),
	}
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO users (id, email, display_name, password_hash, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`),
		user.ID, user.Email, user.DisplayName, string(hash), user.CreatedAt, user.CreatedAt)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Session{}, ErrEmailTaken
		}
		return Session{}, fmt.Errorf("identity: insert user: %w", err)
	}

	orgID := ""
	if s.provisioner != nil {
		var err error
		if in.InviteToken != "" {
			orgID, _, err = s.provisioner.AcceptInvitation(ctx, in.InviteToken, user.ID, user.Email)
		} else {
			orgID, _, err = s.provisioner.JoinDefaultOrg(ctx, user.ID)
		}
		if err != nil {
			_, _ = s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM users WHERE id = ?`), user.ID)
			if errors.Is(err, accounts.ErrInvalidInvitation) {
				return Session{}, &ValidationError{Fields: map[string]string{"invite_token": "is invalid or expired"}} //nolint:gosec // validation message, not a credential
			}
			return Session{}, fmt.Errorf("identity: provision user: %w", err)
		}
	}

	session, err := s.createSession(ctx, user)
	if err != nil {
		return Session{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID:      orgID,
		ActorID:    user.ID,
		Action:     "user.registered",
		TargetType: "user",
		TargetID:   user.ID,
		Metadata: map[string]any{
			"email":        user.Email,
			"display_name": user.DisplayName,
		},
	})
	return session, nil
}

// Login verifies credentials and starts a session. Accounts with MFA enabled
// receive ErrMFARequired; HTTP clients should use LoginWithChallenge.
func (s *Service) Login(ctx context.Context, email, password string) (Session, error) {
	session, challenge, err := s.LoginWithChallenge(ctx, email, password)
	if err != nil {
		return Session{}, err
	}
	if challenge != "" {
		return Session{}, ErrMFARequired
	}
	return session, nil
}

// LoginWithChallenge verifies credentials. If MFA is enabled it returns a
// short-lived challenge token instead of a session.
func (s *Service) LoginWithChallenge(ctx context.Context, email, password string) (Session, string, error) {
	user, err := s.verifyCredentials(ctx, email, password)
	if err != nil {
		return Session{}, "", err
	}
	var enabled int
	err = s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT enabled FROM user_mfa WHERE user_id = ?`), user.ID).Scan(&enabled)
	if err == nil && enabled != 0 {
		challenge, err := idgen.Token(32)
		if err != nil {
			return Session{}, "", err
		}
		now := s.now().UTC()
		if _, err := s.db.ExecContext(ctx, s.db.Rebind(
			`INSERT INTO mfa_challenges (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`),
			hashCode(challenge), user.ID, now.Add(5*time.Minute).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
			return Session{}, "", fmt.Errorf("identity: create MFA challenge: %w", err)
		}
		return Session{}, challenge, nil
	}
	if err != nil && !database.IsNoRows(err) {
		return Session{}, "", fmt.Errorf("identity: check MFA state: %w", err)
	}
	session, err := s.createSession(ctx, user)
	if err != nil {
		return Session{}, "", err
	}
	return session, "", nil
}

func (s *Service) verifyCredentials(ctx context.Context, email, password string) (User, error) {
	email = normalizeEmail(email)
	var user User
	var hash string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, email, display_name, password_hash, created_at FROM users WHERE email = ? AND active = 1`), email).
		Scan(&user.ID, &user.Email, &user.DisplayName, &hash, &user.CreatedAt)
	if database.IsNoRows(err) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, fmt.Errorf("identity: lookup user: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return User{}, ErrInvalidCredentials
	}
	return user, nil
}

// VerifyMFA completes a password login challenge with a TOTP code.
func (s *Service) VerifyMFA(ctx context.Context, challengeToken, code string) (Session, error) {
	if strings.TrimSpace(challengeToken) == "" {
		return Session{}, ErrInvalidMFAChallenge
	}
	tokenHash := hashCode(challengeToken)
	var userID, expiresRaw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT user_id, expires_at FROM mfa_challenges WHERE token_hash = ?`), tokenHash).Scan(&userID, &expiresRaw)
	if database.IsNoRows(err) {
		return Session{}, ErrInvalidMFAChallenge
	}
	if err != nil {
		return Session{}, fmt.Errorf("identity: lookup MFA challenge: %w", err)
	}
	expires, err := time.Parse(time.RFC3339Nano, expiresRaw)
	if err != nil || !s.now().UTC().Before(expires) {
		_, _ = s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM mfa_challenges WHERE token_hash = ?`), tokenHash)
		return Session{}, ErrInvalidMFAChallenge
	}
	var secret string
	var enabled int
	err = s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT secret, enabled FROM user_mfa WHERE user_id = ?`), userID).Scan(&secret, &enabled)
	if database.IsNoRows(err) || (err == nil && enabled == 0) {
		return Session{}, ErrInvalidMFAChallenge
	}
	if err != nil {
		return Session{}, fmt.Errorf("identity: lookup MFA secret: %w", err)
	}
	if !totp.Validate(secret, code, s.now()) {
		return Session{}, ErrInvalidMFACode
	}
	user, err := s.FindByID(ctx, userID)
	if err != nil {
		return Session{}, err
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM mfa_challenges WHERE token_hash = ?`), tokenHash); err != nil {
		return Session{}, fmt.Errorf("identity: delete MFA challenge: %w", err)
	}
	return s.createSession(ctx, user)
}

// MFAEnabled reports whether the user has enabled MFA.
func (s *Service) MFAEnabled(ctx context.Context, userID string) (bool, error) {
	var enabled int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT enabled FROM user_mfa WHERE user_id = ?`), userID).Scan(&enabled)
	if database.IsNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("identity: check MFA: %w", err)
	}
	return enabled != 0, nil
}

// SetupMFA generates a TOTP secret pending verification via EnableMFA.
func (s *Service) SetupMFA(ctx context.Context, userID, email string) (string, string, error) {
	enabled, err := s.MFAEnabled(ctx, userID)
	if err != nil {
		return "", "", err
	}
	if enabled {
		return "", "", ErrMFAAlreadyEnabled
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		return "", "", err
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO user_mfa (user_id, secret, enabled, created_at) VALUES (?, ?, 0, ?)
		 ON CONFLICT (user_id) DO UPDATE SET secret = excluded.secret, enabled = 0, created_at = excluded.created_at`),
		userID, secret, now); err != nil {
		return "", "", fmt.Errorf("identity: save MFA secret: %w", err)
	}
	return secret, totp.ProvisioningURI("Atrium", email, secret), nil
}

// EnableMFA verifies a TOTP code and enables MFA for the user.
func (s *Service) EnableMFA(ctx context.Context, userID, code string) error {
	var secret string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT secret FROM user_mfa WHERE user_id = ?`), userID).Scan(&secret)
	if database.IsNoRows(err) {
		return ErrMFANotSetup
	}
	if err != nil {
		return fmt.Errorf("identity: lookup MFA secret: %w", err)
	}
	if !totp.Validate(secret, code, s.now()) {
		return ErrInvalidMFACode
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`UPDATE user_mfa SET enabled = 1 WHERE user_id = ?`), userID); err != nil {
		return fmt.Errorf("identity: enable MFA: %w", err)
	}
	return nil
}

// DisableMFA disables MFA after checking the password and TOTP code.
func (s *Service) DisableMFA(ctx context.Context, userID, password, code string) error {
	var hash string
	if err := s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT password_hash FROM users WHERE id = ?`), userID).Scan(&hash); err != nil {
		return fmt.Errorf("identity: lookup user password: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return ErrInvalidCredentials
	}
	var secret string
	var enabled int
	err := s.db.QueryRowContext(ctx, s.db.Rebind(`SELECT secret, enabled FROM user_mfa WHERE user_id = ?`), userID).Scan(&secret, &enabled)
	if database.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("identity: lookup MFA secret: %w", err)
	}
	if enabled != 0 && !totp.Validate(secret, code, s.now()) {
		return ErrInvalidMFACode
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM user_mfa WHERE user_id = ?`), userID); err != nil {
		return fmt.Errorf("identity: disable MFA: %w", err)
	}
	return nil
}

// LoginWithExternalIdentity signs in (or provisions) a user from an OIDC/SAML
// identity assertion.
func (s *Service) LoginWithExternalIdentity(ctx context.Context, provider, subject, rawEmail, displayName string, emailVerified bool) (Session, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	subject = strings.TrimSpace(subject)
	if provider == "" || subject == "" {
		return Session{}, ErrExternalEmail
	}
	var userID string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT user_id FROM user_identities WHERE provider = ? AND subject = ?`), provider, subject).Scan(&userID)
	if err == nil {
		user, err := s.FindByID(ctx, userID)
		if err != nil {
			return Session{}, err
		}
		return s.createSession(ctx, user)
	}
	if !database.IsNoRows(err) {
		return Session{}, fmt.Errorf("identity: lookup external identity: %w", err)
	}
	email := normalizeEmail(rawEmail)
	if !emailVerified || validateEmail(email) != nil {
		return Session{}, ErrExternalEmail
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = strings.Split(email, "@")[0]
	}
	if len([]rune(displayName)) > 100 {
		displayName = string([]rune(displayName)[:100])
	}
	ref, err := s.FindByEmail(ctx, email)
	var session Session
	switch {
	case errors.Is(err, directory.ErrUserNotFound):
		randomPassword, tokenErr := idgen.Token(24)
		if tokenErr != nil {
			return Session{}, tokenErr
		}
		session, err = s.Register(ctx, RegisterInput{Email: email, Password: randomPassword, DisplayName: displayName})
		if err != nil {
			return Session{}, err
		}
		userID = session.User.ID
	case err != nil:
		return Session{}, err
	default:
		userID = ref.ID
		user, err := s.FindByID(ctx, userID)
		if err != nil {
			return Session{}, err
		}
		session, err = s.createSession(ctx, user)
		if err != nil {
			return Session{}, err
		}
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO user_identities (provider, subject, user_id, email, created_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (provider, subject) DO NOTHING`),
		provider, subject, userID, email, s.now().UTC().Format(time.RFC3339Nano)); err != nil {
		return Session{}, fmt.Errorf("identity: link external identity: %w", err)
	}
	return session, nil
}

// CleanupCounts reports how many expired records were removed.
type CleanupCounts struct {
	Sessions       int64 `json:"sessions"`
	PasswordResets int64 `json:"password_resets"`
	MFAChallenges  int64 `json:"mfa_challenges"`
}

// CleanupExpired removes expired sessions, password reset tokens and MFA
// challenges.
func (s *Service) CleanupExpired(ctx context.Context) (CleanupCounts, error) {
	cutoff := s.now().UTC().Truncate(time.Second).Format(time.RFC3339)
	var counts CleanupCounts
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		steps := []struct {
			query string
			dst   *int64
		}{
			{`DELETE FROM sessions WHERE expires_at < ?`, &counts.Sessions},
			{`DELETE FROM password_resets WHERE expires_at < ?`, &counts.PasswordResets},
			{`DELETE FROM mfa_challenges WHERE expires_at < ?`, &counts.MFAChallenges},
		}
		for _, step := range steps {
			res, err := tx.ExecContext(ctx, s.db.Rebind(step.query), cutoff)
			if err != nil {
				return fmt.Errorf("identity: cleanup expired records: %w", err)
			}
			n, _ := res.RowsAffected()
			*step.dst = n
		}
		return nil
	})
	if err != nil {
		return CleanupCounts{}, err
	}
	return counts, nil
}

// Authenticate resolves a raw session token.
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	if token == "" {
		return Session{}, ErrInvalidSession
	}
	tokenHash := hashCode(token)
	var session Session
	var expires string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT s.csrf_token, s.expires_at, u.id, u.email, u.display_name, u.created_at
		 FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = ? AND u.active = 1`), tokenHash).
		Scan(&session.CSRFToken, &expires, &session.User.ID, &session.User.Email, &session.User.DisplayName, &session.User.CreatedAt)
	if database.IsNoRows(err) {
		return Session{}, ErrInvalidSession
	}
	if err != nil {
		return Session{}, fmt.Errorf("identity: authenticate: %w", err)
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, expires)
	if err != nil || !s.now().Before(expiresAt) {
		_, _ = s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM sessions WHERE token_hash = ?`), tokenHash)
		return Session{}, ErrInvalidSession
	}
	session.Token = token
	session.ExpiresAt = expiresAt
	return session, nil
}

// Logout deletes the session for token.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM sessions WHERE token_hash = ?`), hashCode(token)); err != nil {
		return fmt.Errorf("identity: logout: %w", err)
	}
	return nil
}

// RequestPasswordReset creates a single-use reset token and emails a link to
// the user. Unknown emails succeed silently to avoid account enumeration.
func (s *Service) RequestPasswordReset(ctx context.Context, rawEmail string) error {
	email := normalizeEmail(rawEmail)
	if err := validateEmail(email); err != nil {
		return &ValidationError{Fields: map[string]string{"email": err.Error()}}
	}
	var user User
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, email, display_name FROM users WHERE email = ?`), email).
		Scan(&user.ID, &user.Email, &user.DisplayName)
	if database.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("identity: lookup reset user: %w", err)
	}
	token, err := idgen.Token(32)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	expires := now.Add(time.Hour)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("identity: begin reset token tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, s.db.Rebind(`DELETE FROM password_resets WHERE user_id = ?`), user.ID); err != nil {
		return fmt.Errorf("identity: clear reset tokens: %w", err)
	}
	if _, err := tx.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO password_resets (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`),
		hashCode(token), user.ID, expires.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("identity: insert reset token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("identity: commit reset token: %w", err)
	}
	link := s.publicURL + "/reset-password?token=" + url.QueryEscape(token)
	msg := mailer.Message{
		To:      user.Email,
		Subject: "Reset your Atrium password",
		Text: fmt.Sprintf("Hello %s,\n\nUse the link below to reset your password. It expires in one hour.\n%s\n\nIf you did not request this, you can ignore this email.\n",
			user.DisplayName, link),
	}
	if err := s.mail.Send(ctx, msg); err != nil {
		_, _ = s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM password_resets WHERE token_hash = ?`), hashCode(token))
		return fmt.Errorf("identity: send reset email: %w", err)
	}
	return nil
}

// ResetPassword sets a new password using a reset token and revokes sessions.
func (s *Service) ResetPassword(ctx context.Context, token, newPassword string) error {
	fields := map[string]string{}
	if len(newPassword) < 8 {
		fields["password"] = "must be at least 8 characters"
	} else if len(newPassword) > 72 {
		fields["password"] = "must be at most 72 bytes"
	}
	if strings.TrimSpace(token) == "" {
		fields["token"] = "is required"
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	tokenHash := hashCode(token)
	var userID, expiresRaw string
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT user_id, expires_at FROM password_resets WHERE token_hash = ?`), tokenHash).
		Scan(&userID, &expiresRaw)
	if database.IsNoRows(err) {
		return &ValidationError{Fields: map[string]string{"token": "is invalid or expired"}} //nolint:gosec // validation message, not a credential
	}
	if err != nil {
		return fmt.Errorf("identity: lookup reset token: %w", err)
	}
	expires, err := time.Parse(time.RFC3339Nano, expiresRaw)
	if err != nil || !s.now().UTC().Before(expires) {
		_, _ = s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM password_resets WHERE token_hash = ?`), tokenHash)
		return &ValidationError{Fields: map[string]string{"token": "is invalid or expired"}} //nolint:gosec // validation message, not a credential
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.bcryptCost)
	if err != nil {
		return fmt.Errorf("identity: hash password: %w", err)
	}
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, s.db.Rebind(`UPDATE users SET password_hash = ? WHERE id = ?`), string(hash), userID); err != nil {
			return fmt.Errorf("identity: update password: %w", err)
		}
		if _, err := tx.ExecContext(ctx, s.db.Rebind(`DELETE FROM password_resets WHERE user_id = ?`), userID); err != nil {
			return fmt.Errorf("identity: clear reset tokens: %w", err)
		}
		if _, err := tx.ExecContext(ctx, s.db.Rebind(`DELETE FROM sessions WHERE user_id = ?`), userID); err != nil {
			return fmt.Errorf("identity: revoke sessions: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

// FindByID returns a user by ID.
func (s *Service) FindByID(ctx context.Context, id string) (User, error) {
	var u User
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, email, display_name, created_at FROM users WHERE id = ?`), id).
		Scan(&u.ID, &u.Email, &u.DisplayName, &u.CreatedAt)
	if database.IsNoRows(err) {
		return User{}, directory.ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("identity: find user: %w", err)
	}
	return u, nil
}

// FindByEmail implements directory.Users.
func (s *Service) FindByEmail(ctx context.Context, email string) (directory.UserRef, error) {
	var ref directory.UserRef
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, email, display_name FROM users WHERE email = ?`), normalizeEmail(email)).
		Scan(&ref.ID, &ref.Email, &ref.DisplayName)
	if database.IsNoRows(err) {
		return directory.UserRef{}, directory.ErrUserNotFound
	}
	if err != nil {
		return directory.UserRef{}, fmt.Errorf("identity: find user by email: %w", err)
	}
	return ref, nil
}

// ByIDs implements directory.Users.
func (s *Service) ByIDs(ctx context.Context, ids []string) (map[string]directory.UserRef, error) {
	result := make(map[string]directory.UserRef, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	query := s.db.Rebind(`SELECT id, email, display_name FROM users WHERE id IN (` + placeholders + `)`)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("identity: lookup users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref directory.UserRef
		if err := rows.Scan(&ref.ID, &ref.Email, &ref.DisplayName); err != nil {
			return nil, fmt.Errorf("identity: scan user: %w", err)
		}
		result[ref.ID] = ref
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("identity: iterate users: %w", err)
	}
	return result, nil
}

func (s *Service) createSession(ctx context.Context, user User) (Session, error) {
	token, err := idgen.Token(32)
	if err != nil {
		return Session{}, err
	}
	csrf, err := idgen.Token(24)
	if err != nil {
		return Session{}, err
	}
	now := s.now().UTC()
	expires := now.Add(s.sessionTTL)
	_, err = s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO sessions (token_hash, user_id, csrf_token, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`),
		hashCode(token), user.ID, csrf, now.Format(time.RFC3339Nano), expires.Format(time.RFC3339Nano))
	if err != nil {
		return Session{}, fmt.Errorf("identity: create session: %w", err)
	}
	return Session{Token: token, CSRFToken: csrf, User: user, ExpiresAt: expires}, nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateEmail(email string) error {
	if email == "" {
		return fmt.Errorf("is required")
	}
	if len(email) > 254 {
		return fmt.Errorf("is too long")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !strings.Contains(email, "@") {
		return fmt.Errorf("must be a valid email address")
	}
	return nil
}

func hashCode(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
