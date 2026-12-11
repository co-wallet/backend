package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
)

type TransactionDraftRepository struct {
	db db.DBTX
}

func NewTransactionDraftRepository(pool *pgxpool.Pool) *TransactionDraftRepository {
	return &TransactionDraftRepository{db: pool}
}

func (r *TransactionDraftRepository) WithTx(tx pgx.Tx) *TransactionDraftRepository {
	return &TransactionDraftRepository{db: tx}
}

func (r *TransactionDraftRepository) lockPreparation(ctx context.Context, key string) error {
	_, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key)
	return err
}

func (r *TransactionDraftRepository) Create(ctx context.Context, draft model.DraftPackage) (model.DraftPackage, error) {
	err := r.db.QueryRow(ctx, `
		INSERT INTO transaction_draft_packages (author_id, source, diagnostics, proposals, expense_cost_filter, expense_cost_key, bank_import_state)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, version, created_at, updated_at`,
		draft.AuthorID, draft.Source, draft.Diagnostics, draft.Proposals, draft.ExpenseCostFilter, draft.ExpenseCostKey, draft.BankImport,
	).Scan(&draft.ID, &draft.Version, &draft.CreatedAt, &draft.UpdatedAt)
	return draft, err
}

func (r *TransactionDraftRepository) Get(ctx context.Context, authorID, id string, forUpdate bool) (model.DraftPackage, error) {
	query := `SELECT id, author_id, source, version, created_at, updated_at, applied_at, diagnostics, proposals,
		expense_cost_filter, expense_cost_key, bank_import_state
		FROM transaction_draft_packages WHERE author_id = $1 AND id = $2`
	if forUpdate {
		query += " FOR UPDATE"
	}
	var draft model.DraftPackage
	err := r.db.QueryRow(ctx, query, authorID, id).Scan(&draft.ID, &draft.AuthorID, &draft.Source, &draft.Version,
		&draft.CreatedAt, &draft.UpdatedAt, &draft.AppliedAt, &draft.Diagnostics, &draft.Proposals,
		&draft.ExpenseCostFilter, &draft.ExpenseCostKey, &draft.BankImport)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	return draft, err
}

func (r *TransactionDraftRepository) List(ctx context.Context, authorID string, limit, offset int) ([]model.DraftPackageSummary, error) {
	rows, err := r.db.Query(ctx, `SELECT id, author_id, source, version, created_at, updated_at, applied_at
		FROM transaction_draft_packages WHERE author_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2 OFFSET $3`,
		authorID, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[model.DraftPackageSummary])
}

// Save is used only while holding the package row lock. Finalized packages are immutable.
func (r *TransactionDraftRepository) Save(ctx context.Context, draft model.DraftPackage, finalize bool) (model.DraftPackage, error) {
	err := r.db.QueryRow(ctx, `
		UPDATE transaction_draft_packages SET proposals = $3, version = version + 1, diagnostics = $5, bank_import_state = $6,
			updated_at = clock_timestamp(), applied_at = CASE WHEN $4 THEN statement_timestamp() END
		WHERE author_id = $1 AND id = $2 AND applied_at IS NULL
		RETURNING version, updated_at, applied_at`,
		draft.AuthorID, draft.ID, draft.Proposals, finalize, draft.Diagnostics, draft.BankImport,
	).Scan(&draft.Version, &draft.UpdatedAt, &draft.AppliedAt)
	return draft, err
}

// RequireAccountAccess locks both the account and the membership checked for this user.
// A concurrent deletion or loss of membership must either precede this check or wait for commit.
func (r *TransactionDraftRepository) RequireAccountAccess(ctx context.Context, accountID, userID string) error {
	var owner bool
	err := r.db.QueryRow(ctx, `SELECT owner_id = $2 FROM accounts
		WHERE id = $1 AND deleted_at IS NULL FOR SHARE`, accountID, userID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.ErrForbidden
	}
	if err != nil || owner {
		return err
	}
	var member int
	err = r.db.QueryRow(ctx, `SELECT 1 FROM account_members
		WHERE account_id = $1 AND user_id = $2 FOR SHARE`, accountID, userID).Scan(&member)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.ErrForbidden
	}
	return err
}

func (r *TransactionDraftRepository) CategoryType(ctx context.Context, categoryID string) (model.CategoryType, error) {
	var kind model.CategoryType
	err := r.db.QueryRow(ctx, "SELECT type FROM categories WHERE id = $1 FOR SHARE", categoryID).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("category is unavailable: %w", apperr.ErrValidation)
	}
	return kind, err
}

func (r *TransactionDraftRepository) TransactionRevision(ctx context.Context, id string) (int64, error) {
	var revision int64
	err := r.db.QueryRow(ctx, "SELECT revision FROM transactions WHERE id = $1", id).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, apperr.ErrNotFound
	}
	return revision, err
}
