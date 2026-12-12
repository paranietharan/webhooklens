package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"webhooklens/internal/api/middleware"
	"webhooklens/internal/models"
	"webhooklens/internal/observability"
	"webhooklens/internal/security"
	"webhooklens/internal/store"
)

const (
	maxReplayResponseBytes = 16 * 1024
	bulkReplayConcurrency  = 5
)

type ReplayHandler struct {
	store store.Store
}

func NewReplayHandler(store store.Store) *ReplayHandler {
	return &ReplayHandler{store: store}
}

type replayRequest struct {
	TargetURL      string            `json:"target_url"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	CustomHeaders  map[string]string `json:"custom_headers"`
}

type bulkReplayRequest struct {
	TargetURL      string            `json:"target_url"`
	LogIDs         []uuid.UUID       `json:"log_ids"`
	From           *time.Time        `json:"from"`
	To             *time.Time        `json:"to"`
	Method         string            `json:"method"`
	Limit          int               `json:"limit"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	CustomHeaders  map[string]string `json:"custom_headers"`
}

type replayResult struct {
	LogID        uuid.UUID           `json:"log_id"`
	TargetURL    string              `json:"target_url"`
	Success      bool                `json:"success"`
	StatusCode   int                 `json:"status_code,omitempty"`
	LatencyMS    int64               `json:"latency_ms"`
	Headers      map[string][]string `json:"headers,omitempty"`
	ResponseBody string              `json:"response_body,omitempty"`
	Error        string              `json:"error,omitempty"`
}

func (h *ReplayHandler) ReplayLog(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok || userID == uuid.Nil {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	ep, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}
	if ep.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	logID, err := uuid.Parse(chi.URLParam(r, "log_id"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid log ID")
		return
	}

	var req replayRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	req.TargetURL = strings.TrimSpace(req.TargetURL)
	if err := security.ValidateTargetURL(r.Context(), req.TargetURL); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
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

	timeout := normalizeTimeout(req.TimeoutSeconds)
	res := executeReplay(r.Context(), logEntry, req.TargetURL, timeout, req.CustomHeaders)
	respondJSON(w, http.StatusOK, res)
}

func (h *ReplayHandler) BulkReplayLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.GetUserID(r.Context())
	if !ok || userID == uuid.Nil {
		respondError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	endpointID := chi.URLParam(r, "endpoint_id")
	ep, err := h.store.Endpoints().GetByID(r.Context(), endpointID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respondError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		respondError(w, http.StatusInternalServerError, "failed to retrieve endpoint")
		return
	}
	if ep.UserID != userID {
		respondError(w, http.StatusForbidden, "access denied")
		return
	}

	var req bulkReplayRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	req.TargetURL = strings.TrimSpace(req.TargetURL)
	if err := security.ValidateTargetURL(r.Context(), req.TargetURL); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	logs, err := h.store.WebhookLogs().ListForReplay(r.Context(), endpointID, store.LogReplayFilter{
		LogIDs: req.LogIDs,
		From:   req.From,
		To:     req.To,
		Method: req.Method,
		Limit:  req.Limit,
	})
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to query logs for replay")
		return
	}

	timeout := normalizeTimeout(req.TimeoutSeconds)
	results := make([]replayResult, len(logs))
	sem := make(chan struct{}, bulkReplayConcurrency)
	var wg sync.WaitGroup

	for i, entry := range logs {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, logItem *models.WebhookLog) {
			defer wg.Done()
			defer func() { <-sem }()
			results[idx] = executeReplay(r.Context(), logItem, req.TargetURL, timeout, req.CustomHeaders)
		}(i, entry)
	}
	wg.Wait()

	succeeded := 0
	for _, res := range results {
		if res.Success {
			succeeded++
		}
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"total":     len(results),
		"succeeded": succeeded,
		"failed":    len(results) - succeeded,
		"results":   results,
	})
}

func executeReplay(ctx context.Context, logEntry *models.WebhookLog, targetURL string, timeout time.Duration, customHeaders map[string]string) replayResult {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	method := logEntry.Method
	if method == "" {
		method = http.MethodPost
	}

	req, err := http.NewRequestWithContext(reqCtx, method, targetURL, bytes.NewReader(logEntry.Body))
	if err != nil {
		return replayResult{LogID: logEntry.ID, TargetURL: targetURL, Error: err.Error()}
	}

	// Copy safe captured headers
	if len(logEntry.Headers) > 0 {
		var parsed map[string]any
		if err := json.Unmarshal(logEntry.Headers, &parsed); err == nil {
			skip := map[string]bool{
				"host": true, "content-length": true, "connection": true,
				"transfer-encoding": true, "accept-encoding": true,
			}
			for k, v := range parsed {
				if skip[strings.ToLower(k)] {
					continue
				}
				switch val := v.(type) {
				case string:
					if val != "[REDACTED]" {
						req.Header.Set(k, val)
					}
				case []any:
					for _, item := range val {
						if s, ok := item.(string); ok && s != "[REDACTED]" {
							req.Header.Add(k, s)
						}
					}
				}
			}
		}
	}

	for k, v := range customHeaders {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}

	req.Header.Set("X-WebHookLens-Replay", "true")
	req.Header.Set("X-WebHookLens-Log-ID", logEntry.ID.String())
	if tp := observability.TraceparentFromContext(ctx); tp != "" {
		req.Header.Set("traceparent", tp)
	}

	start := time.Now()
	client := security.NewSafeHTTPClient(timeout)
	resp, err := client.Do(req)
	latency := time.Since(start)
	if err != nil {
		return replayResult{
			LogID:     logEntry.ID,
			TargetURL: targetURL,
			LatencyMS: latency.Milliseconds(),
			Error:     err.Error(),
		}
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxReplayResponseBytes))
	return replayResult{
		LogID:        logEntry.ID,
		TargetURL:    targetURL,
		Success:      resp.StatusCode >= 200 && resp.StatusCode < 300,
		StatusCode:   resp.StatusCode,
		LatencyMS:    latency.Milliseconds(),
		Headers:      resp.Header,
		ResponseBody: string(bodyBytes),
	}
}

func normalizeTimeout(sec int) time.Duration {
	if sec <= 0 {
		return 10 * time.Second
	}
	if sec > 30 {
		return 30 * time.Second
	}
	return time.Duration(sec) * time.Second
}
