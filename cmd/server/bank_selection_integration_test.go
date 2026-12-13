package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMCPBankSelectionRetry(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-10", "type": "expense", "signedAmount": -10, "includePossibleDuplicate": true}
	args := map[string]any{"rows": []any{row}}
	first := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	args["packageId"], args["version"] = first.PackageID, first.Version
	retry := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	require.Equal(t, first.Version, retry.Version)
}

func TestBankDuplicateSelection(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	f.call(t, http.MethodPatch, "/api/transactions/"+saved.ID, f.ownerToken, map[string]any{"description": "Original description"}, http.StatusOK, nil)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-10", "type": "expense", "signedAmount": -10, "description": "Different description"}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []any{row}})
	require.False(t, *bankRows(t, link.Review).Rows[0].Selected)
	selected := callFinancialMCP[mcpBankDraft](t, session, editBankImportTool, map[string]any{"packageId": link.PackageID, "version": link.Version, "position": 1, "excluded": false})
	require.True(t, *bankRows(t, selected.Review).Rows[0].Selected)
	f.call(t, http.MethodPost, draftPath+"/"+link.PackageID+"/confirm", f.ownerToken, map[string]any{"version": selected.Version}, http.StatusOK, nil)
	require.Equal(t, 2, f.count(t))
}

func TestMCPInitialBankSelection(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-10", "type": "expense", "signedAmount": -10, "excluded": true}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []any{row}})
	require.False(t, *bankRows(t, link.Review).Rows[0].Selected)
}

func TestMCPSelectionSurvivesRowEdit(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-10", "type": "expense", "signedAmount": -10, "excluded": true}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []any{row}})
	delete(row, "excluded")
	edited := callFinancialMCP[mcpBankDraft](t, session, editBankImportTool, map[string]any{"packageId": link.PackageID, "version": link.Version, "position": 1, "row": row})
	require.False(t, *bankRows(t, edited.Review).Rows[0].Selected)
	row["excluded"] = false
	included := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"packageId": link.PackageID, "version": edited.Version, "rows": []any{row}})
	require.True(t, *bankRows(t, included.Review).Rows[0].Selected)
	excluded := callFinancialMCP[mcpBankDraft](t, session, editBankImportTool, map[string]any{"packageId": link.PackageID, "version": included.Version, "position": 1, "excluded": true})
	require.False(t, *bankRows(t, excluded.Review).Rows[0].Selected)
	f.call(t, http.MethodPost, draftPath+"/"+link.PackageID+"/confirm", f.ownerToken, map[string]any{"version": excluded.Version}, http.StatusBadRequest, nil)
	require.Zero(t, f.count(t))
}
