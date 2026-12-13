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
	states := bankImportRowStates(draft.BankImport)
	state := states[edit.Position]
	if state.AppliedProposalID != "" {
		return model.DraftPackage{}, fmt.Errorf("bank row is already applied: %w", apperr.ErrConflict)
	}
	report, err := readBankImportReport(draft)
	if err != nil {
		return model.DraftPackage{}, err
	}
	row := &req.Rows[edit.Position-1]
	state = applyBankRowEdit(row, state, report.Rows[edit.Position-1], edit)
	if edit.Row == nil && state == states[edit.Position] {
		return w.visible(ctx, draft)
	}
	states[edit.Position] = state
	return w.saveBankImport(ctx, draft)
}

func applyBankRowEdit(row *model.BankImportRow, state model.BankImportRowState, original bankImportRowDiagnostic, edit model.BankImportRowEdit) model.BankImportRowState {
	if edit.Row != nil {
		if !state.Corrected {
			state.SourceAccountID = original.AccountID
		}
		*row = correctedBankImportRow(*row, *edit.Row)
		state.Corrected, state.Details = true, edit.Details
		if state.Decision == model.BankImportLegacyReview {
			state.Decision = ""
		}
	} else if *edit.Excluded {
		state.Decision = model.BankImportExclude
	} else {
		state.Decision = model.BankImportRestore
	}
	return state
}

func (w draftWork) editableBankImport(ctx context.Context, userID, id string, version int64) (model.DraftPackage, error) {
	if err := w.repo.LockBankImportPreparation(ctx, userID); err != nil {
		return model.DraftPackage{}, err
	}
	draft, err := w.bankImportTarget(ctx, userID, id, "", "")
	if err != nil {
		return model.DraftPackage{}, err
	}
	if err := requireOpenBankImport(draft, version); err != nil {
		return model.DraftPackage{}, err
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
	return s.RefreshExpenseCostSelection(ctx, userID, id, version, nil)
}

func (s *TransactionDraftService) RefreshExpenseCostSelection(ctx context.Context, userID, id string, version int64, ids []string) (model.DraftPackage, error) {
	draft, err := s.Get(ctx, userID, id)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.ScenarioCost != nil {
		return s.PrepareExpenseCostForDraft(ctx, userID, id, version, ids, draft.ScenarioCost.Filter)
	}
	if draft.ExpenseCostFilter == nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if draft.Status() != model.DraftPackageOpen || draft.Version != version {
		return model.DraftPackage{}, apperr.ErrConflict
	}
	return s.PrepareExpenseCost(ctx, userID, *draft.ExpenseCostFilter)
}
