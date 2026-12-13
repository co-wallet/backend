package main

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestMCPMixedTransactionBatch(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	duplicate := f.createTransaction(t, f.shared, 5)
	session := connectFinancialMCP(t, f, f.ownerID)
	operations := []any{
		map[string]any{"create": map[string]any{"accountId": f.shared, "amount": 7, "currency": "RUB", "type": "expense", "date": "2026-12-10"}},
		map[string]any{"transactionId": saved.ID, "update": map[string]any{"amount": 20, "defaultCurrency": "RUB", "defaultCurrencyAmount": 20, "description": "Changed", "tags": []string{"New tag"}}},
		map[string]any{"transactionId": duplicate.ID, "delete": true},
	}
	args := map[string]any{"requestKey": "mixed-request", "operations": operations}
	draft := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", args)
	retry := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", args)
	require.Equal(t, draft, retry)
	require.Equal(t, 2, f.count(t))
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+draft.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Len(t, review.Proposals, 3)
	f.call(t, http.MethodPost, draftPath+"/"+draft.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0, 1, 2), http.StatusOK, nil)
	require.Equal(t, 2, f.count(t))
	retry = callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", args)
	require.Equal(t, draft.PackageID, retry.PackageID)
	require.Greater(t, retry.Version, draft.Version)
	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, nil).Drafts)
	f.call(t, http.MethodGet, "/api/transactions/"+duplicate.ID, f.ownerToken, nil, http.StatusNotFound, nil)
}

func TestMixedTransactionBatchRollback(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	duplicate := f.createTransaction(t, f.shared, 5)
	draft := f.createPackage(t, f.ownerToken, map[string]any{"create": draftNewTransaction(f.shared, 7)}, map[string]any{"transactionId": saved.ID, "update": map[string]any{"amount": 20}}, map[string]any{"transactionId": duplicate.ID, "delete": true})
	_, err := f.pool.Exec(t.Context(), `ALTER TABLE transactions ADD CONSTRAINT batch_test_amount CHECK(amount<>20)`)
	require.NoError(t, err)
	f.call(t, http.MethodPost, draftPath+"/"+draft.ID+"/confirm", f.ownerToken, confirmDraftBody(draft, 0, 1, 2), http.StatusInternalServerError, nil)
	require.Equal(t, 2, f.count(t))
	var current testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions/"+saved.ID, f.ownerToken, nil, http.StatusOK, &current)
	require.Equal(t, 10.0, current.Amount)
	f.call(t, http.MethodGet, "/api/transactions/"+duplicate.ID, f.ownerToken, nil, http.StatusOK, nil)
}

func TestMCPBatchEditMergesChangesAndClearsFields(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	f.call(t, http.MethodPatch, "/api/transactions/"+saved.ID, f.ownerToken, map[string]any{"description": "Remove me", "tags": []string{"Old"}}, http.StatusOK, nil)
	session := connectFinancialMCP(t, f, f.ownerID)
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "merge-fields", "operations": []any{map[string]any{"transactionId": saved.ID, "update": map[string]any{"amount": 20, "defaultCurrency": "RUB", "defaultCurrencyAmount": 300}}}})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	edited := callFinancialMCP[mcpDraftLink](t, session, "edit_transaction_batch", map[string]any{"packageId": batch.PackageID, "version": batch.Version, "edits": []any{map[string]any{"proposalId": review.Proposals[0].ID, "update": map[string]any{"clearFields": []string{"tags", "description", "defaultCurrencyAmount"}}}}})
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Equal(t, 20.0, review.Proposals[0].After.Amount)
	require.Nil(t, review.Proposals[0].After.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, draftPath+"/"+batch.PackageID+"/confirm", f.ownerToken, map[string]any{"version": edited.Version, "proposalIds": []string{review.Proposals[0].ID}}, http.StatusOK, nil)
	var result struct {
		Amount                float64
		Description           *string
		Tags                  []any
		DefaultCurrencyAmount *float64
	}
	f.call(t, http.MethodGet, "/api/transactions/"+saved.ID, f.ownerToken, nil, http.StatusOK, &result)
	require.Equal(t, 20.0, result.Amount)
	require.Nil(t, result.Description)
	require.Empty(t, result.Tags)
	require.Nil(t, result.DefaultCurrencyAmount)
}

func TestMCPBatchEditRestoresClearedFieldsIndependently(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	f.call(t, http.MethodPatch, "/api/transactions/"+saved.ID, f.ownerToken, map[string]any{"description": "Original", "defaultCurrency": "RUB", "defaultCurrencyAmount": 123}, http.StatusOK, nil)
	session := connectFinancialMCP(t, f, f.ownerID)
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "independent-clears", "operations": []any{map[string]any{"transactionId": saved.ID, "update": map[string]any{"clearFields": []string{"description", "defaultCurrency"}}}}})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	edit := func(update map[string]any) {
		t.Helper()
		batch = callFinancialMCP[mcpDraftLink](t, session, "edit_transaction_batch", map[string]any{"packageId": batch.PackageID, "version": batch.Version, "edits": []any{map[string]any{"proposalId": review.Proposals[0].ID, "update": update}}})
		f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	}
	edit(map[string]any{"description": "New"})
	require.Equal(t, "New", *review.Proposals[0].After.Description)
	require.Nil(t, review.Proposals[0].After.DefaultCurrencyAmount)
	edit(map[string]any{"clearFields": []string{}})
	require.Equal(t, 123.0, *review.Proposals[0].After.DefaultCurrencyAmount)
	edit(map[string]any{"clearFields": []string{"description"}})
	require.Nil(t, review.Proposals[0].After.Description)
	edit(map[string]any{"defaultCurrencyAmount": 40})
	require.Nil(t, review.Proposals[0].After.Description)
	require.Equal(t, 40.0, *review.Proposals[0].After.DefaultCurrencyAmount)
	edit(map[string]any{"description": "Final"})
	require.Equal(t, "Final", *review.Proposals[0].After.Description)
	f.call(t, http.MethodPost, draftPath+"/"+batch.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0), http.StatusOK, nil)
}
