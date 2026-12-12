package main

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
	"webhooklens/internal/config"
)

var (
	demoUserID   = uuid.MustParse("11111111-1111-1111-1111-111111111111")
	demoTargetID = uuid.MustParse("22222222-2222-2222-2222-222222222222")
	demoLog1ID   = uuid.MustParse("33333333-3333-3333-3333-333333333331")
	demoLog2ID   = uuid.MustParse("33333333-3333-3333-3333-333333333332")
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	dbURL := config.LoadDatabaseURL()

	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		logger.Error("seed_db_open_failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		logger.Error("seed_db_ping_failed", "error", err)
		os.Exit(1)
	}

	passwordHash, err := bcrypt.GenerateFromPassword([]byte("Password123!"), bcrypt.DefaultCost)
	if err != nil {
		logger.Error("seed_bcrypt_failed", "error", err)
		os.Exit(1)
	}

	// 1. Seed verified demo user
	if _, err := db.ExecContext(ctx, `
		INSERT INTO users (id, first_name, last_name, email, password_hash, is_verified)
		VALUES ($1, 'Demo', 'Engineer', 'demo@webhooklens.local', $2, TRUE)
		ON CONFLICT (email) DO NOTHING;
	`, demoUserID, string(passwordHash)); err != nil {
		logger.Error("seed_user_failed", "error", err)
		os.Exit(1)
	}

	// Fetch actual user ID in case demo@webhooklens.local already existed with a different UUID
	var actualUserID uuid.UUID
	if err := db.QueryRowContext(ctx, `SELECT id FROM users WHERE email = 'demo@webhooklens.local';`).Scan(&actualUserID); err != nil {
		logger.Error("seed_user_lookup_failed", "error", err)
		os.Exit(1)
	}

	// 2. Seed demo webhook endpoints
	if _, err := db.ExecContext(ctx, `
		INSERT INTO endpoints (
			id, user_id, name, require_auth, auth_token, is_active,
			signature_provider, signature_header, signature_secret, signature_tolerance_seconds,
			idempotency_header, idempotency_ttl_seconds, rate_limit_rpm, retention_days
		)
		VALUES
			('demo-stripe-orders', $1, 'Stripe Orders Webhook', FALSE, NULL, TRUE,
			 'stripe', '', 'whsec_demo_stripe_secret', 300, 'Idempotency-Key', 86400, 120, 30),
			('demo-pos-events', $1, 'POS Vendor Events', TRUE, 'demo-webhook-secret-token', TRUE,
			 'none', '', NULL, 300, 'X-Webhook-ID', 86400, 240, 30)
		ON CONFLICT (id) DO NOTHING;
	`, actualUserID); err != nil {
		logger.Error("seed_endpoints_failed", "error", err)
		os.Exit(1)
	}

	// 3. Seed demo forwarding target
	if _, err := db.ExecContext(ctx, `
		INSERT INTO forwarding_targets (id, endpoint_id, name, target_url, is_active, timeout_seconds, max_retries, custom_headers)
		VALUES ($1, 'demo-stripe-orders', 'HTTPBin Echo Target', 'https://httpbin.org/post', TRUE, 10, 5, '{"X-Forwarded-By":"WebHookLens"}'::jsonb)
		ON CONFLICT (id) DO NOTHING;
	`, demoTargetID); err != nil {
		logger.Error("seed_target_failed", "error", err)
		os.Exit(1)
	}

	// 4. Seed sample captured webhook logs
	if _, err := db.ExecContext(ctx, `
		INSERT INTO webhook_logs (
			id, endpoint_id, method, headers, query_params, body, ip_address,
			signature_status, idempotency_key, is_duplicate, trace_id, received_at
		)
		VALUES
			($1, 'demo-stripe-orders', 'POST',
			 '{"Content-Type":"application/json","User-Agent":"Stripe/1.0"}'::jsonb,
			 '{}'::jsonb,
			 '{"event":"payment_intent.succeeded","order_id":"ord_1001","amount":4250,"currency":"USD"}'::bytea,
			 '203.0.113.10', 'valid', 'evt_demo_1001', FALSE, '00000000000000000000000000000001', NOW() - INTERVAL '5 minutes'),
			($2, 'demo-pos-events', 'POST',
			 '{"Content-Type":"application/json","Authorization":"[REDACTED]"}'::jsonb,
			 '{"source":"pos"}'::jsonb,
			 '{"event":"table.settled","table_id":"T-12","total":8900,"currency":"AED"}'::bytea,
			 '203.0.113.20', 'unverified', 'pos_demo_2001', FALSE, '00000000000000000000000000000002', NOW() - INTERVAL '2 minutes')
		ON CONFLICT (id) DO NOTHING;
	`, demoLog1ID, demoLog2ID); err != nil {
		logger.Error("seed_logs_failed", "error", err)
		os.Exit(1)
	}

	logger.Info("database_seeded_successfully",
		"demo_email", "demo@webhooklens.local",
		"demo_password", "Password123!",
		"endpoints", "demo-stripe-orders, demo-pos-events",
	)
}
