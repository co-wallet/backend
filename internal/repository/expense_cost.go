package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
)

type expenseCostLockMode string

const (
	expenseCostReadLock  expenseCostLockMode = "SHARE"
	expenseCostWriteLock expenseCostLockMode = "EXCLUSIVE"
)

// LockExpenseCostCreate serializes automatic creates before protecting the
// history against all writers, including imports and backdated changes.
// Called only by the ordinary create path inside its write transaction.
func (r *TransactionRepository) LockExpenseCostCreate(ctx context.Context, date time.Time, amount float64) (time.Time, float64, error) {
	if _, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('expense-cost-create:' || current_schema(), 0))`); err != nil {
		return time.Time{}, 0, err
	}
	if err := lockExpenseCostHistory(ctx, r.db, expenseCostWriteLock); err != nil {
		return time.Time{}, 0, err
	}
	// Preview places the new expense last on its date. now() would instead
	// order concurrent creates by transaction start, not by lock acquisition.
	var createdAt time.Time
	var storedAmount float64
	err := r.db.QueryRow(ctx, `SELECT GREATEST(clock_timestamp(), max(created_at) + interval '1 microsecond'), $2::numeric(15,4)::float8
		FROM transactions WHERE date = $1`, date, amount).Scan(&createdAt, &storedAmount)
	return createdAt, storedAmount, err
}

func lockExpenseCostHistory(ctx context.Context, conn db.DBTX, mode expenseCostLockMode) error {
	_, err := conn.Exec(ctx, `LOCK TABLE accounts, account_members, categories, transaction_shares, transactions, users IN `+string(mode)+` MODE NOWAIT`)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return fmt.Errorf("expense cost history is being updated: %w", apperr.ErrConflict)
	}
	return err
}

// ReadExpenseCostHistory uses one statement so rights, transaction revisions,
// opening balances and shares always come from the same PostgreSQL snapshot.
func (r *TransactionRepository) ReadExpenseCostHistory(ctx context.Context, userID string, scope model.ExpenseCostScope) (model.ExpenseCostHistory, error) {
	const query = `
		WITH RECURSIVE visible AS MATERIALIZED (
		    SELECT a.id, a.name, a.currency, a.initial_balance, a.initial_balance_date
		    FROM accounts a
		    WHERE a.deleted_at IS NULL AND (a.owner_id = $1 OR EXISTS (
		        SELECT 1 FROM account_members m WHERE m.account_id = a.id AND m.user_id = $1
		    ))
		), selected AS MATERIALIZED (
		    SELECT t.id, t.account_id, t.date, share.amount AS share_amount
		    FROM transactions t JOIN visible a ON a.id = t.account_id
		    LEFT JOIN transaction_shares share ON share.transaction_id = t.id AND share.user_id = $1
		    WHERE t.type = 'expense' AND (
		        t.id = ANY($2::uuid[]) OR (
		            t.date BETWEEN $4::date AND $5::date AND share.amount IS NOT NULL
		            AND (COALESCE(cardinality($3::uuid[]), 0) = 0 OR a.id = ANY($3::uuid[]))
		        )
		    )
		), cutoff AS (
		    SELECT GREATEST(max(date), $7::date) AS day FROM selected
		), relevant(id) AS (
		    (SELECT account_id FROM selected UNION SELECT id FROM visible WHERE id = $6::uuid OR $9::boolean OR id = ANY($10::uuid[]))
		    UNION
		    SELECT src.id FROM relevant dst
		    JOIN transactions t ON t.to_account_id = dst.id AND t.type = 'transfer'
		    JOIN visible src ON src.id = t.account_id
		    CROSS JOIN cutoff WHERE t.date <= cutoff.day
		), history_end AS (
		    SELECT GREATEST(cutoff.day + 1, (
		        SELECT max(t.date) FROM transactions t JOIN relevant a ON a.id = t.account_id
		        WHERE t.type = 'expense' AND t.date > cutoff.day
		          AND (t.id = ANY($8::uuid[]) OR t.description ~* '[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}')
		    )) AS day FROM cutoff
		), accounts_for_cost AS (
		    SELECT a.id AS "ID", a.name AS "Name", a.currency AS "Currency", a.initial_balance AS "InitialBalance",
		           a.initial_balance_date::timestamp AT TIME ZONE 'UTC' AS "InitialBalanceDate"
		    FROM visible a JOIN relevant r USING (id)
		), movement_ids AS (
		    SELECT t.id FROM relevant a JOIN transactions t ON t.account_id = a.id
		    CROSS JOIN history_end h WHERE t.date <= h.day
		    UNION
		    SELECT t.id FROM relevant a JOIN transactions t ON t.to_account_id = a.id AND t.type = 'transfer'
		    CROSS JOIN history_end h WHERE t.date <= h.day
		    UNION
		    SELECT t.id FROM transactions t JOIN visible a ON a.id = t.account_id
		    CROSS JOIN history_end h WHERE t.date <= h.day AND t.type = 'expense' AND t.id = ANY($8::uuid[])
		), movements AS (
		    SELECT t.id AS "ID", t.revision AS "Revision", t.type AS "Type",
		           t.date::timestamp AT TIME ZONE 'UTC' AS "Date", t.created_at AS "CreatedAt",
		           COALESCE(src.id::text, '') AS "AccountID", COALESCE(dst.id::text, '') AS "ToAccountID",
		           CASE WHEN src.id IS NOT NULL THEN t.amount ELSE 0 END AS "Amount",
		           CASE WHEN src.id IS NOT NULL THEN t.currency ELSE '' END AS "Currency",
		           COALESCE(dst.currency, '') AS "ToCurrency",
		           CASE WHEN dst.id IS NOT NULL THEN COALESCE(t.to_amount,
		                CASE WHEN t.currency = dst.currency THEN t.amount END) END AS "ToAmount",
		           (SELECT amount FROM transaction_shares WHERE transaction_id=t.id AND user_id=$1) AS "ShareAmount", s.id IS NOT NULL AS "Selected",
		           CASE WHEN t.type = 'expense' THEN COALESCE(t.description, '') ELSE '' END AS "Description",
		           COALESCE(c.name, '') AS "Category"
		    FROM transactions t JOIN movement_ids m USING (id)
		    LEFT JOIN visible src ON src.id = t.account_id
		    LEFT JOIN visible dst ON dst.id = t.to_account_id AND t.type = 'transfer'
		    LEFT JOIN selected s ON s.id = t.id
		    LEFT JOIN categories c ON c.id = t.category_id AND t.type = 'expense' AND src.id IS NOT NULL
		)
		SELECT u.default_currency,
		       (SELECT count(*) FROM visible WHERE id = ANY($3::uuid[])),
		       (SELECT jsonb_agg(a) FROM accounts_for_cost a),
		       (SELECT jsonb_agg(t) FROM movements t)
		FROM users u WHERE u.id = $1 AND u.is_active`
	var history model.ExpenseCostHistory
	err := r.db.QueryRow(ctx, query, userID, scope.ExpenseIDs, scope.AccountIDs, scope.DateFrom, scope.DateTo,
		scope.PreviewAccountID, scope.PreviewDate, scope.FeeExpenseIDs, scope.AllVisible, scope.OpeningAccountIDs,
	).Scan(&history.BaseCurrency, &history.VisibleAccountCount, &history.Accounts, &history.Events)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.ExpenseCostHistory{}, fmt.Errorf("expense cost user: %w", apperr.ErrNotFound)
	}
	if err != nil {
		return model.ExpenseCostHistory{}, fmt.Errorf("read expense cost history: %w", err)
	}
	return history, nil
}
