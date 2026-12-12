package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"webhooklens/internal/api/middleware"
	"webhooklens/internal/cache"
	"webhooklens/internal/config"
	"webhooklens/internal/observability"
	"webhooklens/internal/store"
)

type StreamHandler struct {
	store       store.Store
	cache       cache.Cache
	cfg         *config.Config
	shutdownCtx context.Context
	metrics     *observability.Metrics
}

func NewStreamHandler(store store.Store, cache cache.Cache, cfg *config.Config, shutdownCtx context.Context, metrics *observability.Metrics) *StreamHandler {
	if shutdownCtx == nil {
		shutdownCtx = context.Background()
	}
	return &StreamHandler{
		store:       store,
		cache:       cache,
		cfg:         cfg,
		shutdownCtx: shutdownCtx,
		metrics:     metrics,
	}
}

// CreateTicket issues a short-lived, single-use SSE stream ticket stored in Redis
// so browser EventSource clients do not need to pass long-lived JWTs in URLs.
func (h *StreamHandler) CreateTicket(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok || userID == uuid.Nil {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	if endpointID == "" {
		respondError(w, http.StatusBadRequest, "endpoint ID is required")
		return
	}

	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to verify endpoint")
		return
	}

	if endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	ticket, err := GenerateSecureToken()
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate stream ticket")
		return
	}

	ttl := h.cfg.StreamTicketTTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	ticketData := &cache.StreamTicket{
		UserID:     userID,
		EndpointID: endpointID,
	}
	if err := h.cache.CreateStreamTicket(r.Context(), ticket, ticketData, ttl); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to store stream ticket")
		return
	}

	respondJSON(w, http.StatusCreated, map[string]any{
		"ticket":     ticket,
		"expires_in": int(ttl.Seconds()),
	})
}

func (h *StreamHandler) Stream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		respondError(w, http.StatusInternalServerError, "streaming unsupported by server")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	if endpointID == "" {
		respondError(w, http.StatusBadRequest, "endpoint ID is required")
		return
	}

	// Authenticate via Authorization: Bearer <jwt> header OR single-use ?ticket=<ticket>
	userID, err := h.authenticateStreamRequest(r, endpointID)
	if err != nil {
		respondError(w, http.StatusUnauthorized, err.Error())
		return
	}

	// Verify endpoint existence and strict ownership
	endpoint, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to verify endpoint")
		return
	}

	if userID == uuid.Nil || endpoint.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	// Clear the server's write deadline for this long-lived SSE stream
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Send initial connected handshake
	_, _ = fmt.Fprintf(w, "event: connected\ndata: {\"endpoint_id\":\"%s\",\"status\":\"listening\"}\n\n", endpointID)
	flusher.Flush()

	// Subscribe to Redis pub/sub channel for endpoint:{endpoint_id}
	pubsub := h.cache.Subscribe(r.Context(), endpointID)
	defer pubsub.Close()

	if h.metrics != nil {
		h.metrics.IncSSEConnections()
		defer h.metrics.DecSSEConnections()
	}

	ch := pubsub.Channel()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	clientDone := r.Context().Done()
	serverDone := h.shutdownCtx.Done()

	for {
		select {
		case <-clientDone:
			return

		case <-serverDone:
			_, _ = fmt.Fprint(w, "event: shutdown\ndata: {\"reason\":\"server_shutting_down\"}\n\n")
			flusher.Flush()
			return

		case <-ticker.C:
			// Heartbeat comment to prevent client / proxy timeouts
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()

		case msg, ok := <-ch:
			if !ok {
				return
			}
			// Stream incoming webhook payload event to the client connection
			if _, err := fmt.Fprintf(w, "event: webhook\ndata: %s\n\n", msg.Payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (h *StreamHandler) authenticateStreamRequest(r *http.Request, endpointID string) (uuid.UUID, error) {
	if userID, ok := middleware.GetUserID(r.Context()); ok && userID != uuid.Nil {
		return userID, nil
	}

	if authHeader := r.Header.Get("Authorization"); authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
			return uuid.Nil, errors.New("unauthorized: invalid authorization header format")
		}
		claims, err := middleware.ValidateToken(parts[1], h.cfg.JWTSecret)
		if err != nil || claims.UserID == uuid.Nil {
			return uuid.Nil, errors.New("unauthorized: invalid or expired token")
		}
		return claims.UserID, nil
	}

	if ticket := r.URL.Query().Get("ticket"); ticket != "" {
		ticketData, err := h.cache.ConsumeStreamTicket(r.Context(), ticket)
		if err != nil {
			if errors.Is(err, cache.ErrCacheMiss) {
				return uuid.Nil, errors.New("unauthorized: invalid or expired stream ticket")
			}
			return uuid.Nil, errors.New("unauthorized: failed to validate stream ticket")
		}
		if ticketData.UserID == uuid.Nil || ticketData.EndpointID != endpointID {
			return uuid.Nil, errors.New("unauthorized: stream ticket does not match endpoint")
		}
		return ticketData.UserID, nil
	}

	return uuid.Nil, errors.New("unauthorized: Authorization header or single-use stream ticket required")
}
