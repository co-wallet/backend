package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (s *TransactionDraftService) EditBankImportRow(ctx context.Context, userID, id string, edit model.BankImportRowEdit) (model.DraftPackage, error) {
	packageID, err := uuid.Parse(id)
	if err != nil || edit.Position < 1 {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if edit.Version < 1 || (edit.Row == nil) == (edit.Excluded == nil) {
		return model.DraftPackage{}, fmt.Errorf("provide a draft version and one row edit: %w", apperr.ErrValidation)
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		return w.editBankImportRow(ctx, userID, packageID.String(), edit)
	})
}

func (w draftWork) editBankImportRow(ctx context.Context, userID, id string, edit model.BankImportRowEdit) (model.DraftPackage, error) {
	draft, err := w.editableBankImport(ctx, userID, id, edit.Version)
	if err != nil {
		return model.DraftPackage{}, err
	}
	req := draft.BankImport.Submission
	if req == nil || edit.Position > len(req.Rows) {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	row := &req.Rows[edit.Position-1]
	if edit.Row != nil {
		*row = correctedBankImportRow(*row, *edit.Row)
	} else {
		row.Excluded = *edit.Excluded
	}
	key, err := bankImportSubmissionKey(*req)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.BankImport.CurrentKey == key {
		return w.visible(ctx, draft)
	}
	req.ExistingPackageID = draft.ID
	return w.saveBankImport(ctx, draft, *req, key)
}

func (w draftWork) editableBankImport(ctx context.Context, userID, id string, version int64) (model.DraftPackage, error) {
	if err := w.repo.LockBankImportPreparation(ctx, userID); err != nil {
		return model.DraftPackage{}, err
	}
	draft, err := w.bankImportTarget(ctx, userID, id, "")
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.AppliedAt != nil || draft.Version != version {
		return model.DraftPackage{}, fmt.Errorf("bank import package is finalized or changed: %w", apperr.ErrConflict)
	}
	if err := w.bankImportAccess(ctx, draft); err != nil {
		return model.DraftPackage{}, err
	}
	return draft, nil
}

func correctedBankImportRow(original, correction model.BankImportRow) model.BankImportRow {
	correction.Bank, correction.BankOperationID = original.Bank, original.BankOperationID
	correction.ScreenshotID, correction.ScreenshotRow = original.ScreenshotID, original.ScreenshotRow
	return correction
}

func (s *TransactionDraftService) RefreshExpenseCost(ctx context.Context, userID, id string, version int64) (model.DraftPackage, error) {
	draft, err := s.Get(ctx, userID, id)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.ExpenseCostFilter == nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if draft.AppliedAt != nil || draft.Version != version {
		return model.DraftPackage{}, fmt.Errorf("expense cost draft is finalized or changed: %w", apperr.ErrConflict)
	}
	return s.PrepareExpenseCost(ctx, userID, *draft.ExpenseCostFilter)
}
