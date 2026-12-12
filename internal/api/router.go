package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"webhooklens/internal/api/docs"
	"webhooklens/internal/api/handlers"
	"webhooklens/internal/api/middleware"
	"webhooklens/internal/cache"
	"webhooklens/internal/config"
	"webhooklens/internal/mailer"
	"webhooklens/internal/observability"
	"webhooklens/internal/store"
	"webhooklens/internal/worker"
)

const maxManagementBodyBytes = 1 << 20 // 1 MB cap for JSON auth/management endpoints

type RouterDependencies struct {
	Store       store.Store
	Cache       cache.Cache
	WorkerPool  *worker.Pool
	Config      *config.Config
	Mailer      mailer.Mailer
	ShutdownCtx context.Context
	Logger      *slog.Logger
	Metrics     *observability.Metrics
}

func NewRouter(deps RouterDependencies) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	metrics := deps.Metrics
	if metrics == nil {
		metrics = observability.NewMetrics()
	}

	r := chi.NewRouter()

	// Base middlewares applied to all routes (no global request timeout so SSE streams stay open)
	r.Use(chimiddleware.RequestID)
	if deps.Config.TrustProxy {
		r.Use(chimiddleware.RealIP)
	}
	r.Use(middleware.SecurityHeadersMiddleware)
	r.Use(observability.TraceMiddleware)
	r.Use(observability.RequestLoggingMiddleware(logger, metrics))
	r.Use(chimiddleware.Recoverer)

	// CORS configuration driven by environment (never combine wildcard "*" with AllowCredentials)
	allowedOrigins := deps.Config.CORSAllowedOrigins
	if len(allowedOrigins) == 0 {
		allowedOrigins = []string{"http://localhost:3000"}
	}
	allowCredentials := true
	for _, origin := range allowedOrigins {
		if origin == "*" {
			allowCredentials = false
			break
		}
	}

	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   allowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "traceparent"},
		ExposedHeaders:   []string{"Link", "Content-Length", "traceparent", "X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset"},
		AllowCredentials: allowCredentials,
		MaxAge:           300,
	}))

	// Handlers
	authHandler := handlers.NewAuthHandler(deps.Store, deps.Config, deps.Mailer)
	endpointHandler := handlers.NewEndpointHandler(deps.Store, deps.Cache, deps.Config)
	ingestionHandler := handlers.NewIngestionHandler(deps.Store, deps.Cache, deps.WorkerPool, deps.Config, metrics)
	streamHandler := handlers.NewStreamHandler(deps.Store, deps.Cache, deps.Config, deps.ShutdownCtx, metrics)
	forwardingHandler := handlers.NewForwardingHandler(deps.Store)
	replayHandler := handlers.NewReplayHandler(deps.Store)

	// Real-time SSE Stream Route (exempt from 60s request timeout middleware)
	r.Get("/api/endpoints/{endpoint_id}/stream", streamHandler.Stream)

	// Prometheus metrics endpoint (optionally protected by METRICS_TOKEN)
	r.With(middleware.OptionalBearerAuthMiddleware(deps.Config.MetricsToken)).Get("/metrics", metrics.Handler())

	// OpenAPI & Swagger UI (enabled in dev by default, gated via ENABLE_SWAGGER in production)
	if deps.Config.EnableSwagger {
		r.Get("/openapi.yaml", docs.SpecHandler)
		r.Get("/swagger", docs.SwaggerUIHandler)
		r.Get("/swagger/", docs.SwaggerUIHandler)
	}

	// Standard request/response routes with 60s timeout protection
	r.Group(func(standard chi.Router) {
		standard.Use(chimiddleware.Timeout(60 * time.Second))

		// Liveness probe (process alive)
		standard.Get("/livez", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"alive"}`))
		})

		// Readiness probe (PostgreSQL + Redis healthy)
		readyHandler := func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()

			dbErr := deps.Store.Ping(ctx)
			redisErr := deps.Cache.Ping(ctx)

			if dbErr != nil || redisErr != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"status":"degraded","postgres":"` + errStatus(dbErr) + `","redis":"` + errStatus(redisErr) + `"}`))
				return
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"healthy","postgres":"connected","redis":"connected"}`))
		}
		standard.Get("/readyz", readyHandler)
		standard.Get("/healthz", readyHandler)

		// Webhook Ingestion Route - handles any HTTP method (POST, GET, PUT, etc.)
		standard.HandleFunc("/w/{endpoint_id}", ingestionHandler.Ingest)

		// API Routes (1 MB body size cap on all JSON auth & management routes)
		standard.Route("/api", func(api chi.Router) {
			api.Use(middleware.MaxBodySizeMiddleware(maxManagementBodyBytes))

			// Public Auth Routes with per-IP rate limiting
			api.Route("/auth", func(auth chi.Router) {
				auth.Use(middleware.IPRateLimitMiddleware(deps.Cache, deps.Config.AuthRateLimitRPM, deps.Config.TrustProxy))
				auth.Post("/register", authHandler.Register)
				auth.Get("/verify-email", authHandler.VerifyEmail)
				auth.Post("/resend-verification", authHandler.ResendVerification)
				auth.Post("/login", authHandler.Login)
			})

			// Protected Management Routes
			api.Group(func(protected chi.Router) {
				protected.Use(middleware.AuthMiddleware(deps.Config.JWTSecret))

				protected.Get("/auth/me", authHandler.Me)

				protected.Route("/endpoints", func(ep chi.Router) {
					ep.Post("/", endpointHandler.Create)
					ep.Get("/", endpointHandler.List)

					ep.Route("/{endpoint_id}", func(item chi.Router) {
						item.Get("/", endpointHandler.Get)
						item.Patch("/", endpointHandler.Update)
						item.Delete("/", endpointHandler.Delete)

						item.Post("/toggle-auth", endpointHandler.ToggleAuth)
						item.Post("/toggle-active", endpointHandler.ToggleActive)
						item.Post("/regenerate-token", endpointHandler.RegenerateToken)
						item.Post("/stream-ticket", streamHandler.CreateTicket)

						// Captured webhook logs & replay
						item.Get("/logs", endpointHandler.ListLogs)
						item.Delete("/logs", endpointHandler.ClearLogs)
						item.Post("/logs/replay-bulk", replayHandler.BulkReplayLogs)
						item.Get("/logs/{log_id}", endpointHandler.GetLog)
						item.Post("/logs/{log_id}/replay", replayHandler.ReplayLog)

						// Forwarding targets
						item.Post("/targets", forwardingHandler.CreateTarget)
						item.Get("/targets", forwardingHandler.ListTargets)
						item.Patch("/targets/{target_id}", forwardingHandler.UpdateTarget)
						item.Delete("/targets/{target_id}", forwardingHandler.DeleteTarget)

						// Outbox deliveries, attempt history & DLQ retry
						item.Get("/deliveries", forwardingHandler.ListDeliveries)
						item.Get("/deliveries/{delivery_id}/attempts", forwardingHandler.ListDeliveryAttempts)
						item.Post("/deliveries/{delivery_id}/retry", forwardingHandler.RetryDelivery)
					})
				})
			})
		})
	})

	return r
}

func errStatus(err error) string {
	if err != nil {
		return "disconnected"
	}
	return "connected"
}
