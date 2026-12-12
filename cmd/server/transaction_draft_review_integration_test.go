package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
)

func TestTransactionDraftReviewEditsBankStatementRow(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	input := map[string]any{
		"rows": []map[string]any{
			{"accountId": f.shared, "date": "2026-12-04", "type": "expense", "signedAmount": -10.25, "currency": "RUB", "screenshotId": "a", "screenshotRow": 1},
			{"accountId": f.shared, "type": "expense", "signedAmount": -5, "currency": "RUB", "screenshotId": "a", "screenshotRow": 2},
		},
		"controls": []map[string]any{{"type": "expense", "currency": "RUB", "amount": "17"}},
	}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, input)
	detail := draftPath + "/" + link.PackageID
	path := detail + "/bank-rows/2"
	var initial testDraft
	initialResponse := f.call(t, http.MethodGet, detail, f.otherToken, nil, http.StatusOK, &initial)
	require.Contains(t, initialResponse.Body.String(), `"bankRowsEditable":true`)
	require.Len(t, initial.Proposals, 1)

	edit := map[string]any{"version": link.Version, "row": map[string]any{
		"accountId": f.shared, "currency": "RUB", "date": "2026-12-05", "type": "expense", "signedAmount": -6.75, "description": "Corrected",
	}}
	f.call(t, http.MethodPatch, path, f.ownerToken, edit, http.StatusNotFound, nil)
	f.call(t, http.MethodPatch, path, f.mcp, edit, http.StatusUnauthorized, nil)
	f.call(t, http.MethodPatch, detail+"/bank-rows/3", f.otherToken, edit, http.StatusNotFound, nil)
	f.call(t, http.MethodPatch, detail+"/bank-rows/a", f.otherToken, edit, http.StatusNotFound, nil)
	f.call(t, http.MethodPatch, detail+"/bank-rows/0", f.otherToken, edit, http.StatusNotFound, nil)
	f.call(t, http.MethodPatch, path, f.otherToken, map[string]any{"version": link.Version}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPatch, path, f.otherToken, map[string]any{"version": 0, "excluded": true}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPatch, path, f.otherToken, map[string]any{"version": link.Version, "unknown": true}, http.StatusBadRequest, nil)
	var included testDraft
	f.call(t, http.MethodPatch, path, f.otherToken, map[string]any{"version": link.Version, "excluded": false}, http.StatusOK, &included)
	require.Equal(t, initial.Version+1, included.Version)
	require.True(t, *bankRows(t, included.Diagnostics).Rows[1].Selected)
	edit["version"] = included.Version

	var changed testDraft
	f.call(t, http.MethodPatch, path, f.otherToken, edit, http.StatusOK, &changed)
	require.Equal(t, included.Version+1, changed.Version)
	require.Len(t, changed.Proposals, 2)
	require.Equal(t, 6.75, changed.Proposals[1].After.Amount)
	require.Contains(t, string(changed.Diagnostics), `"screenshotRow":2`)
	require.Contains(t, string(changed.Diagnostics), `"status":"matched"`)
	require.Contains(t, string(changed.Diagnostics), `"amount":"17.0000"`)
	f.call(t, http.MethodPatch, path, f.otherToken, edit, http.StatusConflict, nil)
	require.Zero(t, f.count(t))

	var excluded testDraft
	f.call(t, http.MethodPatch, detail+"/bank-rows/1", f.otherToken,
		map[string]any{"version": changed.Version, "excluded": true}, http.StatusOK, &excluded)
	require.Len(t, excluded.Proposals, 1)
	require.Equal(t, 6.75, excluded.Proposals[0].After.Amount)
	require.Contains(t, string(excluded.Diagnostics), "excluded_by_user")
	require.Zero(t, f.count(t))
	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	hidden := f.call(t, http.MethodGet, detail, f.otherToken, nil, http.StatusOK, nil)
	require.NotContains(t, hidden.Body.String(), "Corrected")
	require.NotContains(t, hidden.Body.String(), "bankRowsEditable")
	f.call(t, http.MethodPatch, path, f.otherToken, map[string]any{"version": excluded.Version, "excluded": true}, http.StatusForbidden, nil)
	_, err := f.pool.Exec(t.Context(), `INSERT INTO account_members(account_id,user_id,default_share) VALUES($1,$2,.5)`, f.shared, f.otherID)
	require.NoError(t, err)
	var applied testDraft
	response := f.call(t, http.MethodPost, detail+"/confirm", f.otherToken, confirmDraftBody(excluded, 0), http.StatusOK, &applied)
	require.NotContains(t, response.Body.String(), "bankRowsEditable")
	require.Equal(t, model.DraftApplied, applied.Proposals[0].Status)
	require.Equal(t, 1, f.count(t))
	f.call(t, http.MethodPatch, path, f.otherToken, map[string]any{"version": applied.Version, "excluded": true}, http.StatusConflict, nil)
}

func TestTransactionDraftReviewRefreshesExpenseCost(t *testing.T) {
	f := newCostDraftFixture(t)
	var draft testDraft
	f.call(t, http.MethodPost, prepareExpenseCostPath, f.otherToken, map[string]any{
		"accountIds": []string{f.amd}, "dateFrom": "2026-12-05", "dateTo": "2026-12-06",
	}, http.StatusOK, &draft)
	require.Len(t, draft.Proposals, 2)
	refresh := draftPath + "/" + draft.ID + "/refresh-expense-cost"
	input := map[string]any{"version": draft.Version}
	f.call(t, http.MethodPost, refresh, f.otherToken, map[string]any{"unexpected": true}, http.StatusBadRequest, nil)
	regular := f.createPackage(t, f.otherToken, map[string]any{"create": draftNewTransaction(f.shared, 20)})
	f.call(t, http.MethodPost, draftPath+"/"+regular.ID+"/refresh-expense-cost", f.otherToken, input, http.StatusNotFound, nil)
	f.call(t, http.MethodPost, refresh, f.ownerToken, input, http.StatusNotFound, nil)
	f.call(t, http.MethodPost, refresh, f.mcp, input, http.StatusUnauthorized, nil)
	f.call(t, http.MethodPost, refresh, f.otherToken, map[string]any{"version": draft.Version + 1}, http.StatusConflict, nil)
	var same testDraft
	f.call(t, http.MethodPost, refresh, f.otherToken, input, http.StatusOK, &same)
	require.Equal(t, draft, same)

	f.operation(t, f.amd, nil, "expense", "AMD", 100, nil, 3, 12, "backdated expense")
	path := draftPath + "/" + draft.ID
	response := f.call(t, http.MethodPost, path+"/balance-preview", f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, response.Body.String(), "stale_cost_basis")
	var fresh testDraft
	f.call(t, http.MethodPost, refresh, f.otherToken, input, http.StatusOK, &fresh)
	require.NotEqual(t, draft.ID, fresh.ID)
	require.Len(t, fresh.Proposals, 2)
	require.NotEqual(t, draft.Proposals[0].After.DefaultCurrencyAmount, fresh.Proposals[0].After.DefaultCurrencyAmount)
	require.Equal(t, 2000.0, *fresh.Proposals[0].Before.DefaultCurrencyAmount)
	var applied testDraft
	f.call(t, http.MethodPost, draftPath+"/"+fresh.ID+"/confirm", f.otherToken, confirmDraftBody(fresh, 0), http.StatusOK, &applied)
	require.Equal(t, model.DraftApplied, applied.Proposals[0].Status)
	require.Equal(t, model.DraftSkipped, applied.Proposals[1].Status)
}
