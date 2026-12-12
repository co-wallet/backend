package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
)

func TestBankDraftShowsSavedMatchesAndPreservesThemOnSelectionChanges(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "type": "expense", "date": "2026-12-11",
		"signedAmount": -900, "description": "Сохранённый билет", "bank": "Example", "bankOperationId": "cinema-1"}
	source := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []any{row}})
	var applied testDraft
	f.call(t, http.MethodPost, draftPath+"/"+source.PackageID+"/confirm", f.otherToken,
		map[string]any{"version": source.Version}, http.StatusOK, &applied)
	storedID := applied.Proposals[0].AppliedTransactionID
	ordinary := f.createTransaction(t, f.shared, 25)
	row["description"] = "Билет из выписки"
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []any{row,
		map[string]any{"accountId": f.shared, "currency": "RUB", "type": "expense", "date": "2026-12-10", "signedAmount": -25},
		row,
		map[string]any{"accountId": f.shared, "currency": "RUB", "type": "expense", "signedAmount": -50},
	}})
	initial := bankRows(t, link.Review).Rows
	require.Equal(t, model.BankImportAlreadyAccounted, initial[0].Status)
	require.False(t, *initial[0].Selected)
	require.Equal(t, model.BankImportPossibleDuplicate, initial[1].Status)
	require.True(t, *initial[1].Selected)
	require.NotContains(t, string(link.Review), storedID)

	path := draftPath + "/" + link.PackageID + "/bank-rows/"
	saved := func(position string) []struct {
		Reason      string
		Transaction testDraftTransaction
	} {
		t.Helper()
		var matches []struct {
			Reason      string
			Transaction testDraftTransaction
		}
		f.call(t, http.MethodGet, path+position+"/saved-matches", f.otherToken, nil, http.StatusOK, &matches)
		return matches
	}
	first := saved("1")
	require.Len(t, first, 1)
	exact := first[0]
	require.Equal(t, storedID, exact.Transaction.ID)
	require.Equal(t, "Сохранённый билет", *exact.Transaction.Description)
	require.Equal(t, "same_bank_operation", exact.Reason)
	second := saved("2")
	require.Len(t, second, 1)
	possible := second[0]
	require.Equal(t, ordinary.ID, possible.Transaction.ID)
	require.Equal(t, "same_amount_without_description", possible.Reason)
	require.Equal(t, model.BankImportAlreadyAccounted, initial[2].Status)
	require.Len(t, initial[2].Matches, 2)
	mixed := saved("3")
	require.Len(t, mixed, 1)
	require.Equal(t, storedID, mixed[0].Transaction.ID)
	require.Empty(t, saved("4"))
	for _, position := range []string{"not-a-row", "0", "5"} {
		f.call(t, http.MethodGet, path+position+"/saved-matches", f.otherToken, nil, http.StatusNotFound, nil)
	}
	f.call(t, http.MethodGet, draftPath+"/not-a-draft/bank-rows/1/saved-matches", f.otherToken, nil, http.StatusNotFound, nil)
	f.call(t, http.MethodGet, draftPath+"/"+source.PackageID+"/bank-rows/1/saved-matches", f.otherToken, nil, http.StatusNotFound, nil)
	f.call(t, http.MethodGet, path+"1/saved-matches", f.ownerToken, nil, http.StatusNotFound, nil)

	var updated testDraft
	f.call(t, http.MethodPatch, path+"1", f.otherToken, map[string]any{"version": link.Version, "excluded": false}, http.StatusOK, &updated)
	f.call(t, http.MethodPatch, path+"1", f.otherToken, map[string]any{"version": updated.Version, "excluded": true}, http.StatusOK, &updated)
	excluded := bankRows(t, updated.Diagnostics).Rows[0]
	require.False(t, *excluded.Selected)
	require.Len(t, excluded.Matches, 1)
	require.Equal(t, "transaction", excluded.Matches[0].Kind)
	retained := saved("1")
	require.Len(t, retained, 1)
	require.Equal(t, storedID, retained[0].Transaction.ID)

	f.call(t, http.MethodDelete, "/api/transactions/"+ordinary.ID, f.otherToken, nil, http.StatusNoContent, nil)
	require.Empty(t, saved("2"))

	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	f.call(t, http.MethodGet, path+"1/saved-matches", f.otherToken, nil, http.StatusForbidden, nil)
}
