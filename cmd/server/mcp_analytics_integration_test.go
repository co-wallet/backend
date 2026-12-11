package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	analyticsapi "github.com/co-wallet/backend/internal/handler/analytics"
)

const (
	incomeSummaryTool = "get_income_summary"
	tagBreakdownTool  = "get_tag_breakdown"
	cashFlowTool      = "get_cash_flow"
	totalBalanceTool  = "get_total_balance"
)

type mcpAnalyticsPeriod struct {
	DateFrom, DateTo time.Time
	TimeZone         string
	Currency         string
}

type mcpCashFlowInterval struct {
	DateFrom, DateTo                             time.Time
	Expenses, Income                             float64
	ExpensesMissingAmounts, IncomeMissingAmounts int
	TransactionCount                             int
}

func seedMCPAnalytics(t *testing.T, f draftTestFixture) string {
	t.Helper()
	ctx := t.Context()
	_, err := f.pool.Exec(ctx, `UPDATE accounts SET currency = 'EUR', initial_balance = 40 WHERE id = $1`, f.personal)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE accounts SET initial_balance = 1000 WHERE id = $1`, f.shared)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE account_members SET default_share = CASE WHEN user_id = $2 THEN 0.4 ELSE 0.6 END
		WHERE account_id = $1`, f.shared, f.ownerID)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `INSERT INTO exchange_rates (base_currency, quote_currency, rate)
		VALUES ('USD', 'EUR', 0.8), ('USD', 'RUB', 80)`)
	require.NoError(t, err)
	var savings string
	require.NoError(t, f.pool.QueryRow(ctx, `INSERT INTO accounts (owner_id, name, access_mode, kind, currency, initial_balance, initial_balance_date)
		VALUES ($1, 'Savings', 'personal', 'savings', 'USD', 500, DATE '2026-01-01') RETURNING id`, f.ownerID).Scan(&savings))
	_, err = f.pool.Exec(ctx, `WITH tag AS (
		INSERT INTO tags (user_id, name) VALUES ($3, 'Work') RETURNING id
	), tx AS (
		INSERT INTO transactions (account_id, type, amount, currency, date, default_currency, default_currency_amount, created_by)
		VALUES ($1, 'income', 200, 'RUB', DATE '2026-12-05', 'EUR', 75, $3),
		       ($1, 'expense', 100, 'RUB', DATE '2026-12-07', NULL, NULL, $3),
		       ($2, 'expense', 100, 'EUR', DATE '2026-12-06', NULL, NULL, $3)
		RETURNING id, account_id, type, amount
	), shares AS (
		INSERT INTO transaction_shares (transaction_id, user_id, amount)
		SELECT id, $3, CASE WHEN account_id = $1 THEN amount / 2 ELSE amount END FROM tx
		UNION ALL SELECT id, $4, amount / 2 FROM tx WHERE account_id = $1
	)
	INSERT INTO transaction_tags (transaction_id, tag_id)
	SELECT tx.id, tag.id FROM tx CROSS JOIN tag WHERE tx.type = 'income'`, f.shared, f.personal, f.ownerID, f.otherID)
	require.NoError(t, err)
	return savings
}

