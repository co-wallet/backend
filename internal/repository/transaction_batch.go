package repository

import (
	"context"
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"time"
)

func (r *TransactionDraftRepository) RequireCurrency(ctx context.Context, code string) error {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM currencies WHERE code=$1)`, code).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return apperr.ErrValidation
	}
	return nil
}

func (r *TransactionDraftRepository) TransactionTimestamp(ctx context.Context) (time.Time, error) {
	var value time.Time
	err := r.db.QueryRow(ctx, `SELECT now()`).Scan(&value)
	return value.UTC(), err
}

func (r *TransactionDraftRepository) LockTransactionBatch(ctx context.Context, userID string) error {
	return r.lockPreparation(ctx, "transaction-batch:"+userID)
}

func (r *TransactionDraftRepository) TransactionBatch(ctx context.Context, userID, key string) (model.DraftPackage, error) {
	return scanDraftPackage(r.db.QueryRow(ctx, selectDraftPackage+` WHERE author_id=$1 AND source='transaction_batch' AND diagnostics->>'requestKey'=$2 ORDER BY created_at DESC,id DESC LIMIT 1`, userID, key))
}

func (r *TransactionDraftRepository) UserBaseCurrency(ctx context.Context, userID string) (string, error) {
	var code string
	err := r.db.QueryRow(ctx, `SELECT default_currency FROM users WHERE id=$1 AND is_active`, userID).Scan(&code)
	return code, err
}
