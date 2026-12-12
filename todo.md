# WebHookLens — CV & Production Readiness Roadmap

> **Target Profile:** Software Engineer (~2.5 years of experience — Go, PostgreSQL, Redis, RabbitMQ, Webhooks, Kubernetes/EKS, Next.js/TypeScript).
>
> **Why this project matters on your CV:** Your experience at **QLUB** centers heavily on building Go/Python microservices, integrating 25+ POS vendors via webhooks, adding retries/idempotency, and debugging production webhook failures. Right now, WebHookLens is a clean webhook receiver/inspector, which reads like an early-career CRUD service. Completing this roadmap turns it into a **production-grade Webhook Gateway, Inspector & Replay Platform** that stands alongside **PulseWatch** and **CloudBin** on your resume.

---

## Phase 1: Fix Existing Bugs, Security Gaps & Repo Hygiene

Address these concrete issues in the current codebase before adding new features:

- [x] **Fix 60-second SSE disconnect bug**
  - `chimiddleware.Timeout(60 * time.Second)` in `internal/api/router.go` and `WriteTimeout: 60 * time.Second` in `cmd/server/main.go` forcibly terminate long-lived `/api/endpoints/{endpoint_id}/stream` connections after 60s.
  - Apply the request timeout middleware only to non-streaming routes and use `http.ResponseController` (or disable global `WriteTimeout` on the streaming route) so SSE connections stay alive indefinitely.
- [x] **Fix SSE authentication & ownership check (`internal/api/handlers/stream.go`)**
  - Remove the `&& userID != uuid.Nil` condition on the endpoint ownership check (a nil UUID should never bypass authorization).
  - Stop accepting long-lived JWTs in `?token=` query parameters (they leak into proxy/access logs and browser history). Issue short-lived (e.g., 30s), single-use SSE tickets stored in Redis via `POST /api/endpoints/{endpoint_id}/stream-ticket`.
- [x] **Fix insecure CORS configuration (`internal/api/router.go`)**
  - `AllowedOrigins: []string{"*"}` combined with `AllowCredentials: true` is invalid per the Fetch spec and unsafe. Load allowed origins from an environment variable (`CORS_ALLOWED_ORIGINS`).
- [x] **Fail fast on missing/weak secrets (`internal/config/config.go`)**
  - Remove the hardcoded fallback `JWT_SECRET` in non-dev environments and validate minimum key length (>= 32 bytes) at startup.
- [x] **Bound pagination & add cursor pagination (`internal/api/handlers/endpoints.go`)**
  - Enforce a strict max `limit` (e.g., `100`) on `ListLogs` so callers cannot request `?limit=10000000`.
  - Add keyset/cursor pagination (`received_at, id`) for consistent, fast scrolling over large log tables.
- [x] **Graceful SSE shutdown (`cmd/server/main.go`, `internal/api/handlers/stream.go`)**
  - Pass a server shutdown context into `StreamHandler` so active SSE streams close cleanly on `SIGINT`/`SIGTERM` instead of blocking `srv.Shutdown` until timeout.
- [x] **Clean up repository clutter**
  - Ensure `.idea/`, `.env`, and any non-project directories (e.g., `skills/`) are excluded from Git via `.gitignore` and removed from version control if tracked.

---

## Phase 2: Elevate Core Features (From "Webhook Logger" to "Webhook Platform")

These features directly mirror real-world backend engineering problems and make great interview talking points:

- [x] **Webhook Forwarding with Retries & Dead-Letter Queue (DLQ)**
  - Allow each endpoint to configure one or more destination target URLs.
  - Deliver captured webhooks asynchronously with configurable timeouts, exponential backoff with jitter, max retry attempts, and a DLQ for permanently failed deliveries.
  - Store per-attempt delivery logs (HTTP status, latency, error message, response snippet).
- [x] **SSRF Protection for Outbound Forwarding & Replay**
  - Validate destination URLs and resolve DNS prior to connecting (custom `net.Dialer` `Control` hook) to block private (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), loopback (`127.0.0.0/8`, `::1`), link-local, and cloud metadata (`169.254.169.254`) IPs—preventing DNS rebinding attacks.
- [x] **Webhook Signature Verification (HMAC)**
  - Support verifying incoming webhook signatures (custom HMAC-SHA256 header + popular provider presets like Stripe / GitHub / Shopify) with timestamp tolerance to reject replay attacks.
  - Record signature verification status (`valid`, `invalid`, `unverified`) on every captured log.
- [x] **Idempotency & Deduplication**
  - Support configurable deduplication headers (e.g., `Idempotency-Key`, `X-Webhook-ID`) backed by Redis/PostgreSQL so duplicate vendor deliveries are flagged and not forwarded twice.
- [x] **One-Click & Bulk Webhook Replay**
  - Add `POST /api/endpoints/{endpoint_id}/logs/{log_id}/replay` (and bulk replay by time range/filter) to resend captured payloads to a target URL and return the downstream response status, headers, body, and latency.
