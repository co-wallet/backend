package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

func TestBankDraftChecksIncompleteSelectionBeforeClosing(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{
		{"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -45},
		{"accountId": f.shared, "currency": "RUB", "type": "expense", "signedAmount": -20},
	}})
	path := draftPath + "/" + link.PackageID
	body := map[string]any{"version": link.Version}
	for _, action := range []string{"/balance-preview", "/confirm"} {
		response := f.call(t, http.MethodPost, path+action, f.ownerToken, body, http.StatusConflict, nil)
		require.Contains(t, response.Body.String(), `"position":2`)
		require.Contains(t, response.Body.String(), `"invalid_proposal"`)
	}
	projection := callFinancialMCP[mcpDraftBalanceResult](t, session, previewDraftTool, map[string]any{"packageId": link.PackageID, "version": link.Version})
	require.Empty(t, projection.Balances)
	require.Len(t, projection.Conflicts, 1)
	require.Equal(t, 2, projection.Conflicts[0].Position)
	require.Zero(t, f.count(t))
	var open, applied, retry testDraft
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &open)
	require.Equal(t, "draft", open.Status)
	require.Equal(t, link.Version, open.Version)
	f.call(t, http.MethodPatch, path+"/bank-rows/2", f.ownerToken, map[string]any{"version": open.Version, "excluded": true}, http.StatusOK, &open)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, body, http.StatusConflict, nil)
	body["version"] = open.Version
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, body, http.StatusOK, &applied)
	require.Equal(t, "applied", applied.Status)
	require.Len(t, applied.Proposals, 1)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, body, http.StatusOK, &retry)
	require.Equal(t, applied.Version, retry.Version)
	require.Equal(t, applied.Proposals, retry.Proposals)
	require.JSONEq(t, string(applied.Diagnostics), string(retry.Diagnostics))
	require.Equal(t, model.BankImportExcluded, bankRows(t, applied.Diagnostics).Rows[1].Status)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": applied.Version}, http.StatusConflict, nil)
	require.Equal(t, 1, f.count(t))
}

func TestBankDraftPersistsTransactionDetailsAndSource(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	var category string
	require.NoError(t, f.pool.QueryRow(t.Context(), "INSERT INTO categories(user_id,name,type) VALUES($1,'Groceries','expense') RETURNING id", f.ownerID).Scan(&category))
	source := map[string]any{"accountId": f.personal, "currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -45.25,
		"bank": "Example", "bankOperationId": "source-operation", "screenshotId": "page-a", "screenshotRow": 2}
	args := map[string]any{"rows": []map[string]any{source}}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	path := draftPath + "/" + link.PackageID
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -45.25,
		"categoryId": category, "tags": []string{"Groceries", "Work"}, "exchangeRate": 0.015, "defaultCurrency": "USD", "defaultCurrencyAmount": 0.6788,
		"shares": []map[string]any{{"userId": f.ownerID, "amount": 20.25}, {"userId": f.otherID, "amount": 25}}}
	var edited, applied testDraft
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.ownerToken, map[string]any{"version": link.Version, "row": row}, http.StatusOK, &edited)
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &edited)
	saved := bankRows(t, edited.Diagnostics).Rows[0]
	require.Equal(t, ptr.To(category), saved.CategoryID)
	require.Equal(t, []string{"Groceries", "Work"}, saved.Tags)
	require.Equal(t, ptr.To(0.015), saved.ExchangeRate)
	require.Equal(t, ptr.To("USD"), saved.DefaultCurrency)
	require.Equal(t, ptr.To(0.6788), saved.DefaultCurrencyAmount)
	require.Len(t, saved.Shares, 2)
	require.Equal(t, "source-operation", saved.BankOperationID)
	require.Equal(t, "page-a", saved.ScreenshotID)
	require.Equal(t, 2, saved.ScreenshotRow)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": edited.Version}, http.StatusOK, &applied)
	require.Len(t, applied.Proposals, 1)
	var transaction struct {
		testDraftTransaction
		CategoryID, DefaultCurrency string
		Shares                      []struct {
			UserID   string
			Amount   float64
			IsCustom bool
		}
	}
	f.call(t, http.MethodGet, "/api/transactions/"+applied.Proposals[0].AppliedTransactionID, f.ownerToken, nil, http.StatusOK, &transaction)
	require.Equal(t, category, transaction.CategoryID)
	require.Equal(t, "USD", transaction.DefaultCurrency)
	require.Equal(t, ptr.To(0.015), transaction.ExchangeRate)
	require.Equal(t, ptr.To(0.6788), transaction.DefaultCurrencyAmount)
	require.ElementsMatch(t, []struct{ Name string }{{"groceries"}, {"work"}}, transaction.Tags)
	shares := make(map[string]float64)
	for _, share := range transaction.Shares {
		require.True(t, share.IsCustom)
		shares[share.UserID] = share.Amount
	}
	require.Equal(t, map[string]float64{f.ownerID: 20.25, f.otherID: 25}, shares)
	source["screenshotId"] = "page-b"
	duplicate := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	found := bankRows(t, duplicate.Review).Rows[0]
	require.Equal(t, model.BankImportAlreadyAccounted, found.Status)
	require.False(t, *found.Selected)
	require.Equal(t, "same_bank_operation", found.Matches[0].Reason)
}

