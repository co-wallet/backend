package service

import (
	"math/big"
	"slices"

	"github.com/co-wallet/backend/internal/model"
)

func draftCostEvidenceIDs(costs []model.ExpenseCost) []string {
	unique := make(map[string]struct{})
	for _, cost := range costs {
		for _, issue := range cost.Issues {
			unique[issue.TransferID], unique[issue.FeeExpenseID] = struct{}{}, struct{}{}
		}
		for _, part := range cost.Parts {
			for _, source := range part.Sources {
				unique[source.TransferID] = struct{}{}
				for _, fee := range source.Fees {
					unique[fee.ExpenseID] = struct{}{}
				}
			}
		}
	}
	delete(unique, "")
	ids := make([]string, 0, len(unique))
	for id := range unique {
		ids = append(ids, id)
	}
	return ids
}

func safeDraftExpenseCost(cost model.ExpenseCost, evidence map[string][]string) model.DraftExpenseCost {
	accounts := make(map[string]struct{})
	missing := false
	visible := func(id string) bool {
		if id == "" {
			return true
		}
		ids, ok := evidence[id]
		missing = missing || !ok
		for _, account := range ids {
			accounts[account] = struct{}{}
		}
		return ok
	}
	issues := func(issues []model.ExpenseCostIssue) []model.ExpenseCostIssue {
		clean := make([]model.ExpenseCostIssue, 0, len(issues))
		for _, issue := range issues {
			if !visible(issue.TransferID) {
				issue.TransferID = ""
			}
			if !visible(issue.FeeExpenseID) {
				issue.FeeExpenseID = ""
			}
			clean = addExpenseIssue(clean, issue)
		}
		return clean
	}
	cost.Issues = issues(cost.Issues)
	for i, part := range cost.Parts {
		part.Issues = issues(part.Issues)
		cleanSources := make([]model.ExpenseCostSource, 0, len(part.Sources))
		for _, source := range part.Sources {
			if !visible(source.TransferID) {
				continue
			}
			cleanFees := make([]model.TransferRateFee, 0, len(source.Fees))
			for _, fee := range source.Fees {
				if visible(fee.ExpenseID) {
					cleanFees = append(cleanFees, fee)
				}
			}
			source.Fees = cleanFees
			cleanSources = append(cleanSources, source)
		}
		part.Sources = cleanSources
		cost.Parts[i] = part
	}
	if missing {
		cost.StorageBaseAmount = nil
		cost.Issues = addExpenseIssue(cost.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostUnavailable})
	}
	accountIDs := make([]string, 0, len(accounts))
	for account := range accounts {
		accountIDs = append(accountIDs, account)
	}
	slices.Sort(accountIDs)
	return model.DraftExpenseCost{Calculation: cost, EvidenceAccountIDs: accountIDs}
}

type draftCostTotals struct {
	count, withoutComparableBefore          int
	after, comparableBefore, comparableDiff int64
}

func (totals *draftCostTotals) add(before, after *model.Transaction) {
	if before == nil || after == nil || after.DefaultCurrencyAmount == nil {
		return
	}
	totals.count++
	newUnits := draftMoneyUnits(*after.DefaultCurrencyAmount)
	totals.after += newUnits
	if before.DefaultCurrency == nil || *before.DefaultCurrency != *after.DefaultCurrency || before.DefaultCurrencyAmount == nil {
		totals.withoutComparableBefore++
		return
	}
	oldUnits := draftMoneyUnits(*before.DefaultCurrencyAmount)
	totals.comparableBefore += oldUnits
	totals.comparableDiff += newUnits - oldUnits
}

func (totals draftCostTotals) result() model.DraftExpenseCostTotals {
	return model.DraftExpenseCostTotals{
		Count: totals.count, WithoutComparableBefore: totals.withoutComparableBefore,
		After: draftCostDecimal(totals.after), ComparableBefore: draftCostDecimal(totals.comparableBefore),
		ComparableChange: draftCostDecimal(totals.comparableDiff),
	}
}

func draftCostDecimal(units int64) string {
	return big.NewRat(units, 10000).FloatString(4)
}

func summarizeDraftExpenseCost(proposals []model.DraftProposal) *model.DraftExpenseCostSummary {
	var baseCurrency string
	var proposed, applied draftCostTotals
	for _, p := range proposals {
		if p.ExpenseCost == nil {
			continue
		}
		baseCurrency = p.ExpenseCost.Calculation.BaseCurrency
		switch p.Status {
		case model.DraftPending, model.DraftSkipped:
			proposed.add(p.Before, p.After)
		case model.DraftApplied:
			proposed.add(p.Before, p.After)
			applied.add(p.Before, p.After)
		}
	}
	if baseCurrency == "" {
		return nil
	}
	return &model.DraftExpenseCostSummary{BaseCurrency: baseCurrency, Proposed: proposed.result(), Applied: applied.result()}
}
