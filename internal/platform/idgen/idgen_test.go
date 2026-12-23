package idgen

import (
	"regexp"
	"testing"
)

func TestNewUUID(t *testing.T) {
	pattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := New()
		if !pattern.MatchString(id) {
			t.Fatalf("invalid uuid: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate uuid: %q", id)
		}
		seen[id] = true
	}
}

func TestToken(t *testing.T) {
	if _, err := Token(0); err == nil {
		t.Fatal("expected error for zero token size")
	}
	if _, err := Token(-2); err == nil {
		t.Fatal("expected error for negative token size")
	}
	token, err := Token(16)
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if len(token) != 32 {
		t.Fatalf("expected 32 hex chars, got %d: %q", len(token), token)
	}
	other, err := Token(16)
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if token == other {
		t.Fatal("tokens should be unique")
	}
}
