package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMixedTransactionDraft(t *testing.T) {
	f := newDraftTestFixture(t)
	expense := f.createTransaction(t, f.shared, 10)
	duplicate := f.createTransaction(t, f.shared, 5)
	_, err := f.pool.Exec(t.Context(), `UPDATE accounts SET currency='EUR' WHERE id=$1`, f.personal)
	require.NoError(t, err)
	var transfer testDraftTransaction
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, map[string]any{"accountId": f.shared, "toAccountId": f.personal, "amount": 100, "toAmount": 2, "type": "transfer", "currency": "RUB", "date": "2026-12-10T00:00:00Z"}, http.StatusCreated, &transfer)
	var draft testDraft
	f.call(t, http.MethodPost, draftPath, f.ownerToken, map[string]any{"source": "transaction_batch", "proposals": []any{
		map[string]any{"create": draftNewTransaction(f.shared, 7)},
		map[string]any{"transactionId": expense.ID, "update": map[string]any{"type": "income", "amount": 20, "defaultCurrency": "RUB", "defaultCurrencyAmount": 20, "description": "Updated"}},
		map[string]any{"transactionId": transfer.ID, "update": map[string]any{"amount": 110, "toAmount": 3, "defaultCurrency": "RUB", "defaultCurrencyAmount": 110}},
		map[string]any{"transactionId": duplicate.ID, "delete": true},
	}}, http.StatusCreated, &draft)
	require.Equal(t, 3, f.count(t))
	require.Equal(t, "delete", draft.Proposals[3].Kind)
	require.NotNil(t, draft.Proposals[3].Before)
	require.Nil(t, draft.Proposals[3].After)
	var projected []testBalanceProjection
	f.call(t, http.MethodPost, draftPath+"/"+draft.ID+"/balance-preview", f.ownerToken, confirmDraftBody(draft, 0, 1, 2, 3), http.StatusOK, &projected)
	require.Len(t, projected, 2)
	var applied testDraft
	f.call(t, http.MethodPost, draftPath+"/"+draft.ID+"/confirm", f.ownerToken, confirmDraftBody(draft, 0, 1, 2, 3), http.StatusOK, &applied)
	require.Equal(t, 3, f.count(t))
	f.call(t, http.MethodGet, "/api/transactions/"+duplicate.ID, f.ownerToken, nil, http.StatusNotFound, nil)
	var saved struct{ Amount, ToAmount, DefaultCurrencyAmount float64 }
	f.call(t, http.MethodGet, "/api/transactions/"+transfer.ID, f.ownerToken, nil, http.StatusOK, &saved)
	require.Equal(t, 110.0, saved.Amount)
	require.Equal(t, 3.0, saved.ToAmount)
	require.Equal(t, 110.0, saved.DefaultCurrencyAmount)
	var changed struct{ Type string }
	f.call(t, http.MethodGet, "/api/transactions/"+expense.ID, f.ownerToken, nil, http.StatusOK, &changed)
	require.Equal(t, "income", changed.Type)
	f.call(t, http.MethodPost, draftPath+"/"+draft.ID+"/confirm", f.ownerToken, confirmDraftBody(draft, 0, 1, 2, 3), http.StatusOK, nil)
	require.Equal(t, 3, f.count(t))
}

func TestMixedDraftUnselectedActionsAreNotApplied(t *testing.T) {
	for omitted := range 3 {
		t.Run([]string{"create", "update", "delete"}[omitted], func(t *testing.T) {
			f := newDraftTestFixture(t)
			changed := f.createTransaction(t, f.shared, 10)
			deleted := f.createTransaction(t, f.shared, 5)
			draft := f.createPackage(t, f.ownerToken,
				map[string]any{"create": draftNewTransaction(f.shared, 7)},
				map[string]any{"transactionId": changed.ID, "update": map[string]any{"amount": 20}},
				map[string]any{"transactionId": deleted.ID, "delete": true})
			selected := []int{}
			for i := range 3 {
				if i != omitted {
					selected = append(selected, i)
				}
			}
			f.call(t, http.MethodPost, draftPath+"/"+draft.ID+"/confirm", f.ownerToken, confirmDraftBody(draft, selected...), http.StatusOK, nil)
			count := 2
			if omitted != 0 {
				count++
			}
			if omitted != 2 {
				count--
			}
			require.Equal(t, count, f.count(t))
			var saved testDraftTransaction
			f.call(t, http.MethodGet, "/api/transactions/"+changed.ID, f.ownerToken, nil, http.StatusOK, &saved)
			amount := 20.0
			if omitted == 1 {
				amount = 10
			}
			require.Equal(t, amount, saved.Amount)
			status := http.StatusNotFound
			if omitted == 2 {
				status = http.StatusOK
			}
			f.call(t, http.MethodGet, "/api/transactions/"+deleted.ID, f.ownerToken, nil, status, nil)
		})
	}
}

func TestMixedDraftCannotChangeOperationKind(t *testing.T) {
	f := newDraftTestFixture(t)
	draft := f.createPackage(t, f.ownerToken, map[string]any{"create": draftNewTransaction(f.shared, 7)})
	f.call(t, http.MethodPatch, draftPath+"/"+draft.ID+"/proposals/"+draft.Proposals[0].ID, f.ownerToken,
		map[string]any{"version": draft.Version, "update": map[string]any{"amount": 20}}, http.StatusBadRequest, nil)
	require.Zero(t, f.count(t))
}
