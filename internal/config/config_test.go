package config

import "testing"

func TestLoadValidation(t *testing.T) {
	t.Run("production fails when JWT_SECRET is missing", func(t *testing.T) {
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "")
		t.Setenv("CORS_ALLOWED_ORIGINS", "https://app.webhooklens.dev")

		if _, err := Load(); err == nil {
			t.Fatal("expected error when JWT_SECRET is missing in production")
		}
	})

	t.Run("production fails when JWT_SECRET is too short", func(t *testing.T) {
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "short-secret")
		t.Setenv("CORS_ALLOWED_ORIGINS", "https://app.webhooklens.dev")

		if _, err := Load(); err == nil {
			t.Fatal("expected error when JWT_SECRET is shorter than 32 bytes")
		}
	})

	t.Run("production rejects wildcard CORS", func(t *testing.T) {
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "a-very-strong-production-secret-key-at-least-32-bytes!")
		t.Setenv("CORS_ALLOWED_ORIGINS", "*")

		if _, err := Load(); err == nil {
			t.Fatal("expected error when wildcard CORS is used in production")
		}
	})

	t.Run("production succeeds with valid config", func(t *testing.T) {
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "a-very-strong-production-secret-key-at-least-32-bytes!")
		t.Setenv("CORS_ALLOWED_ORIGINS", "https://app.webhooklens.dev")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(cfg.CORSAllowedOrigins) != 1 || cfg.CORSAllowedOrigins[0] != "https://app.webhooklens.dev" {
			t.Fatalf("unexpected CORS origins: %+v", cfg.CORSAllowedOrigins)
		}
	})
}
