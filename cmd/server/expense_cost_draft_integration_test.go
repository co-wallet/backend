package main

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

const prepareExpenseCostPath = draftPath + "/expense-cost"

type costDraftFixture struct {
	draftTestFixture
	rub, amd, firstTransfer, secondTransfer, fee, completed, incomplete string
}

func newCostDraftFixture(t *testing.T) costDraftFixture {
	t.Helper()
	f := newDraftTestFixture(t)
	var amd string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,initial_balance_date)
		VALUES($1,'AMD','personal','AMD','2026-01-01') RETURNING id`, f.otherID).Scan(&amd))
	costs := costDraftFixture{draftTestFixture: f, rub: f.shared, amd: amd}
	costs.firstTransfer = costs.operation(t, costs.rub, &amd, "transfer", "RUB", 1000, ptr.To(3200.0), 2, 10, "")
	costs.secondTransfer = costs.operation(t, costs.rub, &amd, "transfer", "RUB", 3000, ptr.To(10200.0), 4, 10, "")
	costs.fee = costs.operation(t, costs.rub, nil, "expense", "RUB", 40, nil, 2, 11, "transfer-fee:"+costs.firstTransfer)
	costs.completed = costs.operation(t, amd, nil, "expense", "AMD", 5000, nil, 5, 10, "saved expense")
	costs.incomplete = costs.operation(t, amd, nil, "expense", "AMD", 9000, nil, 6, 10, "partial expense")
	_, err := f.pool.Exec(t.Context(), `UPDATE transactions SET default_currency = 'RUB', default_currency_amount = 2000,
		exchange_rate = 3.2 WHERE id IN ($1,$2)`, costs.completed, costs.incomplete)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `INSERT INTO transaction_shares(transaction_id,user_id,amount,is_custom)
		VALUES($1,$3,5000,true),($2,$3,9000,true)`, costs.completed, costs.incomplete, f.otherID)
	require.NoError(t, err)
	return costs
}

func (f costDraftFixture) operation(t *testing.T, account string, destination *string, kind, currency string, amount float64, credit *float64, day, hour int, description string) string {
	t.Helper()
	date := time.Date(2026, time.December, day, 0, 0, 0, 0, time.UTC)
	var id string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO transactions
		(account_id,to_account_id,type,currency,amount,to_amount,date,created_at,created_by,description)
		VALUES($1,$2,$3,$4,$5,$6,$7::date,($7::date+make_interval(hours=>$8)) AT TIME ZONE 'UTC',$9,$10) RETURNING id`,
		account, destination, kind, currency, amount, credit, date, hour, f.otherID, description).Scan(&id))
	return id
}

func (f costDraftFixture) prepare(t *testing.T, ids ...string) testDraft {
	t.Helper()
	var draft testDraft
	f.call(t, http.MethodPost, prepareExpenseCostPath, f.otherToken, map[string]any{"expenseIds": ids}, http.StatusOK, &draft)
	return draft
}

