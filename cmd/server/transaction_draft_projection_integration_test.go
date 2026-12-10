package main

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

type testBalanceProjection struct {
	AccountID   string
	AccountName string
	Currency    string
	Current     string
	Change      string
	Projected   string
}

func TestTransactionDraftProjectsSelectedBalances(t *testing.T) {
	f := newDraftTestFixture(t)
	_, err := f.pool.Exec(t.Context(), "UPDATE accounts SET initial_balance = 10000 WHERE id IN ($1, $2)", f.shared, f.personal)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), "UPDATE accounts SET currency = 'AMD' WHERE id = $1", f.personal)
	require.NoError(t, err)
	existing := f.createTransaction(t, f.shared, 1000)
	transfer := draftNewTransaction(f.shared, 1200)
	transfer["type"], transfer["toAccountId"], transfer["toAmount"] = "transfer", f.personal, 5000
	income := draftNewTransaction(f.shared, 250.1234)
	income["type"] = "income"
	backdated := draftNewTransaction(f.shared, 300)
	backdated["date"] = "2025-12-31T23:30:00-05:00"
	draft := f.createPackage(t, f.ownerToken,
		map[string]any{"transactionId": existing.ID, "update": map[string]any{"amount": 1200}},
		map[string]any{"create": transfer},
		map[string]any{"create": income},
		map[string]any{"create": backdated},
		map[string]any{"create": draftNewTransaction(f.shared, 70)})
	path := draftPath + "/" + draft.ID
	before, err := f.accounts.ListBalancesByUser(t.Context(), f.ownerID, "RUB")
	require.NoError(t, err)

	var subset, all []testBalanceProjection
	f.call(t, "POST", path+"/balance-preview", f.otherToken, confirmDraftBody(draft, 0), http.StatusNotFound, nil)
	f.call(t, "POST", path+"/balance-preview", f.mcp, confirmDraftBody(draft, 0), http.StatusUnauthorized, nil)
	f.call(t, "POST", path+"/balance-preview", f.ownerToken, confirmDraftBody(draft, 0), http.StatusOK, &subset)
	require.Equal(t, []testBalanceProjection{{f.shared, "Shared", "RUB", "9000.0000", "-200.0000", "8800.0000"}}, subset)
	w := f.call(t, "POST", path+"/balance-preview", f.ownerToken, confirmDraftBody(draft, 0, 1, 2, 3), http.StatusOK, &all)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.ElementsMatch(t, []testBalanceProjection{
		{f.shared, "Shared", "RUB", "9000.0000", "-1149.8766", "7850.1234"},
		{f.personal, "Private", "AMD", "10000.0000", "5000.0000", "15000.0000"},
	}, all)
	require.Equal(t, 1, f.count(t))
	unchanged, err := f.accounts.ListBalancesByUser(t.Context(), f.ownerID, "RUB")
	require.NoError(t, err)
	require.Equal(t, before, unchanged)

	f.call(t, "POST", path+"/confirm", f.ownerToken, confirmDraftBody(draft, 0, 1, 2, 3), http.StatusOK, nil)
	actual, err := f.accounts.ListBalancesByUser(t.Context(), f.ownerID, "RUB")
	require.NoError(t, err)
	for _, row := range all {
		projected, err := strconv.ParseFloat(row.Projected, 64)
		require.NoError(t, err)
		require.Equal(t, projected, actual[row.AccountID].TotalNative)
	}
	require.Equal(t, 4, f.count(t))
}

func TestTransactionDraftBalancePreviewConflicts(t *testing.T) {
	f := newDraftTestFixture(t)
	tx := f.createTransaction(t, f.shared, 10)
	draft := f.createPackage(t, f.otherToken, map[string]any{"transactionId": tx.ID, "update": map[string]any{"amount": 20}})
	path := draftPath + "/" + draft.ID + "/balance-preview"
	f.call(t, "PATCH", "/api/transactions/"+tx.ID, f.ownerToken, map[string]any{"amount": 15}, http.StatusOK, nil)
	w := f.call(t, "POST", path, f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, w.Body.String(), draft.Proposals[0].ID)
	require.Contains(t, w.Body.String(), "stale_transaction")
	_, err := f.pool.Exec(t.Context(), "DELETE FROM account_members WHERE account_id = $1 AND user_id = $2", f.shared, f.otherID)
	require.NoError(t, err)
	w = f.call(t, "POST", path, f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, w.Body.String(), "access_changed")
	require.Equal(t, 1, f.count(t))
}
