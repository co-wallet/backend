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

func (r *TransactionDraftRepository) BankImportPackageID(ctx context.Context, authorID, key, legacyKey string) (string, error) {
	keys := []string{key, legacyKey}
	var id string
	err := r.db.QueryRow(ctx, `SELECT id FROM transaction_draft_packages
		WHERE author_id = $1 AND bank_import_state IS NOT NULL
		AND (bank_import_state->>'InitialKey' = ANY($2) OR bank_import_state->>'CurrentKey' = ANY($2)
			OR bank_import_state->'SubmissionKeys' ?| $2)
		ORDER BY (bank_import_state->>'InitialKey' = $3) DESC, created_at LIMIT 1`, authorID, keys, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", apperr.ErrNotFound
	}
	return id, err
}

func (r *TransactionDraftRepository) LockBankImportConfirmation(ctx context.Context, authorID string) error {
	return r.lockPreparation(ctx, "bank-import-confirm:"+authorID)
}

// AppliedBankImportKeys includes rows of open packages and keeps source
// identities even when a saved transaction was later edited or deleted.
func (r *TransactionDraftRepository) AppliedBankImportKeys(ctx context.Context, authorID string, keys []string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT DISTINCT k.key
		FROM transaction_draft_packages d
		CROSS JOIN LATERAL jsonb_array_elements(d.proposals) AS p
		CROSS JOIN LATERAL (VALUES (p#>>'{Change,Diagnostics,bankOperationKey}'),
			(p#>>'{Change,Diagnostics,screenshotRowKey}'), (p#>>'{Change,Diagnostics,sourceRowKey}')) AS k(key)
		WHERE d.author_id = $1 AND d.source = 'bank_import' AND p->>'Status' = 'applied' AND k.key = ANY($2)`, authorID, keys)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
