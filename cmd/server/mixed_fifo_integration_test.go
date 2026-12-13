package main

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestMixedDraftFIFOUsesProposedEuroAmountsAndOpeningRate(t *testing.T) {
	f := newDraftTestFixture(t)
	_, err := f.pool.Exec(t.Context(), `UPDATE users SET default_currency='RUB' WHERE id=$1`, f.ownerID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `UPDATE accounts SET initial_balance=1000 WHERE id=$1`, f.shared)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `UPDATE accounts SET currency='EUR',initial_balance=10 WHERE id=$1`, f.personal)
	require.NoError(t, err)
	var transfer, expense struct{ ID string }
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, map[string]any{"accountId": f.shared, "toAccountId": f.personal, "type": "transfer", "currency": "RUB", "amount": 100, "toAmount": 10, "date": "2026-12-01T00:00:00Z"}, http.StatusCreated, &transfer)
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, map[string]any{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 2, "defaultCurrency": "RUB", "defaultCurrencyAmount": 999, "date": "2026-12-02T00:00:00Z"}, http.StatusCreated, &expense)
	session := connectFinancialMCP(t, f, f.ownerID)
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "fifo-scenario", "operations": []any{
		map[string]any{"transactionId": transfer.ID, "update": map[string]any{"toAmount": 20}},
		map[string]any{"transactionId": expense.ID, "update": map[string]any{"amount": 14}},
	}})
	costArgs := map[string]any{"packageId": batch.PackageID, "version": batch.Version, "dateFrom": "2026-12-02", "dateTo": "2026-12-02", "accountIds": []string{f.personal}, "openingRates": []any{map[string]any{"accountId": f.personal, "baseCurrency": "RUB", "rate": 7}}}
	cost := callFinancialMCP[mcpDraftLink](t, session, prepareTool, costArgs)
	retry := callFinancialMCP[mcpDraftLink](t, session, prepareTool, costArgs)
	require.Equal(t, cost, retry)
	costArgs["openingRates"] = []any{map[string]any{"accountId": f.personal, "baseCurrency": "RUB", "rate": 8}}
	rejectFinancialMCP(t, session, prepareTool, costArgs, "")
	require.Equal(t, batch.PackageID, cost.PackageID)
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+cost.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Len(t, review.Proposals, 3)
	require.Equal(t, 14.0, review.Proposals[2].After.Amount)
	require.NotNil(t, review.Proposals[2].After.DefaultCurrencyAmount)
	require.Equal(t, 90.0, *review.Proposals[2].After.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/refresh-expense-cost", f.ownerToken, map[string]any{"version": review.Version, "proposalIds": []string{review.Proposals[1].ID}}, http.StatusOK, &review)
	require.Equal(t, 110.0, *review.Proposals[2].After.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/refresh-expense-cost", f.ownerToken, map[string]any{"version": review.Version, "proposalIds": []string{review.Proposals[0].ID, review.Proposals[1].ID}}, http.StatusOK, &review)
	require.Equal(t, 90.0, *review.Proposals[2].After.DefaultCurrencyAmount)
	var stored struct{ Amount, ToAmount float64 }
	f.call(t, http.MethodGet, "/api/transactions/"+transfer.ID, f.ownerToken, nil, http.StatusOK, &stored)
	require.Equal(t, 10.0, stored.ToAmount)
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 1, 2), http.StatusConflict, nil)
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0, 1, 2), http.StatusOK, nil)
	var saved struct{ Amount, DefaultCurrencyAmount float64 }
	f.call(t, http.MethodGet, "/api/transactions/"+expense.ID, f.ownerToken, nil, http.StatusOK, &saved)
	require.Equal(t, 14.0, saved.Amount)
	require.Equal(t, 90.0, saved.DefaultCurrencyAmount)
}

func TestMixedFIFORejectsNewUnpricedHistoryButAllowsManualSelection(t *testing.T) {
	f := newDraftTestFixture(t)
	_, err := f.pool.Exec(t.Context(), `UPDATE users SET default_currency='RUB' WHERE id=$1`, f.ownerID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `UPDATE accounts SET currency='EUR',initial_balance=10 WHERE id=$1`, f.personal)
	require.NoError(t, err)
	var expense struct{ ID string }
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, map[string]any{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 5, "date": "2026-12-04T00:00:00Z"}, http.StatusCreated, &expense)
	session := connectFinancialMCP(t, f, f.ownerID)
	batch := callFinancialMCP[mcpDraftLink](t, session, "prepare_transaction_batch", map[string]any{"requestKey": "unpriced-history", "operations": []any{map[string]any{"create": map[string]any{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 1, "date": "2026-12-05"}}}})
	cost := callFinancialMCP[mcpDraftLink](t, session, prepareTool, map[string]any{"packageId": batch.PackageID, "version": batch.Version, "expenseIds": []string{expense.ID}, "openingRates": []any{map[string]any{"accountId": f.personal, "baseCurrency": "RUB", "rate": 7}}})
	var review testDraft
	f.call(t, http.MethodGet, draftPath+"/"+cost.PackageID, f.ownerToken, nil, http.StatusOK, &review)
	require.Equal(t, 35.0, *review.Proposals[1].After.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, map[string]any{"accountId": f.personal, "type": "expense", "currency": "EUR", "amount": 20, "date": "2026-12-02T00:00:00Z"}, http.StatusCreated, nil)
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0, 1), http.StatusConflict, nil)
	require.Equal(t, 2, f.count(t))
	f.call(t, http.MethodPost, draftPath+"/"+cost.PackageID+"/confirm", f.ownerToken, confirmDraftBody(review, 0), http.StatusOK, nil)
	require.Equal(t, 3, f.count(t))
}
