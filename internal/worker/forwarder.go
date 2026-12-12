package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"webhooklens/internal/models"
	"webhooklens/internal/observability"
	"webhooklens/internal/security"
	"webhooklens/internal/store"
)

const (
	maxResponseSnippetBytes = 4096
	baseBackoffDuration     = 5 * time.Second
	maxBackoffDuration      = 1 * time.Hour
)

type ForwarderConfig struct {
	PollInterval time.Duration
	BatchSize    int
	Concurrency  int
}

// Forwarder polls the PostgreSQL transactional outbox (webhook_deliveries) using
// FOR UPDATE SKIP LOCKED and delivers webhooks asynchronously with SSRF protection,
// exponential backoff + jitter, and dead-letter queueing.
type Forwarder struct {
	store   store.Store
	logger  *slog.Logger
	metrics *observability.Metrics
	cfg     ForwarderConfig
	wg      sync.WaitGroup
}

func NewForwarder(store store.Store, cfg ForwarderConfig, logger *slog.Logger, metrics *observability.Metrics) *Forwarder {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 1 * time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 20
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 8
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Forwarder{
		store:   store,
		logger:  logger,
		metrics: metrics,
		cfg:     cfg,
	}
}

func (f *Forwarder) Start(ctx context.Context) {
	f.wg.Add(1)
	go f.run(ctx)
	f.logger.Info("forwarder_started",
		"poll_interval_ms", f.cfg.PollInterval.Milliseconds(),
		"batch_size", f.cfg.BatchSize,
		"concurrency", f.cfg.Concurrency,
	)
}

func (f *Forwarder) Wait() {
	f.wg.Wait()
	f.logger.Info("forwarder_stopped")
}

func (f *Forwarder) run(ctx context.Context) {
	defer f.wg.Done()

	ticker := time.NewTicker(f.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			f.processBatch(ctx)
		}
	}
}

func (f *Forwarder) processBatch(ctx context.Context) {
	due, err := f.store.Deliveries().ClaimDueDeliveries(ctx, f.cfg.BatchSize)
	if err != nil {
		if ctx.Err() == nil {
			f.logger.Error("forwarder_claim_failed", "error", err)
		}
		return
	}
	if len(due) == 0 {
		return
	}

	sem := make(chan struct{}, f.cfg.Concurrency)
	var batchWG sync.WaitGroup

	for _, item := range due {
		batchWG.Add(1)
		sem <- struct{}{}
		go func(d *models.DueDelivery) {
			defer batchWG.Done()
			defer func() { <-sem }()
			f.executeDelivery(ctx, d)
		}(item)
	}

	batchWG.Wait()
}

