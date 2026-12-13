package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

func (w draftWork) confirmBankImport(ctx context.Context, draft model.DraftPackage, version int64, selected map[string]bool) (model.DraftPackage, error) {
	if draft.Status() == model.DraftPackageApplied && sameBankConfirmation(draft, version, selected) {
		return w.visible(ctx, draft)
	}
	if err := requireOpenBankImport(draft, version); err != nil {
		return model.DraftPackage{}, err
	}
	if err := w.repo.LockBankImportConfirmation(ctx, draft.AuthorID); err != nil {
		return model.DraftPackage{}, err
	}
	order, err := w.prepareBankImportSelection(ctx, &draft, selected)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if err := w.writeDraftSelection(ctx, draft, order); err != nil {
		return model.DraftPackage{}, err
	}
	draft.BankImport.Confirmation = &model.BankImportConfirmation{Version: version, ProposalIDs: slices.Sorted(maps.Keys(selected))}
	if err := retainAppliedBankRows(&draft); err != nil {
		return model.DraftPackage{}, err
	}
	draft, err = w.repo.Save(ctx, draft, model.DraftPackageApplied)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return w.visible(ctx, draft)
}

func sameBankConfirmation(draft model.DraftPackage, version int64, selected map[string]bool) bool {
	if confirmed := draft.BankImport.Confirmation; confirmed != nil {
		return confirmed.Version == version && slices.Equal(confirmed.ProposalIDs, slices.Sorted(maps.Keys(selected)))
	}
	// Older confirmations stored only the resulting proposal statuses.
	var applied []string
	for _, proposal := range draft.Proposals {
		if proposal.Status == model.DraftApplied {
			applied = append(applied, proposal.ID)
		}
	}
	slices.Sort(applied)
	return slices.Equal(applied, slices.Sorted(maps.Keys(selected)))
}

func (w draftWork) prepareBankImportSelection(ctx context.Context, draft *model.DraftPackage, selected map[string]bool) ([]int, error) {
	originalProposals := draft.Proposals
	if err := validateSelectedIDs(originalProposals, selected); err != nil {
		return nil, err
	}
	if err := describeLegacyBankImport(draft); err != nil {
		return nil, err
	}
	report, err := readBankImportReport(*draft)
	if err != nil {
		return nil, err
	}
	for i := range report.Rows {
		if err := w.restoreLegacyBankProposal(ctx, draft, &report.Rows[i]); err != nil {
			return nil, err
		}
	}
	if err := setBankImportReport(draft, report); err != nil {
		return nil, err
	}
	order, err := w.validateBankImportSelection(ctx, *draft, report, originalProposals, selected)
	if err != nil {
		return nil, err
	}
	return order, w.checkBankImportIdentities(ctx, *draft, report, order)
}

func (w draftWork) validateBankImportSelection(ctx context.Context, draft model.DraftPackage, report BankImportDiagnostics, originalProposals []model.DraftProposal, selected map[string]bool) ([]int, error) {
	order := make([]int, 0, len(draft.Proposals))
	conflict := &DraftConfirmationConflict{}
	for _, row := range report.Rows {
		index := row.ProposalPosition - 1
		if !isRequestedBankRow(row, originalProposals, selected) {
			continue
		}
		var proposal *model.DraftProposal
		if index >= 0 {
			proposal = &draft.Proposals[index]
		}
		source := draft.BankImport.Rows[row.Position].SourceAccountID
		reason, err := w.checkBankImportRow(ctx, draft.AuthorID, row, source, proposal)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			conflict.Proposals = append(conflict.Proposals, rowConflict(row.Position, proposal, reason))
			continue
		}
		order = append(order, index)
	}
	if len(conflict.Proposals) > 0 {
		return nil, conflict
	}
	if len(order) == 0 {
		return nil, missingDraftSelection()
	}
	return order, nil
}

func rowConflict(position int, proposal *model.DraftProposal, reason model.DraftConflictReason) DraftProposalConflict {
	conflict := DraftProposalConflict{Position: position, Reason: reason}
	if proposal != nil {
		conflict.ProposalID = proposal.ID
	}
	return conflict
}

func isRequestedBankRow(row bankImportRowDiagnostic, proposals []model.DraftProposal, selected map[string]bool) bool {
	if selected != nil && row.ProposalPosition > 0 && row.ProposalPosition <= len(proposals) {
		return selected[proposals[row.ProposalPosition-1].ID]
	}
	return *row.Selected
}

func (w draftWork) checkBankImportRow(ctx context.Context, userID string, row bankImportRowDiagnostic, source string, proposal *model.DraftProposal) (model.DraftConflictReason, error) {
	for _, accountID := range []string{row.AccountID, row.ToAccountID, source} {
		if accountID == "" {
			continue
		}
		if err := w.requireBankImportAccount(ctx, userID, accountID); err != nil {
			return bankRowConflict(err)
		}
	}
	if proposal == nil {
		return model.DraftInvalid, nil
	}
	if proposal.Status != model.DraftPending {
		return model.DraftNotPending, nil
	}
	return bankRowConflict(w.prepare(ctx, userID, proposal))
}

func bankRowConflict(err error) (model.DraftConflictReason, error) {
	if reason := draftConflictReason(err); reason != "" {
		return reason, nil
	}
	return "", err
}

