package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
)

type AccountRepository struct {
	db db.DBTX
}

const visibleAccount = `a.deleted_at IS NULL
	AND (a.owner_id = $1 OR EXISTS (
		SELECT 1 FROM account_members acl WHERE acl.account_id = a.id AND acl.user_id = $1
	))`

func NewAccountRepository(pool *pgxpool.Pool) *AccountRepository {
	return &AccountRepository{db: pool}
}

// WithTx returns a copy of the repository scoped to the given transaction.
func (r *AccountRepository) WithTx(tx pgx.Tx) *AccountRepository {
	return &AccountRepository{db: tx}
}

// ListByUser returns all non-deleted accounts where user is owner or member.
func (r *AccountRepository) ListByUser(ctx context.Context, userID string) ([]model.Account, error) {
	rows, err := r.db.Query(ctx, `
		SELECT a.id, a.owner_id, a.name, a.access_mode, a.kind, a.currency, a.icon,
		       a.initial_balance, a.initial_balance_date,
		       a.created_at, a.updated_at, a.accept_transfers
		FROM accounts a
		LEFT JOIN account_order ao ON ao.account_id = a.id AND ao.user_id = $1
		WHERE `+visibleAccount+`
		ORDER BY ao.position NULLS LAST, a.created_at, a.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var accounts []model.Account
	for rows.Next() {
		var a model.Account
		if err = rows.Scan(
			&a.ID, &a.OwnerID, &a.Name, &a.AccessMode, &a.Kind, &a.Currency, &a.Icon,
			&a.InitialBalance, &a.InitialBalanceDate,
			&a.CreatedAt, &a.UpdatedAt, &a.AcceptTransfers,
		); err != nil {
			return nil, err
		}
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}

// SetOrder stores only the requesting user's preferences in one atomic statement.
func (r *AccountRepository) SetOrder(ctx context.Context, userID string, accountIDs []string) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO account_order (user_id, account_id, position)
		SELECT $1, account_id, ordinal - 1
		FROM unnest($2::uuid[]) WITH ORDINALITY AS ordered(account_id, ordinal)
		ORDER BY account_id
		ON CONFLICT (user_id, account_id) DO UPDATE SET position = EXCLUDED.position`, userID, accountIDs)
	return err
}

// GetByID returns a non-deleted account by ID. Returns apperr.ErrNotFound if absent or deleted.
func (r *AccountRepository) GetByID(ctx context.Context, id string) (model.Account, error) {
	return r.getAccount(ctx, id, "")
}

// GetTransferAccount keeps external transfer availability stable until commit.
func (r *AccountRepository) GetTransferAccount(ctx context.Context, id string) (model.Account, error) {
	return r.getAccount(ctx, id, " FOR SHARE")
}

func (r *AccountRepository) getAccount(ctx context.Context, id, lock string) (model.Account, error) {
	var a model.Account
	err := r.db.QueryRow(ctx, `
		SELECT id, owner_id, name, access_mode, kind, currency, icon,
		       initial_balance, initial_balance_date,
		       created_at, updated_at, accept_transfers
		FROM accounts WHERE id = $1 AND deleted_at IS NULL`+lock, id,
	).Scan(
		&a.ID, &a.OwnerID, &a.Name, &a.AccessMode, &a.Kind, &a.Currency, &a.Icon,
		&a.InitialBalance, &a.InitialBalanceDate,
		&a.CreatedAt, &a.UpdatedAt, &a.AcceptTransfers,
	)
	if err == pgx.ErrNoRows {
		return model.Account{}, fmt.Errorf("account %s: %w", id, apperr.ErrNotFound)
	}
	return a, err
}

