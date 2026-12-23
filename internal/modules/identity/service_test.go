package identity

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type fakeProvisioner struct {
	calls []string
	err   error
}

func (f *fakeProvisioner) JoinDefaultOrg(_ context.Context, userID string) (string, authz.Role, error) {
	f.calls = append(f.calls, userID)
	if f.err != nil {
		return "", "", f.err
	}
	return "org_default", authz.RoleStudent, nil
}

func newTestService(t *testing.T) (*Service, *fakeProvisioner, *database.DB) {
	t.Helper()
	db := testutil.DB(t, Migrations()...)
	prov := &fakeProvisioner{}
	svc := NewService(db, prov, 4, time.Hour, nil)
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
	if err := db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, session.User.ID).Scan(&hash); err != nil {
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
	svc := NewService(db, &fakeProvisioner{}, 4, time.Hour, rec)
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
