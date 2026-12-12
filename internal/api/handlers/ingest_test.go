package handlers

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestExtractHeadersRedaction(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer secret-token")
	h.Set("X-Api-Key", "api-123")
	h.Set("X-Custom-Secret", "top-secret")
	h.Set("Content-Type", "application/json")

	got := extractHeaders(h, []string{"X-Custom-Secret"})

	if got["Authorization"] != "[REDACTED]" {
		t.Fatalf("expected Authorization to be redacted, got %v", got["Authorization"])
	}
	if got["X-Api-Key"] != "[REDACTED]" {
		t.Fatalf("expected X-Api-Key to be redacted, got %v", got["X-Api-Key"])
	}
	if got["X-Custom-Secret"] != "[REDACTED]" {
		t.Fatalf("expected X-Custom-Secret to be redacted, got %v", got["X-Custom-Secret"])
	}
	if got["Content-Type"] != "application/json" {
		t.Fatalf("expected Content-Type to be preserved, got %v", got["Content-Type"])
	}
}

func TestLogCursorRoundTrip(t *testing.T) {
	ts := time.Now().UTC().Truncate(time.Microsecond)
	id := uuid.New()

	encoded := encodeLogCursor(ts, id)
	decoded, err := decodeLogCursor(encoded)
	if err != nil {
		t.Fatalf("decodeLogCursor failed: %v", err)
	}
	if !decoded.ReceivedAt.Equal(ts) {
		t.Fatalf("timestamp mismatch: got %v, want %v", decoded.ReceivedAt, ts)
	}
	if decoded.ID != id {
		t.Fatalf("id mismatch: got %v, want %v", decoded.ID, id)
	}

	if _, err := decodeLogCursor("not-valid-cursor!!!"); err == nil {
		t.Fatal("expected error for malformed cursor")
	}
}