func TestTransactionDraftExpenseCostLifecycle(t *testing.T) {
	f := newCostDraftFixture(t)
	ctx := t.Context()
	// Rounding these two lot costs separately would incorrectly give 1569.4117.
	f.operation(t, f.amd, nil, "expense", "AMD", 0.0002, nil, 3, 10, "spend before the selected period")
	var draft testDraft
	resp := f.call(t, http.MethodPost, prepareExpenseCostPath, f.otherToken, map[string]any{
		"accountIds": []string{f.amd}, "dateFrom": "2026-12-05", "dateTo": "2026-12-06", "timeZone": "Europe/Moscow",
	}, http.StatusOK, &draft)
	require.Equal(t, "no-store", resp.Header().Get("Cache-Control"))
	require.Equal(t, model.ExpenseCostDraftSource, draft.Source)
	require.Len(t, draft.Proposals, 2)
	first, partial := draft.Proposals[0], draft.Proposals[1]
	require.Equal(t, model.DraftPending, first.Status)
	require.Equal(t, "update", first.Kind)
	require.Equal(t, 2000.0, *first.Before.DefaultCurrencyAmount)
	require.Equal(t, 1569.4118, *first.After.DefaultCurrencyAmount)
	require.Equal(t, model.DraftSkipped, partial.Status)
	require.Equal(t, "review", partial.Kind)
	require.Nil(t, partial.After)
	require.Contains(t, string(partial.Diagnostics), "insufficient_history")
	require.Contains(t, string(partial.Diagnostics), `"unknownAmount":600.0002`)
	var diagnostic struct {
		Parts []struct {
			Amount  float64
			Sources []struct {
				TransferID string
				Fees       []struct {
					ExpenseID string
					Amount    float64
				}
			}
		}
	}
	require.NoError(t, json.Unmarshal(first.Diagnostics, &diagnostic))
	require.Len(t, diagnostic.Parts, 2)
	require.Equal(t, 3199.9998, diagnostic.Parts[0].Amount)
	require.Equal(t, 1800.0002, diagnostic.Parts[1].Amount)
	require.Equal(t, f.firstTransfer, diagnostic.Parts[0].Sources[0].TransferID)
	require.Equal(t, f.secondTransfer, diagnostic.Parts[1].Sources[0].TransferID)
	require.Equal(t, f.fee, diagnostic.Parts[0].Sources[0].Fees[0].ExpenseID)
	require.Equal(t, 40.0, diagnostic.Parts[0].Sources[0].Fees[0].Amount)
	require.JSONEq(t, `{"baseCurrency":"RUB","storageScale":4,"roundingMode":"half_up_per_expense",
		"proposed":{"count":1,"withoutComparableBefore":0,"after":"1569.4118","comparableBefore":"2000.0000","comparableChange":"-430.5882"},
		"applied":{"count":0,"withoutComparableBefore":0,"after":"0.0000","comparableBefore":"0.0000","comparableChange":"0.0000"}}`, string(draft.Diagnostics))

	var stored, nativeAmount, share, rate float64
	var revision int64
	var shareID string
	readStored := func() {
		t.Helper()
		require.NoError(t, f.pool.QueryRow(ctx, `SELECT t.default_currency_amount,t.amount,t.revision,t.exchange_rate,s.amount,s.id
			FROM transactions t JOIN transaction_shares s ON s.transaction_id=t.id WHERE t.id=$1`, f.completed).
			Scan(&stored, &nativeAmount, &revision, &rate, &share, &shareID))
	}
	readStored()
	originalShareID := shareID
	require.Equal(t, *first.ExpectedRevision, revision)
	require.Equal(t, 2000.0, stored)
	balances, err := f.accounts.ListBalancesByUser(ctx, f.otherID, "RUB")
	require.NoError(t, err)
	path := draftPath + "/" + draft.ID
	f.call(t, http.MethodPatch, path+"/proposals/"+first.ID, f.otherToken,
		map[string]any{"version": draft.Version, "create": draftNewTransaction(f.amd, 1)}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(draft, 0, 1), http.StatusConflict, nil)

	var applied, repeated testDraft
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusOK, &applied)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusOK, &repeated)
	require.Equal(t, applied, repeated)
	require.Equal(t, model.DraftApplied, applied.Proposals[0].Status)
	require.Equal(t, f.completed, applied.Proposals[0].AppliedTransactionID)
	require.JSONEq(t, `{"baseCurrency":"RUB","storageScale":4,"roundingMode":"half_up_per_expense",
		"proposed":{"count":1,"withoutComparableBefore":0,"after":"1569.4118","comparableBefore":"2000.0000","comparableChange":"-430.5882"},
		"applied":{"count":1,"withoutComparableBefore":0,"after":"1569.4118","comparableBefore":"2000.0000","comparableChange":"-430.5882"}}`, string(applied.Diagnostics))
	readStored()
	require.Equal(t, *first.ExpectedRevision+1, revision)
	require.Equal(t, 1569.4118, stored)
	require.Equal(t, 5000.0, nativeAmount)
	require.Equal(t, 5000.0, share)
	require.Equal(t, 3.2, rate)
	require.Equal(t, originalShareID, shareID)
	require.Equal(t, 6, f.count(t))
	afterBalances, err := f.accounts.ListBalancesByUser(ctx, f.otherID, "RUB")
	require.NoError(t, err)
	require.Equal(t, balances, afterBalances)
	after := f.prepare(t, f.completed)
	require.Equal(t, "review", after.Proposals[0].Kind)
	require.Contains(t, string(after.Proposals[0].Diagnostics), `"unchanged":true`)
}

