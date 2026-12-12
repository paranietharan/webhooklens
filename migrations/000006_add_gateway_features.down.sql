DROP TABLE IF EXISTS delivery_attempts;
DROP TABLE IF EXISTS webhook_deliveries;
DROP TABLE IF EXISTS forwarding_targets;

DROP INDEX IF EXISTS idx_webhook_logs_idempotency;

ALTER TABLE webhook_logs
    DROP COLUMN IF EXISTS trace_id,
    DROP COLUMN IF EXISTS is_duplicate,
    DROP COLUMN IF EXISTS idempotency_key,
    DROP COLUMN IF EXISTS signature_status;

ALTER TABLE endpoints
    DROP COLUMN IF EXISTS retention_days,
    DROP COLUMN IF EXISTS rate_limit_rpm,
    DROP COLUMN IF EXISTS idempotency_ttl_seconds,
    DROP COLUMN IF EXISTS idempotency_header,
    DROP COLUMN IF EXISTS signature_tolerance_seconds,
    DROP COLUMN IF EXISTS signature_secret,
    DROP COLUMN IF EXISTS signature_header,
    DROP COLUMN IF EXISTS signature_provider;
