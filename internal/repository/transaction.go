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
	"github.com/co-wallet/backend/internal/ptr"
)

type TransactionRepository struct {
	pool *pgxpool.Pool // nil when repo is already scoped to a tx
	db   db.DBTX
}

func NewTransactionRepository(pool *pgxpool.Pool) *TransactionRepository {
	return &TransactionRepository{pool: pool, db: pool}
}

// WithTx returns a copy of the repository scoped to the given transaction.
// Methods on the returned repository will not start new transactions.
func (r *TransactionRepository) WithTx(tx pgx.Tx) *TransactionRepository {
	return &TransactionRepository{db: tx}
}

func (r *TransactionRepository) Create(ctx context.Context, tx model.Transaction) (model.Transaction, error) {
	if r.pool == nil {
		return r.createLocked(ctx, tx)
	}
	var result model.Transaction
	err := db.WithTx(ctx, r.pool, func(pgxTx pgx.Tx) error {
		var innerErr error
		result, innerErr = r.WithTx(pgxTx).createLocked(ctx, tx)
		return innerErr
	})
	return result, err
}

func (r *TransactionRepository) createLocked(ctx context.Context, tx model.Transaction) (model.Transaction, error) {
	createdAt := ptr.To(tx.CreatedAt)
	if tx.CreatedAt.IsZero() {
		createdAt = nil
	}
	err := r.db.QueryRow(ctx, `
		INSERT INTO transactions
		    (id, account_id, to_account_id, to_amount, type, amount, currency, exchange_rate,
		     default_currency, default_currency_amount,
		     category_id, description, date, created_by, created_at, updated_at)
		SELECT COALESCE(NULLIF($15,'')::uuid,gen_random_uuid()),$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13, inserted.at, inserted.at
		FROM (SELECT COALESCE($14::timestamptz, now()) AS at) inserted
		RETURNING id, created_at, updated_at, revision`,
		tx.AccountID, tx.ToAccountID, tx.ToAmount, tx.Type, tx.Amount, tx.Currency, tx.ExchangeRate,
		tx.DefaultCurrency, tx.DefaultCurrencyAmount,
		tx.CategoryID, tx.Description, tx.Date, tx.CreatedBy, createdAt, tx.ID,
	).Scan(&tx.ID, &tx.CreatedAt, &tx.UpdatedAt, &tx.Revision)
	if err != nil {
		return model.Transaction{}, err
	}
	if err = r.upsertShares(ctx, tx.ID, tx.Shares); err != nil {
		return model.Transaction{}, fmt.Errorf("upsert shares: %w", err)
	}
	loaded, err := r.populateAccounts(ctx, []model.Transaction{tx})
	if err != nil {
		return model.Transaction{}, err
	}
	return loaded[0], nil
}

func (r *TransactionRepository) GetByID(ctx context.Context, id string) (model.Transaction, error) {
	return r.getByID(ctx, id, "")
}

// GetForUpdate locks the transaction before reading its shares or tags.
func (r *TransactionRepository) GetForUpdate(ctx context.Context, id string) (model.Transaction, error) {
	return r.getByID(ctx, id, " FOR UPDATE")
}

func (r *TransactionRepository) getByID(ctx context.Context, id, lock string) (model.Transaction, error) {
	var tx model.Transaction
	err := r.db.QueryRow(ctx, `
		SELECT id, account_id, to_account_id, to_amount, type, amount, currency, exchange_rate,
		       default_currency, default_currency_amount,
		       category_id, (SELECT c.name FROM categories c WHERE c.id = transactions.category_id),
		       description, date, created_by, created_at, updated_at, revision
		FROM transactions WHERE id = $1`+lock, id,
	).Scan(
		&tx.ID, &tx.AccountID, &tx.ToAccountID, &tx.ToAmount, &tx.Type, &tx.Amount, &tx.Currency, &tx.ExchangeRate,
		&tx.DefaultCurrency, &tx.DefaultCurrencyAmount,
		&tx.CategoryID, &tx.CategoryName, &tx.Description, &tx.Date, &tx.CreatedBy,
		&tx.CreatedAt, &tx.UpdatedAt, &tx.Revision,
	)
	if isNoRows(err) {
		return model.Transaction{}, fmt.Errorf("transaction %s: %w", id, apperr.ErrNotFound)
	}
	if err != nil {
		return model.Transaction{}, err
	}
	tx.Shares, err = r.listShares(ctx, id)
	if err != nil {
		return model.Transaction{}, err
	}
	loaded, err := r.populateAccounts(ctx, []model.Transaction{tx})
	if err != nil {
		return model.Transaction{}, err
	}
	return loaded[0], nil
}