func (f *Forwarder) executeDelivery(ctx context.Context, item *models.DueDelivery) {
	timeout := time.Duration(item.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	statusCode, respSnippet, execErr := f.sendRequest(reqCtx, item, timeout)
	latency := time.Since(start)

	attempt := &models.DeliveryAttempt{
		DeliveryID:    item.Delivery.ID,
		AttemptNumber: item.Delivery.AttemptCount,
		StatusCode:    statusCode,
		LatencyMS:     int(latency.Milliseconds()),
		ResponseBody:  respSnippet,
	}
	var lastErr *string
	if execErr != nil {
		msg := execErr.Error()
		attempt.ErrorMessage = &msg
		lastErr = &msg
	}

	succeeded := execErr == nil && statusCode != nil && *statusCode >= 200 && *statusCode < 300

	var newStatus string
	var nextAttempt time.Time
	if succeeded {
		newStatus = models.DeliveryStatusDelivered
		nextAttempt = time.Now().UTC()
	} else if item.Delivery.AttemptCount >= item.Delivery.MaxAttempts {
		newStatus = models.DeliveryStatusDeadLetter
		nextAttempt = time.Now().UTC()
	} else {
		newStatus = models.DeliveryStatusRetrying
		nextAttempt = time.Now().UTC().Add(computeBackoffWithJitter(item.Delivery.AttemptCount))
	}

	saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer saveCancel()

	if err := f.store.Deliveries().CompleteDeliveryAttempt(
		saveCtx,
		item.Delivery.ID,
		attempt,
		newStatus,
		nextAttempt,
		statusCode,
		lastErr,
	); err != nil {
		f.logger.Error("forwarder_save_attempt_failed",
			"delivery_id", item.Delivery.ID,
			"endpoint_id", item.Delivery.EndpointID,
			"error", err,
		)
		return
	}

	if f.metrics != nil {
		f.metrics.RecordDelivery(newStatus, latency)
	}

	f.logger.Info("webhook_delivery_attempt",
		"delivery_id", item.Delivery.ID,
		"endpoint_id", item.Delivery.EndpointID,
		"target_url", item.Delivery.TargetURL,
		"attempt", item.Delivery.AttemptCount,
		"max_attempts", item.Delivery.MaxAttempts,
		"status", newStatus,
		"latency_ms", latency.Milliseconds(),
		"trace_id", item.Delivery.TraceID,
	)
}

func (f *Forwarder) sendRequest(ctx context.Context, item *models.DueDelivery, timeout time.Duration) (*int, *string, error) {
	if err := security.ValidateTargetURL(ctx, item.Delivery.TargetURL); err != nil {
		return nil, nil, err
	}

	method := item.Log.Method
	if method == "" {
		method = http.MethodPost
	}

	req, err := http.NewRequestWithContext(ctx, method, item.Delivery.TargetURL, bytes.NewReader(item.Log.Body))
	if err != nil {
		return nil, nil, err
	}

	// Copy safe original headers
	copyCapturedHeaders(req.Header, item.Log.Headers)

	// Apply custom target headers (override if present)
	if len(item.CustomHeaders) > 0 {
		var custom map[string]string
		if err := json.Unmarshal(item.CustomHeaders, &custom); err == nil {
			for k, v := range custom {
				if strings.TrimSpace(k) != "" {
					req.Header.Set(k, v)
				}
			}
		}
	}

	// Standard WebHookLens delivery metadata & W3C trace propagation
	req.Header.Set("X-WebHookLens-Delivery-ID", item.Delivery.ID.String())
	req.Header.Set("X-WebHookLens-Log-ID", item.Delivery.WebhookLogID.String())
	req.Header.Set("X-WebHookLens-Attempt", fmt.Sprintf("%d", item.Delivery.AttemptCount))
	if item.Delivery.TraceID != "" {
		req.Header.Set("X-WebHookLens-Trace-ID", item.Delivery.TraceID)
	}

	client := security.NewSafeHTTPClient(timeout)
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSnippetBytes))
	snippet := string(bodyBytes)
	code := resp.StatusCode

	if code < 200 || code >= 300 {
		return &code, &snippet, fmt.Errorf("downstream returned HTTP %d", code)
	}
	return &code, &snippet, nil
}

func copyCapturedHeaders(dst http.Header, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	skip := map[string]bool{
		"host":              true,
		"content-length":    true,
		"connection":        true,
		"transfer-encoding": true,
		"accept-encoding":   true,
	}
	for k, v := range parsed {
		if skip[strings.ToLower(k)] {
			continue
		}
		switch val := v.(type) {
		case string:
			if val != "[REDACTED]" {
				dst.Set(k, val)
			}
		case []any:
			for _, item := range val {
				if s, ok := item.(string); ok && s != "[REDACTED]" {
					dst.Add(k, s)
				}
			}
		}
	}
}

// computeBackoffWithJitter computes exponential backoff (5s, 10s, 20s, 40s, ...)
// with +/- 25% jitter, capped at maxBackoffDuration.
func computeBackoffWithJitter(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	mult := math.Pow(2, float64(attempt-1))
	delay := time.Duration(float64(baseBackoffDuration) * mult)
	if delay > maxBackoffDuration || delay <= 0 {
		delay = maxBackoffDuration
	}
	jitterRange := float64(delay) * 0.25
	jitter := time.Duration((rand.Float64()*2 - 1) * jitterRange)
	return delay + jitter
}
