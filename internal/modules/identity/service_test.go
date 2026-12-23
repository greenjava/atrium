package identity

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/accounts"
	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/mailer"
	"github.com/jwaechter/atrium/internal/platform/testutil"
	"github.com/jwaechter/atrium/internal/platform/totp"
)

type fakeProvisioner struct {
	calls          []string
	acceptedTokens []string
	err            error
	acceptErr      error
	acceptRole     authz.Role
}

func (f *fakeProvisioner) JoinDefaultOrg(_ context.Context, userID string) (string, authz.Role, error) {
	f.calls = append(f.calls, userID)
	if f.err != nil {
		return "", "", f.err
	}
	return "org_default", authz.RoleStudent, nil
}

func (f *fakeProvisioner) AcceptInvitation(_ context.Context, token, userID, email string) (string, authz.Role, error) {
	f.calls = append(f.calls, userID)
	f.acceptedTokens = append(f.acceptedTokens, token)
	if f.acceptErr != nil {
		return "", "", f.acceptErr
	}
	role := f.acceptRole
	if role == "" {
		role = authz.RoleStudent
	}
	return "org_default", role, nil
}

func newTestService(t *testing.T) (*Service, *fakeProvisioner, *database.DB) {
	t.Helper()
	db := testutil.DB(t, Migrations()...)
	prov := &fakeProvisioner{}
	svc := NewService(db, prov, 4, time.Hour, nil, nil, "")
	return svc, prov, db
}

func TestRegisterValidation(t *testing.T) {
	svc, prov, _ := newTestService(t)
	ctx := context.Background()

	cases := []struct {
		name   string
		input  RegisterInput
		fields []string
	}{
		{
			name:   "empty fields",
			input:  RegisterInput{},
			fields: []string{"email", "password", "display_name"},
		},
		{
			name:   "bad email",
			input:  RegisterInput{Email: "not-an-email", Password: "password123", DisplayName: "Alice"},
			fields: []string{"email"},
		},
		{
			name:   "short password",
			input:  RegisterInput{Email: "a@example.com", Password: "short", DisplayName: "Alice"},
			fields: []string{"password"},
		},
		{
			name:   "long password",
			input:  RegisterInput{Email: "a@example.com", Password: strings.Repeat("x", 73), DisplayName: "Alice"},
			fields: []string{"password"},
		},
		{
			name:   "long display name",
			input:  RegisterInput{Email: "a@example.com", Password: "password123", DisplayName: strings.Repeat("n", 101)},
			fields: []string{"display_name"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Register(ctx, tc.input)
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("expected ValidationError, got %v", err)
			}
			for _, field := range tc.fields {
				if validation.Fields[field] == "" {
					t.Errorf("missing validation error for %s", field)
				}
			}
			if len(validation.Fields) != len(tc.fields) {
				t.Errorf("fields = %v, want %v", validation.Fields, tc.fields)
			}
		})
	}
	if len(prov.calls) != 0 {
		t.Fatalf("provisioner must not be called for invalid input: %v", prov.calls)
	}
}