func (r *TransactionRepository) List(ctx context.Context, userID string, f model.TransactionFilter) ([]model.Transaction, error) {
	args := []any{userID, f.Search}
	q := `
		SELECT DISTINCT t.id, t.account_id, t.to_account_id, t.to_amount, t.type, t.amount, t.currency,
		       t.exchange_rate, t.default_currency, t.default_currency_amount,
		       t.category_id, (SELECT c.name FROM categories c WHERE c.id = t.category_id), t.description, t.date,
		       t.created_by, t.created_at, t.updated_at, t.revision,
		       NOT (a.owner_id = $1 OR EXISTS (SELECT 1 FROM account_members am WHERE am.account_id = a.id AND am.user_id = $1))
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		LEFT JOIN accounts a2 ON a2.id = t.to_account_id
		WHERE (
		    a.owner_id = $1
		    OR EXISTS (SELECT 1 FROM account_members am WHERE am.account_id = t.account_id AND am.user_id = $1)
		    OR (t.to_account_id IS NOT NULL AND (
		        a2.owner_id = $1
		        OR EXISTS (SELECT 1 FROM account_members am WHERE am.account_id = t.to_account_id AND am.user_id = $1)
		    ))
		)
		AND ($2 = '' OR strpos(lower(t.description), lower($2)) > 0)`

	n := 3
	if len(f.AccountIDs) > 0 {
		q += fmt.Sprintf(" AND (t.account_id = ANY($%d) OR t.to_account_id = ANY($%d))", n, n)
		args = append(args, f.AccountIDs)
		n++
	}
	if len(f.Types) > 0 {
		types := make([]string, len(f.Types))
		for i, transactionType := range f.Types {
			types[i] = string(transactionType)
		}
		q += fmt.Sprintf(" AND t.type = ANY($%d)", n)
		args = append(args, types)
		n++
	}
	if len(f.CategoryIDs) > 0 || len(f.TagIDs) > 0 || f.WithoutTags || f.WithoutCategory {
		q += ` AND (a.owner_id = $1 OR EXISTS (SELECT 1 FROM account_members am WHERE am.account_id = a.id AND am.user_id = $1))`
	}
	if f.WithoutCategory {
		q += " AND t.category_id IS NULL AND t.type <> 'transfer'"
	}
	if len(f.CategoryIDs) > 0 {
		q += fmt.Sprintf(" AND t.category_id = ANY($%d)", n)
		args = append(args, f.CategoryIDs)
		n++
	}
	if f.DateFrom != nil {
		q += fmt.Sprintf(" AND t.date >= $%d", n)
		args = append(args, *f.DateFrom)
		n++
	}
	if f.DateTo != nil {
		q += fmt.Sprintf(" AND t.date <= $%d", n)
		args = append(args, *f.DateTo)
		n++
	}
	if len(f.TagIDs) > 0 {
		if f.TagMode == "and" {
			for _, tagID := range f.TagIDs {
				q += fmt.Sprintf(` AND EXISTS (SELECT 1 FROM transaction_tags tt WHERE tt.transaction_id = t.id AND tt.tag_id = $%d)`, n)
				args = append(args, tagID)
				n++
			}
		} else {
			q += fmt.Sprintf(` AND EXISTS (SELECT 1 FROM transaction_tags tt WHERE tt.transaction_id = t.id AND tt.tag_id = ANY($%d))`, n)
			args = append(args, f.TagIDs)
			n++
		}
	}
	if f.WithoutTags {
		q += ` AND NOT EXISTS (SELECT 1 FROM transaction_tags tt WHERE tt.transaction_id = t.id)`
	}

	q += " ORDER BY t.date DESC, t.created_at DESC, t.id DESC"

	limit := f.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset := (f.Page - 1) * limit
	if offset < 0 {
		offset = 0
	}
	q += fmt.Sprintf(" LIMIT $%d OFFSET $%d", n, n+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var txs []model.Transaction
	for rows.Next() {
		var tx model.Transaction
		if err := rows.Scan(
			&tx.ID, &tx.AccountID, &tx.ToAccountID, &tx.ToAmount, &tx.Type, &tx.Amount, &tx.Currency,
			&tx.ExchangeRate, &tx.DefaultCurrency, &tx.DefaultCurrencyAmount,
			&tx.CategoryID, &tx.CategoryName, &tx.Description, &tx.Date,
			&tx.CreatedBy, &tx.CreatedAt, &tx.UpdatedAt, &tx.Revision, &tx.ReadOnly,
		); err != nil {
			return nil, err
		}
		txs = append(txs, tx)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(txs) > 0 {
		ids := make([]string, len(txs))
		for i := range txs {
			ids[i] = txs[i].ID
		}
		sharesByTx, err := r.listSharesForTransactions(ctx, ids)
		if err != nil {
			return nil, err
		}
		for i := range txs {
			txs[i].Shares = sharesByTx[txs[i].ID]
		}
	}
	return r.populateAccounts(ctx, txs)
}

func (r *TransactionRepository) Update(ctx context.Context, tx model.Transaction) (model.Transaction, error) {
	if r.pool == nil {
		return r.updateLocked(ctx, tx)
	}
	var result model.Transaction
	err := db.WithTx(ctx, r.pool, func(pgxTx pgx.Tx) error {
		var innerErr error
		result, innerErr = r.WithTx(pgxTx).updateLocked(ctx, tx)
		return innerErr
	})
	return result, err
}

func (r *TransactionRepository) updateLocked(ctx context.Context, tx model.Transaction) (model.Transaction, error) {
	err := r.db.QueryRow(ctx, `
		UPDATE transactions
		SET amount = $2, to_amount = $3, category_id = $4, description = $5,
		    date = $6, default_currency = $7, default_currency_amount = $8,
		    account_id = $9, to_account_id = $10, currency = $11, exchange_rate = $12, type = $13, updated_at = now()
		WHERE id = $1
		RETURNING id, account_id, to_account_id, to_amount, type, amount, currency, exchange_rate,
		          default_currency, default_currency_amount,
		          category_id, description, date, created_by, created_at, updated_at, revision`,
		tx.ID, tx.Amount, tx.ToAmount, tx.CategoryID, tx.Description, tx.Date, tx.DefaultCurrency, tx.DefaultCurrencyAmount,
		tx.AccountID, tx.ToAccountID, tx.Currency, tx.ExchangeRate, tx.Type,
	).Scan(
		&tx.ID, &tx.AccountID, &tx.ToAccountID, &tx.ToAmount, &tx.Type, &tx.Amount, &tx.Currency, &tx.ExchangeRate,
		&tx.DefaultCurrency, &tx.DefaultCurrencyAmount,
		&tx.CategoryID, &tx.Description, &tx.Date, &tx.CreatedBy,
		&tx.CreatedAt, &tx.UpdatedAt, &tx.Revision,
	)
	if isNoRows(err) {
		return model.Transaction{}, fmt.Errorf("transaction %s: %w", tx.ID, apperr.ErrNotFound)
	}
	if err != nil {
		return model.Transaction{}, err
	}

	if tx.Shares != nil {
		if err = r.upsertShares(ctx, tx.ID, tx.Shares); err != nil {
			return model.Transaction{}, fmt.Errorf("upsert shares: %w", err)
		}
	}
	tx.Shares, err = r.listShares(ctx, tx.ID)
	if err != nil {
		return model.Transaction{}, err
	}
	loaded, err := r.populateAccounts(ctx, []model.Transaction{tx})
	if err != nil {
		return model.Transaction{}, err
	}
	return loaded[0], nil
}

func (r *TransactionRepository) Delete(ctx context.Context, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("transaction %s: %w", id, apperr.ErrNotFound)
	}
	return nil
}

func (r *TransactionRepository) GetMemberDefaults(ctx context.Context, accountID string) ([]model.AccountMember, error) {
	rows, err := r.db.Query(ctx, `
		SELECT user_id, default_share FROM account_members WHERE account_id = $1`, accountID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []model.AccountMember
	for rows.Next() {
		var m model.AccountMember
		if err := rows.Scan(&m.UserID, &m.DefaultShare); err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

// --- internal helpers ---

func (r *TransactionRepository) upsertShares(ctx context.Context, txID string, shares []model.TransactionShare) error {
	_, err := r.db.Exec(ctx, `DELETE FROM transaction_shares WHERE transaction_id = $1`, txID)
	if err != nil {
		return err
	}
	for _, s := range shares {
		_, err = r.db.Exec(ctx, `
			INSERT INTO transaction_shares (transaction_id, user_id, amount, is_custom)
			VALUES ($1, $2, $3, $4)`,
			txID, s.UserID, s.Amount, s.IsCustom,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *TransactionRepository) listSharesForTransactions(ctx context.Context, txIDs []string) (map[string][]model.TransactionShare, error) {
	result := make(map[string][]model.TransactionShare, len(txIDs))
	if len(txIDs) == 0 {
		return result, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, transaction_id, user_id, amount, is_custom
		FROM transaction_shares WHERE transaction_id = ANY($1)`, txIDs,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s model.TransactionShare
		if err := rows.Scan(&s.ID, &s.TransactionID, &s.UserID, &s.Amount, &s.IsCustom); err != nil {
			return nil, err
		}
		result[s.TransactionID] = append(result[s.TransactionID], s)
	}
	return result, rows.Err()
}

func (r *TransactionRepository) listShares(ctx context.Context, txID string) ([]model.TransactionShare, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, transaction_id, user_id, amount, is_custom
		FROM transaction_shares WHERE transaction_id = $1`, txID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var shares []model.TransactionShare
	for rows.Next() {
		var s model.TransactionShare
		if err := rows.Scan(&s.ID, &s.TransactionID, &s.UserID, &s.Amount, &s.IsCustom); err != nil {
			return nil, err
		}
		shares = append(shares, s)
	}
	return shares, rows.Err()
}

func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
