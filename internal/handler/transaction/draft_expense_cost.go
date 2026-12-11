package transactionhandler

import (
	"net/http"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/httputil"
	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
)

func (h *DraftHandler) prepareExpenseCost(w http.ResponseWriter, r *http.Request) {
	var req expensecost.Selection
	if !decodeDraft(w, r, &req) {
		return
	}
	filter, err := req.Filter()
	if err != nil {
		httputil.HandleServiceError(w, err)
		return
	}
	result, err := h.drafts.PrepareExpenseCost(r.Context(), middleware.UserIDFromCtx(r.Context()), filter)
	writeDraft(w, result, http.StatusOK, err)
}

type draftExpenseCostDiagnostics struct {
	expensecost.Details
	Unchanged bool `json:"unchanged,omitempty"`
}

type draftCostSummary struct {
	BaseCurrency string          `json:"baseCurrency"`
	StorageScale int             `json:"storageScale"`
	RoundingMode string          `json:"roundingMode"`
	Proposed     draftCostTotals `json:"proposed"`
	Applied      draftCostTotals `json:"applied"`
}

type draftCostTotals struct {
	Count                   int    `json:"count"`
	WithoutComparableBefore int    `json:"withoutComparableBefore"`
	After                   string `json:"after"`
	ComparableBefore        string `json:"comparableBefore"`
	ComparableChange        string `json:"comparableChange"`
}

func packageDiagnostics(draft model.DraftPackage) any {
	if draft.ExpenseCost != nil {
		summary := draft.ExpenseCost
		return draftCostSummary{
			BaseCurrency: summary.BaseCurrency, StorageScale: 4, RoundingMode: "half_up_per_expense",
			Proposed: draftCostTotals(summary.Proposed), Applied: draftCostTotals(summary.Applied),
		}
	}
	if diagnostics := draftDiagnostics(draft.Diagnostics); len(diagnostics) > 0 {
		return diagnostics
	}
	return nil
}

func proposalDiagnostics(proposal model.DraftProposal) any {
	if proposal.ExpenseCost == nil {
		if diagnostics := draftDiagnostics(proposal.Change.Diagnostics); len(diagnostics) > 0 {
			return diagnostics
		}
		return nil
	}
	return draftExpenseCostDiagnostics{
		Details: expensecost.Describe(proposal.ExpenseCost.Calculation), Unchanged: proposal.ExpenseCost.Unchanged,
	}
}
