package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/ptr"
)

const expensePreviewPath = "/api/transactions/expense-cost-preview"

func newExpenseCreateFixture(t *testing.T) costDraftFixture {
	t.Helper()
	f := newCostDraftFixture(t)
	_, err := f.pool.Exec(t.Context(), `DELETE FROM transactions WHERE id IN ($1, $2)`, f.completed, f.incomplete)
	require.NoError(t, err)
	return f
}

func expensePreviewInput(account, date string, amount float64) map[string]any {
	return map[string]any{"accountId": account, "date": date, "amount": amount}
}

func expenseCreateInput(account, currency, date string, amount float64) map[string]any {
	return map[string]any{"accountId": account, "type": "expense", "currency": currency, "date": date + "T00:00:00Z", "amount": amount}
}

func TestExpenseCreatePreviewAndSave(t *testing.T) {
	f := newExpenseCreateFixture(t)
	ctx := t.Context()
	count := f.count(t)
	preview := func(day string, amount float64) expensecost.Details {
		t.Helper()
		var cost expensecost.Details
		resp := f.call(t, http.MethodPost, expensePreviewPath, f.otherToken, expensePreviewInput(f.amd, day, amount), http.StatusOK, &cost)
		require.Equal(t, "no-store", resp.Header().Get("Cache-Control"))
		return cost
	}
	withFee := preview("2026-12-05", 5000)
	require.Equal(t, ptr.To(1569.4118), withFee.StorageBaseAmount)
	require.Len(t, withFee.Parts, 2)
	require.Equal(t, 3200.0, withFee.Parts[0].Amount)
	require.Equal(t, 1800.0, withFee.Parts[1].Amount)
	require.Len(t, withFee.Parts[0].Sources, 1)
	require.Len(t, withFee.Parts[0].Sources[0].Fees, 1)
	require.Equal(t, ptr.To(40.0), withFee.Parts[0].Sources[0].Fees[0].Amount)
	require.Equal(t, count, f.count(t))
	var pricedFee testDraftTransaction
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, expenseCreateInput(f.amd, "AMD", "2026-12-05", 5000), http.StatusCreated, &pricedFee)
	require.Equal(t, withFee.StorageBaseAmount, pricedFee.DefaultCurrencyAmount)
	f.call(t, http.MethodDelete, "/api/transactions/"+pricedFee.ID, f.otherToken, nil, http.StatusNoContent, nil)

	_, err := f.pool.Exec(ctx, `UPDATE transactions SET description = 'bank fee' WHERE id = $1`, f.fee)
	require.NoError(t, err)
	ambiguous := preview("2026-12-05", 5000)
	require.Nil(t, ambiguous.StorageBaseAmount)
	require.Contains(t, ambiguous.Issues, ambiguous.Parts[0].Issues[0])
	require.Equal(t, "fee_link_uncertain", string(ambiguous.Issues[0].Code))

	_, err = f.pool.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, f.fee)
	require.NoError(t, err)
	require.Equal(t, ptr.To(1529.4118), preview("2026-12-05", 5000).StorageBaseAmount)
	past := preview("2026-12-03", 5000)
	require.Equal(t, 1800.0, past.UnknownAmount)
	require.Nil(t, past.StorageBaseAmount)
	require.Equal(t, "insufficient_history", string(past.Issues[0].Code))
	require.Equal(t, ptr.To(937.5), preview("2026-12-03", 3000).StorageBaseAmount)

	// A newly recorded backdated expense consumes the lot before this save.
	var first, second testDraftTransaction
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, expenseCreateInput(f.amd, "AMD", "2026-12-03", 3000), http.StatusCreated, &first)
	require.Equal(t, ptr.To(937.5), first.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, expenseCreateInput(f.amd, "AMD", "2026-12-05", 5000), http.StatusCreated, &second)
	require.Equal(t, ptr.To(1474.2647), second.DefaultCurrencyAmount)
	var saved testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions/"+second.ID, f.otherToken, nil, http.StatusOK, &saved)
	require.Equal(t, second.DefaultCurrencyAmount, saved.DefaultCurrencyAmount)
}

