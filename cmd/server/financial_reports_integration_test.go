package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

func TestExpenseSummaryPostgres(t *testing.T) {
	ctx := t.Context()
	pool := newMCPTestPool(t)
	user, other := seedMCPTestUsers(t, pool)
	exec := func(q string, args ...any) {
		_, err := pool.Exec(ctx, q, args...)
		require.NoError(t, err)
	}
	account := func(owner, name, currency, mode, kind string) string {
		var id string
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO accounts (owner_id, name, currency, access_mode, kind, initial_balance_date)
			VALUES ($1, $2, $3, $4, $5, DATE '2026-11-01') RETURNING id`, owner, name, currency, mode, kind).Scan(&id))
		return id
	}
	shared := account(other, "Shared", "EUR", "shared", "spending")
	savings := account(user, "Savings", "USD", "personal", "savings")
	private := account(other, "Private", "USD", "personal", "spending")
	noRate := account(user, "No rate", "AMD", "personal", "spending")
	exec(`INSERT INTO account_members (account_id,user_id,default_share) VALUES ($1,$2,.7)`, shared, user)
	exec(`INSERT INTO exchange_rates (base_currency,quote_currency,rate) VALUES ('USD','RUB',90),('USD','EUR',.9)`)
	exec(`INSERT INTO categories (user_id, name, type) VALUES ($1,'Food','expense'),($1,'Rent','expense')`, user)
	exec(`WITH selected(account_id, type, amount, currency, date, category_name, saved_currency, saved_amount, share) AS (
		VALUES ($1::uuid,'expense',100,'EUR',DATE '2026-11-01','Food','RUB',8000,25),
		       ($2::uuid,'expense',10,'USD',DATE '2026-11-30','Rent',NULL,NULL,10),
		       ($3::uuid,'expense',1000,'USD',DATE '2026-11-30',NULL,NULL,NULL,1000),
		       ($4::uuid,'expense',500,'AMD',DATE '2026-11-30',NULL,NULL,NULL,500),
		       ($2::uuid,'income',1000,'USD',DATE '2026-11-30',NULL,NULL,NULL,1000),
		       ($2::uuid,'expense',1000,'USD',DATE '2026-12-01',NULL,NULL,NULL,1000)
	), inserted AS (
		INSERT INTO transactions (account_id, type, amount, currency, date, category_id, default_currency, default_currency_amount, created_by)
		SELECT s.account_id, s.type, s.amount, s.currency, s.date, c.id, s.saved_currency, s.saved_amount, $5
		FROM selected s LEFT JOIN categories c ON c.name = s.category_name
		RETURNING id, account_id, type, date
	)
	INSERT INTO transaction_shares (transaction_id,user_id,amount)
	SELECT i.id, $5, s.share FROM inserted i JOIN selected s USING (account_id,type,date)`, shared, savings, private, noRate, user)
	exec(`WITH transfer AS (
		INSERT INTO transactions (account_id,to_account_id,type,amount,to_amount,currency,date,created_by)
		VALUES ($1,$2,'transfer',1000,900,'USD',DATE '2026-11-30',$3) RETURNING id
	)
	INSERT INTO transaction_shares (transaction_id,user_id,amount) SELECT id,$3,1000 FROM transfer`, savings, shared, user)
	analytics := service.NewAnalyticsService(repository.NewAnalyticsRepository(pool))
	svc := service.NewExpenseSummaryService(analytics, repository.NewAccountRepository(pool), repository.NewUserRepository(pool))
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 1, -1)
	filter := model.ExpenseSummaryFilter{DateFrom: from, DateTo: to, TimeZone: "Europe/Moscow"}
	report, err := svc.Summary(ctx, user, filter)
	require.NoError(t, err)
	require.Equal(t, from, report.DateFrom)
	require.Equal(t, to, report.DateTo)
	require.Equal(t, "RUB", report.Currency)
	require.Len(t, report.Categories, 3)
	require.Equal(t, "Food", report.Categories[0].CategoryName)
	require.Equal(t, 2000.0, report.Categories[0].Amount)
	require.Equal(t, "Rent", report.Categories[1].CategoryName)
	require.Equal(t, 900.0, report.Categories[1].Amount)
	require.Equal(t, "uncategorized", report.Categories[2].CategoryID)
	require.Zero(t, report.Categories[2].Amount)
	require.Equal(t, 1, report.Categories[2].MissingAmounts)

	filter.AccountIDs = []string{savings}
	report, err = svc.Summary(ctx, user, filter)
	require.NoError(t, err)
	require.Len(t, report.Categories, 1)
	require.Equal(t, 900.0, report.Categories[0].Amount)
	filter.AccountIDs = []string{savings, private}
	_, err = svc.Summary(ctx, user, filter)
	require.ErrorIs(t, err, apperr.ErrNotFound)
	report, err = svc.Summary(ctx, user, model.ExpenseSummaryFilter{DateFrom: from.AddDate(0, -1, 0), DateTo: from.AddDate(0, 0, -1)})
	require.NoError(t, err)
	require.NotNil(t, report.Categories)
	require.Empty(t, report.Categories)
}

func TestTransferRatePostgres(t *testing.T) {
	ctx := t.Context()
	pool := newMCPTestPool(t)
	user, other := seedMCPTestUsers(t, pool)
	account := func(owner, currency string) string {
		var id string
		require.NoError(t, pool.QueryRow(ctx, `INSERT INTO accounts (owner_id,name,access_mode,currency,initial_balance_date)
			VALUES ($1,$2,'personal',$2,DATE '2026-11-01') RETURNING id`, owner, currency).Scan(&id))
		return id
	}
	rub, amd, eur := account(other, "RUB"), account(user, "AMD"), account(user, "EUR")
	var first, second, fee, privateFee string
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO transactions (account_id,to_account_id,type,amount,to_amount,currency,exchange_rate,date,created_by)
		VALUES ($1,$2,'transfer',10000,40000,'RUB',5,DATE '2026-11-07',$3) RETURNING id`, rub, amd, other).Scan(&first))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO transactions (account_id,to_account_id,type,amount,to_amount,currency,exchange_rate,date,created_by)
		VALUES ($1,$2,'transfer',40000,95,'AMD',10,DATE '2026-11-08',$3) RETURNING id`, amd, eur, user).Scan(&second))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO transactions (account_id,type,amount,currency,date,created_by)
		VALUES ($1,'expense',2,'EUR',DATE '2026-11-08',$2) RETURNING id`, eur, user).Scan(&fee))
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO transactions (account_id,type,amount,currency,date,created_by)
		VALUES ($1,'expense',2,'RUB',DATE '2026-11-07',$2) RETURNING id`, rub, other).Scan(&privateFee))
	svc := service.NewTransferRateService(repository.NewTransactionRepository(pool))
	selection := []model.TransferRateSelection{
		{TransferID: second, FeeExpenseIDs: []string{fee}}, {TransferID: first},
	}
	report, err := svc.Calculate(ctx, user, selection)
	require.NoError(t, err)
	require.Len(t, report.Stages, 2)
	require.Equal(t, 4.0, report.Stages[0].Rate.ToPerFrom)
	require.Equal(t, 95.0, *report.Stages[1].RecordedCredit)
	require.Equal(t, 93.0, *report.Credited)
	require.False(t, report.FeesConfirmed)
	require.Equal(t, model.DirectedTransferRate{FromCurrency: "RUB", ToCurrency: "EUR", ToPerFrom: 93.0 / 10000}, *report.Rate)
	denied, err := svc.Calculate(ctx, other, selection[:1])
	require.ErrorIs(t, err, apperr.ErrNotFound)
	require.Empty(t, denied.Stages)
	selection[1].FeeExpenseIDs = []string{privateFee}
	denied, err = svc.Calculate(ctx, user, selection)
	require.ErrorIs(t, err, apperr.ErrNotFound)
	require.Empty(t, denied.Stages)
}
