package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

// PrepareExpenseCost stores a proposal based on FIFO calculations for saved
// expenses. The same selection and basis reuse the existing active package.
func (s *TransactionDraftService) PrepareExpenseCost(ctx context.Context, userID string, input model.ExpenseCostFilter) (model.DraftPackage, error) {
	filter, err := normalizeDraftCostFilter(input)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		if err := w.repo.LockExpenseCostPreparation(ctx, userID); err != nil {
			return model.DraftPackage{}, err
		}
		if err := w.repo.LockExpenseCostHistory(ctx, false); err != nil {
			return model.DraftPackage{}, err
		}
		report, err := NewExpenseCostService(w.transactions).Calculate(ctx, userID, filter)
		if err != nil {
			return model.DraftPackage{}, err
		}
		if len(report.Expenses) == 0 {
			return model.DraftPackage{}, fmt.Errorf("no expenses in the selected scope: %w", apperr.ErrNotFound)
		}
		if len(report.Expenses) > maxDraftProposals {
			return model.DraftPackage{}, fmt.Errorf("select at most %d expenses for a draft: %w", maxDraftProposals, apperr.ErrValidation)
		}
		key, err := draftCostKey(filter, report)
		if err != nil {
			return model.DraftPackage{}, err
		}
		existing, err := w.repo.ActiveExpenseCostPackage(ctx, userID, key)
		if err == nil {
			return w.visible(ctx, existing)
		}
		if !errors.Is(err, apperr.ErrNotFound) {
			return model.DraftPackage{}, err
		}
		draft := model.DraftPackage{
			DraftPackageSummary: model.DraftPackageSummary{AuthorID: userID, Source: model.ExpenseCostDraftSource},
			ExpenseCostFilter:   &filter, ExpenseCostKey: &key,
		}
		evidence, err := w.repo.ExpenseCostEvidence(ctx, userID, draftCostEvidenceIDs(report.Expenses))
		if err != nil {
			return model.DraftPackage{}, err
		}
		for _, calculation := range report.Expenses {
			proposal, err := w.expenseCostProposal(ctx, calculation, evidence)
			if err != nil {
				return model.DraftPackage{}, err
			}
			draft.Proposals = append(draft.Proposals, proposal)
		}
		draft, err = w.repo.Create(ctx, draft)
		if err != nil {
			return model.DraftPackage{}, err
		}
		return w.visible(ctx, draft)
	})
}

func normalizeDraftCostFilter(input model.ExpenseCostFilter) (model.ExpenseCostFilter, error) {
	expenses, err := expenseCostIDs(input.ExpenseIDs)
	if err != nil {
		return model.ExpenseCostFilter{}, err
	}
	accounts, err := expenseCostIDs(input.AccountIDs)
	if err != nil {
		return model.ExpenseCostFilter{}, err
	}
	slices.Sort(expenses)
	slices.Sort(accounts)
	opening, err := normalizeOpeningRates(input.OpeningRates)
	if err != nil {
		return model.ExpenseCostFilter{}, err
	}
	filter := model.ExpenseCostFilter{
		OpeningRates: opening,
		ExpenseIDs:   expenses, AccountIDs: accounts, DateFrom: calendarDate(input.DateFrom), DateTo: calendarDate(input.DateTo),
		TimeZone: strings.TrimSpace(input.TimeZone),
	}
	if len(expenses) == 0 && (filter.DateFrom.IsZero() || filter.DateTo.IsZero()) {
		return model.ExpenseCostFilter{}, fmt.Errorf("an explicit period or expense IDs are required: %w", apperr.ErrValidation)
	}
	if len(expenses) == 0 && filter.TimeZone == "" {
		filter.TimeZone = "UTC"
	}
	if len(input.Fees) > 0 {
		filter.Fees, _, err = validateTransferRateSelection(input.Fees)
		if err != nil {
			return model.ExpenseCostFilter{}, err
		}
		for _, selection := range filter.Fees {
			slices.Sort(selection.FeeExpenseIDs)
		}
		slices.SortFunc(filter.Fees, func(a, b model.TransferRateSelection) int {
			return strings.Compare(a.TransferID, b.TransferID)
		})
	}
	return filter, nil
}

func draftCostKey(filter model.ExpenseCostFilter, report model.ExpenseCostReport) (string, error) {
	selection, err := json.Marshal(filter)
	if err != nil {
		return "", fmt.Errorf("marshal expense cost selection: %w", err)
	}
	basis := expenseBasis("expense-cost-draft-v1", string(selection), report.BaseCurrency)
	for _, row := range report.Expenses {
		basis = expenseBasis(basis, row.ExpenseID, row.Revision, row.BasisFingerprint)
	}
	return hex.EncodeToString(basis[:]), nil
}

