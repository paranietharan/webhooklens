# WebHookLens — CV / Resume Bullets

Ready-to-paste project entry formatted to match **PulseWatch** and **CloudBin** on your resume:

---

**WebHookLens – Webhook Gateway, Inspector & Replay Platform** `github.com/paranietharan/webhooklens`
*Go, Chi, Next.js, TypeScript, PostgreSQL, Redis, Docker, Helm, GitHub Actions*

- Built a Go webhook gateway and Next.js live inspector supporting real-time SSE streaming (single-use Redis tickets), cursor-paginated log history, and one-click/bulk webhook replay.
- Implemented a PostgreSQL transactional outbox forwarder (`FOR UPDATE SKIP LOCKED`) with exponential backoff, Dead-Letter Queue (DLQ) retries, and socket-level SSRF protection (`net.Dialer.Control`) blocking private, loopback, and cloud metadata IPs.
- Added constant-time HMAC-SHA256 verification (Stripe, GitHub, Shopify, custom), Redis Lua sliding-window rate limiting, idempotency deduplication, structured `slog` + W3C `traceparent` logging, and Prometheus `/metrics` with Helm deployment manifests.
