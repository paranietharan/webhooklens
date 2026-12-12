package handlers

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	gonanoid "github.com/matoous/go-nanoid/v2"
	"webhooklens/internal/api/middleware"
	"webhooklens/internal/cache"
	"webhooklens/internal/config"
	"webhooklens/internal/models"
	"webhooklens/internal/security"
	"webhooklens/internal/store"
)

type EndpointHandler struct {
	store store.Store
	cache cache.Cache
	cfg   *config.Config
}

func NewEndpointHandler(store store.Store, cache cache.Cache, cfg *config.Config) *EndpointHandler {
	return &EndpointHandler{
		store: store,
		cache: cache,
		cfg:   cfg,
	}
}

func GenerateSecureToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

type createEndpointRequest struct {
	Name                      string  `json:"name"`
	RequireAuth               bool    `json:"require_auth"`
	SignatureProvider         string  `json:"signature_provider"`
	SignatureHeader           string  `json:"signature_header"`
	SignatureSecret           *string `json:"signature_secret"`
	SignatureToleranceSeconds int     `json:"signature_tolerance_seconds"`
	IdempotencyHeader         string  `json:"idempotency_header"`
	IdempotencyTTLSeconds     int     `json:"idempotency_ttl_seconds"`
	RateLimitRPM              int     `json:"rate_limit_rpm"`
	RetentionDays             int     `json:"retention_days"`
}

type updateEndpointRequest struct {
	Name                      *string `json:"name"`
	IsActive                  *bool   `json:"is_active"`
	SignatureProvider         *string `json:"signature_provider"`
	SignatureHeader           *string `json:"signature_header"`
	SignatureSecret           *string `json:"signature_secret"`
	SignatureToleranceSeconds *int    `json:"signature_tolerance_seconds"`
	IdempotencyHeader         *string `json:"idempotency_header"`
	IdempotencyTTLSeconds     *int    `json:"idempotency_ttl_seconds"`
	RateLimitRPM              *int    `json:"rate_limit_rpm"`
	RetentionDays             *int    `json:"retention_days"`
}

type toggleAuthRequest struct {
	RequireAuth bool `json:"require_auth"`
}

type toggleActiveRequest struct {
	IsActive *bool `json:"is_active"`
}

func (h *EndpointHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req createEndpointRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		respondError(w, http.StatusBadRequest, "name is required")
		return
	}
	if !security.IsValidSignatureProvider(req.SignatureProvider) {
		respondError(w, http.StatusBadRequest, "unsupported signature_provider (use none, custom, github, stripe, or shopify)")
		return
	}

	sigProvider := strings.ToLower(strings.TrimSpace(req.SignatureProvider))
	if sigProvider == "" {
		sigProvider = models.SignatureProviderNone
	}
	sigTolerance := req.SignatureToleranceSeconds
	if sigTolerance == 0 {
		sigTolerance = 300
	} else if sigTolerance < 1 || sigTolerance > 86400 {
		respondError(w, http.StatusBadRequest, "signature_tolerance_seconds must be between 1 and 86400")
		return
	}
	idempTTL := req.IdempotencyTTLSeconds
	if idempTTL == 0 {
		idempTTL = 86400
	} else if idempTTL < 60 || idempTTL > 604800 {
		respondError(w, http.StatusBadRequest, "idempotency_ttl_seconds must be between 60 and 604800")
		return
	}
	rateLimit := req.RateLimitRPM
	if rateLimit == 0 {
		rateLimit = h.cfg.DefaultRateLimitRPM
	} else if rateLimit < 1 || rateLimit > 100000 {
		respondError(w, http.StatusBadRequest, "rate_limit_rpm must be between 1 and 100000")
		return
	}
	retentionDays := req.RetentionDays
	if retentionDays == 0 {
		retentionDays = 30
	} else if retentionDays < 1 || retentionDays > 365 {
		respondError(w, http.StatusBadRequest, "retention_days must be between 1 and 365")
		return
	}

	id, err := gonanoid.New(21)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate endpoint ID")
		return
	}

	var authToken *string
	if req.RequireAuth {
		token, err := GenerateSecureToken()
		if err != nil {
			respondError(w, http.StatusInternalServerError, "failed to generate auth token")
			return
		}
		authToken = &token
	}

	endpoint := &models.Endpoint{
		ID:                        id,
		UserID:                    userID,
		Name:                      req.Name,
		RequireAuth:               req.RequireAuth,
		AuthToken:                 authToken,
		IsActive:                  true,
		SignatureProvider:         sigProvider,
		SignatureHeader:           strings.TrimSpace(req.SignatureHeader),
		SignatureSecret:           req.SignatureSecret,
		SignatureToleranceSeconds: sigTolerance,
		IdempotencyHeader:         strings.TrimSpace(req.IdempotencyHeader),
		IdempotencyTTLSeconds:     idempTTL,
		RateLimitRPM:              rateLimit,
		RetentionDays:             retentionDays,
		CreatedAt:                 time.Now().UTC(),
	}

	if err := h.store.Endpoints().Create(r.Context(), endpoint); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to create endpoint")
		return
	}

	// Warm cache
	_ = h.cache.SetEndpointConfig(r.Context(), endpoint.ID, endpoint.ToConfig(), h.cfg.CacheTTL)

	respondJSON(w, http.StatusCreated, endpoint)
}

