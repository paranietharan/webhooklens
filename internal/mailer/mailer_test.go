package mailer

import (
	"testing"

	"webhooklens/internal/config"
)

func TestSendVerificationEmailRejectsHeaderInjection(t *testing.T) {
	m := New(&config.Config{
		SMTPHost:   "127.0.0.1",
		SMTPPort:   1025,
		SMTPFrom:   "noreply@webhooklens.local",
		AppBaseURL: "http://localhost:8080",
	})

	cases := []struct {
		name      string
		email     string
		firstName string
		token     string
	}{
		{"crlf in email", "user@example.com\r\nBcc: evil@example.com", "Alice", "tok123"},
		{"lf in email", "user@example.com\nBcc: evil@example.com", "Alice", "tok123"},
		{"crlf in first name", "user@example.com", "Alice\r\nBcc: evil@example.com", "tok123"},
		{"crlf in token", "user@example.com", "Alice", "tok\r\n123"},
		{"invalid email format", "not-an-email", "Alice", "tok123"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := m.SendVerificationEmail(tc.email, tc.firstName, tc.token); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
