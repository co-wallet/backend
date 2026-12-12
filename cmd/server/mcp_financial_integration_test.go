package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

const (
	bankImportTool = "prepare_bank_import"
	costTool       = "calculate_expense_cost"
	prepareTool    = "prepare_expense_cost"
	summaryTool    = "get_expense_summary"
	categoriesTool = "list_categories"
)

func connectFinancialMCP(t *testing.T, f draftTestFixture, userID string) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	connections := service.NewMCPConnectionService(repository.NewMCPConnectionRepository(f.pool))
	_, token, err := connections.Create(ctx, userID, "Financial assistant", model.MCPScopeRead)
	require.NoError(t, err)
	server := httptest.NewServer(f.router)
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "financial-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   server.URL + "/api/mcp",
		HTTPClient: oauth2.NewClient(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})),
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close()) })
	return session
}

func callFinancialMCP[T any](t *testing.T, session *mcp.ClientSession, tool string, args any) T {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	require.NoError(t, err)
	require.False(t, result.IsError, "%+v", result.Content)
	raw, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	var payload T
	require.NoError(t, json.Unmarshal(raw, &payload))
	return payload
}

func rejectFinancialMCP(t *testing.T, session *mcp.ClientSession, tool string, args any, message string) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Nil(t, result.StructuredContent)
	body, err := json.Marshal(result.Content)
	require.NoError(t, err)
	require.Contains(t, string(body), message)
}

type mcpDraftLink struct {
	PackageID string `json:"packageId"`
	ReviewURL string `json:"reviewUrl"`
	Version   int64
}

type mcpBankDraft struct {
	mcpDraftLink
	NewRows      int
	DisputedRows int
	Review       json.RawMessage
}

func TestMCPFinancialBankImport(t *testing.T) {
	f := newDraftTestFixture(t)
	other := connectFinancialMCP(t, f, f.otherID)
	owner := connectFinancialMCP(t, f, f.ownerID)
	ctx := t.Context()
	var categoryID string
	require.NoError(t, f.pool.QueryRow(ctx, "INSERT INTO categories(user_id,name,type) VALUES($1,'Groceries','expense') RETURNING id", f.ownerID).Scan(&categoryID))
	categories := callFinancialMCP[struct{ Categories []struct{ ID, Name string } }](t, other, categoriesTool, map[string]string{"type": "expense"})
	require.Contains(t, categories.Categories, struct{ ID, Name string }{categoryID, "Groceries"})
	for _, category := range categories.Categories {
		require.NotEmpty(t, category.ID)
		require.NotEmpty(t, category.Name)
	}
	rejectFinancialMCP(t, other, categoriesTool, map[string]string{"type": "transfer"}, "type")

	rows := []map[string]any{
		{"accountId": f.shared, "date": "2026-12-04", "type": "expense", "signedAmount": -10.25, "currency": "RUB", "description": "Groceries", "screenshotId": "screen-a", "screenshotRow": 1},
		{"accountId": f.shared, "date": "unreadable", "type": "expense", "signedAmount": -5, "currency": "RUB", "screenshotId": "screen-a", "screenshotRow": 2},
	}
	controls := []map[string]any{{"currency": "RUB", "type": "expense", "amount": "15.2500"}}
	args := map[string]any{"rows": rows, "controls": controls}
	one := callFinancialMCP[mcpBankDraft](t, other, bankImportTool, args)
	require.NotEmpty(t, one.PackageID)
	require.Equal(t, "https://wallet.example/transaction-draft-packages/"+one.PackageID, one.ReviewURL)
	require.Equal(t, 1, one.NewRows)
	require.Equal(t, 1, one.DisputedRows)
	require.Contains(t, string(one.Review), `"invalid_date"`)
	require.Contains(t, string(one.Review), `"description":"Groceries"`)
	require.Contains(t, string(one.Review), `"date":"2026-12-04T00:00:00Z"`)
	require.Contains(t, string(one.Review), `"status":"matched"`)
	require.Contains(t, string(one.Review), `"bankAmount":"15.2500"`)
	require.Contains(t, string(one.Review), `"schemaVersion":1`)
	var reconciliation struct{ Totals, Reconciliation []json.RawMessage }
	require.NoError(t, json.Unmarshal(one.Review, &reconciliation))
	require.Len(t, reconciliation.Totals, 1)
	require.Len(t, reconciliation.Reconciliation, 1)
	require.Equal(t, one, callFinancialMCP[mcpBankDraft](t, other, bankImportTool, args))
	var draft testDraft
	f.call(t, http.MethodGet, draftPath+"/"+one.PackageID, f.otherToken, nil, http.StatusOK, &draft)
	require.Equal(t, model.BankImportDraftSource, draft.Source)
	require.JSONEq(t, string(one.Review), string(draft.Diagnostics))
	require.Len(t, draft.Proposals, 1)
	require.Equal(t, 10.25, draft.Proposals[0].After.Amount)
	rejectFinancialMCP(t, owner, bankImportTool, map[string]any{"packageId": one.PackageID, "version": one.Version, "rows": rows}, "unavailable")
	rejectFinancialMCP(t, other, bankImportTool, map[string]any{"packageId": one.PackageID, "rows": rows}, "version")
	rejectFinancialMCP(t, other, bankImportTool, map[string]any{"version": 1, "rows": rows}, "packageId")
	rejectFinancialMCP(t, other, bankImportTool, map[string]any{"packageId": "00000000-0000-0000-0000-000000000000", "version": 1, "rows": rows}, "packageId")
	rejectFinancialMCP(t, other, bankImportTool, map[string]any{"rows": []any{}}, "batch size")

	rows[1]["date"] = "2026-12-05"
	refine := map[string]any{"packageId": one.PackageID, "version": one.Version, "rows": rows, "controls": controls}
	two := callFinancialMCP[mcpBankDraft](t, other, bankImportTool, refine)
	require.Equal(t, one.PackageID, two.PackageID)
	require.Equal(t, one.ReviewURL, two.ReviewURL)
	require.Equal(t, one.Version+1, two.Version)
	require.Equal(t, 2, two.NewRows)
	require.Zero(t, two.DisputedRows)
	require.Equal(t, two, callFinancialMCP[mcpBankDraft](t, other, bankImportTool, refine))
	rows[1]["date"] = "2026-12-06"
	rejectFinancialMCP(t, other, bankImportTool, refine, "changed")

	f.call(t, http.MethodGet, draftPath+"/"+one.PackageID, f.otherToken, nil, http.StatusOK, &draft)
	require.Len(t, draft.Proposals, 2)
	require.Equal(t, "draft", draft.Status)
	require.Equal(t, 0, f.count(t))
	require.NoError(t, f.accounts.RemoveMember(ctx, f.shared, f.otherID))
	rows[1]["date"] = "2026-12-05"
	hidden := callFinancialMCP[mcpBankDraft](t, other, bankImportTool, refine)
	require.Equal(t, one.PackageID, hidden.PackageID)
	require.Empty(t, hidden.Review)
	require.Zero(t, hidden.NewRows)
	draft = testDraft{}
	f.call(t, http.MethodGet, draftPath+"/"+one.PackageID, f.otherToken, nil, http.StatusOK, &draft)
	require.Empty(t, draft.Diagnostics)
	require.Nil(t, draft.Proposals[0].After)
}

