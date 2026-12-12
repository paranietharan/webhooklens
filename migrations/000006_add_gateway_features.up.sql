-- Endpoint gateway configuration: signature verification, idempotency, rate limiting, retention
ALTER TABLE endpoints
    ADD COLUMN IF NOT EXISTS signature_provider VARCHAR(32) NOT NULL DEFAULT 'none',
    ADD COLUMN IF NOT EXISTS signature_header VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS signature_secret VARCHAR(512),
    ADD COLUMN IF NOT EXISTS signature_tolerance_seconds INT NOT NULL DEFAULT 300,
    ADD COLUMN IF NOT EXISTS idempotency_header VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS idempotency_ttl_seconds INT NOT NULL DEFAULT 86400,
    ADD COLUMN IF NOT EXISTS rate_limit_rpm INT NOT NULL DEFAULT 120,
    ADD COLUMN IF NOT EXISTS retention_days INT NOT NULL DEFAULT 30;

-- Webhook log metadata: signature status, idempotency deduplication, trace correlation
ALTER TABLE webhook_logs
    ADD COLUMN IF NOT EXISTS signature_status VARCHAR(16) NOT NULL DEFAULT 'unverified',
    ADD COLUMN IF NOT EXISTS idempotency_key VARCHAR(255),
    ADD COLUMN IF NOT EXISTS is_duplicate BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS trace_id VARCHAR(64) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_webhook_logs_idempotency
    ON webhook_logs(endpoint_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

-- Outbound forwarding targets per endpoint
CREATE TABLE IF NOT EXISTS forwarding_targets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    endpoint_id VARCHAR(32) NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
    name VARCHAR(255) NOT NULL,
    target_url TEXT NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    timeout_seconds INT NOT NULL DEFAULT 10,
    max_retries INT NOT NULL DEFAULT 5,
    custom_headers JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_forwarding_targets_endpoint
    ON forwarding_targets(endpoint_id);

-- Transactional outbox & dead-letter queue for outbound webhook deliveries
CREATE TABLE IF NOT EXISTS webhook_deliveries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    webhook_log_id UUID NOT NULL REFERENCES webhook_logs(id) ON DELETE CASCADE,
    endpoint_id VARCHAR(32) NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
    target_id UUID NOT NULL REFERENCES forwarding_targets(id) ON DELETE CASCADE,
    target_url TEXT NOT NULL,
    status VARCHAR(24) NOT NULL DEFAULT 'pending',
    attempt_count INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 5,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_status_code INT,
    last_error TEXT,
    trace_id VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_due
    ON webhook_deliveries(next_attempt_at ASC)
    WHERE status IN ('pending', 'retrying');

CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_endpoint_created
    ON webhook_deliveries(endpoint_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_endpoint_status
    ON webhook_deliveries(endpoint_id, status);

-- Per-attempt delivery audit log
CREATE TABLE IF NOT EXISTS delivery_attempts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    delivery_id UUID NOT NULL REFERENCES webhook_deliveries(id) ON DELETE CASCADE,
    attempt_number INT NOT NULL,
    status_code INT,
    latency_ms INT NOT NULL DEFAULT 0,
    response_body TEXT,
    error_message TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_delivery_attempts_delivery
    ON delivery_attempts(delivery_id, attempt_number ASC);
