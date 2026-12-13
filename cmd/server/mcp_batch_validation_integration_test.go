package main

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMCPBatchValidationAndEditingLifecycle(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	session := connectFinancialMCP(t, f, f.ownerID)
	for _, operation := range []any{
		map[string]any{"create": map[string]any{"amount": 1}},
		map[string]any{"create": map[string]any{"accountId": f.shared, "type": "expense", "amount": 1, "currency": "RUB", "date": "2026-12-10", "clearFields": []string{"tags"}}},
		map[string]any{"transactionId": saved.ID},
		map[string]any{"transactionId": saved.ID, "delete": true, "update": map[string]any{"amount": 20}},
		map[string]any{"transactionId": saved.ID, "update": map[string]any{}},
		map[string]any{"transactionId": saved.ID, "delete": true, "expectedRevision": 0},
		map[string]any{"transactionId": saved.ID, "update": map[string]any{"clearFields": []string{"amount"}}},
		map[string]any{"transactionId": saved.ID, "create": draftNewTransaction(f.shared, 5)},
		map[string]any{"transactionId": saved.ID, "update": map[string]any{"defaultCurrency": "ZZZ"}},
	} {
		rejectFinancialMCP(t, session, "prepare_transaction_batch", map[string]any{"requestKey": uuid.NewString(), "operations": []any{operation}}, "")
	}
	args := map[string]any{"requestKey": "editing-lifecycle", "operations": []any{
		map[string]any{"transactionId": saved.ID, "update": map[string]any{"clearFields": []string{"description", "defaultCurrency"}}},
		map[string]any{"create": draftNewTransaction(f.shared, 5), "excluded": true},
	}}
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", args)
	args["operations"] = []any{map[string]any{"transactionId": saved.ID, "delete": true}}
	rejectFinancialMCP(t, session, "prepare_transaction_batch", args, "")
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.EqualValues(t, "excluded", review.Proposals[1].Status)
	for _, edit := range []any{
		map[string]any{"proposalId": review.Proposals[0].ID},
		map[string]any{"proposalId": uuid.NewString(), "excluded": true},
		map[string]any{"proposalId": review.Proposals[0].ID, "create": draftNewTransaction(f.shared, 3)},
		map[string]any{"proposalId": review.Proposals[0].ID, "update": map[string]any{"amount": -1}},
	} {
		rejectFinancialMCP(t, session, "edit_transaction_batch", map[string]any{"packageId": batch.PackageID, "version": batch.Version, "edits": []any{edit}}, "")
	}
	batch = callFinancialMCP[mcpDraftLink](t, session, "edit_transaction_batch", map[string]any{"packageId": batch.PackageID, "version": batch.Version, "edits": []any{
		map[string]any{"proposalId": review.Proposals[0].ID, "update": map[string]any{"description": "Restored", "defaultCurrencyAmount": 40}},
		map[string]any{"proposalId": review.Proposals[1].ID, "create": draftNewTransaction(f.shared, 7), "excluded": true},
	}})
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Equal(t, "Restored", *review.Proposals[0].After.Description)
	require.Equal(t, 40.0, *review.Proposals[0].After.DefaultCurrencyAmount)
	require.EqualValues(t, "excluded", review.Proposals[1].Status)
	batch = callFinancialMCP[mcpDraftLink](t, session, "edit_transaction_batch", map[string]any{"packageId": batch.PackageID, "version": batch.Version, "edits": []any{
		map[string]any{"proposalId": review.Proposals[1].ID, "excluded": false},
	}})
	f.call(t, http.MethodPost, draftPath+"/"+batch.PackageID+"/reject", f.ownerToken, map[string]any{"version": batch.Version}, http.StatusOK, nil)
	rejectFinancialMCP(t, session, "edit_transaction_batch", map[string]any{"packageId": batch.PackageID, "version": batch.Version, "edits": []any{map[string]any{"proposalId": review.Proposals[0].ID, "excluded": true}}}, "")
	require.Equal(t, 1, f.count(t))
}

func TestMixedDeleteRejectsStaleTargetAndRevokedAccess(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	draft := f.createPackage(t, f.otherToken, map[string]any{"transactionId": saved.ID, "delete": true}, map[string]any{"create": draftNewTransaction(f.shared, 7)})
	f.call(t, http.MethodPatch, "/api/transactions/"+saved.ID, f.ownerToken, map[string]any{"amount": 12}, http.StatusOK, nil)
	f.call(t, http.MethodPost, draftPath+"/"+draft.ID+"/confirm", f.otherToken, confirmDraftBody(draft, 0, 1), http.StatusConflict, nil)
	require.Equal(t, 1, f.count(t))
	fresh := f.createPackage(t, f.otherToken, map[string]any{"transactionId": saved.ID, "delete": true})
	_, err := f.pool.Exec(t.Context(), `DELETE FROM account_members WHERE account_id=$1 AND user_id=$2`, f.shared, f.otherID)
	require.NoError(t, err)
	f.call(t, http.MethodPost, draftPath+"/"+fresh.ID+"/balance-preview", f.otherToken, confirmDraftBody(fresh, 0), http.StatusConflict, nil)
	f.call(t, http.MethodPost, draftPath+"/"+fresh.ID+"/confirm", f.otherToken, confirmDraftBody(fresh, 0), http.StatusConflict, nil)
	require.Equal(t, 1, f.count(t))
}

func TestMixedTransferDraftRedactsSourceAfterMembershipLoss(t *testing.T) {
	f := newDraftTestFixture(t)
	destination := externalTransferAccount(t, f, "RUB")
	var saved struct{ ID string }
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, map[string]any{"accountId": f.shared, "toAccountId": destination, "type": "transfer", "currency": "RUB", "amount": 10, "date": "2026-12-10T00:00:00Z", "tags": []string{"Source private"}}, http.StatusCreated, &saved)
	session := connectFinancialMCP(t, f, f.otherID)
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "recipient-delete", "operations": []any{map[string]any{"transactionId": saved.ID, "delete": true}}})
	_, err := f.pool.Exec(t.Context(), `DELETE FROM account_members WHERE account_id=$1 AND user_id=$2`, f.shared, f.otherID)
	require.NoError(t, err)
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.otherToken, nil, http.StatusOK, &review)
	require.NotNil(t, review.Proposals[0].Before)
	require.Empty(t, review.Proposals[0].Before.Tags)
	require.Empty(t, review.Proposals[0].Before.Shares)
	f.call(t, http.MethodPost, draftPath+"/"+batch.PackageID+"/confirm", f.otherToken, confirmDraftBody(review, 0), http.StatusOK, nil)
	require.Zero(t, f.count(t))
}
