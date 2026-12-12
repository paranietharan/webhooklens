package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"
)

type ctxKey string

const (
	traceIDKey     ctxKey = "trace_id"
	traceparentKey ctxKey = "traceparent"
)

// NewLogger constructs a structured slog.Logger outputting JSON (default) or text.
func NewLogger(format string) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}
	if strings.EqualFold(strings.TrimSpace(format), "text") {
		return slog.New(slog.NewTextHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, opts))
}

// TraceIDFromContext returns the W3C trace ID stored in ctx, if any.
func TraceIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(traceIDKey).(string); ok {
		return v
	}
	return ""
}

// TraceparentFromContext returns the W3C traceparent header stored in ctx, if any.
func TraceparentFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(traceparentKey).(string); ok {
		return v
	}
	return ""
}

// TraceMiddleware extracts an incoming W3C traceparent header or generates a new
// trace/span ID, attaches it to the request context, and echoes traceparent in the response.
func TraceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tp := strings.TrimSpace(r.Header.Get("traceparent"))
		traceID := parseTraceID(tp)
		if traceID == "" {
			traceID = randomHex(16)
			spanID := randomHex(8)
			tp = fmt.Sprintf("00-%s-%s-01", traceID, spanID)
		}

		ctx := context.WithValue(r.Context(), traceIDKey, traceID)
		ctx = context.WithValue(ctx, traceparentKey, tp)
		w.Header().Set("traceparent", tp)

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequestLoggingMiddleware emits structured slog access logs and updates HTTP metrics.
func RequestLoggingMiddleware(logger *slog.Logger, metrics *Metrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := chimiddleware.NewWrapResponseWriter(w, r.ProtoMajor)

			next.ServeHTTP(ww, r)

			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			duration := time.Since(start)

			if metrics != nil {
				metrics.RecordHTTPRequest(r.Method, status)
			}

			logger.Info("http_request",
				"request_id", chimiddleware.GetReqID(r.Context()),
				"trace_id", TraceIDFromContext(r.Context()),
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"bytes", ww.BytesWritten(),
				"duration_ms", duration.Milliseconds(),
				"remote_ip", r.RemoteAddr,
			)
		})
	}
}

func parseTraceID(traceparent string) string {
	// W3C traceparent format: version-traceid-parentid-flags (e.g. 00-<32hex>-<16hex>-01)
	parts := strings.Split(traceparent, "-")
	if len(parts) != 4 || len(parts[1]) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(parts[1]); err != nil {
		return ""
	}
	return parts[1]
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
