package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/co-wallet/backend/internal/apperr"
)

func (r *TransactionDraftRepository) LockBankImportPreparation(ctx context.Context, authorID string) error {
	return r.lockPreparation(ctx, "bank-import-draft:"+authorID)
}

func (r *TransactionDraftRepository) BankImportPackageID(ctx context.Context, authorID, key string) (string, error) {
	var id string
	err := r.db.QueryRow(ctx, `SELECT id FROM transaction_draft_packages
		WHERE author_id = $1 AND bank_import_state IS NOT NULL
		AND bank_import_state->>'InitialKey' = $2`, authorID, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", apperr.ErrNotFound
	}
	return id, err
}
