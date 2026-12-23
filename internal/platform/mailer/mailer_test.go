package mailer

import (
	"context"
	"strings"
	"testing"
)

func TestLogMailer(t *testing.T) {
	m := NewLog(nil)
	if err := m.Send(context.Background(), Message{To: "a@example.com", Subject: "Hi", Text: "Body"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
}

func TestNewSMTPValidation(t *testing.T) {
	if _, err := NewSMTP(SMTPOptions{}); err == nil {
		t.Fatal("expected host error")
	}
	if _, err := NewSMTP(SMTPOptions{Host: "localhost", Port: 0, From: "a@b.c"}); err == nil {
		t.Fatal("expected port error")
	}
	if _, err := NewSMTP(SMTPOptions{Host: "localhost", Port: 25}); err == nil {
		t.Fatal("expected from error")
	}
	m, err := NewSMTP(SMTPOptions{Host: "localhost", Port: 25, From: "a@b.c"})
	if err != nil {
		t.Fatalf("NewSMTP: %v", err)
	}
	msg := buildMessage(m.from, Message{To: "x@y.z", Subject: "Line1\r\nBcc: evil", Text: "Body"})
	text := string(msg)
	if strings.Contains(text, "\r\nBcc") {
		t.Fatalf("header injection not sanitized: %q", text)
	}
	if !strings.Contains(text, "To: x@y.z") || !strings.Contains(text, "Subject: Line1 Bcc: evil") {
		t.Fatalf("unexpected message: %q", text)
	}
}
