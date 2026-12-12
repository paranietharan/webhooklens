package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultDevJWTSecret      = "webhooklens-dev-only-jwt-signing-key-not-for-prod!"
	examplePlaceholderSecret = "replace-with-a-secure-random-32-byte-secret-key!"
	minJWTSecretLength       = 32
)

type Config struct {
	AppEnv                string
	LogFormat             string
	SensitiveHeaders      []string
	CORSAllowedOrigins    []string
	TrustProxy            bool
	EnableSwagger         bool
	MetricsToken          string
	AuthRateLimitRPM      int
	Port                  string
	DatabaseURL           string
	RedisURL              string
	JWTSecret             string
	JWTExpiration         time.Duration
	StreamTicketTTL       time.Duration
	DefaultRateLimitRPM   int
	WorkerPoolSize        int
	WorkerBufferSize      int
	ForwarderPollInterval time.Duration
	ForwarderBatchSize    int
	ForwarderConcurrency  int
	RetentionInterval     time.Duration
	MaxRequestBodyMB      int64
	CacheTTL              time.Duration
	SMTPHost              string
	SMTPPort              int
	SMTPFrom              string
	AppBaseURL            string
}

func (c *Config) IsDevelopment() bool {
	env := strings.ToLower(strings.TrimSpace(c.AppEnv))
	return env == "" || env == "development" || env == "dev" || env == "test"
}

func Load() (*Config, error) {
	appEnv := getEnv("APP_ENV", "development")
	isDev := strings.EqualFold(appEnv, "development") || strings.EqualFold(appEnv, "dev") || strings.EqualFold(appEnv, "test")

	cfg := &Config{
		AppEnv:                appEnv,
		LogFormat:             getEnv("LOG_FORMAT", "json"),
		SensitiveHeaders:      parseCSV(os.Getenv("REDACT_HEADERS")),
		CORSAllowedOrigins:    parseCSV(getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:3000")),
		TrustProxy:            getBoolEnv("TRUST_PROXY", false),
		EnableSwagger:         getBoolEnv("ENABLE_SWAGGER", isDev),
		MetricsToken:          strings.TrimSpace(os.Getenv("METRICS_TOKEN")),
		AuthRateLimitRPM:      getIntEnv("AUTH_RATE_LIMIT_RPM", 20),
		Port:                  getEnv("PORT", "8080"),
		DatabaseURL:           getEnv("DATABASE_URL", "postgres://webhooklens:webhooklens_secret@localhost:5432/webhooklens?sslmode=disable"),
		RedisURL:              getEnv("REDIS_URL", "redis://localhost:6379/0"),
		JWTSecret:             strings.TrimSpace(os.Getenv("JWT_SECRET")),
		JWTExpiration:         getDurationEnv("JWT_EXPIRATION_HOURS", 24) * time.Hour,
		StreamTicketTTL:       getDurationEnv("STREAM_TICKET_TTL_SECONDS", 30) * time.Second,
		DefaultRateLimitRPM:   getIntEnv("DEFAULT_ENDPOINT_RATE_LIMIT_RPM", 120),
		WorkerPoolSize:        getIntEnv("WORKER_POOL_SIZE", 10),
		WorkerBufferSize:      getIntEnv("WORKER_BUFFER_SIZE", 5000),
		ForwarderPollInterval: getDurationEnv("FORWARDER_POLL_INTERVAL_MS", 1000) * time.Millisecond,
		ForwarderBatchSize:    getIntEnv("FORWARDER_BATCH_SIZE", 20),
		ForwarderConcurrency:  getIntEnv("FORWARDER_CONCURRENCY", 8),
		RetentionInterval:     getDurationEnv("RETENTION_CLEANUP_INTERVAL_MINUTES", 60) * time.Minute,
		MaxRequestBodyMB:      int64(getIntEnv("MAX_REQUEST_BODY_MB", 5)),
		CacheTTL:              getDurationEnv("ENDPOINT_CACHE_TTL_MINUTES", 5) * time.Minute,
		SMTPHost:              getEnv("SMTP_HOST", "localhost"),
		SMTPPort:              getIntEnv("SMTP_PORT", 1025),
		SMTPFrom:              getEnv("SMTP_FROM", "noreply@webhooklens.local"),
		AppBaseURL:            getEnv("APP_BASE_URL", "http://localhost:8080"),
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (c *Config) validate() error {
	if c.JWTSecret == "" {
		if c.IsDevelopment() {
			slog.Warn("using development-only fallback JWT_SECRET")
			c.JWTSecret = defaultDevJWTSecret
		} else {
			return errors.New("JWT_SECRET environment variable is required in non-development environments")
		}
	}

	if len(c.JWTSecret) < minJWTSecretLength {
		return fmt.Errorf("JWT_SECRET must be at least %d bytes long (got %d)", minJWTSecretLength, len(c.JWTSecret))
	}

	if !c.IsDevelopment() && c.JWTSecret == examplePlaceholderSecret {
		return errors.New("JWT_SECRET must not use the example placeholder value in non-development environments")
	}

	if !c.IsDevelopment() {
		for _, origin := range c.CORSAllowedOrigins {
			if origin == "*" {
				return errors.New("CORS_ALLOWED_ORIGINS cannot contain wildcard '*' in non-development environments")
			}
		}
	}

	if c.WorkerPoolSize <= 0 {
		return fmt.Errorf("WORKER_POOL_SIZE must be positive (got %d)", c.WorkerPoolSize)
	}
	if c.WorkerBufferSize <= 0 {
		return fmt.Errorf("WORKER_BUFFER_SIZE must be positive (got %d)", c.WorkerBufferSize)
	}
	if c.MaxRequestBodyMB <= 0 {
		return fmt.Errorf("MAX_REQUEST_BODY_MB must be positive (got %d)", c.MaxRequestBodyMB)
	}

	return nil
}

func LoadDatabaseURL() string {
	return getEnv("DATABASE_URL", "postgres://webhooklens:webhooklens_secret@localhost:5432/webhooklens?sslmode=disable")
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getIntEnv(key string, defaultVal int) int {
	if val := os.Getenv(key); val != "" {
		if i, err := strconv.Atoi(val); err == nil {
			return i
		}
	}
	return defaultVal
}

func getDurationEnv(key string, defaultVal int) time.Duration {
	if val := os.Getenv(key); val != "" {
		if i, err := strconv.Atoi(val); err == nil {
			return time.Duration(i)
		}
	}
	return time.Duration(defaultVal)
}

func getBoolEnv(key string, defaultVal bool) bool {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		if b, err := strconv.ParseBool(val); err == nil {
			return b
		}
	}
	return defaultVal
}
