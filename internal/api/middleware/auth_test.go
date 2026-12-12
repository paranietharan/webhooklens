package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestJWTTokenValidation(t *testing.T) {
	secret := "a-super-strong-secret-key-for-jwt-unit-tests-32b!"
	uid := uuid.New()

	tok, err := GenerateToken(uid, "dev@example.com", secret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	claims, err := ValidateToken(tok, secret)
	if err != nil {
		t.Fatalf("ValidateToken failed: %v", err)
	}
	if claims.UserID != uid {
		t.Fatalf("UserID = %v, want %v", claims.UserID, uid)
	}

	// Reject nil UUID claims
	nilTok, _ := GenerateToken(uuid.Nil, "dev@example.com", secret, time.Hour)
	if _, err := ValidateToken(nilTok, secret); err == nil {
		t.Fatal("expected error when token contains uuid.Nil")
	}

	// Reject wrong secret
	if _, err := ValidateToken(tok, "wrong-secret-key-that-does-not-match-32b!"); err == nil {
		t.Fatal("expected error with wrong secret")
	}
}

func TestExtractClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "203.0.113.10:54321"
	req.Header.Set("X-Forwarded-For", "198.51.100.77, 10.0.0.1")

	if got := ExtractClientIP(req, false); got != "203.0.113.10" {
		t.Fatalf("ExtractClientIP(trustProxy=false) = %q, want 203.0.113.10", got)
	}
	if got := ExtractClientIP(req, true); got != "198.51.100.77" {
		t.Fatalf("ExtractClientIP(trustProxy=true) = %q, want 198.51.100.77", got)
	}
}

func TestSecurityHeadersMiddleware(t *testing.T) {
	handler := SecurityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/livez", nil))

	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("missing X-Frame-Options: DENY")
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing Referrer-Policy: no-referrer")
	}
}

func TestOptionalBearerAuthMiddleware(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Empty token -> open
	rec := httptest.NewRecorder()
	OptionalBearerAuthMiddleware("")(okHandler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when token empty, got %d", rec.Code)
	}

	// Non-empty token -> requires matching Bearer token
	guarded := OptionalBearerAuthMiddleware("metrics-secret-123")(okHandler)
	rec2 := httptest.NewRecorder()
	guarded.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", rec2.Code)
	}

	req3 := httptest.NewRequest(http.MethodGet, "/metrics", strings.NewReader(""))
	req3.Header.Set("Authorization", "Bearer metrics-secret-123")
	rec3 := httptest.NewRecorder()
	guarded.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", rec3.Code)
	}
}