func TestTransactionDraftExpenseCostFeeClarification(t *testing.T) {
	f := newCostDraftFixture(t)
	candidate := f.operation(t, f.rub, nil, "expense", "RUB", 40, nil, 2, 12, "commission")
	uncertain := f.prepare(t, f.completed)
	require.Equal(t, "review", uncertain.Proposals[0].Kind)
	require.Nil(t, uncertain.Proposals[0].After)
	require.Contains(t, string(uncertain.Proposals[0].Diagnostics), "fee_link_uncertain")
	require.Contains(t, string(uncertain.Proposals[0].Diagnostics), candidate)

	request := map[string]any{"expenseIds": []string{f.completed}, "fees": []map[string]any{
		{"transferId": f.firstTransfer, "feeExpenseIds": []string{f.fee, candidate}},
	}}
	var priced, applied testDraft
	f.call(t, http.MethodPost, prepareExpenseCostPath, f.otherToken, request, http.StatusOK, &priced)
	require.Equal(t, model.DraftPending, priced.Proposals[0].Status)
	require.Equal(t, 1609.4118, *priced.Proposals[0].After.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, draftPath+"/"+priced.ID+"/confirm", f.otherToken, confirmDraftBody(priced, 0), http.StatusOK, &applied)
	require.Equal(t, model.DraftApplied, applied.Proposals[0].Status)
	require.Equal(t, 1609.4118, *applied.Proposals[0].After.DefaultCurrencyAmount)
	require.Contains(t, string(applied.Proposals[0].Diagnostics), `"feesConfirmed":true`)
}

func TestTransactionDraftExpenseCostDeduplicationAndAccess(t *testing.T) {
	f := newCostDraftFixture(t)
	f.call(t, http.MethodPost, prepareExpenseCostPath, f.ownerToken, map[string]any{"expenseIds": []string{f.completed}}, http.StatusNotFound, nil)
	f.call(t, http.MethodPost, prepareExpenseCostPath, f.otherToken, map[string]any{}, http.StatusBadRequest, nil)
	f.call(t, http.MethodPost, prepareExpenseCostPath, f.otherToken, map[string]any{
		"dateFrom": "2026-12-01", "dateTo": "2026-12-05", "accountIds": []string{f.personal},
	}, http.StatusNotFound, nil)
	f.call(t, http.MethodPost, draftPath, f.otherToken, map[string]any{
		"source": model.ExpenseCostDraftSource, "proposals": []map[string]any{{"create": draftNewTransaction(f.shared, 20)}},
	}, http.StatusBadRequest, nil)

	a, err := json.Marshal(map[string]any{"expenseIds": []string{f.completed, f.incomplete}})
	require.NoError(t, err)
	b, err := json.Marshal(map[string]any{"expenseIds": []string{f.incomplete, f.completed}})
	require.NoError(t, err)
	start := make(chan struct{})
	var group sync.WaitGroup
	results := make([]string, 2)
	statuses := make([]int, 2)
	for i, body := range [][]byte{a, b} {
		group.Go(func() {
			<-start
			recorder := f.request(http.MethodPost, prepareExpenseCostPath, f.otherToken, body)
			results[i], statuses[i] = recorder.Body.String(), recorder.Code
		})
	}
	close(start)
	group.Wait()
	require.Equal(t, []int{200, 200}, statuses, results)
	require.JSONEq(t, results[0], results[1])
	var draft testDraft
	require.NoError(t, json.Unmarshal([]byte(results[0]), &draft))
	path := draftPath + "/" + draft.ID
	_, err = f.pool.Exec(t.Context(), "DELETE FROM account_members WHERE account_id=$1 AND user_id=$2", f.rub, f.otherID)
	require.NoError(t, err)
	var revoked testDraft
	response := f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &revoked)
	require.Equal(t, model.DraftAccessChanged, revoked.Proposals[0].Conflict)
	require.Empty(t, revoked.Proposals[0].Diagnostics)
	require.Nil(t, revoked.Proposals[0].After)
	require.NotContains(t, response.Body.String(), f.firstTransfer)
	require.NotContains(t, response.Body.String(), f.fee)
	confirm := f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, confirm.Body.String(), "access_changed")
	unpriced := f.prepare(t, f.completed)
	require.Equal(t, "review", unpriced.Proposals[0].Kind)
	require.Contains(t, string(unpriced.Proposals[0].Diagnostics), "history_unavailable")
	require.NotContains(t, string(unpriced.Proposals[0].Diagnostics), f.firstTransfer)
	require.NotContains(t, string(unpriced.Proposals[0].Diagnostics), f.fee)
}

