package service

import (
	"context"
	"errors"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

// Lock memberships on both sides before the ordinary transaction service checks
// the operation. One visible side suffices for a transfer, including its history.
func (w draftWork) requireAccounts(ctx context.Context, userID, source string, destination *string) error {
	if destination == nil {
		return w.requireAccount(ctx, userID, source)
	}
	var external []string
	for _, id := range []string{source, *destination} {
		err := w.requireAccount(ctx, userID, id)
		if errors.Is(err, apperr.ErrForbidden) {
			external = append(external, id)
		} else if err != nil {
			return err
		}
	}
	if len(external) == 2 {
		return apperr.ErrForbidden
	}
	for _, id := range external {
		account, err := w.existingTransferAccount(ctx, id)
		if err != nil {
			return err
		}
		if account.AccessMode != model.AccountAccessModePersonal {
			return apperr.ErrForbidden
		}
	}
	return nil
}

func (w draftWork) existingTransferAccount(ctx context.Context, id string) (model.Account, error) {
	account, err := w.tx.accounts.GetTransferAccount(ctx, id)
	if errors.Is(err, apperr.ErrNotFound) {
		err = apperr.ErrForbidden
	}
	return account, err
}

// Bank evidence can name an external account, but never grants access to its
// transactions, balances, or members. Confirmation still validates the full pair.
func (w draftWork) requireBankImportAccount(ctx context.Context, userID, id string) error {
	err := w.requireAccount(ctx, userID, id)
	if !errors.Is(err, apperr.ErrForbidden) {
		return err
	}
	account, err := w.existingTransferAccount(ctx, id)
	if err != nil {
		return err
	}
	if account.AccessMode != model.AccountAccessModePersonal || !account.AcceptTransfers {
		return apperr.ErrForbidden
	}
	return nil
}

// Existing transfers remain visible and editable from either participating side,
// even when the other side is a shared account or is closed to new transfers.
func (w draftWork) requireSavedTransactionAccess(ctx context.Context, userID string, tx model.Transaction) error {
	ids := []string{tx.AccountID}
	if tx.Type == model.TransactionTypeTransfer && tx.ToAccountID != nil {
		ids = append(ids, *tx.ToAccountID)
	}
	accessible := false
	for _, id := range ids {
		err := w.requireAccount(ctx, userID, id)
		if err == nil {
			accessible = true
		} else if !errors.Is(err, apperr.ErrForbidden) {
			return err
		}
	}
	if !accessible {
		return apperr.ErrForbidden
	}
	return nil
}
