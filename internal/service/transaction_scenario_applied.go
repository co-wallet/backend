package service

import (
	"context"
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

// Verify the shadow calculation against the actual uncommitted rows before the
// outer transaction commits. Revisions in the audit trail now reference saved rows.
func (w draftWork) finalizeScenarioCosts(ctx context.Context, draft model.DraftPackage, order []int) error {
	if draft.ScenarioCost == nil {
		return nil
	}
	if !scenarioHasSelectedCosts(draft, order) {
		return nil
	}
	report, history, err := w.scenarioCostReport(ctx, draft.AuthorID, draft.ScenarioCost.Filter, appliedScenarioDeletes(draft, order))
	if err != nil {
		return err
	}
	current := make(map[string]model.ExpenseCost, len(report.Expenses))
	for _, cost := range report.Expenses {
		current[cost.ExpenseID] = cost
	}
	evidence := scenarioEvidence(history.Events)
	for _, i := range order {
		p := &draft.Proposals[i]
		if p.ExpenseCost == nil {
			continue
		}
		if err := applyScenarioCostAudit(p, current[p.Change.TransactionID], evidence); err != nil {
			return err
		}
	}
	return nil
}

func applyScenarioCostAudit(p *model.DraftProposal, actual model.ExpenseCost, evidence map[string][]string) error {
	planned := p.ExpenseCost.Calculation.StorageBaseAmount
	if actual.StorageBaseAmount == nil || planned == nil || *actual.StorageBaseAmount != *planned {
		return apperr.ErrConflict
	}
	safe := safeDraftExpenseCost(actual, evidence)
	p.ExpenseCost = &safe
	return nil
}

func scenarioHasSelectedCosts(draft model.DraftPackage, order []int) bool {
	for _, i := range order {
		if draft.Proposals[i].ExpenseCost != nil {
			return true
		}
	}
	return false
}

func appliedScenarioDeletes(draft model.DraftPackage, order []int) []model.DraftProposal {
	result := []model.DraftProposal{}
	for _, i := range order {
		if draft.Proposals[i].Change.Delete {
			result = append(result, draft.Proposals[i])
		}
	}
	return result
}
