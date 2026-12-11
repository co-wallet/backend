package transactionhandler

import (
	"net/http"
	"time"

	"github.com/co-wallet/backend/internal/httputil"
	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
)

type prepareExpenseCostRequest struct {
	ExpenseIDs []string `json:"expenseIds"`
	AccountIDs []string `json:"accountIds"`
	DateFrom   string   `json:"dateFrom"`
	DateTo     string   `json:"dateTo"`
	TimeZone   string   `json:"timeZone"`
	Fees       []struct {
		TransferID    string   `json:"transferId"`
		FeeExpenseIDs []string `json:"feeExpenseIds"`
	} `json:"fees"`
}

func (h *DraftHandler) prepareExpenseCost(w http.ResponseWriter, r *http.Request) {
	var req prepareExpenseCostRequest
	if !decodeDraft(w, r, &req) {
		return
	}
	filter := model.ExpenseCostFilter{ExpenseIDs: req.ExpenseIDs, AccountIDs: req.AccountIDs, TimeZone: req.TimeZone}
	if req.DateFrom != "" || req.DateTo != "" {
		from, fromErr := time.Parse(time.DateOnly, req.DateFrom)
		to, toErr := time.Parse(time.DateOnly, req.DateTo)
		if fromErr != nil || toErr != nil {
			httputil.JSONError(w, "expected dateFrom and dateTo in YYYY-MM-DD format", http.StatusBadRequest)
			return
		}
		filter.DateFrom, filter.DateTo = from, to
	}
	for _, item := range req.Fees {
		filter.Fees = append(filter.Fees, model.TransferRateSelection{TransferID: item.TransferID, FeeExpenseIDs: item.FeeExpenseIDs})
	}
	result, err := h.drafts.PrepareExpenseCost(r.Context(), middleware.UserIDFromCtx(r.Context()), filter)
	writeDraft(w, result, http.StatusOK, err)
}

type draftExpenseCostDiagnostics struct {
	BaseCurrency      string           `json:"baseCurrency"`
	Currency          string           `json:"currency"`
	NativeAmount      float64          `json:"nativeAmount"`
	KnownBaseAmount   float64          `json:"knownBaseAmount"`
	UnknownAmount     float64          `json:"unknownAmount"`
	StorageBaseAmount *float64         `json:"storageBaseAmount,omitempty"`
	Unchanged         bool             `json:"unchanged,omitempty"`
	Parts             []draftCostPart  `json:"parts"`
	Issues            []draftCostIssue `json:"issues"`
}

type draftCostIssue struct {
	Code         model.ExpenseCostIssueCode `json:"code"`
	TransferID   string                     `json:"transferId,omitempty"`
	FeeExpenseID string                     `json:"feeExpenseId,omitempty"`
}

type draftCostPart struct {
	Amount     float64           `json:"amount"`
	BaseAmount *float64          `json:"baseAmount,omitempty"`
	Rate       *draftCostRate    `json:"rate,omitempty"`
	Sources    []draftCostSource `json:"sources"`
	Issues     []draftCostIssue  `json:"issues"`
}

type draftCostRate struct {
	FromCurrency string  `json:"fromCurrency"`
	ToCurrency   string  `json:"toCurrency"`
	ToPerFrom    float64 `json:"toPerFrom"`
}

type draftCostSource struct {
	TransferID    string         `json:"transferId"`
	Date          time.Time      `json:"date"`
	Rate          *draftCostRate `json:"rate,omitempty"`
	FeesConfirmed bool           `json:"feesConfirmed"`
	Fees          []draftCostFee `json:"fees"`
}

type draftCostFee struct {
	ExpenseID string                    `json:"expenseId"`
	Currency  string                    `json:"currency"`
	Amount    *float64                  `json:"amount,omitempty"`
	Side      model.TransferRateFeeSide `json:"side"`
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
	cost := proposal.ExpenseCost.Calculation
	result := draftExpenseCostDiagnostics{
		BaseCurrency: cost.BaseCurrency, Currency: cost.Currency, NativeAmount: cost.Amount, KnownBaseAmount: cost.KnownBaseAmount,
		UnknownAmount: cost.UnknownAmount, StorageBaseAmount: cost.StorageBaseAmount, Unchanged: proposal.ExpenseCost.Unchanged,
		Parts: make([]draftCostPart, 0, len(cost.Parts)), Issues: draftCostIssues(cost.Issues),
	}
	for _, part := range cost.Parts {
		row := draftCostPart{Amount: part.Amount, BaseAmount: part.BaseAmount, Rate: toDraftCostRate(part.Rate),
			Sources: make([]draftCostSource, 0, len(part.Sources)), Issues: draftCostIssues(part.Issues)}
		for _, source := range part.Sources {
			fees := make([]draftCostFee, 0, len(source.Fees))
			for _, fee := range source.Fees {
				fees = append(fees, draftCostFee{fee.ExpenseID, fee.Currency, fee.Amount, fee.Side})
			}
			row.Sources = append(row.Sources, draftCostSource{source.TransferID, source.Date, toDraftCostRate(source.Rate), source.FeesConfirmed, fees})
		}
		result.Parts = append(result.Parts, row)
	}
	return result
}

func draftCostIssues(issues []model.ExpenseCostIssue) []draftCostIssue {
	result := make([]draftCostIssue, 0, len(issues))
	for _, issue := range issues {
		result = append(result, draftCostIssue(issue))
	}
	return result
}

func toDraftCostRate(rate *model.DirectedTransferRate) *draftCostRate {
	return (*draftCostRate)(rate)
}
