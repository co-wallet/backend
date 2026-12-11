package mcphandler

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	analyticsapi "github.com/co-wallet/backend/internal/handler/analytics"
	"github.com/co-wallet/backend/internal/model"
)

type analyticsPeriod struct {
	DateFrom time.Time `json:"dateFrom"`
	DateTo   time.Time `json:"dateTo"`
	TimeZone string    `json:"timeZone"`
	Currency string    `json:"currency"`
}

func toAnalyticsPeriod(period model.AnalyticsPeriod) analyticsPeriod {
	return analyticsPeriod{DateFrom: period.DateFrom, DateTo: period.DateTo, TimeZone: period.TimeZone, Currency: period.Currency}
}

type incomeSummary struct {
	analyticsPeriod
	Income               float64                             `json:"income"`
	IncomeMissingAmounts int                                 `json:"incomeMissingAmounts"`
	Categories           []analyticsapi.CategoryStatResponse `json:"categories"`
}

type tagBreakdownFilter struct {
	summaryFilter
	Type model.TransactionType `json:"type" jsonschema:"Choose income or expense. Transactions without tags form a separate bucket."`
}

type tagBreakdown struct {
	analyticsPeriod
	Type model.TransactionType          `json:"type"`
	Tags []analyticsapi.TagStatResponse `json:"tags"`
}

type cashFlowFilter struct {
	summaryFilter
	Interval model.AnalyticsInterval `json:"interval,omitempty" jsonschema:"Calendar interval: day (default), week (starts Monday), or month. At most 366 intervals."`
}

type cashFlowInterval struct {
	DateFrom               time.Time `json:"dateFrom"`
	DateTo                 time.Time `json:"dateTo"`
	Expenses               float64   `json:"expenses"`
	Income                 float64   `json:"income"`
	ExpensesMissingAmounts int       `json:"expensesMissingAmounts"`
	IncomeMissingAmounts   int       `json:"incomeMissingAmounts"`
	TransactionCount       int       `json:"transactionCount" jsonschema:"Zero when the interval has no matching transactions."`
}

type cashFlow struct {
	analyticsPeriod
	Interval  model.AnalyticsInterval `json:"interval"`
	Intervals []cashFlowInterval      `json:"intervals"`
}

type totalBalanceFilter struct {
	AccountIDs    []string            `json:"accountIds,omitempty" jsonschema:"Optionally narrow the balance to these accessible account IDs."`
	AccountKinds  []model.AccountKind `json:"accountKinds,omitempty" jsonschema:"Kinds displayed on the co-wallet dashboard: spending, savings, deposit, savings_account, investment. Omit for spending only. Use an empty array for all kinds."`
	AmountMode    model.AmountMode    `json:"amountMode,omitempty" jsonschema:"share uses the connected user's share (default). total uses the full balance of shared accounts."`
	Currency      string              `json:"currency,omitempty" jsonschema:"Three-letter display currency. Defaults to the connected user's base currency."`
	IncludeShared bool                `json:"includeShared,omitempty" jsonschema:"Include shared accounts, like the dashboard toggle. Defaults to false."`
}

type totalBalance struct {
	AccountIDs []string         `json:"accountIds"`
	AmountMode model.AmountMode `json:"amountMode"`
	Currency   string           `json:"currency"`
	Balance    float64          `json:"balance"`
}

func readAnalyticsTool(name, description string) *mcp.Tool {
	return &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
}

func registerAnalyticsTools(server *mcp.Server, svc analyticsReader) {
	registerTool(server, readAnalyticsTool("get_income_summary", "Get income totals and category breakdown in the requested currency. Excludes transfers and defaults to the current month."),
		func(ctx context.Context, userID string, input summaryFilter) (incomeSummary, error) {
			filter, err := input.analyticsFilter()
			if err != nil {
				return incomeSummary{}, err
			}
			report, err := svc.IncomeSummary(ctx, userID, filter)
			return incomeSummary{analyticsPeriod: toAnalyticsPeriod(report.AnalyticsPeriod), Income: report.Income,
				IncomeMissingAmounts: report.IncomeMissingAmounts, Categories: analyticsapi.CategoryStatResponses(report.Categories)}, err
		})
	registerTool(server, readAnalyticsTool("get_tag_breakdown", "Break down income or expenses by tag in the requested currency, excluding transfers. Transactions with multiple tags are counted under each of them."),
		func(ctx context.Context, userID string, input tagBreakdownFilter) (tagBreakdown, error) {
			filter, err := input.analyticsFilter()
			if err != nil {
				return tagBreakdown{}, err
			}
			report, err := svc.TagBreakdown(ctx, userID, filter, input.Type)
			return tagBreakdown{analyticsPeriod: toAnalyticsPeriod(report.AnalyticsPeriod), Type: report.Type, Tags: analyticsapi.TagStatResponses(report.Tags)}, err
		})
	registerTool(server, readAnalyticsTool("get_cash_flow", "Get income and expenses by calendar interval, excluding transfers. Includes empty intervals, with inclusive dates clipped to the requested period."),
		func(ctx context.Context, userID string, input cashFlowFilter) (cashFlow, error) {
			filter, err := input.analyticsFilter()
			if err != nil {
				return cashFlow{}, err
			}
			report, err := svc.CashFlow(ctx, userID, filter, input.Interval)
			intervals := make([]cashFlowInterval, len(report.Buckets))
			for i, b := range report.Buckets {
				intervals[i] = cashFlowInterval{DateFrom: b.DateFrom, DateTo: b.DateTo, Expenses: b.Expenses, Income: b.Income,
					ExpensesMissingAmounts: b.ExpensesMissingAmounts, IncomeMissingAmounts: b.IncomeMissingAmounts, TransactionCount: b.TransactionCount}
			}
			return cashFlow{analyticsPeriod: toAnalyticsPeriod(report.AnalyticsPeriod), Interval: report.Interval, Intervals: intervals}, err
		})
	registerTool(server, readAnalyticsTool("get_total_balance", "Get the current overall balance using the co-wallet dashboard's account selection. This is not net income for a period."),
		func(ctx context.Context, userID string, input totalBalanceFilter) (totalBalance, error) {
			report, err := svc.TotalBalance(ctx, userID, model.TotalBalanceFilter{
				AccountIDs: input.AccountIDs, AccountKinds: input.AccountKinds, AmountMode: input.AmountMode,
				Currency: input.Currency, IncludeShared: input.IncludeShared,
			})
			return totalBalance{AccountIDs: report.AccountIDs, AmountMode: report.AmountMode, Currency: report.Currency, Balance: report.Balance}, err
		})
}
