package service

import (
	"context"
	"fmt"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

func (s *TransactionService) PreviewExpenseCost(ctx context.Context, userID string, input model.ExpenseCostPreview) (model.ExpenseCost, error) {
	return s.expenseCosts.Preview(ctx, userID, input)
}

func (s *TransactionService) priceExpenseOnCreate(ctx context.Context, tx *model.Transaction) error {
	if s.lockExpenseCost == nil || tx.Type != model.TransactionTypeExpense || tx.DefaultCurrencyAmount != nil {
		return nil
	}
	date := calendarDate(tx.Date)
	// Price the amount PostgreSQL will store, including four-place rounding.
	createdAt, amount, err := s.lockExpenseCost(ctx, date, tx.Amount)
	if err != nil {
		return err
	}
	cost, err := s.PreviewExpenseCost(ctx, tx.CreatedBy, model.ExpenseCostPreview{AccountID: tx.AccountID, Date: date, Amount: amount})
	if err != nil {
		return err
	}
	if tx.Currency != cost.Currency {
		return fmt.Errorf("expense currency does not match the account: %w", apperr.ErrValidation)
	}
	tx.CreatedAt, tx.Amount = createdAt, amount
	tx.DefaultCurrencyAmount, tx.DefaultCurrency = cost.StorageBaseAmount, nil
	if cost.StorageBaseAmount != nil {
		tx.DefaultCurrency = ptr.To(cost.BaseCurrency)
	}
	return nil
}