func TestBankDraftRejectedHistoryAndFinalActions(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	other := connectFinancialMCP(t, f, f.ownerID)
	rows := []map[string]any{{"accountId": f.shared, "description": "Private receipt",
		"currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -45}}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": rows})
	path := draftPath + "/" + link.PackageID
	var open, rejected testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &open)
	body := map[string]any{"version": open.Version}
	f.call(t, http.MethodPost, path+"/reject", f.ownerToken, body, http.StatusNotFound, nil)
	f.call(t, http.MethodPost, draftPath+"/invalid/reject", f.otherToken, body, http.StatusNotFound, nil)
	f.call(t, http.MethodPost, path+"/reject", f.mcp, body, http.StatusUnauthorized, nil)
	f.call(t, http.MethodPost, path+"/reject", f.otherToken, map[string]any{"version": 0}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPost, path+"/reject", f.otherToken, map[string]any{"version": 1, "unexpected": true}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPost, path+"/reject", f.otherToken, map[string]any{"version": open.Version + 1}, http.StatusConflict, nil)
	response := f.call(t, http.MethodPost, path+"/reject", f.otherToken, body, http.StatusOK, &rejected)
	require.Equal(t, "rejected", rejected.Status)
	require.Contains(t, response.Body.String(), "rejectedAt")
	require.NotContains(t, response.Body.String(), "bankRowsEditable")
	require.JSONEq(t, string(open.Diagnostics), string(rejected.Diagnostics))
	require.Equal(t, model.DraftSkipped, rejected.Proposals[0].Status)
	require.Zero(t, f.count(t))

	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{"view": "active"}).Drafts)
	history := callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{"view": "history"})
	require.Len(t, history.Drafts, 1)
	require.Equal(t, rejected.ID, history.Drafts[0].PackageID)
	require.Equal(t, "rejected", history.Drafts[0].Status)
	require.NotNil(t, history.Drafts[0].RejectedAt)
	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, other, listDraftsTool, map[string]any{"view": "history"}).Drafts)
	lookup := map[string]any{"packageId": rejected.ID}
	details := callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.Contains(t, string(details), `"status":"rejected"`)
	require.Contains(t, string(details), "Private receipt")
	rejectFinancialMCP(t, other, getDraftTool, lookup, "unavailable")
	rejectFinancialMCP(t, session, listDraftsTool, map[string]any{"view": "unknown"}, "view")

	var packages []testDraft
	f.call(t, http.MethodGet, draftPath, f.otherToken, nil, http.StatusOK, &packages)
	require.Empty(t, packages)
	f.call(t, http.MethodGet, draftPath+"?view=history", f.otherToken, nil, http.StatusOK, &packages)
	require.Len(t, packages, 1)
	require.Equal(t, rejected.ID, packages[0].ID)
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusNotFound, nil)
	assertFinalBankDraftActions(t, f, f.otherToken, open, rejected)
	rejectFinancialMCP(t, session, bankImportTool, map[string]any{"packageId": rejected.ID, "version": rejected.Version, "rows": rows}, "changed")
	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	details = callFinancialMCP[json.RawMessage](t, session, getDraftTool, lookup)
	require.Contains(t, string(details), `"status":"rejected"`)
	require.NotContains(t, string(details), "Private receipt")
}

func assertFinalBankDraftActions(t *testing.T, f draftTestFixture, token string, open, final testDraft) {
	t.Helper()
	path := draftPath + "/" + final.ID
	body := map[string]any{"version": final.Version}
	for _, action := range []string{"/reject", "/confirm", "/balance-preview"} {
		f.call(t, http.MethodPost, path+action, token, body, http.StatusConflict, nil)
	}
	for _, excluded := range []bool{false, true} {
		f.call(t, http.MethodPatch, path+"/bank-rows/1", token,
			map[string]any{"version": final.Version, "excluded": excluded}, http.StatusConflict, nil)
	}
	f.call(t, http.MethodPatch, path+"/bank-rows/1", token, map[string]any{"version": final.Version, "row": map[string]any{}}, http.StatusConflict, nil)
	f.call(t, http.MethodPatch, path+"/proposals/"+open.Proposals[0].ID, token,
		map[string]any{"version": final.Version, "excluded": true}, http.StatusConflict, nil)
}

func TestBankDraftConcurrentClosure(t *testing.T) {
	for _, competingAction := range []string{"confirm", "reject"} {
		t.Run(competingAction, func(t *testing.T) {
			f := newDraftTestFixture(t)
			session := connectFinancialMCP(t, f, f.ownerID)
			link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{{
				"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -45,
			}}})
			path := draftPath + "/" + link.PackageID
			body, err := json.Marshal(map[string]any{"version": link.Version})
			require.NoError(t, err)
			start, results := make(chan struct{}), make(chan int, 2)
			for _, action := range []string{"confirm", competingAction} {
				go func() {
					<-start
					results <- f.request(http.MethodPost, path+"/"+action, f.ownerToken, body).Code
				}()
			}
			close(start)
			codes := []int{<-results, <-results}
			var final testDraft
			f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &final)
			require.Equal(t, link.Version+1, final.Version)
			if competingAction == "confirm" {
				require.Equal(t, []int{http.StatusOK, http.StatusOK}, codes)
				require.Equal(t, "applied", final.Status)
			} else {
				require.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, codes)
			}
			if final.Status == "rejected" {
				require.Zero(t, f.count(t))
			} else {
				require.Equal(t, "applied", final.Status)
				require.Equal(t, 1, f.count(t))
			}
		})
	}
}

