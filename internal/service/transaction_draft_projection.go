package service

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
)

func (s *TransactionDraftService) ProjectBalances(ctx context.Context, userID, id string, version int64, proposalIDs []string) ([]model.DraftBalanceProjection, error) {
	packageID, err := uuid.Parse(id)
	if err != nil {
		return nil, apperr.ErrNotFound
	}
	selected, err := draftSelection(version, proposalIDs)
	if err != nil {
		return nil, err
	}

	var balances []model.DraftBalanceProjection
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		w := s.scoped(tx)
		draft, err := w.repo.Get(ctx, userID, packageID.String(), true)
		if err != nil {
			return err
		}
		order, err := w.prepareSelection(ctx, draft, version, selected)
		if err != nil {
			return err
		}
		changes := make([]model.DraftBalanceChange, 0, 2*len(order))
		for _, i := range order {
			p := draft.Proposals[i]
			changes = appendDraftBalanceChanges(changes, p.Before, -1)
			changes = appendDraftBalanceChanges(changes, p.After, 1)
		}
		balances, err = s.account.WithTx(tx).ProjectBalances(ctx, userID, changes)
		return err
	})
	return balances, err
}

func appendDraftBalanceChanges(changes []model.DraftBalanceChange, tx *model.Transaction, direction float64) []model.DraftBalanceChange {
	if tx == nil {
		return changes
	}
	amount := tx.Amount
	if tx.Type != model.TransactionTypeIncome {
		amount = -amount
	}
	changes = append(changes, model.DraftBalanceChange{AccountID: tx.AccountID, Date: tx.Date, Amount: direction * amount})
	if tx.Type == model.TransactionTypeTransfer && tx.ToAccountID != nil {
		destinationAmount := tx.Amount
		if tx.ToAmount != nil {
			destinationAmount = *tx.ToAmount
		}
		changes = append(changes, model.DraftBalanceChange{AccountID: *tx.ToAccountID, Date: tx.Date, Amount: direction * destinationAmount})
	}
	return changes
}
