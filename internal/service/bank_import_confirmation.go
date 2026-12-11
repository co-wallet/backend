package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/co-wallet/backend/internal/model"
)

func (w draftWork) confirmBankImport(ctx context.Context, draft model.DraftPackage, version int64, selected map[string]bool) (model.DraftPackage, error) {
	if err := validateSelectedIDs(draft.Proposals, selected); err != nil {
		return model.DraftPackage{}, err
	}
	if !slices.ContainsFunc(draft.Proposals, func(p model.DraftProposal) bool {
		return selected[p.ID] && p.Status != model.DraftApplied
	}) {
		return w.visible(ctx, draft)
	}
	if err := w.repo.LockBankImportConfirmation(ctx, draft.AuthorID); err != nil {
		return model.DraftPackage{}, err
	}
	order, err := w.prepareSelection(ctx, draft, version, selected)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if err := w.writeDraftSelection(ctx, draft, order); err != nil {
		return model.DraftPackage{}, err
	}
	return w.saveBankImportConfirmation(ctx, draft, selected)
}

func (w draftWork) saveBankImportConfirmation(ctx context.Context, draft model.DraftPackage, selected map[string]bool) (model.DraftPackage, error) {
	if err := describeLegacyBankImport(&draft); err != nil {
		return model.DraftPackage{}, err
	}
	report, err := readBankImportReport(draft)
	if err != nil {
		return model.DraftPackage{}, err
	}
	recordAppliedBankRows(draft, &report, selected)
	if err := setBankImportReport(&draft, report); err != nil {
		return model.DraftPackage{}, err
	}
	draft, err = w.repo.Save(ctx, draft, bankImportCompleted(report))
	if err != nil {
		return model.DraftPackage{}, err
	}
	return w.visible(ctx, draft)
}

func recordAppliedBankRows(draft model.DraftPackage, report *BankImportDiagnostics, selected map[string]bool) {
	states := bankImportRowStates(draft.BankImport)
	for i := range report.Rows {
		row := &report.Rows[i]
		if row.ProposalPosition == 0 {
			continue
		}
		proposal := draft.Proposals[row.ProposalPosition-1]
		if !selected[proposal.ID] {
			continue
		}
		state := states[row.Position]
		state.AppliedProposalID = proposal.ID
		states[row.Position] = state
		row.Status = model.BankImportApplied
		report.NewRows--
		for j := range report.Totals {
			group := &report.Totals[j]
			if group.Currency == proposal.After.Currency && group.Type == proposal.After.Type {
				units, _ := bankImportControlUnits(group.Selected.Amount)
				group.Selected.Amount = formatImportUnits(units - draftMoneyUnits(proposal.After.Amount))
				group.Selected.Count--
				break
			}
		}
	}
}

func (w draftWork) checkBankImportIdentities(ctx context.Context, draft model.DraftPackage, order []int) error {
	proposalKeys := make([][]string, len(order))
	var keys []string
	for i, index := range order {
		var identity bankImportIdentity
		if err := json.Unmarshal(draft.Proposals[index].Change.Diagnostics, &identity); err != nil {
			return fmt.Errorf("decode bank import proposal identity: %w", err)
		}
		for _, key := range identity.keys() {
			if key != "" {
				proposalKeys[i] = append(proposalKeys[i], key)
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	applied, err := w.repo.AppliedBankImportKeys(ctx, draft.AuthorID, keys)
	if err != nil {
		return err
	}
	return bankImportIdentityConflicts(draft.Proposals, order, proposalKeys, applied)
}

func bankImportIdentityConflicts(proposals []model.DraftProposal, order []int, proposalKeys [][]string, applied []string) error {
	seen := make(map[string]bool)
	for _, key := range applied {
		seen[key] = true
	}
	conflict := &DraftConfirmationConflict{}
	for i, keys := range proposalKeys {
		if slices.ContainsFunc(keys, func(key string) bool { return seen[key] }) {
			conflict.Proposals = append(conflict.Proposals, DraftProposalConflict{
				ProposalID: proposals[order[i]].ID, Reason: model.DraftBankDuplicate,
			})
		}
		for _, key := range keys {
			seen[key] = true
		}
	}
	if len(conflict.Proposals) > 0 {
		return conflict
	}
	return nil
}
