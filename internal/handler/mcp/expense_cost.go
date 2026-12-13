package mcphandler

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

type expenseCostReport struct {
	DateFrom     *time.Time    `json:"dateFrom,omitempty"`
	DateTo       *time.Time    `json:"dateTo,omitempty"`
	TimeZone     string        `json:"timeZone,omitempty"`
	BaseCurrency string        `json:"baseCurrency"`
	Expenses     []expenseCost `json:"expenses"`
}

type expenseCost struct {
	expensecost.Details
	ExpenseID            string    `json:"expenseId"`
	AccountID            string    `json:"accountId"`
	Date                 time.Time `json:"date"`
	ShareAmount          *float64  `json:"shareAmount,omitempty"`
	KnownShareBaseAmount *float64  `json:"knownShareBaseAmount,omitempty"`
	UnknownShareAmount   *float64  `json:"unknownShareAmount,omitempty"`
}

type prepareExpenseCostRequest struct {
	expensecost.Selection
	PackageID   string   `json:"packageId,omitempty" jsonschema:"Optional mixed transaction package to price after its proposed changes."`
	Version     int64    `json:"version,omitempty" jsonschema:"Current package version, required with packageId."`
	ProposalIDs []string `json:"proposalIds,omitempty" jsonschema:"Business proposal IDs to include in the FIFO scenario; omit for all pending business proposals."`
}

func registerExpenseCostTools(server *mcp.Server, cost costReader, drafts draftPreparer, links draftLinks) {
	registerTool(server, &mcp.Tool{
		Name: "calculate_expense_cost", Description: "Calculate the actual cost of saved expenses in the user's base currency. FIFO finds funding transfers and separate fees in co-wallet history and reports incomplete parts. Defaults to the current month.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input expensecost.Selection) (expenseCostReport, error) {
		filter, err := input.Filter()
		if err != nil {
			return expenseCostReport{}, err
		}
		report, err := cost.Calculate(ctx, userID, filter)
		if err != nil {
			return expenseCostReport{}, err
		}
		out := expenseCostReport{TimeZone: report.TimeZone, BaseCurrency: report.BaseCurrency, Expenses: make([]expenseCost, 0, len(report.Expenses))}
		if !report.DateFrom.IsZero() {
			out.DateFrom, out.DateTo = ptr.To(report.DateFrom), ptr.To(report.DateTo)
		}
		for _, item := range report.Expenses {
			out.Expenses = append(out.Expenses, expenseCost{Details: expensecost.Describe(item),
				ExpenseID: item.ExpenseID, AccountID: item.AccountID, Date: item.Date, ShareAmount: item.ShareAmount,
				KnownShareBaseAmount: item.KnownShareBaseAmount, UnknownShareAmount: item.UnknownShareAmount})
		}
		return out, nil
	})
	registerTool(server, &mcp.Tool{
		Name: "prepare_expense_cost", Description: "Prepare a co-wallet review draft for the FIFO cost of selected saved expenses. Supply expense IDs or an explicit period. With packageId and version, append FIFO corrections after the selected proposed additions, edits and deletions in that mixed package. openingRates confirm the cost of opening funds. Return the link for review and confirmation in co-wallet.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(false), IdempotentHint: true},
	}, func(ctx context.Context, userID string, input prepareExpenseCostRequest) (draftLink, error) {
		filter, err := input.Filter()
		if err != nil {
			return draftLink{}, err
		}
		var draft model.DraftPackage
		if input.PackageID != "" {
			draft, err = drafts.PrepareExpenseCostForDraft(ctx, userID, input.PackageID, input.Version, input.ProposalIDs, filter)
		} else {
			draft, err = drafts.PrepareExpenseCost(ctx, userID, filter)
		}
		if err != nil {
			return draftLink{}, err
		}
		return links.to(draft.DraftPackageSummary), nil
	})
}