func TestTransactionDraftExpenseCostStaleBasis(t *testing.T) {
	f := newCostDraftFixture(t)
	ctx := t.Context()
	var stored float64
	mutations := []struct {
		name string
		edit func(t *testing.T)
		want string
	}{
		{"new prior expense", func(t *testing.T) {
			f.operation(t, f.amd, nil, "expense", "AMD", 100, nil, 3, 12, "backdated expense")
		}, "stale_cost_basis"},
		{"changed source transfer", func(t *testing.T) {
			_, err := f.pool.Exec(ctx, "UPDATE transactions SET to_amount=3300 WHERE id=$1", f.firstTransfer)
			require.NoError(t, err)
		}, "stale_cost_basis"},
		{"removed allocated fee", func(t *testing.T) {
			_, err := f.pool.Exec(ctx, "DELETE FROM transactions WHERE id=$1", f.fee)
			require.NoError(t, err)
		}, "stale_cost_basis"},
		{"edited selected expense", func(t *testing.T) {
			_, err := f.pool.Exec(ctx, "UPDATE transactions SET description='corrected' WHERE id=$1", f.completed)
			require.NoError(t, err)
		}, "stale_transaction"},
		{"base currency changed", func(t *testing.T) {
			_, err := f.pool.Exec(ctx, "UPDATE users SET default_currency='AMD' WHERE id=$1", f.otherID)
			require.NoError(t, err)
		}, "stale_cost_basis"},
	}
	for _, mutation := range mutations {
		t.Run(mutation.name, func(t *testing.T) {
			draft := f.prepare(t, f.completed)
			require.Equal(t, model.DraftPending, draft.Proposals[0].Status)
			mutation.edit(t)
			w := f.call(t, http.MethodPost, draftPath+"/"+draft.ID+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
			require.Contains(t, w.Body.String(), mutation.want)
			require.NoError(t, f.pool.QueryRow(t.Context(), "SELECT default_currency_amount FROM transactions WHERE id=$1", f.completed).Scan(&stored))
			require.Equal(t, 2000.0, stored)
			latest := f.prepare(t, f.completed)
			require.NotEqual(t, draft.ID, latest.ID)
		})
	}
}

func TestTransactionDraftExpenseCostConcurrentHistoryWriter(t *testing.T) {
	f := newCostDraftFixture(t)
	draft := f.prepare(t, f.completed)
	tx, err := f.pool.Begin(t.Context())
	require.NoError(t, err)
	defer func() {
		// Откат освобождает блокировку даже при падении проверки до Commit.
		_ = tx.Rollback(t.Context())
	}()
	_, err = tx.Exec(t.Context(), `INSERT INTO transactions(account_id,type,currency,amount,date,created_by)
		VALUES($1,'expense','AMD',100,'2026-12-03',$2)`, f.amd, f.otherID)
	require.NoError(t, err)
	path := draftPath + "/" + draft.ID + "/confirm"
	w := f.call(t, http.MethodPost, path, f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, w.Body.String(), "cost_history_busy")
	require.NoError(t, tx.Commit(t.Context()))
	w = f.call(t, http.MethodPost, path, f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, w.Body.String(), "stale_cost_basis")
}

func TestTransactionDraftManualCostEdit(t *testing.T) {
	f := newCostDraftFixture(t)
	draft := f.prepare(t, f.completed)
	path := draftPath + "/" + draft.ID
	var excluded testDraft
	f.call(t, http.MethodPatch, path+"/proposals/"+draft.Proposals[0].ID, f.otherToken, map[string]any{"version": draft.Version, "excluded": true}, http.StatusOK, &excluded)
	f.call(t, http.MethodPatch, path+"/proposals/"+excluded.Proposals[0].ID, f.otherToken, map[string]any{"version": excluded.Version, "excluded": false}, http.StatusOK, &draft)
	require.Equal(t, model.DraftPending, draft.Proposals[0].Status)
	var edited testDraft
	f.call(t, http.MethodPatch, path+"/proposals/"+draft.Proposals[0].ID, f.otherToken, map[string]any{
		"version": draft.Version, "update": map[string]any{"amount": 4500, "description": "Manual edit", "defaultCurrency": "RUB", "defaultCurrencyAmount": 1234},
	}, http.StatusOK, &edited)
	require.Equal(t, 4500.0, edited.Proposals[0].After.Amount)
	require.Equal(t, 1234.0, *edited.Proposals[0].After.DefaultCurrencyAmount)
	var saved testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions/"+f.completed, f.otherToken, nil, http.StatusOK, &saved)
	require.Equal(t, 5000.0, saved.Amount)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(edited, 0), http.StatusOK, nil)
	f.call(t, http.MethodGet, "/api/transactions/"+f.completed, f.otherToken, nil, http.StatusOK, &saved)
	require.Equal(t, 4500.0, saved.Amount)
	require.Equal(t, "Manual edit", *saved.Description)
	require.Equal(t, 1234.0, *saved.DefaultCurrencyAmount)
}