func TestRegisterLoginAndLookup(t *testing.T) {
	svc, prov, db := newTestService(t)
	ctx := context.Background()

	session, err := svc.Register(ctx, RegisterInput{
		Email: "  Alice@Example.COM ", Password: "password123", DisplayName: " Alice ",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if session.User.Email != "alice@example.com" || session.User.DisplayName != "Alice" {
		t.Fatalf("unexpected normalized user: %+v", session.User)
	}
	if session.Token == "" || session.CSRFToken == "" {
		t.Fatalf("missing tokens: %+v", session)
	}
	if len(prov.calls) != 1 || prov.calls[0] != session.User.ID {
		t.Fatalf("provisioner calls = %v", prov.calls)
	}

	var hash string
	if err := db.QueryRowContext(ctx, db.Rebind(`SELECT password_hash FROM users WHERE id = ?`), session.User.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash == "password123" || !strings.HasPrefix(hash, "$2") {
		t.Fatalf("password not hashed with bcrypt: %q", hash)
	}

	if _, err := svc.Register(ctx, RegisterInput{
		Email: "ALICE@example.com", Password: "password123", DisplayName: "Alice 2",
	}); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("expected ErrEmailTaken, got %v", err)
	}

	authenticated, err := svc.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if authenticated.User.ID != session.User.ID || authenticated.CSRFToken != session.CSRFToken {
		t.Fatalf("unexpected authenticated session: %+v", authenticated)
	}
	if _, err := svc.Authenticate(ctx, "wrong-token"); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected ErrInvalidSession, got %v", err)
	}
	if _, err := svc.Authenticate(ctx, ""); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected ErrInvalidSession for empty token, got %v", err)
	}

	login, err := svc.Login(ctx, " Alice@Example.com ", "password123")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if login.User.ID != session.User.ID {
		t.Fatalf("login returned wrong user: %+v", login.User)
	}
	if _, err := svc.Login(ctx, "alice@example.com", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	if _, err := svc.Login(ctx, "nobody@example.com", "password123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials for unknown email, got %v", err)
	}

	ref, err := svc.FindByEmail(ctx, "ALICE@EXAMPLE.COM")
	if err != nil {
		t.Fatalf("FindByEmail: %v", err)
	}
	if ref.ID != session.User.ID || ref.DisplayName != "Alice" {
		t.Fatalf("unexpected ref: %+v", ref)
	}
	if _, err := svc.FindByEmail(ctx, "missing@example.com"); !errors.Is(err, directory.ErrUserNotFound) {
		t.Fatalf("expected directory.ErrUserNotFound, got %v", err)
	}
	found, err := svc.FindByID(ctx, session.User.ID)
	if err != nil || found.Email != "alice@example.com" {
		t.Fatalf("FindByID: %+v %v", found, err)
	}
	if _, err := svc.FindByID(ctx, "missing"); !errors.Is(err, directory.ErrUserNotFound) {
		t.Fatalf("expected directory.ErrUserNotFound, got %v", err)
	}

	byIDs, err := svc.ByIDs(ctx, []string{session.User.ID, "missing"})
	if err != nil {
		t.Fatalf("ByIDs: %v", err)
	}
	if len(byIDs) != 1 || byIDs[session.User.ID].Email != "alice@example.com" {
		t.Fatalf("unexpected ByIDs result: %+v", byIDs)
	}
	empty, err := svc.ByIDs(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty ByIDs: %v %v", empty, err)
	}
}

func TestSessionExpiryAndLogout(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }

	session, err := svc.Register(ctx, RegisterInput{
		Email: "bob@example.com", Password: "password123", DisplayName: "Bob",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := svc.Authenticate(ctx, session.Token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected expired session error, got %v", err)
	}
	// Expired sessions are removed.
	var count int
	if err := svc.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expired session not deleted: %d", count)
	}

	now = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	login, err := svc.Login(ctx, "bob@example.com", "password123")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if err := svc.Logout(ctx, login.Token); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := svc.Authenticate(ctx, login.Token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected invalid session after logout, got %v", err)
	}
	if err := svc.Logout(ctx, ""); err != nil {
		t.Fatalf("empty logout should be a no-op: %v", err)
	}
}

func TestRegisterRollsBackOnProvisionerFailure(t *testing.T) {
	svc, prov, _ := newTestService(t)
	prov.err = errors.New("provision failed")
	_, err := svc.Register(context.Background(), RegisterInput{
		Email: "carol@example.com", Password: "password123", DisplayName: "Carol",
	})
	if err == nil {
		t.Fatal("expected provisioner error")
	}
	var count int
	if err := svc.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("user should be rolled back after provisioning failure, count=%d", count)
	}
}

type captureRecorder struct {
	events []audit.Event
}