func (h *EndpointHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpoints, err := h.store.Endpoints().ListByUserID(r.Context(), userID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to list endpoints")
		return
	}
	if endpoints == nil {
		endpoints = []*models.Endpoint{}
	}

	respondJSON(w, http.StatusOK, endpoints)
}

func (h *EndpointHandler) Get(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	respondJSON(w, http.StatusOK, endpoint)
}

func (h *EndpointHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	var req updateEndpointRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			respondError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		endpoint.Name = trimmed
	}
	if req.IsActive != nil {
		endpoint.IsActive = *req.IsActive
	}
	if req.SignatureProvider != nil {
		if !security.IsValidSignatureProvider(*req.SignatureProvider) {
			respondError(w, http.StatusBadRequest, "unsupported signature_provider (use none, custom, github, stripe, or shopify)")
			return
		}
		p := strings.ToLower(strings.TrimSpace(*req.SignatureProvider))
		if p == "" {
			p = models.SignatureProviderNone
		}
		endpoint.SignatureProvider = p
	}
	if req.SignatureHeader != nil {
		endpoint.SignatureHeader = strings.TrimSpace(*req.SignatureHeader)
	}
	if req.SignatureSecret != nil {
		if *req.SignatureSecret == "" {
			endpoint.SignatureSecret = nil
		} else {
			endpoint.SignatureSecret = req.SignatureSecret
		}
	}
	if req.SignatureToleranceSeconds != nil {
		if *req.SignatureToleranceSeconds < 1 || *req.SignatureToleranceSeconds > 86400 {
			respondError(w, http.StatusBadRequest, "signature_tolerance_seconds must be between 1 and 86400")
			return
		}
		endpoint.SignatureToleranceSeconds = *req.SignatureToleranceSeconds
	}
	if req.IdempotencyHeader != nil {
		endpoint.IdempotencyHeader = strings.TrimSpace(*req.IdempotencyHeader)
	}
	if req.IdempotencyTTLSeconds != nil {
		if *req.IdempotencyTTLSeconds < 60 || *req.IdempotencyTTLSeconds > 604800 {
			respondError(w, http.StatusBadRequest, "idempotency_ttl_seconds must be between 60 and 604800")
			return
		}
		endpoint.IdempotencyTTLSeconds = *req.IdempotencyTTLSeconds
	}
	if req.RateLimitRPM != nil {
		if *req.RateLimitRPM < 1 || *req.RateLimitRPM > 100000 {
			respondError(w, http.StatusBadRequest, "rate_limit_rpm must be between 1 and 100000")
			return
		}
		endpoint.RateLimitRPM = *req.RateLimitRPM
	}
	if req.RetentionDays != nil {
		if *req.RetentionDays < 1 || *req.RetentionDays > 365 {
			respondError(w, http.StatusBadRequest, "retention_days must be between 1 and 365")
			return
		}
		endpoint.RetentionDays = *req.RetentionDays
	}

	if err := h.store.Endpoints().Update(r.Context(), endpoint); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to update endpoint")
		return
	}

	// Invalidate and refresh cache
	_ = h.cache.SetEndpointConfig(r.Context(), endpoint.ID, endpoint.ToConfig(), h.cfg.CacheTTL)

	respondJSON(w, http.StatusOK, endpoint)
}

func (h *EndpointHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}
	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	if err := h.store.Endpoints().Delete(r.Context(), endpointID, userID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to delete endpoint")
		return
	}

	_ = h.cache.InvalidateEndpointConfig(r.Context(), endpointID)

	respondJSON(w, http.StatusOK, map[string]string{"message": "endpoint deleted successfully"})
}

func (h *EndpointHandler) ToggleAuth(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	var req toggleAuthRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// If enabling auth and no auth token exists yet, generate one
	if req.RequireAuth && (endpoint.AuthToken == nil || *endpoint.AuthToken == "") {
		token, err := GenerateSecureToken()
		if err != nil {
			respondError(w, http.StatusInternalServerError, "failed to generate auth token")
			return
		}
		endpoint, err = h.store.Endpoints().UpdateAuthToken(r.Context(), endpointID, userID, &token)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "failed to set auth token")
			return
		}
	}

	updated, err := h.store.Endpoints().ToggleRequireAuth(r.Context(), endpointID, userID, req.RequireAuth)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to toggle auth")
		return
	}

	_ = h.cache.SetEndpointConfig(r.Context(), updated.ID, updated.ToConfig(), h.cfg.CacheTTL)

	respondJSON(w, http.StatusOK, updated)
}

