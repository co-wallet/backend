package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
)

const (
	listDraftsTool   = "list_draft_packages"
	getDraftTool     = "get_draft_package"
	previewDraftTool = "preview_draft_balances"
)

type mcpDraftHistory struct {
	Drafts []struct {
		mcpDraftLink
		Status, Source string
		AppliedAt      *time.Time
		RejectedAt     *time.Time
	}
	Page int
}

type mcpDraftBalanceResult struct {
	Balances  []testBalanceProjection
	Conflicts []struct {
		ProposalID string
		Position   int
		Reason     model.DraftConflictReason
	}
}

func TestMCPDraftHistoryAfterPartialConfirmation(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	owner := connectFinancialMCP(t, f, f.ownerID)
	var eur, ownRUB string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,initial_balance_date)
		VALUES($1,'EUR wallet','personal','EUR','2026-01-01') RETURNING id`, f.otherID).Scan(&eur))
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,initial_balance_date)
		VALUES($1,'Cash','personal','RUB','2026-01-01') RETURNING id`, f.otherID).Scan(&ownRUB))
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{
		{"accountId": f.shared, "type": "transfer", "signedAmount": -560, "currency": "RUB",
			"date": "2026-12-09", "description": "Protected transfer", "toAccountId": eur, "toCurrency": "EUR", "toAmount": 5.25},
		{"accountId": ownRUB, "type": "expense", "signedAmount": -20.125, "currency": "RUB", "date": "2026-12-10"},
		{"accountId": ownRUB, "type": "expense", "signedAmount": -70, "currency": "RUB", "date": "2026-12-11"},
		{"accountId": ownRUB, "type": "expense", "signedAmount": -15, "currency": "RUB", "date": "unreadable"},
	}})
	require.Equal(t, 3, link.NewRows, string(link.Review))
	path := draftPath + "/" + link.PackageID
	lookup := map[string]any{"packageId": link.PackageID}
	open := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.Contains(t, string(open), `"status":"draft"`)
	require.Contains(t, string(open), `"invalid_date"`)
	require.NotContains(t, string(open), `"appliedTotals"`)
	rejectFinancialMCP(t, owner, getDraftTool, lookup, "unavailable")
	rejectFinancialMCP(t, owner, getDraftTool, map[string]any{"packageId": "invalid"}, "packageId")
	rejectFinancialMCP(t, session, listDraftsTool, map[string]any{"page": -1}, "invalid page")
	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, owner, listDraftsTool, map[string]any{}).Drafts)

	var draft, applied testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	f.call(t, http.MethodPatch, path+"/bank-rows/4", f.otherToken,
		map[string]any{"version": draft.Version, "excluded": true}, http.StatusOK, &draft)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(draft, 0, 1), http.StatusOK, &applied)
	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{}).Drafts)
	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, owner, listDraftsTool, map[string]any{"view": "history"}).Drafts)
	rejectFinancialMCP(t, owner, getDraftTool, lookup, "unavailable")
	history := callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{"view": "history"})
	require.Equal(t, 1, history.Page)
	require.Len(t, history.Drafts, 1)
	require.Equal(t, applied.ID, history.Drafts[0].PackageID)
	require.Equal(t, applied.Version, history.Drafts[0].Version)
	require.Equal(t, "applied", history.Drafts[0].Status)
	require.Equal(t, model.BankImportDraftSource, history.Drafts[0].Source)
	require.Equal(t, link.ReviewURL, history.Drafts[0].ReviewURL)
	require.NotNil(t, history.Drafts[0].AppliedAt)
	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{"view": "history", "page": 2}).Drafts)

	final := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	var details struct {
		testDraft
		ReviewURL     string
		AppliedTotals json.RawMessage
	}
	require.NoError(t, json.Unmarshal(final, &details))
	require.Equal(t, applied.Version, details.Version)
	require.Equal(t, link.ReviewURL, details.ReviewURL)
	require.Len(t, details.Proposals, 2)
	require.Equal(t, model.DraftApplied, details.Proposals[0].Status)
	require.Equal(t, applied.Proposals[0].AppliedTransactionID, details.Proposals[0].AppliedTransactionID)
	require.Equal(t, "Protected transfer", *details.Proposals[0].After.Description)
	require.Equal(t, model.BankImportSkipped, bankRows(t, details.Diagnostics).Rows[2].Status)
	require.JSONEq(t, `[{"currency":"EUR","type":"transfer_credit","count":1,"amount":"5.2500"},
		{"currency":"RUB","type":"expense","count":1,"amount":"20.1250"},
		{"currency":"RUB","type":"transfer","count":1,"amount":"560.0000"}]`, string(details.AppliedTotals))
	require.Equal(t, 2, f.count(t))
	assertFinalBankDraftActions(t, f, f.otherToken, draft, applied)
	var packages []testDraft
	f.call(t, http.MethodGet, draftPath, f.otherToken, nil, http.StatusOK, &packages)
	require.Empty(t, packages)
	f.call(t, http.MethodGet, draftPath+"?view=history", f.otherToken, nil, http.StatusOK, &packages)
	require.Len(t, packages, 1)
	require.Equal(t, applied.ID, packages[0].ID)
	require.Equal(t, "applied", packages[0].Status)

	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	recipientView := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.Contains(t, string(recipientView), `"readOnly":true`)
	require.Contains(t, string(recipientView), "Protected transfer")
	_, err := f.pool.Exec(t.Context(), `UPDATE accounts SET owner_id=$1 WHERE id=$2`, f.ownerID, eur)
	require.NoError(t, err)
	hidden := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	for _, secret := range []string{f.shared, "Protected transfer", applied.Proposals[0].AppliedTransactionID, "5.2500", "560.0000", `"diagnostics"`} {
		require.NotContains(t, string(hidden), secret)
	}
	require.Contains(t, string(hidden), `"conflict":"access_changed"`)
	require.Contains(t, string(hidden), `"amount":"20.1250"`)
	require.Contains(t, string(hidden), applied.Proposals[1].AppliedTransactionID)
	require.Contains(t, string(hidden), `"status":"applied"`)
}

