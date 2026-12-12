package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
	"webhooklens/internal/models"
	"webhooklens/internal/store"
)

const endpointSelectCols = `
	id, user_id, name, require_auth, auth_token, is_active,
	signature_provider, signature_header, signature_secret, signature_tolerance_seconds,
	idempotency_header, idempotency_ttl_seconds, rate_limit_rpm, retention_days, created_at
`

type endpointStore struct {
	db *sql.DB
}

func NewEndpointStore(db *sql.DB) store.EndpointStore {
	return &endpointStore{db: db}
}

func scanEndpoint(scanner interface{ Scan(dest ...any) error }) (*models.Endpoint, error) {
	var ep models.Endpoint
	err := scanner.Scan(
		&ep.ID,
		&ep.UserID,
		&ep.Name,
		&ep.RequireAuth,
		&ep.AuthToken,
		&ep.IsActive,
		&ep.SignatureProvider,
		&ep.SignatureHeader,
		&ep.SignatureSecret,
		&ep.SignatureToleranceSeconds,
		&ep.IdempotencyHeader,
		&ep.IdempotencyTTLSeconds,
		&ep.RateLimitRPM,
		&ep.RetentionDays,
		&ep.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &ep, nil
}

func (s *endpointStore) Create(ctx context.Context, endpoint *models.Endpoint) error {
	if endpoint.SignatureProvider == "" {
		endpoint.SignatureProvider = models.SignatureProviderNone
	}
	if endpoint.SignatureToleranceSeconds <= 0 {
		endpoint.SignatureToleranceSeconds = 300
	}
	if endpoint.IdempotencyTTLSeconds <= 0 {
		endpoint.IdempotencyTTLSeconds = 86400
	}
	if endpoint.RateLimitRPM <= 0 {
		endpoint.RateLimitRPM = 120
	}
	if endpoint.RetentionDays <= 0 {
		endpoint.RetentionDays = 30
	}

	query := `
		INSERT INTO endpoints (
			id, user_id, name, require_auth, auth_token, is_active,
			signature_provider, signature_header, signature_secret, signature_tolerance_seconds,
			idempotency_header, idempotency_ttl_seconds, rate_limit_rpm, retention_days, created_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING created_at;
	`
	err := s.db.QueryRowContext(
		ctx,
		query,
		endpoint.ID,
		endpoint.UserID,
		endpoint.Name,
		endpoint.RequireAuth,
		endpoint.AuthToken,
		endpoint.IsActive,
		endpoint.SignatureProvider,
		endpoint.SignatureHeader,
		endpoint.SignatureSecret,
		endpoint.SignatureToleranceSeconds,
		endpoint.IdempotencyHeader,
		endpoint.IdempotencyTTLSeconds,
		endpoint.RateLimitRPM,
		endpoint.RetentionDays,
		endpoint.CreatedAt,
	).Scan(&endpoint.CreatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") && strings.Contains(err.Error(), "auth_token") {
			return store.ErrDuplicateToken
		}
		return err
	}
	return nil
}

func (s *endpointStore) GetByID(ctx context.Context, id string) (*models.Endpoint, error) {
	query := `SELECT ` + endpointSelectCols + ` FROM endpoints WHERE id = $1;`
	ep, err := scanEndpoint(s.db.QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	return ep, nil
}

func (s *endpointStore) ListByUserID(ctx context.Context, userID uuid.UUID) ([]*models.Endpoint, error) {
	query := `SELECT ` + endpointSelectCols + ` FROM endpoints WHERE user_id = $1 ORDER BY created_at DESC;`
	rows, err := s.db.QueryContext(ctx, query, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var endpoints []*models.Endpoint
	for rows.Next() {
		ep, err := scanEndpoint(rows)
		if err != nil {
			return nil, err
		}
		endpoints = append(endpoints, ep)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return endpoints, nil
}

func (s *endpointStore) Update(ctx context.Context, endpoint *models.Endpoint) error {
	query := `
		UPDATE endpoints
		SET name = $1,
		    is_active = $2,
		    signature_provider = $3,
		    signature_header = $4,
		    signature_secret = $5,
		    signature_tolerance_seconds = $6,
		    idempotency_header = $7,
		    idempotency_ttl_seconds = $8,
		    rate_limit_rpm = $9,
		    retention_days = $10
		WHERE id = $11 AND user_id = $12;
	`
	result, err := s.db.ExecContext(
		ctx,
		query,
		endpoint.Name,
		endpoint.IsActive,
		endpoint.SignatureProvider,
		endpoint.SignatureHeader,
		endpoint.SignatureSecret,
		endpoint.SignatureToleranceSeconds,
		endpoint.IdempotencyHeader,
		endpoint.IdempotencyTTLSeconds,
		endpoint.RateLimitRPM,
		endpoint.RetentionDays,
		endpoint.ID,
		endpoint.UserID,
	)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *endpointStore) Delete(ctx context.Context, id string, userID uuid.UUID) error {
	query := `DELETE FROM endpoints WHERE id = $1 AND user_id = $2;`
	result, err := s.db.ExecContext(ctx, query, id, userID)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *endpointStore) ToggleRequireAuth(ctx context.Context, id string, userID uuid.UUID, requireAuth bool) (*models.Endpoint, error) {
	query := `
		UPDATE endpoints
		SET require_auth = $1
		WHERE id = $2 AND user_id = $3
		RETURNING ` + endpointSelectCols + `;
	`
	ep, err := scanEndpoint(s.db.QueryRowContext(ctx, query, requireAuth, id, userID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	return ep, nil
}

func (s *endpointStore) ToggleActive(ctx context.Context, id string, userID uuid.UUID, isActive *bool) (*models.Endpoint, error) {
	var query string
	var args []any

	if isActive != nil {
		query = `
			UPDATE endpoints
			SET is_active = $1
			WHERE id = $2 AND user_id = $3
			RETURNING ` + endpointSelectCols + `;
		`
		args = []any{*isActive, id, userID}
	} else {
		query = `
			UPDATE endpoints
			SET is_active = NOT is_active
			WHERE id = $1 AND user_id = $2
			RETURNING ` + endpointSelectCols + `;
		`
		args = []any{id, userID}
	}

	ep, err := scanEndpoint(s.db.QueryRowContext(ctx, query, args...))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	return ep, nil
}

func (s *endpointStore) UpdateAuthToken(ctx context.Context, id string, userID uuid.UUID, authToken *string) (*models.Endpoint, error) {
	query := `
		UPDATE endpoints
		SET auth_token = $1
		WHERE id = $2 AND user_id = $3
		RETURNING ` + endpointSelectCols + `;
	`
	ep, err := scanEndpoint(s.db.QueryRowContext(ctx, query, authToken, id, userID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		if strings.Contains(err.Error(), "duplicate key") && strings.Contains(err.Error(), "auth_token") {
			return nil, store.ErrDuplicateToken
		}
		return nil, err
	}
	return ep, nil
}
