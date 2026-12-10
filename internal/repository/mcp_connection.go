package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

type MCPConnectionRepository struct {
	pool *pgxpool.Pool
}

func NewMCPConnectionRepository(pool *pgxpool.Pool) *MCPConnectionRepository {
	return &MCPConnectionRepository{pool: pool}
}

func (r *MCPConnectionRepository) Create(ctx context.Context, c model.MCPConnection, tokenHash []byte) (model.MCPConnection, error) {
	err := r.pool.QueryRow(ctx, `
		INSERT INTO mcp_connections (user_id, name, scope, token_hash)
		SELECT id, $2, $3, $4 FROM users WHERE id = $1 AND is_active
		RETURNING id, created_at`, c.UserID, c.Name, c.Scope, tokenHash).Scan(&c.ID, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.MCPConnection{}, apperr.ErrUnauthorized
	}
	return c, err
}

func (r *MCPConnectionRepository) ListByUser(ctx context.Context, userID string) ([]model.MCPConnection, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, name, scope, created_at, revoked_at
		FROM mcp_connections WHERE user_id = $1 ORDER BY created_at DESC, id`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[model.MCPConnection])
}

func (r *MCPConnectionRepository) Revoke(ctx context.Context, userID, connectionID string) error {
	result, err := r.pool.Exec(ctx, `
		UPDATE mcp_connections SET revoked_at = COALESCE(revoked_at, now())
		WHERE user_id = $1 AND id = $2`, userID, connectionID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.ErrNotFound
	}
	return nil
}

func (r *MCPConnectionRepository) ActiveUserByToken(ctx context.Context, tokenHash []byte, scope model.MCPScope) (string, error) {
	var userID string
	err := r.pool.QueryRow(ctx, `
		SELECT c.user_id
		FROM mcp_connections c
		JOIN users u ON u.id = c.user_id
		WHERE c.token_hash = $1 AND c.scope = $2 AND c.revoked_at IS NULL AND u.is_active`,
		tokenHash, scope).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", apperr.ErrUnauthorized
	}
	return userID, err
}
