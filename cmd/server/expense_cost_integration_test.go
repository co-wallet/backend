package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

func TestExpenseCostPostgres(t *testing.T) {
	ctx := t.Context()
	pool := newMCPTestPool(t)
	user, other := seedMCPTestUsers(t, pool)
	account := func(owner, name, currency, mode string) string {
		t.Helper()
		var id string
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO accounts(owner_id, name, currency, access_mode, initial_balance_date)
			VALUES($1,$2,$3,$4,DATE '2026-11-01') RETURNING id`, owner, name, currency, mode).Scan(&id))
		return id
	}
	rub := account(user, "Base", "RUB", "personal")
	amd := account(other, "Shared", "AMD", "shared")
	eur := account(user, "Destination", "EUR", "personal")
	private := account(other, "Private", "RUB", "personal")
	_, err := pool.Exec(ctx, `INSERT INTO account_members(account_id,user_id,default_share) VALUES($1,$2,.5)`, amd, user)
	require.NoError(t, err)
	date := func(day int) time.Time { return time.Date(2026, time.November, day, 0, 0, 0, 0, time.UTC) }
	operation := func(owner, from string, to *string, txType model.TransactionType, currency string, amount float64, toAmount *float64, day, hour int, description string) string {
		t.Helper()
		var id string
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO transactions(account_id, to_account_id, type, currency, amount, to_amount, date, created_at, created_by, description)
			VALUES($1,$2,$3,$4,$5,$6,$7::date,($7::date + make_interval(hours => $8)) AT TIME ZONE 'UTC',$9,$10) RETURNING id`,
			from, to, txType, currency, amount, toAmount, date(day), hour, owner, description).Scan(&id))
		return id
	}
	first := operation(user, rub, &amd, model.TransactionTypeTransfer, "RUB", 1000, ptr.To(3200.0), 2, 8, "")
	operation(other, amd, nil, model.TransactionTypeExpense, "AMD", 400, nil, 3, 8, "Older spend from another member")
	visibleFee := operation(user, rub, nil, model.TransactionTypeExpense, "RUB", 40, nil, 2, 9, "Комиссия за перевод "+first)
	second := operation(user, amd, &eur, model.TransactionTypeTransfer, "AMD", 2800, ptr.To(28.0), 4, 8, "")
	hiddenTransfer := operation(other, private, &eur, model.TransactionTypeTransfer, "RUB", 500, ptr.To(5.0), 5, 8, "")
	hiddenFee := operation(other, private, nil, model.TransactionTypeExpense, "RUB", 10, nil, 5, 9, "transfer-fee: "+hiddenTransfer)
	expense := operation(user, eur, nil, model.TransactionTypeExpense, "EUR", 30, nil, 6, 8, "Selected by share")
	_, err = pool.Exec(ctx, `INSERT INTO transaction_shares(transaction_id,user_id,amount) VALUES($1,$2,15)`, expense, user)
	require.NoError(t, err)

	repo := repository.NewTransactionRepository(pool)
	svc := service.NewExpenseCostService(repo)
	filter := model.ExpenseCostFilter{DateFrom: date(6), DateTo: date(6), AccountIDs: []string{eur}}
	report, err := svc.Calculate(ctx, user, filter)
	require.NoError(t, err)
	require.Equal(t, "RUB", report.BaseCurrency)
	require.Len(t, report.Expenses, 1)
	priced := report.Expenses[0]
	require.Equal(t, expense, priced.ExpenseID)
	require.Equal(t, 910.0, priced.KnownBaseAmount)
	require.Equal(t, 2.0, priced.UnknownAmount)
	require.Nil(t, priced.StorageBaseAmount)
	require.Equal(t, 455.0, *priced.KnownShareBaseAmount)
	require.Equal(t, 1.0, *priced.UnknownShareAmount)
	require.Len(t, priced.Parts, 2)
	require.Len(t, priced.Parts[0].Sources, 2)
	require.Equal(t, first, priced.Parts[0].Sources[0].TransferID)
	require.Equal(t, visibleFee, priced.Parts[0].Sources[0].Fees[0].ExpenseID)
	require.Equal(t, second, priced.Parts[0].Sources[1].TransferID)
	require.Equal(t, hiddenTransfer, priced.Parts[1].Sources[0].TransferID)
	require.Nil(t, priced.Parts[1].Sources[0].Rate)
	require.Empty(t, priced.Parts[1].Sources[0].Fees)
	require.NotContains(t, priced.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostFeeUncertain, TransferID: hiddenTransfer, FeeExpenseID: hiddenFee})

	_, err = svc.Calculate(ctx, other, model.ExpenseCostFilter{ExpenseIDs: []string{expense}})
	require.ErrorIs(t, err, apperr.ErrNotFound)
	_, err = svc.Calculate(ctx, user, model.ExpenseCostFilter{ExpenseIDs: []string{expense}, Fees: []model.TransferRateSelection{{
		TransferID: hiddenTransfer, FeeExpenseIDs: []string{hiddenFee},
	}}})
	require.ErrorIs(t, err, apperr.ErrNotFound)
	_, err = svc.Preview(ctx, user, model.ExpenseCostPreview{AccountID: private, Date: date(6), Amount: 1})
	require.ErrorIs(t, err, apperr.ErrNotFound)

	preview, err := svc.Preview(ctx, user, model.ExpenseCostPreview{AccountID: eur, Date: date(4), Amount: 1})
	require.NoError(t, err)
	require.Empty(t, preview.ExpenseID)
	require.NotNil(t, preview.StorageBaseAmount)
	require.Equal(t, 32.5, *preview.StorageBaseAmount)
	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM transactions`).Scan(&count))
	require.Equal(t, 7, count)
}