func (w draftWork) expenseCostProposal(ctx context.Context, calculation model.ExpenseCost, evidence map[string][]string) (model.DraftProposal, error) {
	before, err := w.transactions.GetByID(ctx, calculation.ExpenseID)
	if err != nil {
		return model.DraftProposal{}, err
	}
	before.Tags, err = w.tx.tags.ListForTransaction(ctx, before.ID)
	if err != nil {
		return model.DraftProposal{}, err
	}
	cost := safeDraftExpenseCost(calculation, evidence)
	proposal := model.DraftProposal{
		ID: uuid.NewString(), Kind: "review", Status: model.DraftSkipped, Before: &before, ExpenseCost: &cost,
		Change: model.DraftProposalInput{TransactionID: before.ID, ExpectedRevision: &before.Revision},
	}
	value := cost.Calculation.StorageBaseAmount
	if value == nil {
		return proposal, nil
	}
	if before.DefaultCurrency != nil && *before.DefaultCurrency == calculation.BaseCurrency &&
		before.DefaultCurrencyAmount != nil && *before.DefaultCurrencyAmount == *value {
		cost.Unchanged = true
		return proposal, nil
	}
	after := before
	after.DefaultCurrency = ptr.To(calculation.BaseCurrency)
	after.DefaultCurrencyAmount = value
	proposal.Kind, proposal.Status, proposal.After = "update", model.DraftPending, &after
	return proposal, nil
}

func (w draftWork) prepareExpenseCostSelection(ctx context.Context, draft *model.DraftPackage, order []int) ([]int, error) {
	if err := w.repo.LockExpenseCostHistory(ctx, true); err != nil {
		if !errors.Is(err, apperr.ErrConflict) {
			return nil, err
		}
		conflict := &DraftConfirmationConflict{}
		for _, i := range order {
			conflict.Proposals = append(conflict.Proposals, DraftProposalConflict{ProposalID: draft.Proposals[i].ID, Reason: model.DraftCostBusy})
		}
		return nil, conflict
	}
	report, err := NewExpenseCostService(w.transactions).Calculate(ctx, draft.AuthorID, *draft.ExpenseCostFilter)
	if err != nil && !errors.Is(err, apperr.ErrNotFound) && !errors.Is(err, apperr.ErrValidation) {
		return nil, err
	}
	current := make(map[string]model.ExpenseCost, len(report.Expenses))
	for _, row := range report.Expenses {
		current[row.ExpenseID] = row
	}
	conflict := &DraftConfirmationConflict{}
	for _, i := range order {
		p := &draft.Proposals[i]
		var reason model.DraftConflictReason
		var err error
		if p.ExpenseCost == nil {
			reason, err = w.manualCostConflict(ctx, draft.AuthorID, p)
		} else {
			reason, err = w.expenseCostConflict(ctx, draft.AuthorID, *p, current[p.Change.TransactionID])
		}
		if err != nil {
			return nil, err
		}
		if reason != "" {
			conflict.Proposals = append(conflict.Proposals, DraftProposalConflict{ProposalID: p.ID, Reason: reason})
		}
	}
	if len(conflict.Proposals) > 0 {
		return nil, conflict
	}
	return order, nil
}

func (w draftWork) expenseCostConflict(ctx context.Context, userID string, p model.DraftProposal, current model.ExpenseCost) (model.DraftConflictReason, error) {
	if p.Status != model.DraftPending {
		return model.DraftNotPending, nil
	}
	if err := w.requireSnapshotAccess(ctx, userID, p); err != nil {
		if errors.Is(err, apperr.ErrForbidden) {
			return model.DraftAccessChanged, nil
		}
		return "", err
	}
	revision, err := w.repo.TransactionRevision(ctx, p.Change.TransactionID)
	if err != nil && !errors.Is(err, apperr.ErrNotFound) {
		return "", err
	}
	saved := p.ExpenseCost.Calculation
	if revision != saved.Revision {
		return model.DraftStale, nil
	}
	for _, accountID := range p.ExpenseCost.EvidenceAccountIDs {
		if err := w.requireAccount(ctx, userID, accountID); err != nil {
			if errors.Is(err, apperr.ErrForbidden) {
				return model.DraftAccessChanged, nil
			}
			return "", err
		}
	}
	if current.StorageBaseAmount == nil || current.Revision != saved.Revision || current.BaseCurrency != saved.BaseCurrency ||
		current.BasisFingerprint != saved.BasisFingerprint || *current.StorageBaseAmount != *saved.StorageBaseAmount {
		return model.DraftCostStale, nil
	}
	return "", nil
}

func (w draftWork) manualCostConflict(ctx context.Context, userID string, p *model.DraftProposal) (model.DraftConflictReason, error) {
	if p.Status != model.DraftPending {
		return model.DraftNotPending, nil
	}
	err := w.requireSnapshotAccess(ctx, userID, *p)
	if err == nil {
		err = w.prepare(ctx, userID, p)
	}
	if reason := draftConflictReason(err); reason != "" {
		return reason, nil
	}
	return "", err
}