func TestMCPAnalyticsPeriod(t *testing.T) {
	f := newDraftTestFixture(t)
	seedMCPAnalytics(t, f)
	mcp := connectFinancialMCP(t, f, f.otherID)
	args := map[string]any{"dateFrom": "2026-12-05", "dateTo": "2026-12-07", "accountIds": []string{f.shared},
		"currency": " eur ", "timeZone": "Europe/Moscow"}
	web := url.Values{"date_from": {"2026-12-05"}, "date_to": {"2026-12-07"}, "account_ids": {f.shared},
		"account_kinds": {"all"}, "currency": {"EUR"}, "type": {"income"}}
	read := func(route string, out any) {
		t.Helper()
		f.call(t, http.MethodGet, "/api/analytics/"+route+"?"+web.Encode(), f.otherToken, nil, http.StatusOK, out)
	}
	income := callFinancialMCP[struct {
		mcpAnalyticsPeriod
		Income               float64
		IncomeMissingAmounts int
		Categories           []analyticsapi.CategoryStatResponse
	}](t, mcp, incomeSummaryTool, args)
	wantPeriod := mcpAnalyticsPeriod{time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), "Europe/Moscow", "EUR"}
	require.Equal(t, wantPeriod, income.mcpAnalyticsPeriod)
	var totals analyticsapi.SummaryResponse
	read("summary", &totals)
	var categories []analyticsapi.CategoryStatResponse
	read("by-category", &categories)
	require.Equal(t, 37.5, totals.Income)
	require.Equal(t, totals.Income, income.Income)
	require.Equal(t, totals.IncomeMissingAmounts, income.IncomeMissingAmounts)
	require.Equal(t, categories, income.Categories)

	for kind, amount := range map[string]float64{"income": 37.5, "expense": 0.5} {
		args["type"] = kind
		web.Set("type", kind)
		var tags []analyticsapi.TagStatResponse
		read("by-tag", &tags)
		got := callFinancialMCP[struct {
			mcpAnalyticsPeriod
			Type string
			Tags []analyticsapi.TagStatResponse
		}](t, mcp, tagBreakdownTool, args)
		require.Equal(t, wantPeriod, got.mcpAnalyticsPeriod)
		require.Equal(t, kind, got.Type)
		require.Equal(t, tags, got.Tags)
		require.Len(t, got.Tags, 1)
		require.Equal(t, amount, got.Tags[0].Amount)
	}
	delete(args, "type")
	got := callFinancialMCP[struct {
		mcpAnalyticsPeriod
		Interval  string
		Intervals []mcpCashFlowInterval
	}](t, mcp, cashFlowTool, args)
	require.Equal(t, wantPeriod, got.mcpAnalyticsPeriod)
	require.Equal(t, "day", got.Interval)
	between := wantPeriod.DateFrom.AddDate(0, 0, 1)
	require.Equal(t, []mcpCashFlowInterval{
		{DateFrom: wantPeriod.DateFrom, DateTo: wantPeriod.DateFrom, Income: totals.Income, TransactionCount: 1},
		{DateFrom: between, DateTo: between},
		{DateFrom: wantPeriod.DateTo, DateTo: wantPeriod.DateTo, Expenses: totals.Expenses, TransactionCount: 1},
	}, got.Intervals)
	args["amountMode"] = "total"
	full := callFinancialMCP[struct{ Intervals []mcpCashFlowInterval }](t, mcp, cashFlowTool, args)
	require.Equal(t, 75.0, full.Intervals[0].Income)
	require.Equal(t, 1.0, full.Intervals[2].Expenses)
	delete(args, "amountMode")

	args["interval"] = "week"
	week := callFinancialMCP[struct{ Intervals []mcpCashFlowInterval }](t, mcp, cashFlowTool, args)
	require.Equal(t, []mcpCashFlowInterval{
		{DateFrom: wantPeriod.DateFrom, DateTo: between, Income: totals.Income, TransactionCount: 1},
		{DateFrom: wantPeriod.DateTo, DateTo: wantPeriod.DateTo, Expenses: totals.Expenses, TransactionCount: 1},
	}, week.Intervals)
	args["interval"], args["currency"] = "month", "JPY"
	month := callFinancialMCP[struct{ Intervals []mcpCashFlowInterval }](t, mcp, cashFlowTool, args)
	require.Equal(t, []mcpCashFlowInterval{{DateFrom: wantPeriod.DateFrom, DateTo: wantPeriod.DateTo,
		ExpensesMissingAmounts: 1, IncomeMissingAmounts: 1, TransactionCount: 2}}, month.Intervals)
	args["dateFrom"], args["dateTo"] = "2000-01-31", "2000-02-01"
	empty := callFinancialMCP[struct{ Intervals []mcpCashFlowInterval }](t, mcp, cashFlowTool, args)
	require.Len(t, empty.Intervals, 2)
	for i, day := range []time.Time{time.Date(2000, 1, 31, 0, 0, 0, 0, time.UTC), time.Date(2000, 2, 1, 0, 0, 0, 0, time.UTC)} {
		require.Equal(t, mcpCashFlowInterval{DateFrom: day, DateTo: day}, empty.Intervals[i])
	}
	args["accountIds"] = []string{f.personal}
	delete(args, "interval")
	rejectFinancialMCP(t, mcp, incomeSummaryTool, args, "unavailable")
}