func TestTransactionDraftManualCostReviewAndExclusion(t *testing.T) {
	f := newCostDraftFixture(t)
	draft := f.prepare(t, f.incomplete)
	require.Equal(t, "review", draft.Proposals[0].Kind)
	path := draftPath + "/" + draft.ID
	var edited testDraft
	f.call(t, http.MethodPatch, path+"/proposals/"+draft.Proposals[0].ID, f.otherToken, map[string]any{
		"version": draft.Version, "update": map[string]any{"description": "Resolved", "defaultCurrency": "RUB", "defaultCurrencyAmount": 2500},
	}, http.StatusOK, &edited)
	require.Equal(t, "update", edited.Proposals[0].Kind)
	require.Equal(t, model.DraftPending, edited.Proposals[0].Status)
	var excluded testDraft
	f.call(t, http.MethodPatch, path+"/proposals/"+edited.Proposals[0].ID, f.otherToken, map[string]any{
		"version": edited.Version, "excluded": true,
	}, http.StatusOK, &excluded)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(excluded, 0), http.StatusConflict, nil)
	f.call(t, http.MethodPatch, path+"/proposals/"+excluded.Proposals[0].ID, f.otherToken, map[string]any{
		"version": excluded.Version, "update": map[string]any{"description": "Still excluded", "defaultCurrencyAmount": 2600},
	}, http.StatusOK, &edited)
	require.Equal(t, model.DraftExcluded, edited.Proposals[0].Status)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(edited, 0), http.StatusConflict, nil)
	var saved testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions/"+f.incomplete, f.otherToken, nil, http.StatusOK, &saved)
	require.Equal(t, 2000.0, *saved.DefaultCurrencyAmount)
}
