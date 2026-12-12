package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"webhooklens/internal/models"
	"webhooklens/internal/store"
)

const webhookLogSelectCols = `
	id, endpoint_id, method, headers, query_params, body, ip_address,
	signature_status, idempotency_key, is_duplicate, trace_id, received_at
`

type webhookLogStore struct {
	db *sql.DB
}

func NewWebhookLogStore(db *sql.DB) store.WebhookLogStore {
	return &webhookLogStore{db: db}
}

func (s *webhookLogStore) Create(ctx context.Context, log *models.WebhookLog) error {
	if log.ID == uuid.Nil {
		log.ID = uuid.New()
	}
	if log.SignatureStatus == "" {
		log.SignatureStatus = models.SignatureStatusUnverified
	}

	query := `
		INSERT INTO webhook_logs (
			id, endpoint_id, method, headers, query_params, body, ip_address,
			signature_status, idempotency_key, is_duplicate, trace_id, received_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id, received_at;
	`
	return s.db.QueryRowContext(
		ctx,
		query,
		log.ID,
		log.EndpointID,
		log.Method,
		log.Headers,
		log.QueryParams,
		log.Body,
		log.IPAddress,
		log.SignatureStatus,
		log.IdempotencyKey,
		log.IsDuplicate,
		log.TraceID,
		log.ReceivedAt,
	).Scan(&log.ID, &log.ReceivedAt)
}

