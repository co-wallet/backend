package main

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestMixedFIFOIncludesNewAndDeletedTransactions(t *testing.T) {
	f := newDraftTestFixture(t)
	_, err := f.pool.Exec(t.Context(), `UPDATE users SET default_currency='RUB' WHERE id=$1`, f.ownerID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `UPDATE accounts SET currency='EUR',initial_balance=10 WHERE id=$1`, f.personal)
	require.NoError(t, err)
	var duplicate, expense struct{ ID string }
	for i, row := range []map[string]any{
		{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 5, "date": "2026-12-01T00:00:00Z", "defaultCurrency": "RUB", "defaultCurrencyAmount": 35},
		{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 4, "date": "2026-12-03T00:00:00Z", "defaultCurrency": "RUB", "defaultCurrencyAmount": 28},
	} {
		if i == 0 {
			f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, row, http.StatusCreated, &duplicate)
		} else {
			f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, row, http.StatusCreated, &expense)
		}
	}
	session := connectFinancialMCP(t, f, f.ownerID)
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "fifo-new-delete", "operations": []any{
		map[string]any{"create": map[string]any{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 3, "date": "2026-12-04"}},
		map[string]any{"transactionId": duplicate.ID, "delete": true},
	}})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	newID := review.Proposals[0].After.ID
	require.NotEmpty(t, newID)
	cost := callFinancialMCP[mcpDraftLink](t, session, prepareTool, map[string]any{"packageId": batch.PackageID, "version": batch.Version, "expenseIds": []string{expense.ID, newID, duplicate.ID}, "openingRates": []any{map[string]any{"accountId": f.personal, "baseCurrency": "RUB", "rate": 7}}})
	f.call(t, http.MethodGet, draftPath+"/"+cost.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Len(t, review.Proposals, 4)
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0, 2, 3), http.StatusConflict, nil)
	require.Equal(t, 2, f.count(t))
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0, 1, 2, 3), http.StatusOK, nil)
	require.Equal(t, 2, f.count(t))
	var saved struct{ Amount, DefaultCurrencyAmount float64 }
	f.call(t, http.MethodGet, "/api/transactions/"+newID, f.ownerToken, nil, http.StatusOK, &saved)
	require.Equal(t, 3.0, saved.Amount)
	require.Equal(t, 21.0, saved.DefaultCurrencyAmount)
	f.call(t, http.MethodGet, "/api/transactions/"+duplicate.ID, f.ownerToken, nil, http.StatusNotFound, nil)
}
