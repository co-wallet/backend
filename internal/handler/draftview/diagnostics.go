package draftview

import (
	"encoding/json"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/model"
)

type expenseCostDiagnostics struct {
	expensecost.Details
	Unchanged bool `json:"unchanged,omitempty"`
}

type costSummary struct {
	BaseCurrency string     `json:"baseCurrency"`
	StorageScale int        `json:"storageScale"`
	RoundingMode string     `json:"roundingMode"`
	Proposed     costTotals `json:"proposed"`
	Applied      costTotals `json:"applied"`
}

type costTotals struct {
	Count                   int    `json:"count"`
	WithoutComparableBefore int    `json:"withoutComparableBefore"`
	After                   string `json:"after"`
	ComparableBefore        string `json:"comparableBefore"`
	ComparableChange        string `json:"comparableChange"`
}

func PackageDiagnostics(draft model.DraftPackage) any {
	if summary := draft.ExpenseCost; summary != nil {
		return costSummary{
			BaseCurrency: summary.BaseCurrency, StorageScale: 4, RoundingMode: "half_up_per_expense",
			Proposed: costTotals(summary.Proposed), Applied: costTotals(summary.Applied),
		}
	}
	return diagnostics(draft.Diagnostics)
}

func ProposalDiagnostics(proposal model.DraftProposal) any {
	if cost := proposal.ExpenseCost; cost != nil {
		return expenseCostDiagnostics{Details: expensecost.Describe(cost.Calculation), Unchanged: cost.Unchanged}
	}
	return diagnostics(proposal.Change.Diagnostics)
}

func diagnostics(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}
