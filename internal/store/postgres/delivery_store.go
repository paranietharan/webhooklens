package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"webhooklens/internal/models"
	"webhooklens/internal/store"
)

type deliveryStore struct {
	db *sql.DB
}

func NewDeliveryStore(db *sql.DB) store.DeliveryStore {
	return &deliveryStore{db: db}
}

func (s *deliveryStore) CreateTarget(ctx context.Context, target *models.ForwardingTarget) error {
	if target.ID == uuid.Nil {
		target.ID = uuid.New()
	}
	if target.TimeoutSeconds <= 0 {
		target.TimeoutSeconds = 10
	}
	if target.MaxRetries <= 0 {
		target.MaxRetries = 5
	}
	if len(target.CustomHeaders) == 0 {
		target.CustomHeaders = []byte(`{}`)
	}

	query := `
		INSERT INTO forwarding_targets (
			id, endpoint_id, name, target_url, is_active, timeout_seconds, max_retries, custom_headers
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING created_at, updated_at;
	`
	return s.db.QueryRowContext(
		ctx,
		query,
		target.ID,
		target.EndpointID,
		target.Name,
		target.TargetURL,
		target.IsActive,
		target.TimeoutSeconds,
		target.MaxRetries,
		target.CustomHeaders,
	).Scan(&target.CreatedAt, &target.UpdatedAt)
}