func TestExpenseCreateExternalInputs(t *testing.T) {
	f := newExpenseCreateFixture(t)
	const day = "2026-12-01"
	f.call(t, http.MethodPost, expensePreviewPath, "", expensePreviewInput(f.amd, day, 5000), http.StatusUnauthorized, nil)
	require.Equal(t, http.StatusBadRequest, f.request(http.MethodPost, expensePreviewPath, f.otherToken, []byte(`{"amount":`)).Code)
	f.call(t, http.MethodPost, expensePreviewPath, f.ownerToken, expensePreviewInput(f.amd, day, 5000), http.StatusNotFound, nil)
	f.call(t, http.MethodPost, expensePreviewPath, f.otherToken, expensePreviewInput(f.amd, "2026-02-30", 5000), http.StatusBadRequest, nil)
	f.call(t, http.MethodPost, expensePreviewPath, f.otherToken, expensePreviewInput(f.amd, day, 0), http.StatusBadRequest, nil)
	f.call(t, http.MethodPost, expensePreviewPath, f.otherToken, expensePreviewInput(f.amd, day, 0.00001), http.StatusBadRequest, nil)
	f.call(t, http.MethodPost, expensePreviewPath, f.otherToken, expensePreviewInput(f.amd, day, 100000000000), http.StatusBadRequest, nil)
	const maxAmount = 99999999999.9999
	var largest expensecost.Details
	f.call(t, http.MethodPost, expensePreviewPath, f.ownerToken, expensePreviewInput(f.rub, day, maxAmount), http.StatusOK, &largest)
	require.Equal(t, ptr.To(float64(maxAmount)), largest.StorageBaseAmount)
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, expenseCreateInput(f.amd, "AMD", day, 5000), http.StatusForbidden, nil)
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, expenseCreateInput(f.amd, "RUB", day, 5000), http.StatusBadRequest, nil)

	var missing, manual, native struct {
		Amount                float64
		DefaultCurrency       *string
		DefaultCurrencyAmount *float64
	}
	input := expenseCreateInput(f.amd, "AMD", day, 5000)
	input["exchangeRate"] = 3.2
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, input, http.StatusCreated, &missing)
	require.Nil(t, missing.DefaultCurrencyAmount)
	require.Nil(t, missing.DefaultCurrency)
	input["defaultCurrency"], input["defaultCurrencyAmount"] = "RUB", 1550.1234
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, input, http.StatusCreated, &manual)
	require.Equal(t, ptr.To("RUB"), manual.DefaultCurrency)
	require.Equal(t, ptr.To(1550.1234), manual.DefaultCurrencyAmount)
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, expenseCreateInput(f.rub, "RUB", day, 17.12345), http.StatusCreated, &native)
	require.Equal(t, 17.1235, native.Amount)
	require.Equal(t, ptr.To("RUB"), native.DefaultCurrency)
	require.Equal(t, ptr.To(native.Amount), native.DefaultCurrencyAmount)
}

func TestExpenseCreatePreviewHidesPrivateTransfer(t *testing.T) {
	f := newExpenseCreateFixture(t)
	private := f.operation(t, f.personal, &f.amd, "transfer", "RUB", 1000, ptr.To(3200.0), 1, 10, "private topup")
	const day = "2026-12-01"
	var cost expensecost.Details
	w := f.call(t, http.MethodPost, expensePreviewPath, f.otherToken, expensePreviewInput(f.amd, day, 3200), http.StatusOK, &cost)
	require.NotContains(t, w.Body.String(), private)
	require.Empty(t, cost.Parts[0].Sources)
	require.Nil(t, cost.StorageBaseAmount)
	var created testDraftTransaction
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, expenseCreateInput(f.amd, "AMD", day, 3200), http.StatusCreated, &created)
	require.Equal(t, cost.StorageBaseAmount, created.DefaultCurrencyAmount)
}