func TestMCPFinancialBankImportMatchesAndFinalizedRetry(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	row := map[string]any{"accountId": f.shared, "date": "2026-12-04", "type": "expense",
		"signedAmount": -10.25, "currency": "RUB", "description": "Groceries", "screenshotId": "screen-a", "screenshotRow": 1}
	submit := func() map[string]any { return map[string]any{"rows": []any{row}} }
	first := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, submit())
	row["screenshotId"] = "screen-b"
	second := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, submit())
	require.Equal(t, 1, second.NewRows)
	require.Equal(t, 1, second.DisputedRows)
	require.Contains(t, string(second.Review), `"kind":"draft"`)
	require.NotContains(t, string(second.Review), first.PackageID)

	var open, applied testDraft
	path := draftPath + "/" + first.PackageID
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &open)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(open, 0), http.StatusOK, &applied)
	require.Equal(t, 1, f.count(t))
	row["screenshotId"] = "screen-a"
	retry := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, submit())
	require.Equal(t, first.PackageID, retry.PackageID)
	require.Equal(t, applied.Version, retry.Version)
	row["screenshotId"] = "screen-c"
	third := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, submit())
	require.Equal(t, 1, third.DisputedRows)
	require.Contains(t, string(third.Review), `"kind":"transaction"`)
	require.NotContains(t, string(third.Review), applied.Proposals[0].AppliedTransactionID)
	rejectFinancialMCP(t, session, bankImportTool, map[string]any{
		"packageId": first.PackageID, "version": applied.Version, "rows": []any{row},
	}, "changed")
	legacy := f.createPackage(t, f.otherToken, map[string]any{"create": draftNewTransaction(f.shared, 2)})
	rejectFinancialMCP(t, session, bankImportTool, map[string]any{
		"packageId": legacy.ID, "version": legacy.Version, "rows": []any{row},
	}, "unavailable")
	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	hidden := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, submit())
	require.Equal(t, third.PackageID, hidden.PackageID)
	require.Empty(t, hidden.Review)
	require.Zero(t, hidden.DisputedRows)
}