// Create inserts a new account and returns it with DB-generated fields populated.
func (r *AccountRepository) Create(ctx context.Context, a model.Account) (model.Account, error) {
	err := r.db.QueryRow(ctx, `
		INSERT INTO accounts (owner_id, name, access_mode, kind, currency, icon, initial_balance, initial_balance_date, accept_transfers)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, created_at, updated_at`,
		a.OwnerID, a.Name, a.AccessMode, a.Kind, a.Currency, a.Icon,
		a.InitialBalance, a.InitialBalanceDate, a.AcceptTransfers,
	).Scan(&a.ID, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

// Update persists account field changes. Returns the updated account.
func (r *AccountRepository) Update(ctx context.Context, a model.Account) (model.Account, error) {
	err := r.db.QueryRow(ctx, `
		UPDATE accounts
		SET name = $1, icon = $2,
		    initial_balance = $3, initial_balance_date = $4,
		    updated_at = now(), accept_transfers = $6
		WHERE id = $5 AND deleted_at IS NULL
		RETURNING updated_at`,
		a.Name, a.Icon, a.InitialBalance, a.InitialBalanceDate, a.ID, a.AcceptTransfers,
	).Scan(&a.UpdatedAt)
	return a, err
}

func (r *AccountRepository) HasTransactions(ctx context.Context, accountID string) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM transactions
			WHERE account_id = $1 OR to_account_id = $1
		)`, accountID,
	).Scan(&exists)
	return exists, err
}

func (r *AccountRepository) SoftDelete(ctx context.Context, id string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE accounts SET deleted_at = now(), updated_at = now() WHERE id = $1`, id)
	return err
}

// Members

func (r *AccountRepository) GetMembers(ctx context.Context, userID, accountID string) ([]model.AccountMember, error) {
	rows, err := r.db.Query(ctx, `
		SELECT a.id, COALESCE(am.user_id::text, ''), COALESCE(u.username, ''), COALESCE(am.default_share, 0)
		FROM accounts a
		LEFT JOIN (account_members am JOIN users u ON u.id = am.user_id) ON am.account_id = a.id
		WHERE a.id = $2 AND `+visibleAccount+`
		ORDER BY u.username`, userID, accountID)
	if err != nil {
		return nil, err
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[model.AccountMember])
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, apperr.ErrNotFound
	}
	// LEFT JOIN preserves an accessible account even when it has no member rows.
	if members[0].UserID == "" {
		return []model.AccountMember{}, nil
	}
	return members, nil
}