// CreateWithOutbox atomically persists a webhook log and enqueues outbound delivery
// jobs for all active forwarding targets in a single PostgreSQL transaction.
// Duplicate deliveries (IsDuplicate == true) are logged for inspection but not forwarded.
func (s *webhookLogStore) CreateWithOutbox(ctx context.Context, log *models.WebhookLog) (int, error) {
	if log.ID == uuid.Nil {
		log.ID = uuid.New()
	}
	if log.SignatureStatus == "" {
		log.SignatureStatus = models.SignatureStatusUnverified
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	insertLogQuery := `
		INSERT INTO webhook_logs (
			id, endpoint_id, method, headers, query_params, body, ip_address,
			signature_status, idempotency_key, is_duplicate, trace_id, received_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id, received_at;
	`
	if err := tx.QueryRowContext(
		ctx,
		insertLogQuery,
		log.ID,
		log.EndpointID,
		log.Method,
		log.Headers,
		log.QueryParams,
		log.Body,
		log.IPAddress,
		log.SignatureStatus,
		log.IdempotencyKey,
		log.IsDuplicate,
		log.TraceID,
		log.ReceivedAt,
	).Scan(&log.ID, &log.ReceivedAt); err != nil {
		return 0, err
	}

	var enqueuedCount int
	if !log.IsDuplicate {
		outboxQuery := `
			INSERT INTO webhook_deliveries (
				webhook_log_id, endpoint_id, target_id, target_url,
				status, attempt_count, max_attempts, next_attempt_at, trace_id
			)
			SELECT $1, endpoint_id, id, target_url, 'pending', 0, max_retries, NOW(), $3
			FROM forwarding_targets
			WHERE endpoint_id = $2 AND is_active = TRUE;
		`
		res, err := tx.ExecContext(ctx, outboxQuery, log.ID, log.EndpointID, log.TraceID)
		if err != nil {
			return 0, err
		}
		if n, err := res.RowsAffected(); err == nil {
			enqueuedCount = int(n)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return enqueuedCount, nil
}

func (s *webhookLogStore) GetByID(ctx context.Context, id uuid.UUID, endpointID string) (*models.WebhookLog, error) {
	query := `SELECT ` + webhookLogSelectCols + ` FROM webhook_logs WHERE id = $1 AND endpoint_id = $2;`
	var log models.WebhookLog
	err := s.db.QueryRowContext(ctx, query, id, endpointID).Scan(
		&log.ID,
		&log.EndpointID,
		&log.Method,
		&log.Headers,
		&log.QueryParams,
		&log.Body,
		&log.IPAddress,
		&log.SignatureStatus,
		&log.IdempotencyKey,
		&log.IsDuplicate,
		&log.TraceID,
		&log.ReceivedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	if len(log.Body) > 0 {
		log.BodyRaw = string(log.Body)
	}
	return &log, nil
}

func (s *webhookLogStore) ListByEndpointID(ctx context.Context, endpointID string, limit, offset int) ([]*models.WebhookLog, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 101 {
		limit = 101
	}
	if offset < 0 {
		offset = 0
	}

	query := `
		SELECT ` + webhookLogSelectCols + `
		FROM webhook_logs
		WHERE endpoint_id = $1
		ORDER BY received_at DESC, id DESC
		LIMIT $2 OFFSET $3;
	`
	rows, err := s.db.QueryContext(ctx, query, endpointID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanWebhookLogs(rows)
}

func (s *webhookLogStore) ListByEndpointIDCursor(ctx context.Context, endpointID string, limit int, cursor *store.LogCursor) ([]*models.WebhookLog, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 101 {
		limit = 101
	}

	var (
		rows *sql.Rows
		err  error
	)

	if cursor != nil {
		query := `
			SELECT ` + webhookLogSelectCols + `
			FROM webhook_logs
			WHERE endpoint_id = $1
			  AND (received_at, id) < ($2, $3)
			ORDER BY received_at DESC, id DESC
			LIMIT $4;
		`
		rows, err = s.db.QueryContext(ctx, query, endpointID, cursor.ReceivedAt, cursor.ID, limit)
	} else {
		query := `
			SELECT ` + webhookLogSelectCols + `
			FROM webhook_logs
			WHERE endpoint_id = $1
			ORDER BY received_at DESC, id DESC
			LIMIT $2;
		`
		rows, err = s.db.QueryContext(ctx, query, endpointID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanWebhookLogs(rows)
}

func (s *webhookLogStore) ListForReplay(ctx context.Context, endpointID string, filter store.LogReplayFilter) ([]*models.WebhookLog, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 25
	} else if limit > 100 {
		limit = 100
	}

	conditions := []string{"endpoint_id = $1"}
	args := []any{endpointID}
	argIdx := 2

	if len(filter.LogIDs) > 0 {
		placeholders := make([]string, len(filter.LogIDs))
		for i, id := range filter.LogIDs {
			placeholders[i] = fmt.Sprintf("$%d", argIdx)
			args = append(args, id)
			argIdx++
		}
		conditions = append(conditions, fmt.Sprintf("id IN (%s)", strings.Join(placeholders, ",")))
	}
	if filter.From != nil {
		conditions = append(conditions, fmt.Sprintf("received_at >= $%d", argIdx))
		args = append(args, *filter.From)
		argIdx++
	}
	if filter.To != nil {
		conditions = append(conditions, fmt.Sprintf("received_at <= $%d", argIdx))
		args = append(args, *filter.To)
		argIdx++
	}
	if filter.Method != "" {
		conditions = append(conditions, fmt.Sprintf("UPPER(method) = $%d", argIdx))
		args = append(args, strings.ToUpper(filter.Method))
		argIdx++
	}

	query := fmt.Sprintf(`
		SELECT %s
		FROM webhook_logs
		WHERE %s
		ORDER BY received_at ASC, id ASC
		LIMIT $%d;
	`, webhookLogSelectCols, strings.Join(conditions, " AND "), argIdx)
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanWebhookLogs(rows)
}

func (s *webhookLogStore) DeleteByEndpointID(ctx context.Context, endpointID string) error {
	query := `DELETE FROM webhook_logs WHERE endpoint_id = $1;`
	_, err := s.db.ExecContext(ctx, query, endpointID)
	return err
}

// DeleteExpiredLogs deletes up to batchSize expired webhook_logs based on each endpoint's retention_days.
func (s *webhookLogStore) DeleteExpiredLogs(ctx context.Context, batchSize int) (int64, error) {
	if batchSize <= 0 {
		batchSize = 1000
	}
	query := `
		DELETE FROM webhook_logs
		WHERE id IN (
			SELECT wl.id
			FROM webhook_logs wl
			JOIN endpoints e ON e.id = wl.endpoint_id
			WHERE wl.received_at < NOW() - (e.retention_days * INTERVAL '1 day')
			LIMIT $1
		);
	`
	res, err := s.db.ExecContext(ctx, query, batchSize)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanWebhookLogs(rows *sql.Rows) ([]*models.WebhookLog, error) {
	var logs []*models.WebhookLog
	for rows.Next() {
		var log models.WebhookLog
		if err := rows.Scan(
			&log.ID,
			&log.EndpointID,
			&log.Method,
			&log.Headers,
			&log.QueryParams,
			&log.Body,
			&log.IPAddress,
			&log.SignatureStatus,
			&log.IdempotencyKey,
			&log.IsDuplicate,
			&log.TraceID,
			&log.ReceivedAt,
		); err != nil {
			return nil, err
		}
		if len(log.Body) > 0 {
			log.BodyRaw = string(log.Body)
		}
		logs = append(logs, &log)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return logs, nil
}