func TestBankDraftRechecksAccessAndRowMetadata(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	valid := map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -45}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{
		valid, {"accountId": f.shared, "currency": "RUB", "type": "expense", "signedAmount": -25},
	}})
	path := draftPath + "/" + link.PackageID
	valid["tags"] = []string{" "}
	var edited testDraft
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.otherToken, map[string]any{"version": link.Version, "row": valid}, http.StatusOK, &edited)
	invalid := bankRows(t, edited.Diagnostics).Rows[0]
	require.True(t, *invalid.Selected)
	require.Contains(t, invalid.Reasons, "invalid_proposal")
	require.Zero(t, invalid.ProposalPosition)
	version := map[string]any{"version": edited.Version}
	response := f.call(t, http.MethodPost, path+"/confirm", f.otherToken, version, http.StatusConflict, nil)
	require.JSONEq(t, `{"error":"selected proposals cannot be applied","conflicts":[{"position":1,"reason":"invalid_proposal"},{"position":2,"reason":"invalid_proposal"}]}`, response.Body.String())
	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	response = f.call(t, http.MethodPost, path+"/confirm", f.otherToken, version, http.StatusConflict, nil)
	require.JSONEq(t, `{"error":"selected proposals cannot be applied","conflicts":[{"position":1,"reason":"access_changed"},{"position":2,"reason":"access_changed"}]}`, response.Body.String())
	require.Zero(t, f.count(t))
	var open testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &open)
	require.Equal(t, "draft", open.Status)
	require.Equal(t, edited.Version, open.Version)
}

func TestBankDraftRechecksNewExactDuplicate(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "type": "expense", "signedAmount": -45,
		"bank": "Example", "bankOperationId": "shared-bank-operation"}
	args := map[string]any{"rows": []map[string]any{row}}
	incomplete := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	row["date"] = "2026-12-11"
	ready := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	require.True(t, *bankRows(t, ready.Review).Rows[0].Selected)
	path := draftPath + "/" + incomplete.PackageID
	delete(row, "bank")
	delete(row, "bankOperationId")
	var fixed testDraft
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.ownerToken, map[string]any{"version": incomplete.Version, "row": row}, http.StatusOK, &fixed)
	require.False(t, *bankRows(t, fixed.Diagnostics).Rows[0].Selected)
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.ownerToken, map[string]any{"version": fixed.Version, "excluded": false}, http.StatusOK, &fixed)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": fixed.Version}, http.StatusOK, nil)

	path = draftPath + "/" + ready.PackageID
	response := f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": ready.Version}, http.StatusConflict, nil)
	require.Contains(t, response.Body.String(), `"position":1`)
	require.Contains(t, response.Body.String(), `"reason":"bank_duplicate"`)
	require.Equal(t, 1, f.count(t))
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.ownerToken, map[string]any{"version": ready.Version, "excluded": false}, http.StatusOK, &fixed)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": fixed.Version}, http.StatusOK, nil)
	require.Equal(t, 2, f.count(t))
}

func TestBankDraftReadsLegacyPossibleDuplicateAndConfirmation(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	f.createTransaction(t, f.shared, 45)
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{{
		"accountId": f.shared, "currency": "RUB", "date": "2026-12-10", "type": "expense", "signedAmount": -45,
	}}})
	require.Equal(t, model.BankImportPossibleDuplicate, bankRows(t, link.Review).Rows[0].Status)
	_, err := f.pool.Exec(t.Context(), `UPDATE transaction_draft_packages
		SET proposals = '[]', diagnostics = jsonb_set(diagnostics, '{rows,0}', (diagnostics#>'{rows,0}') - 'selected' - 'proposalPosition')
		WHERE id = $1`, link.PackageID)
	require.NoError(t, err)
	path := draftPath + "/" + link.PackageID
	var open, applied testDraft
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &open)
	require.True(t, *bankRows(t, open.Diagnostics).Rows[0].Selected)
	f.call(t, http.MethodPost, path+"/balance-preview", f.ownerToken, map[string]any{"version": open.Version}, http.StatusOK, nil)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": open.Version}, http.StatusOK, &applied)
	require.Len(t, applied.Proposals, 1)
	_, err = f.pool.Exec(t.Context(), "UPDATE transaction_draft_packages SET bank_import_state = bank_import_state - 'Confirmation' WHERE id = $1", applied.ID)
	require.NoError(t, err)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(applied, 0), http.StatusOK, nil)
	require.Equal(t, 2, f.count(t))
}
