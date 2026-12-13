package service

import (
	"context"
	"errors"
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (w draftWork) validateScenarioCosts(ctx context.Context, draft *model.DraftPackage, order []int) error {
	selected, costs := scenarioSelection(*draft, order)
	if len(costs) == 0 {
		return nil
	}
	if err := w.repo.LockExpenseCostHistory(ctx, true); err != nil {
		return err
	}
	current, err := w.currentScenarioCosts(ctx, *draft, selected)
	if err != nil {
		return err
	}
	conflict := &DraftConfirmationConflict{}
	for _, i := range costs {
		p := &draft.Proposals[i]
		reason, err := w.scenarioCostConflict(ctx, draft.AuthorID, *p, current[p.Change.TransactionID], selected)
		if err != nil {
			return err
		}
		if reason != "" {
			conflict.Proposals = append(conflict.Proposals, DraftProposalConflict{ProposalID: p.ID, Reason: reason})
		}
	}
	if len(conflict.Proposals) > 0 {
		return conflict
	}
	return nil
}

func (w draftWork) scenarioCostConflict(ctx context.Context, userID string, p model.DraftProposal, current model.ExpenseCost, business []model.DraftProposal) (model.DraftConflictReason, error) {
	if p.After == nil {
		return model.DraftCostStale, nil
	}
	if reason, err := w.scenarioCostReady(ctx, userID, p, business); reason != "" || err != nil {
		return reason, err
	}
	saved := p.ExpenseCost.Calculation
	if !scenarioPriceMatches(saved, current) {
		return model.DraftCostStale, nil
	}
	return "", nil
}

func (w draftWork) scenarioCostReady(ctx context.Context, userID string, p model.DraftProposal, business []model.DraftProposal) (model.DraftConflictReason, error) {
	if err := w.requireSnapshotAccess(ctx, userID, p); err != nil {
		return scenarioCostReason(err)
	}
	if reason, err := w.scenarioEvidenceAccess(ctx, userID, p); reason != "" || err != nil {
		return reason, err
	}
	return w.scenarioTargetRevision(ctx, p, business)
}

func scenarioCostReason(err error) (model.DraftConflictReason, error) {
	if reason := draftConflictReason(err); reason != "" {
		return reason, nil
	}
	return "", err
}

func (w draftWork) writeScenarioCost(ctx context.Context, p model.DraftProposal) (model.Transaction, error) {
	current, err := w.transactions.GetForUpdate(ctx, p.Change.TransactionID)
	if err != nil {
		return model.Transaction{}, err
	}
	current.Tags, err = w.tx.tags.ListForTransaction(ctx, current.ID)
	if err != nil {
		return model.Transaction{}, err
	}
	current.DefaultCurrency = p.After.DefaultCurrency
	current.DefaultCurrencyAmount = p.After.DefaultCurrencyAmount
	return w.transactions.UpdateExpenseBaseAmount(ctx, current)
}

func (w draftWork) currentScenarioCosts(ctx context.Context, draft model.DraftPackage, selected []model.DraftProposal) (map[string]model.ExpenseCost, error) {
	report, _, err := w.scenarioCostReport(ctx, draft.AuthorID, draft.ScenarioCost.Filter, selected)
	if err != nil && !errors.Is(err, apperr.ErrNotFound) && !errors.Is(err, apperr.ErrValidation) {
		return nil, err
	}
	result := make(map[string]model.ExpenseCost, len(report.Expenses))
	for _, cost := range report.Expenses {
		result[cost.ExpenseID] = cost
	}
	return result, nil
}
func (w draftWork) scenarioEvidenceAccess(ctx context.Context, userID string, p model.DraftProposal) (model.DraftConflictReason, error) {
	for _, id := range p.ExpenseCost.EvidenceAccountIDs {
		if err := w.requireAccount(ctx, userID, id); err != nil {
			return scenarioCostReason(err)
		}
	}
	return "", nil
}
func scenarioTargetCreated(id string, business []model.DraftProposal) bool {
	for _, p := range business {
		if p.Change.Create != nil && p.After != nil && p.After.ID == id {
			return true
		}
	}
	return false
}
func (w draftWork) scenarioTargetRevision(ctx context.Context, p model.DraftProposal, business []model.DraftProposal) (model.DraftConflictReason, error) {
	if scenarioTargetCreated(p.Change.TransactionID, business) {
		return "", nil
	}
	before, err := w.transactions.GetForUpdate(ctx, p.Change.TransactionID)
	if err != nil {
		return scenarioCostReason(err)
	}
	if p.Change.ExpectedRevision == nil || before.Revision != *p.Change.ExpectedRevision {
		return model.DraftStale, nil
	}
	return "", nil
}
func scenarioPriceMatches(saved, current model.ExpenseCost) bool {
	return current.StorageBaseAmount != nil && saved.StorageBaseAmount != nil && current.BasisFingerprint == saved.BasisFingerprint && current.BaseCurrency == saved.BaseCurrency && *current.StorageBaseAmount == *saved.StorageBaseAmount
}

func scenarioSelection(draft model.DraftPackage, order []int) ([]model.DraftProposal, []int) {
	selected := make([]model.DraftProposal, 0, len(order))
	costs := []int{}
	for _, i := range order {
		p := draft.Proposals[i]
		if p.ExpenseCost != nil {
			costs = append(costs, i)
		} else {
			selected = append(selected, p)
		}
	}
	return selected, costs
}
