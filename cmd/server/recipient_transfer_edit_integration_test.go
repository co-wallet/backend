package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRecipientEditsTransfer(t *testing.T) {
	f := newDraftTestFixture(t)
	source := externalTransferAccount(t, f, "RUB")
	_, err := f.pool.Exec(t.Context(), `UPDATE accounts SET accept_transfers=true WHERE id=$1`, f.personal)
	require.NoError(t, err)
	var tx struct{ ID string }
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, map[string]any{
		"accountId": source, "toAccountId": f.personal, "type": "transfer", "currency": "RUB", "amount": 100, "toAmount": 100, "date": "2026-12-10T00:00:00Z", "tags": []string{"Private source tag"},
	}, http.StatusCreated, &tx)
	path := "/api/transactions/" + tx.ID
	var edited struct {
		Amount   float64
		ReadOnly bool
		Tags     []any
		Shares   []any
	}
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"amount": 120, "description": "Corrected by recipient", "date": "2026-12-11T00:00:00Z", "toAccountId": f.shared}, http.StatusOK, &edited)
	require.Equal(t, 120.0, edited.Amount)
	var description, date string
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT description,date::text FROM transactions WHERE id=$1`, tx.ID).Scan(&description, &date))
	require.Equal(t, "Corrected by recipient", description)
	require.Equal(t, "2026-12-11", date)
	require.True(t, edited.ReadOnly)
	require.Empty(t, edited.Tags)
	require.Empty(t, edited.Shares)
	var original struct {
		Tags   []any
		Shares []struct{ Amount float64 }
	}
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &original)
	require.Len(t, original.Tags, 1)
	require.Len(t, original.Shares, 1)
	require.Equal(t, 120.0, original.Shares[0].Amount)
	var cleared struct {
		Description *string
		ToAmount    *float64
	}
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"clearFields": []string{"description", "toAmount"}}, http.StatusOK, &cleared)
	require.Nil(t, cleared.Description)
	require.Nil(t, cleared.ToAmount)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"clearFields": []string{"tags"}}, http.StatusForbidden, nil)
	f.call(t, http.MethodPatch, path, f.otherToken, map[string]any{"clearFields": []string{"toAccountId"}}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"tags": []string{"No"}}, http.StatusForbidden, nil)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"accountId": f.personal}, http.StatusForbidden, nil)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"toAccountId": source}, http.StatusForbidden, nil)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"amount": 0}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"toAmount": 0}, http.StatusBadRequest, nil)
	session := connectFinancialMCP(t, f, f.ownerID)
	draft := callFinancialMCP[mcpDraftLink](t, session, transactionEditTool, map[string]any{"transactionId": tx.ID, "description": "Edited through MCP"})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+draft.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Empty(t, review.Proposals[0].Before.Tags)
	require.Empty(t, review.Proposals[0].After.Tags)
	f.call(t, http.MethodPost, draftPath+"/"+draft.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0), http.StatusOK, nil)
	f.call(t, http.MethodDelete, path, f.ownerToken, nil, http.StatusNoContent, nil)
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusNotFound, nil)
}

func TestRecipientEditsTransferCurrencies(t *testing.T) {
	f := newDraftTestFixture(t)
	source := externalTransferAccount(t, f, "EUR")
	var tx struct{ ID string }
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, map[string]any{"accountId": source, "toAccountId": f.personal, "type": "transfer", "currency": "EUR", "amount": 10, "toAmount": 1000, "date": "2026-12-10T00:00:00Z"}, http.StatusCreated, &tx)
	var destination string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,initial_balance_date) VALUES($1,'USD','personal','USD','2026-01-01') RETURNING id`, f.ownerID).Scan(&destination))
	_, err := f.pool.Exec(t.Context(), `INSERT INTO account_members(account_id,user_id,default_share) VALUES($1,$2,1)`, destination, f.ownerID)
	require.NoError(t, err)
	path := "/api/transactions/" + tx.ID
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"toAccountId": destination}, http.StatusBadRequest, nil)
	var edited struct {
		ToCurrency string
		ToAmount   float64
	}
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"toAccountId": destination, "toAmount": 12}, http.StatusOK, &edited)
	require.Equal(t, "USD", edited.ToCurrency)
	require.Equal(t, 12.0, edited.ToAmount)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"amount": 11}, http.StatusOK, &edited)
	require.Equal(t, 12.0, edited.ToAmount)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"amount": 0.5, "toAmount": 0.7}, http.StatusOK, &edited)
	require.Equal(t, 0.7, edited.ToAmount)
	var second string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,initial_balance_date) VALUES($1,'USD2','personal','USD','2026-01-01') RETURNING id`, f.ownerID).Scan(&second))
	_, err = f.pool.Exec(t.Context(), `INSERT INTO account_members(account_id,user_id,default_share) VALUES($1,$2,1)`, second, f.ownerID)
	require.NoError(t, err)
	f.call(t, http.MethodPatch, path, f.ownerToken, map[string]any{"toAccountId": second}, http.StatusOK, &edited)
	require.Equal(t, 0.7, edited.ToAmount)
}
