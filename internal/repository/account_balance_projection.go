package repository

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/co-wallet/backend/internal/model"
)

// ProjectBalances uses the same full native account balance as the Accounts page.
// The change rows are query parameters. PostgreSQL adds them as exact decimals.
func (r *AccountRepository) ProjectBalances(ctx context.Context, userID string, changes []model.DraftBalanceChange) ([]model.DraftBalanceProjection, error) {
	accounts := make([]string, len(changes))
	dates := make([]string, len(changes))
	amounts := make([]string, len(changes))
	for i, change := range changes {
		accounts[i] = change.AccountID
		if !change.Date.IsZero() {
			dates[i] = change.Date.Format(time.DateOnly)
		}
		amounts[i] = strconv.FormatFloat(change.Amount, 'f', 4, 64)
	}
	const query = accountBalanceCTEs + `,
		changes AS (
		    SELECT a.id,
		           COALESCE(SUM(effect.amount::numeric) FILTER (
		               WHERE effect.day = '' OR a.initial_balance_date IS NULL
		                   OR NULLIF(effect.day, '')::date >= a.initial_balance_date), 0
		           ) AS amount
		    FROM unnest($2::uuid[], $3::text[], $4::text[]) AS effect(account_id, day, amount)
		    JOIN accounts a ON a.id = effect.account_id
		    GROUP BY a.id
		)
		SELECT a.id, a.name, a.currency, (` + accountTotalNative + `)::text, c.amount::text,
		       (` + accountTotalNative + ` + c.amount)::text
		FROM changes c
		JOIN per_account pa ON pa.id = c.id
		JOIN accounts a ON a.id = pa.id
		LEFT JOIN transfer_in ti ON ti.id = pa.id
		ORDER BY a.name, a.id`
	rows, err := r.db.Query(ctx, query, userID, accounts, dates, amounts)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[model.DraftBalanceProjection])
}