func TestMCPDraftForecastUsesWebSelection(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	other := connectFinancialMCP(t, f, f.otherID)
	_, err := f.pool.Exec(t.Context(), "UPDATE accounts SET initial_balance=10000 WHERE id IN ($1,$2)", f.shared, f.personal)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), "UPDATE accounts SET currency='AMD' WHERE id=$1", f.personal)
	require.NoError(t, err)
	existing := f.createTransaction(t, f.shared, 10)
	transfer := draftNewTransaction(f.shared, 20)
	transfer["type"], transfer["toAccountId"], transfer["toAmount"] = "transfer", f.personal, 500
	draft := f.createPackage(t, f.ownerToken,
		map[string]any{"transactionId": existing.ID, "update": map[string]any{"amount": 15}},
		map[string]any{"create": transfer})
	path := draftPath + "/" + draft.ID
	for _, indices := range [][]int{{0}, {0, 1}} {
		args := confirmDraftBody(draft, indices...)
		var web []testBalanceProjection
		f.call(t, http.MethodPost, path+"/balance-preview", f.ownerToken, args, http.StatusOK, &web)
		args["packageId"] = draft.ID
		mcp := callFinancialMCP[mcpDraftBalanceResult](t, session, previewDraftTool, args)
		require.Empty(t, mcp.Conflicts)
		require.Equal(t, web, mcp.Balances)
		require.Len(t, mcp.Balances, len(indices))
		rejectFinancialMCP(t, other, previewDraftTool, args, "unavailable")
	}
	require.Equal(t, 1, f.count(t))
	var unchanged testDraft
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &unchanged)
	require.Equal(t, draft, unchanged)
}

