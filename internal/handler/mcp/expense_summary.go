package mcphandler

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/model"
)

type summaryFilter struct {
	expensecost.Period
	Currency string `json:"currency,omitempty" jsonschema:"Three-letter display currency. Defaults to the connected user's base currency."`
}

type expenseSummary struct {
	DateFrom   time.Time      `json:"dateFrom"`
	DateTo     time.Time      `json:"dateTo"`
	TimeZone   string         `json:"timeZone"`
	Currency   string         `json:"currency"`
	Categories []categoryCost `json:"categories"`
}

type categoryCost struct {
	CategoryID     string  `json:"categoryId"`
	CategoryName   string  `json:"categoryName"`
	Amount         float64 `json:"amount"`
	MissingAmounts int     `json:"missingAmounts"`
}

func registerSummaryTool(server *mcp.Server, svc summaryReader) {
	registerTool(server, &mcp.Tool{
		Name: "get_expense_summary", Description: "Summarize the connected user's saved expense shares by category in the requested currency. Defaults to the current month.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input summaryFilter) (expenseSummary, error) {
		from, to, err := input.Dates()
		if err != nil {
			return expenseSummary{}, err
		}
		report, err := svc.Summary(ctx, userID, model.ExpenseSummaryFilter{
			DateFrom: from, DateTo: to, TimeZone: input.TimeZone, AccountIDs: input.AccountIDs, Currency: input.Currency,
		})
		if err != nil {
			return expenseSummary{}, err
		}
		out := expenseSummary{DateFrom: report.DateFrom, DateTo: report.DateTo, TimeZone: report.TimeZone,
			Currency: report.Currency, Categories: make([]categoryCost, 0, len(report.Categories))}
		for _, item := range report.Categories {
			out.Categories = append(out.Categories, categoryCost{
				CategoryID: item.CategoryID, CategoryName: item.CategoryName, Amount: item.Amount, MissingAmounts: item.MissingAmounts,
			})
		}
		return out, nil
	})
}
