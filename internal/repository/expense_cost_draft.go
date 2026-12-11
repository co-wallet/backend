package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

// Serialize identical preparations by author before reading the current
// snapshot. The unique index also protects the invariant at the storage layer.
func (r *TransactionDraftRepository) LockExpenseCostPreparation(ctx context.Context, author string) error {
	_, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('expense-cost-draft:' || $1, 0))`, author)
	return err
}

// Use table locks because newly inserted movements can change a FIFO basis
// even when all previously known rows are locked. Ordinary reads keep working.
// NOWAIT avoids deadlocks with other flows holding a row or table lock.
func (r *TransactionDraftRepository) LockExpenseCostHistory(ctx context.Context, write bool) error {
	mode := "SHARE"
	if write {
		mode = "EXCLUSIVE"
	}
	_, err := r.db.Exec(ctx, `LOCK TABLE accounts, account_members, categories, transaction_shares, transactions, users IN `+mode+` MODE NOWAIT`)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return fmt.Errorf("expense cost history is being updated: %w", apperr.ErrConflict)
	}
	return err
}

func (r *TransactionDraftRepository) ActiveExpenseCostPackage(ctx context.Context, author, key string) (model.DraftPackage, error) {
	var id string
	err := r.db.QueryRow(ctx, `SELECT id FROM transaction_draft_packages
		WHERE author_id = $1 AND expense_cost_key = $2 AND expense_cost_key IS NOT NULL AND applied_at IS NULL`, author, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if err != nil {
		return model.DraftPackage{}, err
	}
	return r.Get(ctx, author, id, false)
}

// ExpenseCostEvidence returns the account IDs of operations whose complete
// details can be presented to the package author. A transfer requires both
// accounts. Account IDs are kept with the snapshot for later access checks.
func (r *TransactionDraftRepository) ExpenseCostEvidence(ctx context.Context, author string, ids []string) (map[string][]string, error) {
	rows, err := r.db.Query(ctx, `
		WITH visible AS (
			SELECT a.id FROM accounts a WHERE a.deleted_at IS NULL AND (a.owner_id = $1 OR EXISTS (
				SELECT 1 FROM account_members m WHERE m.account_id = a.id AND m.user_id = $1
			))
		)
		SELECT t.id, t.account_id, t.to_account_id
		FROM transactions t JOIN visible src ON src.id = t.account_id
		LEFT JOIN visible dst ON dst.id = t.to_account_id
		WHERE t.id = ANY($2::uuid[]) AND (t.to_account_id IS NULL OR dst.id IS NOT NULL)`, author, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	evidence := make(map[string][]string)
	for rows.Next() {
		var id, source string
		var destination *string
		if err := rows.Scan(&id, &source, &destination); err != nil {
			return nil, err
		}
		evidence[id] = []string{source}
		if destination != nil {
			evidence[id] = append(evidence[id], *destination)
		}
	}
	return evidence, rows.Err()
}

// UpdateExpenseBaseAmount writes the same expense snapshot's base fields.
// It deliberately avoids resaving shares, tags, or any native amounts.
func (r *TransactionRepository) UpdateExpenseBaseAmount(ctx context.Context, after model.Transaction) (model.Transaction, error) {
	err := r.db.QueryRow(ctx, `UPDATE transactions
		SET default_currency = $3, default_currency_amount = $4, updated_at = now()
		WHERE id = $1 AND revision = $2 AND type = 'expense'
		RETURNING updated_at, revision`,
		after.ID, after.Revision, after.DefaultCurrency, after.DefaultCurrencyAmount).Scan(&after.UpdatedAt, &after.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Transaction{}, apperr.ErrConflict
	}
	return after, err
}