func (c *captureRecorder) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func TestRegisterEmitsAuditEvent(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	rec := &captureRecorder{}
	svc := NewService(db, &fakeProvisioner{}, 4, time.Hour, rec, nil, "")
	session, err := svc.Register(context.Background(), RegisterInput{
		Email: "dave@example.com", Password: "password123", DisplayName: "Dave",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if len(rec.events) != 1 {
		t.Fatalf("expected 1 audit event, got %+v", rec.events)
	}
	event := rec.events[0]
	if event.Action != "user.registered" || event.OrgID != "org_default" ||
		event.TargetID != session.User.ID || event.Metadata["email"] != "dave@example.com" {
		t.Fatalf("unexpected audit event: %+v", event)
	}
}

type captureMailer struct {
	messages []mailer.Message
}

func (c *captureMailer) Send(_ context.Context, msg mailer.Message) error {
	c.messages = append(c.messages, msg)
	return nil
}

func TestRequestAndResetPassword(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	prov := &fakeProvisioner{}
	mail := &captureMailer{}
	svc := NewService(db, prov, 4, time.Hour, nil, mail, "https://lms.example.test/")
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc.now = func() time.Time { return now }

	session, err := svc.Register(ctx, RegisterInput{
		Email: "alice@example.com", Password: "oldpassword", DisplayName: "Alice",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := svc.RequestPasswordReset(ctx, " Alice@Example.com "); err != nil {
		t.Fatalf("RequestPasswordReset: %v", err)
	}
	if len(mail.messages) != 1 {
		t.Fatalf("expected 1 email, got %d", len(mail.messages))
	}
	msg := mail.messages[0]
	if msg.To != "alice@example.com" || !strings.Contains(msg.Subject, "Reset") ||
		!strings.Contains(msg.Text, "https://lms.example.test/reset-password?token=") {
		t.Fatalf("unexpected reset email: %+v", msg)
	}
	const marker = "?token="
	start := strings.Index(msg.Text, marker)
	if start < 0 {
		t.Fatal("token missing from email")
	}
	rest := msg.Text[start+len(marker):]
	token := strings.Fields(rest)[0]

	// Unknown email succeeds silently; invalid email is a validation error.
	if err := svc.RequestPasswordReset(ctx, "nobody@example.com"); err != nil {
		t.Fatalf("unknown email should succeed: %v", err)
	}
	if len(mail.messages) != 1 {
		t.Fatalf("unknown email must not send mail, got %d", len(mail.messages))
	}
	if err := svc.RequestPasswordReset(ctx, "invalid"); err == nil {
		t.Fatal("expected email validation error")
	}

	var validation *ValidationError
	if err := svc.ResetPassword(ctx, token, "short"); !errors.As(err, &validation) || validation.Fields["password"] == "" {
		t.Fatalf("expected password validation, got %v", err)
	}
	if err := svc.ResetPassword(ctx, "wrong-token", "newpassword123"); !errors.As(err, &validation) || validation.Fields["token"] == "" {
		t.Fatalf("expected token validation, got %v", err)
	}
	if err := svc.ResetPassword(ctx, token, "newpassword123"); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if _, err := svc.Login(ctx, "alice@example.com", "oldpassword"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password should fail, got %v", err)
	}
	if _, err := svc.Login(ctx, "alice@example.com", "newpassword123"); err != nil {
		t.Fatalf("new password should work: %v", err)
	}
	if _, err := svc.Authenticate(ctx, session.Token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("existing sessions should be revoked: %v", err)
	}
	if err := svc.ResetPassword(ctx, token, "anotherpassword"); !errors.As(err, &validation) {
		t.Fatalf("token should be single-use, got %v", err)
	}

	// Expired token.
	if err := svc.RequestPasswordReset(ctx, "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if len(mail.messages) != 2 {
		t.Fatal("expected second reset email")
	}
	msg = mail.messages[1]
	start = strings.Index(msg.Text, marker)
	token = strings.Fields(msg.Text[start+len(marker):])[0]
	now = now.Add(2 * time.Hour)
	if err := svc.ResetPassword(ctx, token, "newpassword456"); !errors.As(err, &validation) {
		t.Fatalf("expired token should fail, got %v", err)
	}
}

func TestRegisterWithInvitation(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	prov := &fakeProvisioner{acceptRole: authz.RoleTeacher}
	svc := NewService(db, prov, 4, time.Hour, nil, nil, "")
	ctx := context.Background()

	session, err := svc.Register(ctx, RegisterInput{
		Email: "bob@example.com", Password: "password123", DisplayName: "Bob", InviteToken: "invite-token",
	})
	if err != nil {
		t.Fatalf("Register with invitation: %v", err)
	}
	if session.User.Email != "bob@example.com" || len(prov.acceptedTokens) != 1 || prov.acceptedTokens[0] != "invite-token" {
		t.Fatalf("invitation not used: %+v", prov.acceptedTokens)
	}

	prov.acceptErr = accounts.ErrInvalidInvitation
	_, err = svc.Register(ctx, RegisterInput{
		Email: "carol@example.com", Password: "password123", DisplayName: "Carol", InviteToken: "bad",
	})
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields["invite_token"] == "" {
		t.Fatalf("expected invite_token validation error, got %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, db.Rebind(`SELECT COUNT(*) FROM users WHERE email = ?`), "carol@example.com").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed invitation registration should not leave a user, count=%d", count)
	}
}

func TestMFALifecycle(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	svc := NewService(db, &fakeProvisioner{}, 4, time.Hour, nil, nil, "")
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc.now = func() time.Time { return now }

	session, err := svc.Register(ctx, RegisterInput{Email: "mfa@example.com", Password: "password123", DisplayName: "MFA"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableMFA(ctx, session.User.ID, "123456"); !errors.Is(err, ErrMFANotSetup) {
		t.Fatalf("expected ErrMFANotSetup, got %v", err)
	}
	secret, uri, err := svc.SetupMFA(ctx, session.User.ID, session.User.Email)
	if err != nil || secret == "" || !strings.Contains(uri, "otpauth://") {
		t.Fatalf("SetupMFA: %q %q %v", secret, uri, err)
	}
	code, err := totp.Code(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.EnableMFA(ctx, session.User.ID, "000000"); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected ErrInvalidMFACode, got %v", err)
	}
	if err := svc.EnableMFA(ctx, session.User.ID, code); err != nil {
		t.Fatalf("EnableMFA: %v", err)
	}
	if _, _, err := svc.SetupMFA(ctx, session.User.ID, session.User.Email); !errors.Is(err, ErrMFAAlreadyEnabled) {
		t.Fatalf("expected ErrMFAAlreadyEnabled, got %v", err)
	}
	if _, err := svc.Login(ctx, "mfa@example.com", "password123"); !errors.Is(err, ErrMFARequired) {
		t.Fatalf("expected ErrMFARequired, got %v", err)
	}
	_, challenge, err := svc.LoginWithChallenge(ctx, "mfa@example.com", "password123")
	if err != nil || challenge == "" {
		t.Fatalf("LoginWithChallenge: challenge=%q err=%v", challenge, err)
	}
	if _, err := svc.VerifyMFA(ctx, challenge, "000000"); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected ErrInvalidMFACode, got %v", err)
	}
	mfaSession, err := svc.VerifyMFA(ctx, challenge, code)
	if err != nil || mfaSession.User.ID != session.User.ID {
		t.Fatalf("VerifyMFA: %+v err=%v", mfaSession, err)
	}
	if _, err := svc.VerifyMFA(ctx, challenge, code); !errors.Is(err, ErrInvalidMFAChallenge) {
		t.Fatalf("challenge should be single-use, got %v", err)
	}
	if err := svc.DisableMFA(ctx, session.User.ID, "wrong-password", code); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
	if err := svc.DisableMFA(ctx, session.User.ID, "password123", "000000"); !errors.Is(err, ErrInvalidMFACode) {
		t.Fatalf("expected ErrInvalidMFACode, got %v", err)
	}
	if err := svc.DisableMFA(ctx, session.User.ID, "password123", code); err != nil {
		t.Fatalf("DisableMFA: %v", err)
	}
	if enabled, err := svc.MFAEnabled(ctx, session.User.ID); err != nil || enabled {
		t.Fatalf("MFA should be disabled: %v %v", enabled, err)
	}
	if _, err := svc.Login(ctx, "mfa@example.com", "password123"); err != nil {
		t.Fatalf("login without MFA failed: %v", err)
	}
}

func TestCleanupExpired(t *testing.T) {
	svc, _, db := newTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	if _, err := svc.Register(ctx, RegisterInput{Email: "clean@example.com", Password: "password123", DisplayName: "Clean"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RequestPasswordReset(ctx, "clean@example.com"); err != nil {
		t.Fatal(err)
	}
	// A second challenge row verifies cleanup of MFA challenges.
	if _, err := db.ExecContext(ctx,
		db.Rebind(`INSERT INTO mfa_challenges (token_hash, user_id, expires_at, created_at)
		 SELECT 'challenge-hash', id, ?, ? FROM users WHERE email = 'clean@example.com'`),
		now.Add(5*time.Minute).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	counts, err := svc.CleanupExpired(ctx)
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if counts.Sessions != 1 || counts.PasswordResets != 1 || counts.MFAChallenges != 1 {
		t.Fatalf("unexpected counts: %+v", counts)
	}
	var remaining int
	for _, table := range []string{"sessions", "password_resets", "mfa_challenges"} {
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining != 0 {
			t.Fatalf("table %s still has %d rows", table, remaining)
		}
	}
}

func TestLoginWithExternalIdentity(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	if _, err := svc.LoginWithExternalIdentity(ctx, "oidc", "sub-1", "ext@example.com", "External", false); !errors.Is(err, ErrExternalEmail) {
		t.Fatalf("expected ErrExternalEmail, got %v", err)
	}
	session, err := svc.LoginWithExternalIdentity(ctx, "oidc", "sub-1", "ext@example.com", "External User", true)
	if err != nil {
		t.Fatalf("first external login: %v", err)
	}
	if session.User.Email != "ext@example.com" || session.User.DisplayName != "External User" {
		t.Fatalf("unexpected user: %+v", session.User)
	}
	again, err := svc.LoginWithExternalIdentity(ctx, "oidc", "sub-1", "changed@example.com", "Other", true)
	if err != nil || again.User.ID != session.User.ID {
		t.Fatalf("same subject should resolve same user: %+v err=%v", again.User, err)
	}
	// Existing local account can be linked by verified email.
	local, err := svc.Register(ctx, RegisterInput{Email: "local@example.com", Password: "password123", DisplayName: "Local"})
	if err != nil {
		t.Fatal(err)
	}
	linked, err := svc.LoginWithExternalIdentity(ctx, "oidc", "sub-2", "LOCAL@example.com", "Local SSO", true)
	if err != nil || linked.User.ID != local.User.ID {
		t.Fatalf("existing email should link: %+v err=%v", linked.User, err)
	}
}
