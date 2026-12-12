# WebHookLens

WebHookLens is a Go backend API for capturing, verifying, inspecting, forwarding, and replaying incoming webhooks in real time. Built with Go (`chi/v5`), PostgreSQL (`pgx/v5`), and Redis, it supports HMAC signature verification, idempotent deduplication, sliding-window rate limiting, transactional outbox forwarding with retries and DLQ, Server-Sent Events (SSE), and interactive Swagger/OpenAPI documentation.