func TestExpenseCreateConcurrentAndSameDay(t *testing.T) {
	f := newExpenseCreateFixture(t)
	// Simulate a same-day row whose recorded time is ahead of the DB clock.
	lastCredit := time.Date(2200, 12, 4, 10, 0, 0, 0, time.UTC)
	_, err := f.pool.Exec(t.Context(), `DELETE FROM transactions WHERE id = $1`, f.fee)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `UPDATE transactions SET created_at = $2 WHERE id = $1`, f.secondTransfer, lastCredit)
	require.NoError(t, err)
	input, err := json.Marshal(expenseCreateInput(f.amd, "AMD", "2026-12-04", 3000))
	require.NoError(t, err)
	start := make(chan struct{})
	responses := make(chan struct {
		code int
		body []byte
	}, 2)
	for range 2 {
		go func() {
			<-start
			w := f.request(http.MethodPost, "/api/transactions", f.otherToken, input)
			responses <- struct {
				code int
				body []byte
			}{w.Code, w.Body.Bytes()}
		}()
	}
	close(start)
	var values []float64
	created := map[float64]time.Time{}
	for range 2 {
		response := <-responses
		require.Equal(t, http.StatusCreated, response.code, string(response.body))
		var tx struct {
			CreatedAt             time.Time
			DefaultCurrencyAmount *float64
		}
		require.NoError(t, json.Unmarshal(response.body, &tx))
		require.NotNil(t, tx.DefaultCurrencyAmount)
		values = append(values, *tx.DefaultCurrencyAmount)
		created[*tx.DefaultCurrencyAmount] = tx.CreatedAt
	}
	require.ElementsMatch(t, []float64{937.5, 886.0294}, values)
	require.True(t, lastCredit.Before(created[937.5]))
	require.True(t, created[937.5].Before(created[886.0294]))
}

func TestExpenseCreateHistoryBusy(t *testing.T) {
	f := newExpenseCreateFixture(t)
	other, err := f.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Rollback(t.Context()) }) // При завершении теста транзакция могла быть уже закрыта.
	_, err = other.Exec(t.Context(), `LOCK TABLE transactions IN ROW EXCLUSIVE MODE`)
	require.NoError(t, err)
	input := expenseCreateInput(f.amd, "AMD", "2026-12-05", 5000)
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, input, http.StatusConflict, nil)
	require.NoError(t, other.Rollback(t.Context()))
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, input, http.StatusCreated, nil)
}

func TestExpenseCreateOrderIndependentHistory(t *testing.T) {
	f := newExpenseCreateFixture(t)
	_, err := f.pool.Exec(t.Context(), `DELETE FROM transactions WHERE id = $1`, f.fee)
	require.NoError(t, err)
	// A batch-import timestamp ties the second topup to an uncosted cent.
	f.operation(t, f.amd, nil, "income", "AMD", .01, nil, 4, 10, "import rounding")
	f.operation(t, f.amd, nil, "expense", "AMD", 4000, nil, 5, 10, "consume the older topup")
	f.operation(t, f.amd, nil, "expense", "AMD", 100, nil, 6, 10, "subscription")
	f.operation(t, f.amd, nil, "expense", "AMD", 200, nil, 6, 10, "another subscription")
	var preview expensecost.Details
	f.call(t, http.MethodPost, expensePreviewPath, f.otherToken, expensePreviewInput(f.amd, "2026-12-14", 169.98), http.StatusOK, &preview)
	require.Empty(t, preview.Issues)
	require.Equal(t, ptr.To(49.9941), preview.StorageBaseAmount)
	require.Empty(t, preview.Parts[0].Issues)
	var created testDraftTransaction
	f.call(t, http.MethodPost, "/api/transactions", f.otherToken, expenseCreateInput(f.amd, "AMD", "2026-12-14", 169.98), http.StatusCreated, &created)
	require.Equal(t, preview.StorageBaseAmount, created.DefaultCurrencyAmount)
	var saved testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions/"+created.ID, f.otherToken, nil, http.StatusOK, &saved)
	require.Equal(t, preview.StorageBaseAmount, saved.DefaultCurrencyAmount)
}
