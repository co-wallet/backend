package service

import (
	"context"
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (w draftWork) rejectableDraft(ctx context.Context, userID, id string, version int64) (model.DraftPackage, error) {
	if err := w.repo.LockBankImportPreparation(ctx, userID); err != nil {
		return model.DraftPackage{}, err
	}
	draft, err := w.repo.Get(ctx, userID, id, true)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if err := requireOpenBankImport(draft, version); err != nil {
		return model.DraftPackage{}, err
	}
	if draft.Source == "transaction_batch" {
		return draft, nil
	}
	if draft.BankImport == nil || draft.BankImport.Submission == nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if err := w.bankImportAccess(ctx, draft); err != nil {
		return model.DraftPackage{}, err
	}
	return draft, nil
}