func TestMCPFinancialBankImportConcurrentRetry(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	args := map[string]any{"rows": []map[string]any{{"accountId": f.personal, "type": "expense", "currency": "RUB"}}}
	var wg sync.WaitGroup
	results := make(chan string, 2)
	for range 2 {
		wg.Go(func() {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: bankImportTool, Arguments: args})
			if err != nil || result.IsError {
				t.Errorf("call %s: %v, %+v", bankImportTool, err, result)
				return
			}
			results <- result.StructuredContent.(map[string]any)["packageId"].(string)
		})
	}
	wg.Wait()
	close(results)
	require.Len(t, results, 2)
	first, second := <-results, <-results
	require.NotEmpty(t, first)
	require.Equal(t, first, second)
	var packages int
	require.NoError(t, f.pool.QueryRow(t.Context(), "SELECT count(*) FROM transaction_draft_packages").Scan(&packages))
	require.Equal(t, 1, packages)
	var draft testDraft
	f.call(t, http.MethodGet, draftPath+"/"+first, f.otherToken, nil, http.StatusOK, &draft)
	require.Empty(t, draft.Proposals)
	require.Contains(t, string(draft.Diagnostics), `"account_unavailable"`)
	require.Contains(t, string(draft.Diagnostics), `"needs_clarification"`)
}

