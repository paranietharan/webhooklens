package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"webhooklens/internal/api/middleware"
	"webhooklens/internal/models"
	"webhooklens/internal/security"
	"webhooklens/internal/store"
)

type ForwardingHandler struct {
	store store.Store
}

func NewForwardingHandler(store store.Store) *ForwardingHandler {
	return &ForwardingHandler{store: store}
}

type createTargetRequest struct {
	Name           string            `json:"name"`
	TargetURL      string            `json:"target_url"`
	IsActive       *bool             `json:"is_active"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	MaxRetries     int               `json:"max_retries"`
	CustomHeaders  map[string]string `json:"custom_headers"`
}

type updateTargetRequest struct {
	Name           *string           `json:"name"`
	TargetURL      *string           `json:"target_url"`
	IsActive       *bool             `json:"is_active"`
	TimeoutSeconds *int              `json:"timeout_seconds"`
	MaxRetries     *int              `json:"max_retries"`
	CustomHeaders  map[string]string `json:"custom_headers"`
}

func (h *ForwardingHandler) verifyEndpointOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok || userID == uuid.Nil {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return "", false
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	ep, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return "", false
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return "", false
	}
	if ep.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return "", false
	}
	return endpointID, true
}

func (h *ForwardingHandler) CreateTarget(w http.ResponseWriter, r *http.Request) {
	endpointID, ok := h.verifyEndpointOwner(w, r)
	if !ok {
		return
	}

	var req createTargetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.TargetURL = strings.TrimSpace(req.TargetURL)
	if req.Name == "" {
		respondError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := security.ValidateTargetURL(r.Context(), req.TargetURL); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	timeoutSec := req.TimeoutSeconds
	if timeoutSec <= 0 {
		timeoutSec = 10
	} else if timeoutSec > 60 {
		timeoutSec = 60
	}

	maxRetries := req.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 5
	} else if maxRetries > 10 {
		maxRetries = 10
	}

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	headersJSON := json.RawMessage(`{}`)
	if req.CustomHeaders != nil {
		b, err := json.Marshal(req.CustomHeaders)
		if err != nil {
			respondError(w, http.StatusBadRequest, "invalid custom_headers")
			return
		}
		headersJSON = b
	}

	target := &models.ForwardingTarget{
		ID:             uuid.New(),
		EndpointID:     endpointID,
		Name:           req.Name,
		TargetURL:      req.TargetURL,
		IsActive:       isActive,
		TimeoutSeconds: timeoutSec,
		MaxRetries:     maxRetries,
		CustomHeaders:  headersJSON,
	}

	if err := h.store.Deliveries().CreateTarget(r.Context(), target); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to create forwarding target")
		return
	}

	respondJSON(w, http.StatusCreated, target)
}

func (h *ForwardingHandler) ListTargets(w http.ResponseWriter, r *http.Request) {
	endpointID, ok := h.verifyEndpointOwner(w, r)
	if !ok {
		return
	}

	targets, err := h.store.Deliveries().ListTargetsByEndpoint(r.Context(), endpointID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to list forwarding targets")
		return
	}
	if targets == nil {
		targets = []*models.ForwardingTarget{}
	}
	respondJSON(w, http.StatusOK, targets)
}

func (h *ForwardingHandler) UpdateTarget(w http.ResponseWriter, r *http.Request) {
	endpointID, ok := h.verifyEndpointOwner(w, r)
	if !ok {
		return
	}

	targetID, err := uuid.Parse(chi.URLParam(r, "target_id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid target ID")
		return
	}

	target, err := h.store.Deliveries().GetTargetByID(r.Context(), targetID, endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "forwarding target not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve forwarding target")
		return
	}

	var req updateTargetRequest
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
		target.Name = trimmed
	}
	if req.TargetURL != nil {
		trimmed := strings.TrimSpace(*req.TargetURL)
		if err := security.ValidateTargetURL(r.Context(), trimmed); err != nil {
			respondError(w, http.StatusBadRequest, err.Error())
			return
		}
		target.TargetURL = trimmed
	}
	if req.IsActive != nil {
		target.IsActive = *req.IsActive
	}
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds < 1 || *req.TimeoutSeconds > 60 {
			respondError(w, http.StatusBadRequest, "timeout_seconds must be between 1 and 60")
			return
		}
		target.TimeoutSeconds = *req.TimeoutSeconds
	}
	if req.MaxRetries != nil {
		if *req.MaxRetries < 1 || *req.MaxRetries > 10 {
			respondError(w, http.StatusBadRequest, "max_retries must be between 1 and 10")
			return
		}
		target.MaxRetries = *req.MaxRetries
	}
	if req.CustomHeaders != nil {
		b, err := json.Marshal(req.CustomHeaders)
		if err != nil {
			respondError(w, http.StatusBadRequest, "invalid custom_headers")
			return
		}
		target.CustomHeaders = b
	}

	if err := h.store.Deliveries().UpdateTarget(r.Context(), target); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to update forwarding target")
		return
	}

	respondJSON(w, http.StatusOK, target)
}

func (h *ForwardingHandler) DeleteTarget(w http.ResponseWriter, r *http.Request) {
	endpointID, ok := h.verifyEndpointOwner(w, r)
	if !ok {
		return
	}

	targetID, err := uuid.Parse(chi.URLParam(r, "target_id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid target ID")
		return
	}

	if err := h.store.Deliveries().DeleteTarget(r.Context(), targetID, endpointID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "forwarding target not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to delete forwarding target")
		return
	}

	respondJSON(w, http.StatusOK, map[string]string{"message": "forwarding target deleted successfully"})
}

func (h *ForwardingHandler) ListDeliveries(w http.ResponseWriter, r *http.Request) {
	endpointID, ok := h.verifyEndpointOwner(w, r)
	if !ok {
		return
	}

	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		val, err := strconv.Atoi(l)
		if err != nil || val <= 0 {
			respondError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if val > 100 {
			val = 100
		}
		limit = val
	}

	deliveries, err := h.store.Deliveries().ListDeliveriesByEndpoint(r.Context(), endpointID, status, limit)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to list deliveries")
		return
	}
	if deliveries == nil {
		deliveries = []*models.WebhookDelivery{}
	}
	respondJSON(w, http.StatusOK, deliveries)
}

func (h *ForwardingHandler) ListDeliveryAttempts(w http.ResponseWriter, r *http.Request) {
	endpointID, ok := h.verifyEndpointOwner(w, r)
	if !ok {
		return
	}

	deliveryID, err := uuid.Parse(chi.URLParam(r, "delivery_id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid delivery ID")
		return
	}

	if _, err := h.store.Deliveries().GetDeliveryByID(r.Context(), deliveryID, endpointID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "delivery not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve delivery")
		return
	}

	attempts, err := h.store.Deliveries().ListAttemptsByDelivery(r.Context(), deliveryID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to retrieve delivery attempts")
		return
	}
	if attempts == nil {
		attempts = []*models.DeliveryAttempt{}
	}
	respondJSON(w, http.StatusOK, attempts)
}

func (h *ForwardingHandler) RetryDelivery(w http.ResponseWriter, r *http.Request) {
	endpointID, ok := h.verifyEndpointOwner(w, r)
	if !ok {
		return
	}

	deliveryID, err := uuid.Parse(chi.URLParam(r, "delivery_id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid delivery ID")
		return
	}

	updated, err := h.store.Deliveries().RetryDeadLetter(r.Context(), deliveryID, endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "dead-letter delivery not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to requeue dead-letter delivery")
		return
	}

	respondJSON(w, http.StatusOK, updated)
}
