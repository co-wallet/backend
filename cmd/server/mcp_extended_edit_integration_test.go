package main

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestMCPExtendedEditFillsReportingCurrency(t *testing.T) {
	f := newDraftTestFixture(t)
	_, err := f.pool.Exec(t.Context(), `UPDATE users SET default_currency='RUB' WHERE id=$1`, f.ownerID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `UPDATE accounts SET currency='EUR' WHERE id=$1`, f.personal)
	require.NoError(t, err)
	var saved struct{ ID string }
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, map[string]any{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 2, "date": "2026-12-10T00:00:00Z"}, http.StatusCreated, &saved)
	_, err = f.pool.Exec(t.Context(), `UPDATE transactions SET default_currency=NULL,default_currency_amount=NULL WHERE id=$1`, saved.ID)
	require.NoError(t, err)
	session := connectFinancialMCP(t, f, f.ownerID)
	draft := callFinancialMCP[mcpDraftLink](t, session, transactionEditTool, map[string]any{"transactionId": saved.ID, "amount": 5, "defaultCurrencyAmount": 250})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+draft.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Equal(t, 250.0, *review.Proposals[0].After.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, draftPath+"/"+draft.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0), http.StatusOK, nil)
	var result struct {
		Currency, DefaultCurrency     string
		Amount, DefaultCurrencyAmount float64
	}
	f.call(t, http.MethodGet, "/api/transactions/"+saved.ID, f.ownerToken, nil, http.StatusOK, &result)
	require.Equal(t, "EUR", result.Currency)
	require.Equal(t, "RUB", result.DefaultCurrency)
	require.Equal(t, 250.0, result.DefaultCurrencyAmount)
}

func TestMixedTransactionUpdatesCategorySharesAndClearsMetadata(t *testing.T) {
	f := newDraftTestFixture(t)
	saved := f.createTransaction(t, f.shared, 10)
	var categoryID string
	require.NoError(t, f.pool.QueryRow(t.Context(), "INSERT INTO categories(user_id,name,type) VALUES($1,'Review category','expense') RETURNING id", f.ownerID).Scan(&categoryID))
	session := connectFinancialMCP(t, f, f.ownerID)
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "all-business-fields", "operations": []any{
		map[string]any{"transactionId": saved.ID, "update": map[string]any{"categoryId": categoryID, "exchangeRate": 0.5, "defaultCurrency": "RUB", "defaultCurrencyAmount": 20, "shares": []any{map[string]any{"userId": f.ownerID, "amount": 8}, map[string]any{"userId": f.otherID, "amount": 2}}}},
	}})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+batch.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	f.call(t, http.MethodPost, draftPath+"/"+batch.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0), http.StatusOK, nil)
	clear := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "clear-business-fields", "operations": []any{
		map[string]any{"transactionId": saved.ID, "update": map[string]any{"clearFields": []string{"categoryId", "exchangeRate", "defaultCurrency", "shares"}}},
	}})
	f.call(t, http.MethodGet, draftPath+"/"+clear.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	f.call(t, http.MethodPost, draftPath+"/"+clear.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0), http.StatusOK, nil)
	var result struct {
		CategoryID, DefaultCurrency         *string
		ExchangeRate, DefaultCurrencyAmount *float64
		Shares                              []struct {
			Amount   float64
			IsCustom bool
		}
	}
	f.call(t, http.MethodGet, "/api/transactions/"+saved.ID, f.ownerToken, nil, http.StatusOK, &result)
	require.Nil(t, result.CategoryID)
	require.Nil(t, result.DefaultCurrency)
	require.Nil(t, result.DefaultCurrencyAmount)
	require.Nil(t, result.ExchangeRate)
	require.Len(t, result.Shares, 2)
	for _, share := range result.Shares {
		require.Equal(t, 5.0, share.Amount)
		require.False(t, share.IsCustom)
	}
}
