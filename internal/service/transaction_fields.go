package service

import (
	"context"
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func applyTransactionFields(tx model.Transaction, req *model.UpdateTransactionReq) (model.Transaction, error) {
	if req.Type != nil {
		if !req.Type.IsValid() {
			return model.Transaction{}, apperr.ErrValidation
		}
		if tx.Type != *req.Type {
			tx.CategoryID = nil
			tx.CategoryName = nil
		}
		tx.Type = *req.Type
		if tx.Type != model.TransactionTypeTransfer {
			tx.ToAccountID = nil
			tx.AccountTo = nil
			tx.ToAmount = nil
		}
	}
	for _, field := range req.ClearFields {
		if err := clearTransactionField(&tx, req, field); err != nil {
			return model.Transaction{}, err
		}
	}
	return tx, nil
}

func clearTransactionField(tx *model.Transaction, req *model.UpdateTransactionReq, field string) error {
	switch field {
	case "description":
		tx.Description = nil
		req.Description = nil
	case "categoryId":
		tx.CategoryID = nil
		tx.CategoryName = nil
		req.CategoryID = nil
	case "toAccountId":
		tx.ToAccountID = nil
		tx.AccountTo = nil
		req.ToAccountID = nil
	case "toAmount":
		tx.ToAmount = nil
		req.ToAmount = nil
	case "exchangeRate":
		tx.ExchangeRate = nil
		req.ExchangeRate = nil
	case "defaultCurrency":
		tx.DefaultCurrency = nil
		tx.DefaultCurrencyAmount = nil
		req.DefaultCurrency = nil
		req.DefaultCurrencyAmount = nil
	case "defaultCurrencyAmount":
		tx.DefaultCurrencyAmount = nil
		req.DefaultCurrencyAmount = nil
	case "tags":
		req.Tags = []string{}
	case "shares":
		req.Shares = nil
	default:
		return apperr.ErrValidation
	}
	return nil
}

func applyRecipientClears(tx *model.Transaction, req *model.UpdateTransactionReq) error {
	for _, field := range req.ClearFields {
		switch field {
		case "description":
			tx.Description = nil
			req.Description = nil
		case "toAmount":
			tx.ToAmount = nil
			req.ToAmount = nil
		default:
			return apperr.ErrForbidden
		}
	}
	return nil
}

func normalizeTransactionUpdate(req model.UpdateTransactionReq) model.UpdateTransactionReq {
	var unused model.Transaction
	for _, field := range req.ClearFields {
		// Неизвестные поля повторно проверяются после авторизации в prepareUpdate.
		if err := clearTransactionField(&unused, &req, field); err != nil {
			return req
		}
	}
	return req
}

func (w draftWork) fillDraftBaseCurrency(ctx context.Context, userID string, current *string, requested **string, amount *float64) error {
	if amount == nil || *requested != nil || current != nil {
		return nil
	}
	code, err := w.repo.UserBaseCurrency(ctx, userID)
	if err != nil {
		return err
	}
	*requested = &code
	return nil
}