func TestMCPDraftForecastConflicts(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	tx := f.createTransaction(t, f.shared, 10)
	draft := f.createPackage(t, f.otherToken,
		map[string]any{"transactionId": tx.ID, "update": map[string]any{"amount": 20}},
		map[string]any{"create": draftNewTransaction(f.shared, 5)})
	f.call(t, http.MethodPatch, "/api/transactions/"+tx.ID, f.ownerToken, map[string]any{"amount": 15}, http.StatusOK, nil)
	args := confirmDraftBody(draft, 0, 1)
	args["packageId"] = draft.ID
	assertConflict := func(reason model.DraftConflictReason) {
		t.Helper()
		result := callFinancialMCP[mcpDraftBalanceResult](t, session, previewDraftTool, args)
		require.Empty(t, result.Balances)
		require.Len(t, result.Conflicts, 1)
		require.Equal(t, draft.Proposals[0].ID, result.Conflicts[0].ProposalID)
		require.Equal(t, reason, result.Conflicts[0].Reason)
	}
	assertConflict(model.DraftStale)
	args["proposalIds"] = []string{draft.Proposals[1].ID}
	fresh := callFinancialMCP[mcpDraftBalanceResult](t, session, previewDraftTool, args)
	require.Empty(t, fresh.Conflicts)
	require.Len(t, fresh.Balances, 1)
	require.Equal(t, "-5.0000", fresh.Balances[0].Change)
	lookup := map[string]any{"packageId": draft.ID}
	stale := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.Contains(t, string(stale), `"conflict":"stale_transaction"`)
	require.Contains(t, string(stale), `"status":"conflict"`)

	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	args["proposalIds"] = []string{draft.Proposals[0].ID}
	assertConflict(model.DraftAccessChanged)
	hidden := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.Contains(t, string(hidden), `"conflict":"access_changed"`)
	require.NotContains(t, string(hidden), f.shared)
	require.NotContains(t, string(hidden), tx.ID)
	args["version"] = draft.Version + 1
	rejectFinancialMCP(t, session, previewDraftTool, args, "changed")
	args["packageId"] = "invalid"
	rejectFinancialMCP(t, session, previewDraftTool, args, "packageId")
	args["packageId"], args["version"] = draft.ID, draft.Version
	args["proposalIds"] = []string{}
	rejectFinancialMCP(t, session, previewDraftTool, args, "selected proposals")
	require.Equal(t, 1, f.count(t))
}

func TestMCPDraftHistoryAppliedTransferGroups(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	transfer := func(amount float64) map[string]any {
		row := draftNewTransaction(f.shared, amount)
		row["type"], row["toAccountId"] = "transfer", f.personal
		return map[string]any{"create": row}
	}
	draft := f.createPackage(t, f.ownerToken, transfer(25), transfer(44.125))
	path := draftPath + "/" + draft.ID
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(draft, 0, 1), http.StatusOK, nil)
	details := callFinancialMCP[struct{ AppliedTotals json.RawMessage }](t, session, getDraftTool, map[string]any{"packageId": draft.ID})
	require.JSONEq(t, `[{"currency":"RUB","type":"transfer","count":2,"amount":"69.1250"},
		{"currency":"RUB","type":"transfer_credit","count":2,"amount":"69.1250"}]`, string(details.AppliedTotals))
}

func TestMCPDraftHistoryExpenseCost(t *testing.T) {
	f := newCostDraftFixture(t)
	session := connectFinancialMCP(t, f.draftTestFixture, f.otherID)
	link := callFinancialMCP[mcpDraftLink](t, session, prepareTool, map[string]any{"expenseIds": []string{f.completed, f.incomplete}})
	path := draftPath + "/" + link.PackageID
	var open, applied testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &open)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(open, 0), http.StatusOK, &applied)
	lookup := map[string]any{"packageId": link.PackageID}
	result := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.NotContains(t, string(result), `"appliedTotals"`)
	var details testDraft
	require.NoError(t, json.Unmarshal(result, &details))
	require.JSONEq(t, string(applied.Diagnostics), string(details.Diagnostics))
	require.JSONEq(t, string(applied.Proposals[0].Diagnostics), string(details.Proposals[0].Diagnostics))

	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.rub, f.otherID))
	hidden := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.NotContains(t, string(hidden), f.firstTransfer)
	require.NotContains(t, string(hidden), f.fee)
	require.NotContains(t, string(hidden), "1569.4118")
	require.Contains(t, string(hidden), `"conflict":"access_changed"`)
}
