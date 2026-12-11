package mcphandler

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/model"
)

type summaryFilter struct {
	expensecost.Period
	Currency   string           `json:"currency,omitempty" jsonschema:"Three-letter display currency. Defaults to the connected user's base currency."`
	AmountMode model.AmountMode `json:"amountMode,omitempty" jsonschema:"share uses the connected user's saved shares (default). total uses full transaction amounts."`
}

func (input summaryFilter) analyticsFilter() (model.AnalyticsPeriodFilter, error) {
	from, to, err := input.Dates()
	return model.AnalyticsPeriodFilter{
		DateFrom: from, DateTo: to, TimeZone: input.TimeZone, AccountIDs: input.AccountIDs, Currency: input.Currency, AmountMode: input.AmountMode,
	}, err
}

type expenseSummary struct {
	analyticsPeriod
	Categories []categoryCost `json:"categories"`
}

type categoryCost struct {
	CategoryID     string  `json:"categoryId"`
	CategoryName   string  `json:"categoryName"`
	Amount         float64 `json:"amount"`
	MissingAmounts int     `json:"missingAmounts"`
}

func registerSummaryTool(server *mcp.Server, svc analyticsReader) {
	registerTool(server, &mcp.Tool{
		Name: "get_expense_summary", Description: "Summarize the connected user's expenses by category in the requested currency, excluding transfers. Defaults to the current month.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input summaryFilter) (expenseSummary, error) {
		filter, err := input.analyticsFilter()
		if err != nil {
			return expenseSummary{}, err
		}
		report, err := svc.Summary(ctx, userID, filter)
		if err != nil {
			return expenseSummary{}, err
		}
		out := expenseSummary{analyticsPeriod: toAnalyticsPeriod(report.AnalyticsPeriod),
			Categories: make([]categoryCost, 0, len(report.Categories))}
		for _, item := range report.Categories {
			out.Categories = append(out.Categories, categoryCost{
				CategoryID: item.CategoryID, CategoryName: item.CategoryName, Amount: item.Amount, MissingAmounts: item.MissingAmounts,
			})
		}
		return out, nil
	})
}
