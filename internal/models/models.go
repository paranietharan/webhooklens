package models

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	SignatureProviderNone    = "none"
	SignatureProviderCustom  = "custom"
	SignatureProviderGitHub  = "github"
	SignatureProviderStripe  = "stripe"
	SignatureProviderShopify = "shopify"

	SignatureStatusValid      = "valid"
	SignatureStatusInvalid    = "invalid"
	SignatureStatusUnverified = "unverified"

	DeliveryStatusPending    = "pending"
	DeliveryStatusProcessing = "processing"
	DeliveryStatusDelivered  = "delivered"
	DeliveryStatusRetrying   = "retrying"
	DeliveryStatusDeadLetter = "dead_letter"
)

type User struct {
	ID           uuid.UUID `json:"id"`
	FirstName    string    `json:"first_name"`
	LastName     string    `json:"last_name"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	IsVerified   bool      `json:"is_verified"`
	CreatedAt    time.Time `json:"created_at"`
}

type EmailVerification struct {
	ID        uuid.UUID `json:"id"`
	UserID    uuid.UUID `json:"user_id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

type Endpoint struct {
	ID                        string    `json:"id"`
	UserID                    uuid.UUID `json:"user_id"`
	Name                      string    `json:"name"`
	RequireAuth               bool      `json:"require_auth"`
	AuthToken                 *string   `json:"auth_token,omitempty"`
	IsActive                  bool      `json:"is_active"`
	SignatureProvider         string    `json:"signature_provider"`
	SignatureHeader           string    `json:"signature_header,omitempty"`
	SignatureSecret           *string   `json:"-"`
	SignatureToleranceSeconds int       `json:"signature_tolerance_seconds"`
	IdempotencyHeader         string    `json:"idempotency_header,omitempty"`
	IdempotencyTTLSeconds     int       `json:"idempotency_ttl_seconds"`
	RateLimitRPM              int       `json:"rate_limit_rpm"`
	RetentionDays             int       `json:"retention_days"`
	CreatedAt                 time.Time `json:"created_at"`
}

func (e Endpoint) MarshalJSON() ([]byte, error) {
	type Alias Endpoint
	return json.Marshal(&struct {
		Alias
		HasSignatureSecret bool `json:"has_signature_secret"`
	}{
		Alias:              Alias(e),
		HasSignatureSecret: e.SignatureSecret != nil && *e.SignatureSecret != "",
	})
}

type EndpointConfig struct {
	ID                        string    `json:"id"`
	UserID                    uuid.UUID `json:"user_id"`
	RequireAuth               bool      `json:"require_auth"`
	AuthToken                 *string   `json:"auth_token,omitempty"`
	IsActive                  bool      `json:"is_active"`
	SignatureProvider         string    `json:"signature_provider"`
	SignatureHeader           string    `json:"signature_header,omitempty"`
	SignatureSecret           *string   `json:"signature_secret,omitempty"`
	SignatureToleranceSeconds int       `json:"signature_tolerance_seconds"`
	IdempotencyHeader         string    `json:"idempotency_header,omitempty"`
	IdempotencyTTLSeconds     int       `json:"idempotency_ttl_seconds"`
	RateLimitRPM              int       `json:"rate_limit_rpm"`
	RetentionDays             int       `json:"retention_days"`
}

func (e *Endpoint) ToConfig() *EndpointConfig {
	return &EndpointConfig{
		ID:                        e.ID,
		UserID:                    e.UserID,
		RequireAuth:               e.RequireAuth,
		AuthToken:                 e.AuthToken,
		IsActive:                  e.IsActive,
		SignatureProvider:         e.SignatureProvider,
		SignatureHeader:           e.SignatureHeader,
		SignatureSecret:           e.SignatureSecret,
		SignatureToleranceSeconds: e.SignatureToleranceSeconds,
		IdempotencyHeader:         e.IdempotencyHeader,
		IdempotencyTTLSeconds:     e.IdempotencyTTLSeconds,
		RateLimitRPM:              e.RateLimitRPM,
		RetentionDays:             e.RetentionDays,
	}
}

type WebhookLog struct {
	ID              uuid.UUID       `json:"id"`
	EndpointID      string          `json:"endpoint_id"`
	Method          string          `json:"method"`
	Headers         json.RawMessage `json:"headers"`
	QueryParams     json.RawMessage `json:"query_params"`
	Body            []byte          `json:"-"`
	BodyRaw         string          `json:"body,omitempty"`
	IPAddress       string          `json:"ip_address"`
	SignatureStatus string          `json:"signature_status"`
	IdempotencyKey  *string         `json:"idempotency_key,omitempty"`
	IsDuplicate     bool            `json:"is_duplicate"`
	TraceID         string          `json:"trace_id,omitempty"`
	ReceivedAt      time.Time       `json:"received_at"`
}

type WebhookEvent struct {
	ID              uuid.UUID       `json:"id"`
	EndpointID      string          `json:"endpoint_id"`
	Method          string          `json:"method"`
	Headers         json.RawMessage `json:"headers"`
	QueryParams     json.RawMessage `json:"query_params"`
	Body            string          `json:"body"`
	BodySize        int             `json:"body_size"`
	ContentType     string          `json:"content_type"`
	IPAddress       string          `json:"ip_address"`
	SignatureStatus string          `json:"signature_status"`
	IdempotencyKey  *string         `json:"idempotency_key,omitempty"`
	IsDuplicate     bool            `json:"is_duplicate"`
	TraceID         string          `json:"trace_id,omitempty"`
	ReceivedAt      time.Time       `json:"received_at"`
}

type ForwardingTarget struct {
	ID             uuid.UUID       `json:"id"`
	EndpointID     string          `json:"endpoint_id"`
	Name           string          `json:"name"`
	TargetURL      string          `json:"target_url"`
	IsActive       bool            `json:"is_active"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	MaxRetries     int             `json:"max_retries"`
	CustomHeaders  json.RawMessage `json:"custom_headers"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type WebhookDelivery struct {
	ID             uuid.UUID `json:"id"`
	WebhookLogID   uuid.UUID `json:"webhook_log_id"`
	EndpointID     string    `json:"endpoint_id"`
	TargetID       uuid.UUID `json:"target_id"`
	TargetURL      string    `json:"target_url"`
	Status         string    `json:"status"`
	AttemptCount   int       `json:"attempt_count"`
	MaxAttempts    int       `json:"max_attempts"`
	NextAttemptAt  time.Time `json:"next_attempt_at"`
	LastStatusCode *int      `json:"last_status_code,omitempty"`
	LastError      *string   `json:"last_error,omitempty"`
	TraceID        string    `json:"trace_id,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type DeliveryAttempt struct {
	ID            uuid.UUID `json:"id"`
	DeliveryID    uuid.UUID `json:"delivery_id"`
	AttemptNumber int       `json:"attempt_number"`
	StatusCode    *int      `json:"status_code,omitempty"`
	LatencyMS     int       `json:"latency_ms"`
	ResponseBody  *string   `json:"response_body,omitempty"`
	ErrorMessage  *string   `json:"error_message,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type DueDelivery struct {
	Delivery      WebhookDelivery
	Log           WebhookLog
	CustomHeaders json.RawMessage
	TimeoutSec    int
}
