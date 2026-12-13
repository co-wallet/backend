package service

import (
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"strings"
)

func normalizeOpeningRates(input []model.OpeningBalanceRate) ([]model.OpeningBalanceRate, error) {
	result := make([]model.OpeningBalanceRate, len(input))
	ids := make([]string, len(input))
	for i, rate := range input {
		rate.BaseCurrency = strings.ToUpper(strings.TrimSpace(rate.BaseCurrency))
		if !validCurrencyCode(rate.BaseCurrency) || !draftAmountFits(rate.Rate, 6) {
			return nil, apperr.ErrValidation
		}
		ids[i] = rate.AccountID
		result[i] = rate
	}
	normalized, err := expenseCostIDs(ids)
	if err != nil {
		return nil, err
	}
	for i, id := range normalized {
		result[i].AccountID = id
	}
	return result, nil
}

func applyOpeningRates(history *model.ExpenseCostHistory, rates []model.OpeningBalanceRate) error {
	for _, rate := range rates {
		found := false
		for i, account := range history.Accounts {
			if account.ID != rate.AccountID {
				continue
			}
			if rate.BaseCurrency != history.BaseCurrency || (account.Currency == history.BaseCurrency && rate.Rate != 1) {
				return apperr.ErrValidation
			}
			history.Accounts[i].OpeningBaseRate = ptr.To(rate.Rate)
			found = true
		}
		if !found {
			return apperr.ErrNotFound
		}
	}
	return nil
}
