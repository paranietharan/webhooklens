# WebHookLens

WebHookLens is a real-time **Webhook Gateway, Inspector, and Replay Platform** built with **Go (`chi/v5`)**, **PostgreSQL (`pgx/v5`)**, **Redis**, and **Next.js (TypeScript)**. It durably captures incoming webhooks, verifies HMAC signatures, deduplicates retries, streams live events over Server-Sent Events (SSE), and forwards payloads to downstream targets with exponential backoff, SSRF protection, and a Dead-Letter Queue (DLQ).

## Architecture

```mermaid
flowchart LR
    Sender["Webhook Sender (Stripe / GitHub / POS)"] -->|"ANY /w/{endpoint_id}"| API["Go API (chi/v5)"]
    API -->|"Rate Limit (Lua) + Idempotency + Cache"| Redis[("Redis")]
    API -->|"Atomic TX: webhook_logs + webhook_deliveries"| PG[("PostgreSQL")]
    API -->|"Async Publish"| PubSub["Redis Pub/Sub"]
    PubSub -->|"SSE (?ticket=)"| UI["Next.js Live Inspector"]
    PG -->|"FOR UPDATE SKIP LOCKED"| Fwd["Outbox Forwarder (SSRF-Safe)"]
    Fwd -->|"Exponential Backoff + Jitter"| Target["Downstream Target"]
    Fwd -->|"Max Retries Exhausted"| DLQ["Dead-Letter Queue"]
```

## Key Features

- **Durable Transactional Outbox & Horizontal Scaling**: Persists incoming webhooks and enqueues outbound delivery jobs atomically in PostgreSQL; workers claim batches with `FOR UPDATE SKIP LOCKED` so multiple API replicas scale without duplicate delivery.
- **Reliable Forwarding & DLQ**: Configurable per-endpoint forwarding targets with exponential backoff + jitter, per-attempt latency/status history, and one-click DLQ retry.
- **SSRF Protection**: Validates target URLs, resolves DNS, enforces a `net.Dialer.Control` socket-level IP filter (blocking RFC1918, loopback, link-local, CGNAT, and cloud metadata `169.254.169.254` against DNS rebinding), and re-validates redirects.
- **HMAC Signature Verification**: Constant-time SHA-256 verification for **Stripe** (with timestamp replay window), **GitHub**, **Shopify**, and **Custom** headers.
- **Idempotency & Deduplication**: Configurable deduplication header backed by Redis `SET NX EX`; duplicate deliveries are logged and flagged without double-forwarding.
- **Per-Endpoint Sliding-Window Rate Limiting**: Atomic Redis Lua sliding-window limiter returning `429 Too Many Requests`, `Retry-After`, and `X-RateLimit-*` headers.
- **Real-Time SSE Streaming**: Single-use Redis stream tickets (`POST /api/endpoints/{id}/stream-ticket`), exempt from HTTP write timeouts, with graceful server shutdown notifications.
- **One-Click & Concurrent Bulk Replay**: Replay captured webhooks to any SSRF-validated target URL and inspect downstream status, headers, body, and latency.
- **Observability & Operations**: Structured JSON logging (`log/slog`), W3C `traceparent` propagation, Prometheus `/metrics`, Kubernetes `/livez` and `/readyz` probes, automated retention cleanup, OpenAPI 3.0 spec ([openapi.yaml](openapi.yaml)), and a Helm chart ([deploy/helm/webhooklens](deploy/helm/webhooklens)).

## Quick Start

### 1. Start PostgreSQL, Redis, and Mailpit
```bash
cp .env.example .env
make docker-up
```

### 2. Run Database Migrations & Start the Go API
```bash
make migrate-up
make dev
```
The API listens on `http://localhost:8080` (Prometheus metrics at `/metrics`, Mailpit at `http://localhost:8025`).

### 3. Start the Next.js Dashboard
```bash
cd web
cp .env.example .env.local
npm install
npm run dev
```
Open `http://localhost:3000`.

## Testing & Load Testing

```bash
# Run unit tests with the race detector
make test

# Run k6 ingestion benchmark
ENDPOINT_ID=<your-endpoint-id> make loadtest
```

## Kubernetes Deployment (Helm)

```bash
helm upgrade --install webhooklens ./deploy/helm/webhooklens \
  --set env.CORS_ALLOWED_ORIGINS="https://your-domain.com"
```
