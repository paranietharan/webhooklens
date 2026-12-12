package handlers

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"webhooklens/internal/api/middleware"
	"webhooklens/internal/cache"
	"webhooklens/internal/config"
	"webhooklens/internal/models"
	"webhooklens/internal/observability"
	"webhooklens/internal/security"
	"webhooklens/internal/store"
	"webhooklens/internal/worker"
)

type IngestionHandler struct {
	store      store.Store
	cache      cache.Cache
	workerPool *worker.Pool
	cfg        *config.Config
	metrics    *observability.Metrics
}

func NewIngestionHandler(store store.Store, cache cache.Cache, workerPool *worker.Pool, cfg *config.Config, metrics *observability.Metrics) *IngestionHandler {
	return &IngestionHandler{
		store:      store,
		cache:      cache,
		workerPool: workerPool,
		cfg:        cfg,
		metrics:    metrics,
	}
}

func (h *IngestionHandler) Ingest(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	endpointID := chi.URLParam(r, "endpoint_id")
	if endpointID == "" {
		respondError(w, http.StatusBadRequest, "endpoint ID is required")
		return
	}

	// Check endpoint validity and configuration via Redis cache / DB fallback
	epConfig, err := h.getEndpointConfig(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			h.recordIngest("not_found", start)
			respondError(w, http.StatusNotFound, "webhook endpoint not found")
			return
		}
		h.recordIngest("error", start)
		respondError(w, http.StatusInternalServerError, "failed to verify endpoint")
		return
	}

	if !epConfig.IsActive {
		h.recordIngest("inactive", start)
		respondError(w, http.StatusNotFound, "webhook endpoint is inactive")
		return
	}

	// Per-endpoint Redis sliding-window rate limiting
	rateLimit := epConfig.RateLimitRPM
	if rateLimit <= 0 {
		rateLimit = h.cfg.DefaultRateLimitRPM
	}
	if rateLimit > 0 {
		rl, err := h.cache.AllowRateLimit(r.Context(), endpointID, rateLimit, time.Minute)
		if err == nil && rl != nil {
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(rl.Limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(rl.Remaining))
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(rl.ResetAt.Unix(), 10))
			if !rl.Allowed {
				retryAfter := int(math.Ceil(time.Until(rl.ResetAt).Seconds()))
				if retryAfter < 1 {
					retryAfter = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				h.recordIngest("rate_limited", start)
				respondError(w, http.StatusTooManyRequests, "endpoint rate limit exceeded")
				return
			}
		}
	}

	// Validate Authorization if require_auth is enabled
	if epConfig.RequireAuth {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			h.recordIngest("invalid_auth", start)
			respondError(w, http.StatusUnauthorized, "authorization required: missing Authorization header")
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			h.recordIngest("invalid_auth", start)
			respondError(w, http.StatusUnauthorized, "invalid authorization header format, expected 'Bearer <token>'")
			return
		}

		providedToken := parts[1]
		if epConfig.AuthToken == nil || subtle.ConstantTimeCompare([]byte(providedToken), []byte(*epConfig.AuthToken)) != 1 {
			h.recordIngest("invalid_auth", start)
			respondError(w, http.StatusUnauthorized, "invalid webhook auth token")
			return
		}
	}

	// Enforce MaxBytesReader limit
	maxBytes := h.cfg.MaxRequestBodyMB << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || strings.Contains(err.Error(), "request body too large") {
			h.recordIngest("payload_too_large", start)
			respondError(w, http.StatusRequestEntityTooLarge, "request body exceeds size limit")
			return
		}
		h.recordIngest("error", start)
		respondError(w, http.StatusBadRequest, "failed to read request body")
		return
	}

	now := time.Now().UTC()

	// Verify HMAC signature if configured on the endpoint
	signatureStatus := security.VerifySignature(epConfig, r.Header, bodyBytes, now)

	// Deduplicate via configurable idempotency header backed by Redis
	var idempotencyKey *string
	isDuplicate := false
	claimedIdempotency := false
	if headerName := strings.TrimSpace(epConfig.IdempotencyHeader); headerName != "" {
		if rawKey := strings.TrimSpace(r.Header.Get(headerName)); rawKey != "" {
			// Normalize oversized keys (>255 chars) via SHA-256 to fit VARCHAR(255) deterministically
			if len(rawKey) > 255 {
				sum := sha256.Sum256([]byte(rawKey))
				rawKey = "sha256:" + hex.EncodeToString(sum[:])
			}
			idempotencyKey = &rawKey
			ttl := time.Duration(epConfig.IdempotencyTTLSeconds) * time.Second
			if ttl <= 0 {
				ttl = 24 * time.Hour
			}
			claimed, err := h.cache.ClaimIdempotencyKey(r.Context(), endpointID, rawKey, ttl)
			if err == nil {
				if claimed {
					claimedIdempotency = true
				} else {
					isDuplicate = true
				}
			}
		}
	}

	// Capture metadata
	headersJSON, _ := json.Marshal(extractHeaders(r.Header, h.cfg.SensitiveHeaders))
	queryParamsJSON, _ := json.Marshal(extractQueryParams(r.URL.Query()))
	clientIP := middleware.ExtractClientIP(r, h.cfg.TrustProxy)
	if len(clientIP) > 45 {
		clientIP = clientIP[:45]
	}
	logID := uuid.New()
	traceID := observability.TraceIDFromContext(r.Context())

	webhookLog := &models.WebhookLog{
		ID:              logID,
		EndpointID:      endpointID,
		Method:          r.Method,
		Headers:         headersJSON,
		QueryParams:     queryParamsJSON,
		Body:            bodyBytes,
		IPAddress:       clientIP,
		SignatureStatus: signatureStatus,
		IdempotencyKey:  idempotencyKey,
		IsDuplicate:     isDuplicate,
		TraceID:         traceID,
		ReceivedAt:      now,
	}

	// Atomically persist webhook log and enqueue outbound delivery outbox rows in PostgreSQL
	deliveriesQueued, err := h.store.WebhookLogs().CreateWithOutbox(r.Context(), webhookLog)
	if err != nil {
		if claimedIdempotency && idempotencyKey != nil {
			_ = h.cache.ReleaseIdempotencyKey(r.Context(), endpointID, *idempotencyKey)
		}
		slog.Error("webhook_persist_failed",
			"endpoint_id", endpointID,
			"log_id", logID,
			"trace_id", traceID,
			"error", err,
		)
		h.recordIngest("error", start)
		respondError(w, http.StatusServiceUnavailable, "unable to persist webhook")
		return
	}

	// Broadcast live SSE notification asynchronously (non-blocking)
	webhookEvent := &models.WebhookEvent{
		ID:              logID,
		EndpointID:      endpointID,
		Method:          r.Method,
		Headers:         headersJSON,
		QueryParams:     queryParamsJSON,
		Body:            string(bodyBytes),
		BodySize:        len(bodyBytes),
		ContentType:     r.Header.Get("Content-Type"),
		IPAddress:       clientIP,
		SignatureStatus: signatureStatus,
		IdempotencyKey:  idempotencyKey,
		IsDuplicate:     isDuplicate,
		TraceID:         traceID,
		ReceivedAt:      now,
	}
	h.workerPool.Enqueue(&worker.PublishJob{
		EndpointID: endpointID,
		Event:      webhookEvent,
	})

	if isDuplicate {
		h.recordIngest("duplicate", start)
	} else {
		h.recordIngest("accepted", start)
	}

	respondJSON(w, http.StatusAccepted, map[string]any{
		"status":            "accepted",
		"id":                logID,
		"endpoint_id":       endpointID,
		"signature_status":  signatureStatus,
		"duplicate":         isDuplicate,
		"deliveries_queued": deliveriesQueued,
		"trace_id":          traceID,
		"received_at":       now,
	})
}

