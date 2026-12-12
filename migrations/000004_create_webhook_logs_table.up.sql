CREATE TABLE IF NOT EXISTS webhook_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    endpoint_id VARCHAR(32) NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
    method VARCHAR(16) NOT NULL,
    headers JSONB NOT NULL DEFAULT '{}'::jsonb,
    query_params JSONB NOT NULL DEFAULT '{}'::jsonb,
    body BYTEA,
    ip_address VARCHAR(45) NOT NULL,
    signature_status VARCHAR(16) NOT NULL DEFAULT 'unverified',
    idempotency_key VARCHAR(255),
    is_duplicate BOOLEAN NOT NULL DEFAULT FALSE,
    trace_id VARCHAR(64) NOT NULL DEFAULT '',
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_webhook_logs_endpoint_received_id
    ON webhook_logs(endpoint_id, received_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_logs_idempotency
    ON webhook_logs(endpoint_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
