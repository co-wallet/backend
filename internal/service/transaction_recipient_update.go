package service

import (
	"context"
	"fmt"
	"math"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (s *TransactionService) prepareRecipientUpdate(ctx context.Context, userID string, tx model.Transaction, req model.UpdateTransactionReq) (model.Transaction, error) {
	if err := s.recipientUpdateAccess(ctx, userID, tx); err != nil {
		return model.Transaction{}, err
	}
	if err := validateRecipientEdit(tx, req); err != nil {
		return model.Transaction{}, err
	}
	var err error
	tx, err = s.moveRecipientDestination(ctx, userID, tx, req.ToAccountID)
	if err != nil {
		return model.Transaction{}, err
	}

	if err := applyRecipientClears(&tx, &req); err != nil {
		return model.Transaction{}, err
	}
	if err := applyRecipientFields(&tx, req); err != nil {
		return model.Transaction{}, err
	}
	if req.Amount != nil {
		tx.Shares, err = s.recalcShares(ctx, tx)
		if err != nil {
			return model.Transaction{}, err
		}
	}
	tx.ReadOnly = true
	return tx, nil
}

func validateRecipientEdit(tx model.Transaction, req model.UpdateTransactionReq) error {
	if req.AccountID != nil && *req.AccountID != tx.AccountID {
		return fmt.Errorf("source members must change the source account: %w", apperr.ErrForbidden)
	}
	for _, specified := range []bool{req.Shares != nil, req.Tags != nil, req.CategoryID != nil, req.ExchangeRate != nil, req.DefaultCurrency != nil, req.DefaultCurrencyAmount != nil, req.Type != nil, req.Currency != nil} {
		if specified {
			return fmt.Errorf("source metadata is private: %w", apperr.ErrForbidden)
		}
	}

	return nil
}

func (s *TransactionService) recipientDestination(ctx context.Context, userID, id string) (model.Account, error) {
	member, err := s.accounts.IsMember(ctx, id, userID)
	if err != nil {
		return model.Account{}, err
	}
	if !member {
		return model.Account{}, apperr.ErrForbidden
	}
	return s.accounts.GetTransferAccount(ctx, id)
}

func applyRecipientFields(tx *model.Transaction, req model.UpdateTransactionReq) error {
	amount, err := recipientAmount(tx.Amount, req.Amount)
	if err != nil {
		return err
	}
	tx.Amount = amount
	syncRecipientCredit(tx, req)

	if err := validateTransferAmount(*tx); err != nil {
		return err
	}
	if req.Description != nil {
		tx.Description = req.Description
	}
	if req.Date != nil {
		tx.Date = *req.Date
	}
	return nil
}

func (s *TransactionService) recipientUpdateAccess(ctx context.Context, userID string, tx model.Transaction) error {
	if tx.Type != model.TransactionTypeTransfer || tx.ToAccountID == nil {
		return apperr.ErrForbidden
	}
	member, err := s.accounts.IsMember(ctx, *tx.ToAccountID, userID)
	if err != nil {
		return err
	}
	if !member {
		return apperr.ErrForbidden
	}
	return nil
}

func recipientAmount(current float64, amount *float64) (float64, error) {
	if amount == nil {
		return current, nil
	}
	if *amount <= 0 || math.IsNaN(*amount) || math.IsInf(*amount, 0) {
		return 0, apperr.ErrValidation
	}
	return *amount, nil
}
func syncRecipientCredit(tx *model.Transaction, req model.UpdateTransactionReq) {
	if req.ToAmount != nil {
		tx.ToAmount = req.ToAmount
		return
	}
	if req.Amount == nil {
		return
	}
	if tx.AccountTo != nil && tx.AccountTo.Currency == tx.Currency {
		tx.ToAmount = req.Amount
	}
}

func (s *TransactionService) moveRecipientDestination(ctx context.Context, userID string, tx model.Transaction, id *string) (model.Transaction, error) {
	if id == nil || *id == *tx.ToAccountID {
		return tx, nil
	}
	destination, err := s.recipientDestination(ctx, userID, *id)
	if err != nil {
		return model.Transaction{}, err
	}
	if tx.AccountTo == nil || tx.AccountTo.Currency != destination.Currency {
		tx.ToAmount = nil
	}
	tx.ToAccountID, tx.AccountTo = id, &destination
	return tx, nil
}
