package service

import (
	"context"
	"slices"

	"github.com/co-wallet/backend/internal/model"
)

type bankImportAccounts struct {
	owned, transfers []model.Account
}

func (s *BankImportService) importAccounts(ctx context.Context, userID string) (bankImportAccounts, error) {
	owned, err := s.accounts.ListByUser(ctx, userID)
	if err != nil {
		return bankImportAccounts{}, err
	}
	external, err := s.accounts.ListAvailableTransferAccounts(ctx, userID)
	if err != nil {
		return bankImportAccounts{}, err
	}
	transfers := slices.Clone(owned)
	for _, account := range external {
		transfers = append(transfers, model.Account{ID: account.ID, Name: account.Name, Currency: account.Currency, OwnerUsername: account.OwnerUsername})
	}
	return bankImportAccounts{owned: owned, transfers: transfers}, nil
}

func (a bankImportAccounts) forRow(row model.BankImportRow) []model.Account {
	if row.Type == model.TransactionTypeTransfer {
		return a.transfers
	}
	return a.owned
}
