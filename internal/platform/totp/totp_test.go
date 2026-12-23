package totp

import (
	"strings"
	"testing"
	"time"
)

func TestRFCVectorAndValidate(t *testing.T) {
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	code, err := Code(secret, time.Unix(59, 0))
	if err != nil {
		t.Fatalf("Code: %v", err)
	}
	if code != "287082" {
		t.Fatalf("code = %q, want 287082", code)
	}
	if !Validate(secret, code, time.Unix(59, 0)) {
		t.Fatal("valid code rejected")
	}
	if !Validate(secret, code, time.Unix(59+30, 0)) {
		t.Fatal("adjacent period should be accepted")
	}
	if Validate(secret, code, time.Unix(59+120, 0)) {
		t.Fatal("stale code accepted")
	}
	if Validate(secret, "abc", time.Unix(59, 0)) {
		t.Fatal("malformed code accepted")
	}
	if _, err := codeOrErr("invalid!secret", time.Now()); err == nil {
		t.Fatal("expected invalid secret error")
	}
}

func codeOrErr(secret string, t time.Time) (string, error) { return Code(secret, t) }

func TestGenerateSecretAndURI(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) < 20 || strings.Contains(secret, "=") {
		t.Fatalf("unexpected secret %q", secret)
	}
	uri := ProvisioningURI("Atrium", "a@example.com", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/Atrium:a@example.com?secret=") ||
		!strings.Contains(uri, "issuer=Atrium") {
		t.Fatalf("unexpected uri %q", uri)
	}
}