func (h *EndpointHandler) RegenerateToken(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	newToken, err := GenerateSecureToken()
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate secure token")
		return
	}

	updated, err := h.store.Endpoints().UpdateAuthToken(r.Context(), endpointID, userID, &newToken)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to update auth token")
		return
	}

	_ = h.cache.SetEndpointConfig(r.Context(), updated.ID, updated.ToConfig(), h.cfg.CacheTTL)

	respondJSON(w, http.StatusOK, updated)
}

func (h *EndpointHandler) ToggleActive(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	var req toggleActiveRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			respondError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	updated, err := h.store.Endpoints().ToggleActive(r.Context(), endpointID, userID, req.IsActive)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to toggle active state")
		return
	}

	_ = h.cache.SetEndpointConfig(r.Context(), updated.ID, updated.ToConfig(), h.cfg.CacheTTL)

	respondJSON(w, http.StatusOK, updated)
}

const (
	defaultLogsPageLimit = 50
	maxLogsPageLimit     = 100
)

type logsPagination struct {
	Limit      int     `json:"limit"`
	HasMore    bool    `json:"has_more"`
	NextCursor *string `json:"next_cursor,omitempty"`
}

type listLogsResponse struct {
	Data       []*models.WebhookLog `json:"data"`
	Pagination logsPagination       `json:"pagination"`
}

func encodeLogCursor(receivedAt time.Time, id uuid.UUID) string {
	raw := fmt.Sprintf("%s|%s", receivedAt.UTC().Format(time.RFC3339Nano), id.String())
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeLogCursor(encoded string) (*store.LogCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("invalid cursor encoding")
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 {
		return nil, errors.New("invalid cursor format")
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, errors.New("invalid cursor timestamp")
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return nil, errors.New("invalid cursor id")
	}
	return &store.LogCursor{
		ReceivedAt: ts,
		ID:         id,
	}, nil
}

func (h *EndpointHandler) ListLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	limit := defaultLogsPageLimit
	if l := r.URL.Query().Get("limit"); l != "" {
		val, err := strconv.Atoi(l)
		if err != nil || val <= 0 {
			respondError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if val > maxLogsPageLimit {
			val = maxLogsPageLimit
		}
		limit = val
	}

	cursorStr := strings.TrimSpace(r.URL.Query().Get("cursor"))
	offsetStr := strings.TrimSpace(r.URL.Query().Get("offset"))

	// Support legacy offset pagination only when explicitly requested without a cursor
	if cursorStr == "" && offsetStr != "" {
		offset, err := strconv.Atoi(offsetStr)
		if err != nil || offset < 0 {
			respondError(w, http.StatusBadRequest, "offset must be a non-negative integer")
			return
		}

		// Fetch limit+1 rows so has_more is exact even on page-size multiples
		logs, err := h.store.WebhookLogs().ListByEndpointID(r.Context(), endpointID, limit+1, offset)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "failed to retrieve webhook logs")
			return
		}
		hasMore := false
		if len(logs) > limit {
			hasMore = true
			logs = logs[:limit]
		}
		if logs == nil {
			logs = []*models.WebhookLog{}
		}

		respondJSON(w, http.StatusOK, listLogsResponse{
			Data: logs,
			Pagination: logsPagination{
				Limit:   limit,
				HasMore: hasMore,
			},
		})
		return
	}

	var cursor *store.LogCursor
	if cursorStr != "" {
		cursor, err = decodeLogCursor(cursorStr)
		if err != nil {
			respondError(w, http.StatusBadRequest, "invalid cursor parameter")
			return
		}
	}

	// Fetch limit+1 rows to determine has_more without a separate COUNT(*) query
	logs, err := h.store.WebhookLogs().ListByEndpointIDCursor(r.Context(), endpointID, limit+1, cursor)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to retrieve webhook logs")
		return
	}

	hasMore := false
	var nextCursor *string
	if len(logs) > limit {
		hasMore = true
		logs = logs[:limit]
		last := logs[len(logs)-1]
		encoded := encodeLogCursor(last.ReceivedAt, last.ID)
		nextCursor = &encoded
	}
	if logs == nil {
		logs = []*models.WebhookLog{}
	}

	respondJSON(w, http.StatusOK, listLogsResponse{
		Data: logs,
		Pagination: logsPagination{
			Limit:      limit,
			HasMore:    hasMore,
			NextCursor: nextCursor,
		},
	})
}

func (h *EndpointHandler) GetLog(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	logIDStr := chi.URLParam(r, "log_id")
	logID, err := uuid.Parse(logIDStr)
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid log ID")
		return
	}

	logEntry, err := h.store.WebhookLogs().GetByID(r.Context(), logID, endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "webhook log not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve webhook log")
		return
	}

	respondJSON(w, http.StatusOK, logEntry)
}

func (h *EndpointHandler) ClearLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	if err := h.store.WebhookLogs().DeleteByEndpointID(r.Context(), endpointID); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to clear webhook logs")
		return
	}

	respondJSON(w, http.StatusOK, map[string]string{"message": "logs cleared successfully"})
}