func TestMCPAnalyticsValidation(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	for _, tc := range []struct {
		tool, message string
		args          map[string]any
	}{
		{incomeSummaryTool, "YYYY-MM-DD", map[string]any{"dateFrom": "2026-12-05"}},
		{incomeSummaryTool, "IANA", map[string]any{"timeZone": "unknown"}},
		{incomeSummaryTool, "3-letter", map[string]any{"currency": "190"}},
		{incomeSummaryTool, "amountMode", map[string]any{"amountMode": "invalid"}},
		{tagBreakdownTool, "type", map[string]any{"type": "transfer"}},
		{cashFlowTool, "day, week or month", map[string]any{"interval": "year"}},
		{cashFlowTool, "366 intervals", map[string]any{"dateFrom": "2024-01-01", "dateTo": "2025-01-01"}},
		{cashFlowTool, "both dates in order", map[string]any{"dateFrom": "2026-12-05", "dateTo": "2026-12-01"}},
		{totalBalanceTool, "accountKind", map[string]any{"accountKinds": []string{"unknown"}}},
		{totalBalanceTool, "invalid account ID", map[string]any{"accountIds": []string{"invalid"}}},
		{totalBalanceTool, "invalid account ID", map[string]any{"accountIds": []string{"00000000-0000-0000-0000-000000000000"}}},
		{totalBalanceTool, "userId", map[string]any{"userId": f.ownerID}},
	} {
		rejectFinancialMCP(t, session, tc.tool, tc.args, tc.message)
	}
	limit := callFinancialMCP[struct{ Intervals []mcpCashFlowInterval }](t, session, cashFlowTool,
		map[string]any{"dateFrom": "2024-01-01", "dateTo": "2024-12-31", "interval": "day"})
	require.Len(t, limit.Intervals, 366)
	require.Equal(t, "2024-12-31", limit.Intervals[365].DateTo.Format(time.DateOnly))
}

func TestMCPTotalBalanceMatchesDashboard(t *testing.T) {
	f := newDraftTestFixture(t)
	savings := seedMCPAnalytics(t, f)
	session := connectFinancialMCP(t, f, f.ownerID)
	member := connectFinancialMCP(t, f, f.otherID)
	for _, tc := range []struct {
		name, currency, kinds, mode string
		includeShared               bool
		filter, dashboardAccounts   []string
		balance                     float64
	}{
		{name: "dashboard defaults", currency: "EUR", dashboardAccounts: []string{f.personal}, balance: -60},
		{name: "shared spending", currency: "EUR", includeShared: true, dashboardAccounts: []string{f.personal, f.shared}, balance: -55.5},
		{name: "all funds", currency: "USD", kinds: "all", includeShared: true, dashboardAccounts: []string{f.personal, f.shared, savings}, balance: 430.625},
		{name: "shared total", currency: "EUR", mode: "total", includeShared: true, filter: []string{f.shared}, dashboardAccounts: []string{f.shared}, balance: 11},
		{name: "empty intersection", currency: "EUR", filter: []string{savings}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"currency": tc.currency, "includeShared": tc.includeShared}
			web := url.Values{"currency": {tc.currency}, "date_from": {"2000-01-01"}, "date_to": {"2000-01-01"}}
			if tc.mode != "" {
				args["amountMode"] = tc.mode
				web.Set("amount_mode", tc.mode)
			}
			if tc.kinds == "all" {
				args["accountKinds"] = []string{}
				web.Set("account_kinds", "all")
			}
			if tc.filter != nil {
				args["accountIds"] = tc.filter
			}
			var dashboard analyticsapi.SummaryResponse
			if len(tc.dashboardAccounts) > 0 {
				web.Set("account_ids", strings.Join(tc.dashboardAccounts, ","))
				f.call(t, http.MethodGet, "/api/analytics/summary?"+web.Encode(), f.ownerToken, nil, http.StatusOK, &dashboard)
			}
			got := callFinancialMCP[struct {
				Balance    float64
				Currency   string
				AccountIDs []string
			}](t, session, totalBalanceTool, args)
			require.Equal(t, tc.currency, got.Currency)
			require.Equal(t, tc.balance, dashboard.Balance)
			require.Equal(t, dashboard.Balance, got.Balance)
			require.NotNil(t, got.AccountIDs)
			require.ElementsMatch(t, tc.dashboardAccounts, got.AccountIDs)
		})
	}
	shared := callFinancialMCP[struct {
		Balance    float64
		Currency   string
		AccountIDs []string
	}](t, member, totalBalanceTool, map[string]any{"includeShared": true})
	require.Equal(t, "RUB", shared.Currency)
	require.Equal(t, 650.0, shared.Balance)
	require.Equal(t, []string{f.shared}, shared.AccountIDs)
	rejectFinancialMCP(t, member, totalBalanceTool, map[string]any{"accountIds": []string{f.personal}, "includeShared": true}, "unavailable")
}