// Some older rows have no proposal because their historical status blocked preparation.
// Rebuild the proposal from current fields before validation.
func (w draftWork) restoreLegacyBankProposal(ctx context.Context, draft *model.DraftPackage, row *bankImportRowDiagnostic) error {
	legacy := row.Status == model.BankImportPossibleDuplicate || slices.Contains(row.Reasons, legacyBankExclusionReason)
	if row.ProposalPosition != 0 || !legacy || !*row.Selected {
		return nil
	}
	accounts, err := w.bankImport.importAccounts(ctx, draft.AuthorID)
	if err != nil {
		return err
	}
	input := draft.BankImport.Submission.Rows[row.Position-1]
	item := prepareBankImportRow(input, row.Position, accounts.forRow(input))
	item.state = draft.BankImport.Rows[row.Position]
	item.applyTransactionDetails()
	if item.create == nil {
		return nil
	}
	data, err := json.Marshal(item.identity)
	if err != nil {
		return fmt.Errorf("encode bank import identity: %w", err)
	}
	draft.Proposals = append(draft.Proposals, model.DraftProposal{
		ID: uuid.NewString(), Kind: "create", Status: model.DraftPending, Change: model.DraftProposalInput{Create: item.create, Diagnostics: data},
	})
	row.ProposalPosition = len(draft.Proposals)
	return nil
}

func retainAppliedBankRows(draft *model.DraftPackage) error {
	report, err := readBankImportReport(*draft)
	if err != nil {
		return err
	}
	proposals := make([]model.DraftProposal, 0, len(draft.Proposals))
	for i := range report.Rows {
		row := &report.Rows[i]
		if row.ProposalPosition > 0 {
			proposal := draft.Proposals[row.ProposalPosition-1]
			row.ProposalPosition = 0
			if proposal.Status == model.DraftApplied {
				proposals = append(proposals, proposal)
				row.ProposalPosition, row.Status = len(proposals), model.BankImportApplied
			}
		}
		if *row.Selected && row.Status != model.BankImportApplied {
			row.Status = model.BankImportSkipped
		}
		row.Selected = ptr.To(false)
	}
	report.NewRows = 0
	for i := range report.Totals {
		report.Totals[i].Selected = bankImportAmountDiagnostic{Amount: "0.0000"}
	}
	draft.Proposals = proposals
	return setBankImportReport(draft, report)
}

func (w draftWork) checkBankImportIdentities(ctx context.Context, draft model.DraftPackage, report BankImportDiagnostics, order []int) error {
	positions := make(map[int]int, len(report.Rows))
	for _, row := range report.Rows {
		if row.ProposalPosition > 0 {
			positions[row.ProposalPosition-1] = row.Position
		}
	}
	var checks []bankImportIdentityCheck
	var keys []string
	for _, index := range order {
		position := positions[index]
		if draft.BankImport.Rows[position].Decision == model.BankImportRestore {
			continue
		}
		proposal := draft.Proposals[index]
		check, err := bankImportCheck(position, proposal)
		if err != nil {
			return err
		}
		checks = append(checks, check)
		keys = append(keys, check.keys...)
	}
	if len(keys) == 0 {
		return nil
	}
	applied, err := w.repo.AppliedBankImportKeys(ctx, draft.AuthorID, keys)
	if err != nil {
		return err
	}
	return bankImportIdentityConflicts(checks, applied)
}

type bankImportIdentityCheck struct {
	keys     []string
	conflict DraftProposalConflict
}

func bankImportCheck(position int, proposal model.DraftProposal) (bankImportIdentityCheck, error) {
	var identity bankImportIdentity
	if err := json.Unmarshal(proposal.Change.Diagnostics, &identity); err != nil {
		return bankImportIdentityCheck{}, fmt.Errorf("decode bank import proposal identity: %w", err)
	}
	keys := slices.DeleteFunc(identity.keys(), func(key string) bool { return key == "" })
	return bankImportIdentityCheck{
		keys: keys, conflict: rowConflict(position, &proposal, model.DraftBankDuplicate),
	}, nil
}

func bankImportIdentityConflicts(checks []bankImportIdentityCheck, applied []string) error {
	seen := make(map[string]bool)
	for _, key := range applied {
		seen[key] = true
	}
	conflict := &DraftConfirmationConflict{}
	for _, check := range checks {
		if slices.ContainsFunc(check.keys, func(key string) bool { return seen[key] }) {
			conflict.Proposals = append(conflict.Proposals, check.conflict)
		}
		for _, key := range check.keys {
			seen[key] = true
		}
	}
	if len(conflict.Proposals) > 0 {
		return conflict
	}
	return nil
}

func (s *TransactionDraftService) RejectBankImport(ctx context.Context, userID, id string, version int64) (model.DraftPackage, error) {
	packageID, err := uuid.Parse(id)
	if err != nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if version < 1 {
		return model.DraftPackage{}, fmt.Errorf("version is required: %w", apperr.ErrValidation)
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		draft, err := w.editableBankImport(ctx, userID, packageID.String(), version)
		if err != nil {
			return model.DraftPackage{}, err
		}
		for i := range draft.Proposals {
			if draft.Proposals[i].Status == model.DraftPending {
				draft.Proposals[i].Status = model.DraftSkipped
			}
		}
		draft, err = w.repo.Save(ctx, draft, model.DraftPackageRejected)
		if err != nil {
			return model.DraftPackage{}, err
		}
		return w.visible(ctx, draft)
	})
}