- [x] **Per-Endpoint Rate Limiting**
  - Add Redis-backed sliding-window or token-bucket rate limiting on `ANY /w/{endpoint_id}` returning `429 Too Many Requests` with `Retry-After` and `X-RateLimit-*` headers.
- [x] **Log Retention & Automated Cleanup**
  - Add configurable per-endpoint retention (e.g., 7/30 days) with a background cleanup job—or PostgreSQL time-based table partitioning on `received_at`—to prevent unbounded table growth.

---

## Phase 3: Architecture, Reliability & Observability

Demonstrate 2.5-year backend engineering maturity in how the system operates under load and in production:

- [x] **Durable Async Pipeline (Horizontal Scaling)**
  - Currently, `IngestionHandler` blocks waiting on an in-memory worker channel (`<-stored`), and Redis Pub/Sub is fire-and-forget.
  - Separate concerns cleanly: persist incoming webhooks durably in PostgreSQL, then publish forwarding jobs via a **transactional outbox** (using `FOR UPDATE SKIP LOCKED` or RabbitMQ / Redis Streams) so multiple API replicas can scale horizontally without losing jobs on crash.
- [x] **Structured Logging (`log/slog`)**
  - Replace all `log.Printf` calls with `log/slog` JSON logging, attaching `request_id`, `endpoint_id`, `log_id`, HTTP status, and duration to every log line.
- [x] **Prometheus Metrics & Health Probes**
  - Split `/healthz` into `/livez` (process alive) and `/readyz` (PostgreSQL + Redis healthy).
  - Expose `/metrics` with `prometheus/client_golang`: ingestion request rate/latency, queue depth, worker processing latency, DB errors, active SSE connections, and forwarding success/retry/DLQ counters.
- [x] **OpenTelemetry Tracing (Optional Bonus)**
  - Propagate trace context from ingestion (`POST /w/{endpoint_id}`) through worker persistence and outbound forwarding so end-to-end latency is traceable in Jaeger/Tempo.

---

## Phase 4: Full-Stack Dashboard (Next.js + TypeScript)

Matches the **React, Next.js, TypeScript** skills on your CV and makes the project visually compelling to recruiters:

- [x] **Web UI (`web/` directory)**
  - Authentication flow (register, verify email, login).
  - Endpoint management: create/edit/pause endpoints, toggle auth, rotate tokens, configure forwarding targets & HMAC secrets.
  - **Live Inspector**: real-time SSE event feed with connection status indicator, search/filter by HTTP method/status/body, pretty-printed JSON payload viewer, redacted header badges, and one-click **Replay** button with response viewer.

---

## Phase 5: Testing, CI/CD & Cloud Deployment

- [x] **Comprehensive Test Suite**
  - Unit tests (table-driven) for header redaction, HMAC signature verification, SSRF IP blocker, rate limiter, and worker pool graceful drain.
  - Integration tests using `testcontainers-go` against real PostgreSQL and Redis instances covering auth, ingestion, SSE streaming, forwarding retries, and replay.
  - Run with `go test -race -cover ./...`.
- [x] **CI/CD with GitHub Actions**
  - Add `.github/workflows/ci.yml`: `golangci-lint`, `go vet`, `go test -race`, SQL migration up/down verification, and multi-arch Docker image build (`linux/amd64`, `linux/arm64`).
  - Once `.github/workflows/` exists, add `package-ecosystem: github-actions` to `.github/dependabot.yml`.
- [x] **API Documentation & Developer Experience**
  - Add an `openapi.yaml` (OpenAPI 3.0) spec and a `Makefile` (`make dev`, `make migrate-up`, `make test`, `make lint`).
- [x] **Production Deployment**
  - Provide Kubernetes manifests / Helm chart (or Terraform + AWS EKS config, consistent with PulseWatch) and optionally host a live demo URL.

---

## Phase 6: Benchmarking, README & CV Integration

- [x] **Load Test & Benchmark**
  - Run `k6` or `vegeta` against `/w/{endpoint_id}` and concurrent SSE subscribers; record reproducible numbers (sustained RPS, p50/p95/p99 latency, memory footprint, zero dropped webhooks during graceful shutdown).
- [x] **Finalize `README.md`**
  - Expand `README.md` with an architecture diagram (Mermaid), feature highlights, benchmark results, live dashboard screenshots/GIF, quick start, and API reference.
- [x] **Add to CV**
  - Draft 2–3 concise, impact-focused bullets matching the style of **PulseWatch** and **CloudBin** on your resume, highlighting the strongest technical work (e.g., *durable ingestion + transactional outbox forwarding with exponential backoff & DLQ, HMAC signature verification, SSRF-safe replay, Redis-backed rate limiting & SSE streaming, and real benchmark metrics*).
