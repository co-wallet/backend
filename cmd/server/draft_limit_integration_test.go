package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMCPDraftLimit250(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	operations := make([]any, 250)
	for i := range operations {
		operations[i] = map[string]any{"create": draftNewTransaction(f.shared, 1)}
	}
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "250-operations", "operations": operations})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Len(t, review.Proposals, 250)
	edits := make([]any, 250)
	ids := make([]string, 250)
	for i, p := range review.Proposals {
		ids[i] = p.ID
		edits[i] = map[string]any{"proposalId": p.ID, "excluded": false}
	}
	batch = callFinancialMCP[mcpDraftLink](t, session, "edit_transaction_batch", map[string]any{"packageId": batch.PackageID, "version": batch.Version, "edits": edits})
	selection := map[string]any{"version": batch.Version, "proposalIds": ids}
	f.call(t, http.MethodPost, draftPath+"/"+batch.PackageID+"/balance-preview", f.ownerToken, selection, http.StatusOK, nil)
	f.call(t, http.MethodPost, draftPath+"/"+batch.PackageID+"/confirm", f.ownerToken, selection, http.StatusOK, nil)
	require.Equal(t, 250, f.count(t))
	rejectFinancialMCP(t, session, "prepare_transaction_batch", map[string]any{"requestKey": "251-operations", "operations": append(operations, operations[0])}, "")
}

func TestMCPBankImportLimit250(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	rows := make([]map[string]any, 250)
	for i := range rows {
		rows[i] = map[string]any{"accountId": f.shared, "type": "expense", "currency": "RUB", "date": "2026-12-10", "signedAmount": -(i + 1)}
	}
	draft := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": rows})
	require.Equal(t, 250, draft.NewRows)
	rejectFinancialMCP(t, session, bankImportTool, map[string]any{"rows": append(rows, rows[0])}, "")
	require.Zero(t, f.count(t))
}