func (s *deliveryStore) GetTargetByID(ctx context.Context, targetID uuid.UUID, endpointID string) (*models.ForwardingTarget, error) {
	query := `
		SELECT id, endpoint_id, name, target_url, is_active, timeout_seconds, max_retries, custom_headers, created_at, updated_at
		FROM forwarding_targets
		WHERE id = $1 AND endpoint_id = $2;
	`
	var t models.ForwardingTarget
	err := s.db.QueryRowContext(ctx, query, targetID, endpointID).Scan(
		&t.ID, &t.EndpointID, &t.Name, &t.TargetURL, &t.IsActive,
		&t.TimeoutSeconds, &t.MaxRetries, &t.CustomHeaders, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	return &t, nil
}

func (s *deliveryStore) ListTargetsByEndpoint(ctx context.Context, endpointID string) ([]*models.ForwardingTarget, error) {
	query := `
		SELECT id, endpoint_id, name, target_url, is_active, timeout_seconds, max_retries, custom_headers, created_at, updated_at
		FROM forwarding_targets
		WHERE endpoint_id = $1
		ORDER BY created_at DESC;
	`
	rows, err := s.db.QueryContext(ctx, query, endpointID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var targets []*models.ForwardingTarget
	for rows.Next() {
		var t models.ForwardingTarget
		if err := rows.Scan(
			&t.ID, &t.EndpointID, &t.Name, &t.TargetURL, &t.IsActive,
			&t.TimeoutSeconds, &t.MaxRetries, &t.CustomHeaders, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		targets = append(targets, &t)
	}
	return targets, rows.Err()
}

func (s *deliveryStore) UpdateTarget(ctx context.Context, target *models.ForwardingTarget) error {
	query := `
		UPDATE forwarding_targets
		SET name = $1, target_url = $2, is_active = $3, timeout_seconds = $4,
		    max_retries = $5, custom_headers = $6, updated_at = NOW()
		WHERE id = $7 AND endpoint_id = $8
		RETURNING updated_at;
	`
	err := s.db.QueryRowContext(
		ctx,
		query,
		target.Name,
		target.TargetURL,
		target.IsActive,
		target.TimeoutSeconds,
		target.MaxRetries,
		target.CustomHeaders,
		target.ID,
		target.EndpointID,
	).Scan(&target.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		return err
	}
	return nil
}

func (s *deliveryStore) DeleteTarget(ctx context.Context, targetID uuid.UUID, endpointID string) error {
	query := `DELETE FROM forwarding_targets WHERE id = $1 AND endpoint_id = $2;`
	res, err := s.db.ExecContext(ctx, query, targetID, endpointID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// ClaimDueDeliveries claims a batch of pending/retrying deliveries using
// PostgreSQL FOR UPDATE SKIP LOCKED so multiple worker replicas can scale horizontally.
func (s *deliveryStore) ClaimDueDeliveries(ctx context.Context, batchSize int) ([]*models.DueDelivery, error) {
	if batchSize <= 0 {
		batchSize = 20
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Reclaim stale leases from workers that crashed while processing
	reclaimQuery := `
		UPDATE webhook_deliveries
		SET status = CASE WHEN attempt_count >= max_attempts THEN 'dead_letter' ELSE 'retrying' END,
		    next_attempt_at = NOW(),
		    last_error = COALESCE(last_error, 'worker lease expired'),
		    updated_at = NOW()
		WHERE status = 'processing'
		  AND updated_at < NOW() - INTERVAL '5 minutes';
	`
	if _, err := tx.ExecContext(ctx, reclaimQuery); err != nil {
		return nil, err
	}

	query := `
		WITH due AS (
			SELECT wd.id
			FROM webhook_deliveries wd
			JOIN forwarding_targets ft ON ft.id = wd.target_id AND ft.is_active = TRUE
			WHERE wd.status IN ('pending', 'retrying')
			  AND wd.next_attempt_at <= NOW()
			ORDER BY wd.next_attempt_at ASC
			LIMIT $1
			FOR UPDATE OF wd SKIP LOCKED
		),
		claimed AS (
			UPDATE webhook_deliveries wd
			SET status = 'processing',
			    attempt_count = wd.attempt_count + 1,
			    updated_at = NOW()
			FROM due
			WHERE wd.id = due.id
			RETURNING wd.id, wd.webhook_log_id, wd.endpoint_id, wd.target_id, wd.target_url,
			          wd.status, wd.attempt_count, wd.max_attempts, wd.next_attempt_at,
			          wd.last_status_code, wd.last_error, wd.trace_id, wd.created_at, wd.updated_at
		)
		SELECT
			c.id, c.webhook_log_id, c.endpoint_id, c.target_id, c.target_url,
			c.status, c.attempt_count, c.max_attempts, c.next_attempt_at,
			c.last_status_code, c.last_error, c.trace_id, c.created_at, c.updated_at,
			wl.method, wl.headers, wl.query_params, wl.body, wl.received_at,
			ft.custom_headers, ft.timeout_seconds
		FROM claimed c
		JOIN webhook_logs wl ON wl.id = c.webhook_log_id
		JOIN forwarding_targets ft ON ft.id = c.target_id;
	`

	rows, err := tx.QueryContext(ctx, query, batchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*models.DueDelivery
	for rows.Next() {
		var d models.DueDelivery
		if err := rows.Scan(
			&d.Delivery.ID, &d.Delivery.WebhookLogID, &d.Delivery.EndpointID, &d.Delivery.TargetID, &d.Delivery.TargetURL,
			&d.Delivery.Status, &d.Delivery.AttemptCount, &d.Delivery.MaxAttempts, &d.Delivery.NextAttemptAt,
			&d.Delivery.LastStatusCode, &d.Delivery.LastError, &d.Delivery.TraceID, &d.Delivery.CreatedAt, &d.Delivery.UpdatedAt,
			&d.Log.Method, &d.Log.Headers, &d.Log.QueryParams, &d.Log.Body, &d.Log.ReceivedAt,
			&d.CustomHeaders, &d.TimeoutSec,
		); err != nil {
			return nil, err
		}
		d.Log.ID = d.Delivery.WebhookLogID
		d.Log.EndpointID = d.Delivery.EndpointID
		result = append(result, &d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *deliveryStore) CompleteDeliveryAttempt(
	ctx context.Context,
	deliveryID uuid.UUID,
	attempt *models.DeliveryAttempt,
	newStatus string,
	nextAttemptAt time.Time,
	lastStatusCode *int,
	lastErr *string,
) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if attempt.ID == uuid.Nil {
		attempt.ID = uuid.New()
	}
	insertAttempt := `
		INSERT INTO delivery_attempts (
			id, delivery_id, attempt_number, status_code, latency_ms, response_body, error_message
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7);
	`
	if _, err := tx.ExecContext(
		ctx,
		insertAttempt,
		attempt.ID,
		deliveryID,
		attempt.AttemptNumber,
		attempt.StatusCode,
		attempt.LatencyMS,
		attempt.ResponseBody,
		attempt.ErrorMessage,
	); err != nil {
		return err
	}

	updateDelivery := `
		UPDATE webhook_deliveries
		SET status = $1,
		    next_attempt_at = $2,
		    last_status_code = $3,
		    last_error = $4,
		    updated_at = NOW()
		WHERE id = $5;
	`
	if _, err := tx.ExecContext(ctx, updateDelivery, newStatus, nextAttemptAt, lastStatusCode, lastErr, deliveryID); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *deliveryStore) ListDeliveriesByEndpoint(ctx context.Context, endpointID, status string, limit int) ([]*models.WebhookDelivery, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 100 {
		limit = 100
	}

	var (
		rows *sql.Rows
		err  error
	)
	if status != "" {
		query := `
			SELECT id, webhook_log_id, endpoint_id, target_id, target_url, status,
			       attempt_count, max_attempts, next_attempt_at, last_status_code, last_error,
			       trace_id, created_at, updated_at
			FROM webhook_deliveries
			WHERE endpoint_id = $1 AND status = $2
			ORDER BY created_at DESC
			LIMIT $3;
		`
		rows, err = s.db.QueryContext(ctx, query, endpointID, status, limit)
	} else {
		query := `
			SELECT id, webhook_log_id, endpoint_id, target_id, target_url, status,
			       attempt_count, max_attempts, next_attempt_at, last_status_code, last_error,
			       trace_id, created_at, updated_at
			FROM webhook_deliveries
			WHERE endpoint_id = $1
			ORDER BY created_at DESC
			LIMIT $2;
		`
		rows, err = s.db.QueryContext(ctx, query, endpointID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*models.WebhookDelivery
	for rows.Next() {
		var d models.WebhookDelivery
		if err := rows.Scan(
			&d.ID, &d.WebhookLogID, &d.EndpointID, &d.TargetID, &d.TargetURL, &d.Status,
			&d.AttemptCount, &d.MaxAttempts, &d.NextAttemptAt, &d.LastStatusCode, &d.LastError,
			&d.TraceID, &d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &d)
	}
	return list, rows.Err()
}

func (s *deliveryStore) GetDeliveryByID(ctx context.Context, deliveryID uuid.UUID, endpointID string) (*models.WebhookDelivery, error) {
	query := `
		SELECT id, webhook_log_id, endpoint_id, target_id, target_url, status,
		       attempt_count, max_attempts, next_attempt_at, last_status_code, last_error,
		       trace_id, created_at, updated_at
		FROM webhook_deliveries
		WHERE id = $1 AND endpoint_id = $2;
	`
	var d models.WebhookDelivery
	err := s.db.QueryRowContext(ctx, query, deliveryID, endpointID).Scan(
		&d.ID, &d.WebhookLogID, &d.EndpointID, &d.TargetID, &d.TargetURL, &d.Status,
		&d.AttemptCount, &d.MaxAttempts, &d.NextAttemptAt, &d.LastStatusCode, &d.LastError,
		&d.TraceID, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}

func (s *deliveryStore) ListAttemptsByDelivery(ctx context.Context, deliveryID uuid.UUID) ([]*models.DeliveryAttempt, error) {
	query := `
		SELECT id, delivery_id, attempt_number, status_code, latency_ms, response_body, error_message, created_at
		FROM delivery_attempts
		WHERE delivery_id = $1
		ORDER BY created_at ASC, attempt_number ASC;
	`
	rows, err := s.db.QueryContext(ctx, query, deliveryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var attempts []*models.DeliveryAttempt
	for rows.Next() {
		var a models.DeliveryAttempt
		if err := rows.Scan(
			&a.ID, &a.DeliveryID, &a.AttemptNumber, &a.StatusCode,
			&a.LatencyMS, &a.ResponseBody, &a.ErrorMessage, &a.CreatedAt,
		); err != nil {
			return nil, err
		}
		attempts = append(attempts, &a)
	}
	return attempts, rows.Err()
}

func (s *deliveryStore) RetryDeadLetter(ctx context.Context, deliveryID uuid.UUID, endpointID string) (*models.WebhookDelivery, error) {
	query := `
		UPDATE webhook_deliveries wd
		SET status = 'pending',
		    target_url = ft.target_url,
		    max_attempts = ft.max_retries,
		    attempt_count = 0,
		    next_attempt_at = NOW(),
		    last_error = NULL,
		    updated_at = NOW()
		FROM forwarding_targets ft
		WHERE wd.target_id = ft.id
		  AND wd.id = $1
		  AND wd.endpoint_id = $2
		  AND wd.status = 'dead_letter'
		RETURNING wd.id, wd.webhook_log_id, wd.endpoint_id, wd.target_id, wd.target_url, wd.status,
		          wd.attempt_count, wd.max_attempts, wd.next_attempt_at, wd.last_status_code, wd.last_error,
		          wd.trace_id, wd.created_at, wd.updated_at;
	`
	var d models.WebhookDelivery
	err := s.db.QueryRowContext(ctx, query, deliveryID, endpointID).Scan(
		&d.ID, &d.WebhookLogID, &d.EndpointID, &d.TargetID, &d.TargetURL, &d.Status,
		&d.AttemptCount, &d.MaxAttempts, &d.NextAttemptAt, &d.LastStatusCode, &d.LastError,
		&d.TraceID, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}