func TestMCPFinancialBankImportChecksVersionAfterConcurrentEdit(t *testing.T) {
	f := newDraftTestFixture(t)
	ctx := t.Context()
	session := connectFinancialMCP(t, f, f.otherID)
	row := map[string]any{"accountId": f.shared, "date": "2026-12-04", "type": "expense", "signedAmount": -10.25, "currency": "RUB"}
	open := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []any{row}})

	edit, err := f.pool.Begin(ctx)
	require.NoError(t, err)
	committed := false
	t.Cleanup(func() {
		if !committed {
			require.NoError(t, edit.Rollback(context.WithoutCancel(ctx)))
		}
	})
	var editorPID int32
	require.NoError(t, edit.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&editorPID))
	_, err = edit.Exec(ctx, "UPDATE transaction_draft_packages SET version = version+1 WHERE id = $1", open.PackageID)
	require.NoError(t, err)

	row["signedAmount"] = -12.25
	type toolCall struct {
		result *mcp.CallToolResult
		err    error
	}
	done := make(chan toolCall, 1)
	go func() {
		changed, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: bankImportTool, Arguments: map[string]any{
			"packageId": open.PackageID, "version": open.Version, "rows": []any{row},
		}})
		done <- toolCall{changed, callErr}
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		err := f.pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))
		)`, editorPID).Scan(&blocked)
		return err == nil && blocked
	}, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, edit.Commit(ctx))
	committed = true
	result := <-done
	require.NoError(t, result.err)
	require.True(t, result.result.IsError)
	var draft testDraft
	f.call(t, http.MethodGet, draftPath+"/"+open.PackageID, f.otherToken, nil, http.StatusOK, &draft)
	require.Equal(t, open.Version+1, draft.Version)
	require.Equal(t, 10.25, draft.Proposals[0].After.Amount)
}

func TestMCPFinancialBankImportBatchLimits(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	rows := make([]map[string]any, 101)
	controls := make([]map[string]any, 101)
	for i := range rows {
		rows[i] = map[string]any{}
		code := fmt.Sprintf("%c%cX", 'A'+i/26, 'A'+i%26)
		controls[i] = map[string]any{"currency": code, "type": "expense", "amount": "0"}
	}
	for _, input := range []map[string]any{
		{"rows": rows},
		{"rows": rows[:1], "controls": controls},
	} {
		rejectFinancialMCP(t, session, bankImportTool, input, "batch size")
	}
	atLimit := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{
		"rows": rows[:100], "controls": controls[:100],
	})
	require.Zero(t, atLimit.NewRows)
	require.Equal(t, 100, atLimit.DisputedRows)
}

func TestMCPFinancialExpenseCost(t *testing.T) {
	f := newCostDraftFixture(t)
	other := connectFinancialMCP(t, f.draftTestFixture, f.otherID)
	owner := connectFinancialMCP(t, f.draftTestFixture, f.ownerID)
	period := map[string]any{
		"dateFrom": "2026-12-05", "dateTo": "2026-12-06", "accountIds": []string{f.amd}, "timeZone": "Europe/Moscow",
	}
	report := callFinancialMCP[json.RawMessage](t, other, costTool, period)
	require.Contains(t, string(report), `"baseCurrency":"RUB"`)
	require.Contains(t, string(report), `"dateFrom":"2026-12-05T00:00:00Z"`)
	require.Contains(t, string(report), `"dateTo":"2026-12-06T00:00:00Z"`)
	require.Contains(t, string(report), `"storageBaseAmount":1569.4118`)
	require.Contains(t, string(report), `"insufficient_history"`)
	require.Contains(t, string(report), `"toPerFrom"`)
	require.Contains(t, string(report), `"transferId":"`+f.firstTransfer+`"`)
	require.Contains(t, string(report), `"transferId":"`+f.secondTransfer+`"`)
	require.Contains(t, string(report), `"expenseId":"`+f.fee+`"`)
	summary := callFinancialMCP[json.RawMessage](t, other, summaryTool, period)
	require.Contains(t, string(summary), `"currency":"RUB"`)
	require.Contains(t, string(summary), `"amount":4000`)
	require.Contains(t, string(summary), `"timeZone":"Europe/Moscow"`)
	var grouped struct{ Categories []json.RawMessage }
	require.NoError(t, json.Unmarshal(summary, &grouped))
	require.Len(t, grouped.Categories, 1)
	current := callFinancialMCP[json.RawMessage](t, other, summaryTool, map[string]any{})
	require.Contains(t, string(current), `"timeZone":"UTC"`)
	empty := callFinancialMCP[json.RawMessage](t, other, costTool, map[string]any{
		"dateFrom": "2000-01-01", "dateTo": "2000-01-31",
	})
	require.Contains(t, string(empty), `"expenses":[]`)

	ids := map[string]any{"expenseIds": []string{f.completed, f.incomplete}}
	rejectFinancialMCP(t, owner, costTool, ids, "unavailable")
	rejectFinancialMCP(t, owner, prepareTool, ids, "unavailable")
	rejectFinancialMCP(t, owner, summaryTool, period, "unavailable")
	rejectFinancialMCP(t, other, costTool, map[string]string{"dateFrom": "2026-12-05"}, "YYYY-MM-DD")
	rejectFinancialMCP(t, other, costTool, map[string]string{"userId": f.ownerID}, "userId")
	for _, mixed := range []map[string]any{
		{"expenseIds": []string{f.completed}, "accountIds": []string{f.amd}},
		{"expenseIds": []string{f.completed}, "timeZone": "Europe/Moscow"},
		{"expenseIds": []string{f.completed}, "dateFrom": "2026-12-05", "dateTo": "2026-12-06"},
	} {
		rejectFinancialMCP(t, other, costTool, mixed, "select expense IDs or a period")
	}
	rejectFinancialMCP(t, other, prepareTool, map[string]any{}, "invalid")
	rejectFinancialMCP(t, other, prepareTool, map[string]string{"dateFrom": "2026-12-05"}, "YYYY-MM-DD")

	feeSelection := func(val any) map[string]any {
		return map[string]any{"expenseIds": []string{f.completed}, "fees": []map[string]any{
			{"transferId": f.firstTransfer, "feeExpenseIds": val},
		}}
	}
	withoutFee := callFinancialMCP[json.RawMessage](t, other, costTool, feeSelection([]string{}))
	require.NotContains(t, string(withoutFee), `"dateFrom"`)
	require.NotContains(t, string(withoutFee), f.incomplete)
	require.Contains(t, string(withoutFee), `"storageBaseAmount":1529.4118`)
	require.Contains(t, string(withoutFee), `"feesConfirmed":true`)
	unconfirmed := callFinancialMCP[json.RawMessage](t, other, costTool, feeSelection(nil))
	require.Contains(t, string(unconfirmed), `"storageBaseAmount":1569.4118`)
	prepared := callFinancialMCP[mcpDraftLink](t, other, prepareTool, ids)
	require.Equal(t, "https://wallet.example/transaction-draft-packages/"+prepared.PackageID, prepared.ReviewURL)
	require.Equal(t, prepared, callFinancialMCP[mcpDraftLink](t, other, prepareTool, ids))
	var draft testDraft
	f.call(t, http.MethodGet, draftPath+"/"+prepared.PackageID, f.otherToken, nil, http.StatusOK, &draft)
	require.Equal(t, model.ExpenseCostDraftSource, draft.Source)
	require.Len(t, draft.Proposals, 2)
	require.Equal(t, 1569.4118, *draft.Proposals[0].After.DefaultCurrencyAmount)
	require.Equal(t, model.DraftSkipped, draft.Proposals[1].Status)
	var saved float64
	require.NoError(t, f.pool.QueryRow(t.Context(), "SELECT default_currency_amount FROM transactions WHERE id=$1", f.completed).Scan(&saved))
	require.Equal(t, 2000.0, saved)
	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.rub, f.otherID))
	limited := callFinancialMCP[json.RawMessage](t, other, costTool, ids)
	require.Contains(t, string(limited), `"history_unavailable"`)
	require.NotContains(t, string(limited), f.firstTransfer)
	require.NotContains(t, string(limited), f.secondTransfer)
	require.NotContains(t, string(limited), f.fee)
}