func (r *AccountRepository) AddMember(ctx context.Context, m model.AccountMember) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO account_members (account_id, user_id, default_share) VALUES ($1, $2, $3)
		ON CONFLICT (account_id, user_id) DO UPDATE SET default_share = EXCLUDED.default_share`,
		m.AccountID, m.UserID, m.DefaultShare)
	return err
}

func (r *AccountRepository) UpdateMemberShare(ctx context.Context, accountID, userID string, share float64) error {
	_, err := r.db.Exec(ctx,
		`UPDATE account_members SET default_share = $1 WHERE account_id = $2 AND user_id = $3`,
		share, accountID, userID)
	return err
}

func (r *AccountRepository) RemoveMember(ctx context.Context, accountID, userID string) error {
	_, err := r.db.Exec(ctx,
		`DELETE FROM account_members WHERE account_id = $1 AND user_id = $2`,
		accountID, userID)
	return err
}

const accountBalanceCTEs = `
		WITH per_account AS (
		    SELECT
		        a.id,
		        a.currency,
		        a.initial_balance
		            * COALESCE((SELECT am_me.default_share FROM account_members am_me
		                        WHERE am_me.account_id = a.id AND am_me.user_id = $1), 1.0)
		            + COALESCE(SUM(CASE WHEN t.type = 'income'   THEN ts.amount ELSE 0 END), 0)
		            - COALESCE(SUM(CASE WHEN t.type = 'expense'  THEN ts.amount ELSE 0 END), 0)
		            - COALESCE(SUM(CASE WHEN t.type = 'transfer' THEN ts.amount ELSE 0 END), 0)
		        AS balance_native,
		        a.initial_balance
		            + COALESCE(SUM(CASE WHEN t.type = 'income'   THEN t.amount ELSE 0 END), 0)
		            - COALESCE(SUM(CASE WHEN t.type = 'expense'  THEN t.amount ELSE 0 END), 0)
		            - COALESCE(SUM(CASE WHEN t.type = 'transfer' THEN t.amount ELSE 0 END), 0)
		        AS total_native
		    FROM accounts a
		    LEFT JOIN transactions t ON t.account_id = a.id
		        AND (a.initial_balance_date IS NULL OR t.date >= a.initial_balance_date)
		    LEFT JOIN transaction_shares ts ON ts.transaction_id = t.id AND ts.user_id = $1
		    WHERE a.deleted_at IS NULL
		      AND (a.owner_id = $1 OR EXISTS (
		               SELECT 1 FROM account_members am
		               WHERE am.account_id = a.id AND am.user_id = $1))
		    GROUP BY a.id, a.currency, a.initial_balance
		),
		transfer_in AS (
		    SELECT
		        a.id,
		        COALESCE(SUM(COALESCE(t.to_amount, t.amount)), 0) AS amount
		    FROM accounts a
		    JOIN transactions t ON t.to_account_id = a.id AND t.type = 'transfer'
		        AND (a.initial_balance_date IS NULL OR t.date >= a.initial_balance_date)
		    WHERE a.deleted_at IS NULL
		      AND (a.owner_id = $1 OR EXISTS (
		               SELECT 1 FROM account_members am
		               WHERE am.account_id = a.id AND am.user_id = $1))
		    GROUP BY a.id
		)`

const accountTotalNative = "pa.total_native + COALESCE(ti.amount, 0)"

// ListBalancesByUser returns per-account balance breakdown for all accounts the user
// owns or belongs to. Amounts are converted to displayCurrency using USD-pivot rates.
func (r *AccountRepository) ListBalancesByUser(ctx context.Context, userID, displayCurrency string) (map[string]model.AccountBalance, error) {
	q := accountBalanceCTEs + fmt.Sprintf(`
		SELECT
		    pa.id,
		    pa.balance_native + COALESCE(ti.amount, 0)
		        * COALESCE((SELECT am_me.default_share FROM account_members am_me
		                    WHERE am_me.account_id = pa.id AND am_me.user_id = $1), 1.0),
		    %s AS balance_display,
		    %s,
		    %s AS total_display
		FROM per_account pa
		LEFT JOIN transfer_in ti ON ti.id = pa.id`,
		convertExpr("pa.balance_native + COALESCE(ti.amount, 0) * COALESCE((SELECT am_me.default_share FROM account_members am_me WHERE am_me.account_id = pa.id AND am_me.user_id = $1), 1.0)", "pa.currency", 2),
		accountTotalNative,
		convertExpr(accountTotalNative, "pa.currency", 2),
	)

	rows, err := r.db.Query(ctx, q, userID, displayCurrency)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]model.AccountBalance)
	for rows.Next() {
		var b model.AccountBalance
		if err = rows.Scan(&b.AccountID, &b.BalanceNative, &b.BalanceDisplay, &b.TotalNative, &b.TotalDisplay); err != nil {
			return nil, err
		}
		result[b.AccountID] = b
	}
	return result, rows.Err()
}

func (r *AccountRepository) IsMember(ctx context.Context, accountID, userID string) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM account_members WHERE account_id = $1 AND user_id = $2
			UNION
			SELECT 1 FROM accounts WHERE id = $1 AND owner_id = $2 AND deleted_at IS NULL
		)`, accountID, userID,
	).Scan(&exists)
	return exists, err
}

func (r *AccountRepository) ListTransferAccounts(ctx context.Context, username string) ([]model.TransferAccount, error) {
	rows, err := r.db.Query(ctx, `SELECT a.id, a.name, a.icon, a.currency
		FROM accounts a JOIN users u ON u.id = a.owner_id
		WHERE u.username = $1 AND a.accept_transfers AND a.access_mode = 'personal' AND a.deleted_at IS NULL
		ORDER BY a.name, a.id`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []model.TransferAccount{}
	for rows.Next() {
		var a model.TransferAccount
		if err := rows.Scan(&a.ID, &a.Name, &a.Icon, &a.Currency); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

// ListAvailableTransferAccounts exposes only enabled personal accounts of other active users.
func (r *AccountRepository) ListAvailableTransferAccounts(ctx context.Context, requesterID string) ([]model.TransferAccount, error) {
	rows, err := r.db.Query(ctx, `SELECT a.id, a.name, a.icon, a.currency, u.username
		FROM accounts a JOIN users u ON u.id = a.owner_id
		WHERE a.owner_id <> $1 AND u.is_active AND a.accept_transfers
		  AND a.access_mode = 'personal' AND a.deleted_at IS NULL
		ORDER BY u.username, a.name, a.id`, requesterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []model.TransferAccount{}
	for rows.Next() {
		var a model.TransferAccount
		if err := rows.Scan(&a.ID, &a.Name, &a.Icon, &a.Currency, &a.OwnerUsername); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
