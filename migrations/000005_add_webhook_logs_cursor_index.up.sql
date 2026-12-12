CREATE INDEX IF NOT EXISTS idx_webhook_logs_endpoint_received_id
    ON webhook_logs(endpoint_id, received_at DESC, id DESC);