func (h *IngestionHandler) recordIngest(result string, start time.Time) {
	if h.metrics != nil {
		h.metrics.RecordIngest(result, time.Since(start))
	}
}

func (h *IngestionHandler) getEndpointConfig(ctx context.Context, endpointID string) (*models.EndpointConfig, error) {
	// Try Redis cache first
	cfg, err := h.cache.GetEndpointConfig(ctx, endpointID)
	if err == nil && cfg != nil {
		return cfg, nil
	}

	// Cache miss: query database
	endpoint, err := h.store.Endpoints().GetByID(ctx, endpointID)
	if err != nil {
		return nil, err
	}

	cfg = endpoint.ToConfig()
	_ = h.cache.SetEndpointConfig(ctx, endpointID, cfg, h.cfg.CacheTTL)

	return cfg, nil
}

func extractHeaders(header http.Header, sensitive []string) map[string]any {
	result := make(map[string]any, len(header))
	redact := map[string]bool{"authorization": true, "proxy-authorization": true, "cookie": true, "set-cookie": true, "x-api-key": true}
	for _, key := range sensitive {
		redact[strings.ToLower(strings.TrimSpace(key))] = true
	}
	for k, v := range header {
		if redact[strings.ToLower(k)] {
			result[k] = "[REDACTED]"
			continue
		}
		if len(v) == 1 {
			result[k] = v[0]
		} else {
			result[k] = v
		}
	}
	return result
}

func extractQueryParams(values map[string][]string) map[string]any {
	result := make(map[string]any, len(values))
	for k, v := range values {
		if len(v) == 1 {
			result[k] = v[0]
		} else {
			result[k] = v
		}
	}
	return result
}
