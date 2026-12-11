package repository

import (
	"context"
	"fmt"

	"github.com/co-wallet/backend/internal/model"
)

// ListForTransferRate loads the selected records and checks their visibility in
// one statement. A recipient can read the transfer amounts, while fee expenses
// are only visible through their own source account.
func (r *TransactionRepository) ListForTransferRate(ctx context.Context, userID string, ids []string) ([]model.TransferRateEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT t.id, t.revision, t.type, t.date, t.account_id, t.currency, t.amount,
		       COALESCE(t.to_account_id::text, ''), COALESCE(destination.currency, ''), t.to_amount
		FROM transactions t
		LEFT JOIN accounts destination ON destination.id = t.to_account_id
		WHERE t.id = ANY($2::uuid[]) AND EXISTS (
		    SELECT 1 FROM accounts side
		    WHERE (side.id = t.account_id OR (t.type = 'transfer' AND side.id = t.to_account_id))
		      AND ((side.owner_id = $1 AND side.deleted_at IS NULL) OR EXISTS (
		          SELECT 1 FROM account_members am WHERE am.account_id = side.id AND am.user_id = $1
		      ))
		)`, userID, ids)
	if err != nil {
		return nil, fmt.Errorf("list transfer rate entries: %w", err)
	}
	defer rows.Close()

	var entries []model.TransferRateEntry
	for rows.Next() {
		var entry model.TransferRateEntry
		if err := rows.Scan(&entry.ID, &entry.Revision, &entry.Type, &entry.Date,
			&entry.FromAccountID, &entry.FromCurrency, &entry.Amount,
			&entry.ToAccountID, &entry.ToCurrency, &entry.ToAmount); err != nil {
			return nil, fmt.Errorf("scan transfer rate entry: %w", err)
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
