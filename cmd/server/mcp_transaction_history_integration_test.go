package main

import (
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/ptr"
)

const (
	listTransactionsTool = "list_transactions"
	getTransactionTool   = "get_transaction"
)

type historyTag struct{ ID, Name string }

type historyTransaction struct {
	ID, Type, AccountID, AccountName, Currency, Description  string
	Amount, ToAmount, DefaultCurrencyAmount, UserShareAmount *float64
	ToAccountID, ToAccountName, ToCurrency, DefaultCurrency  string
	CategoryID, CategoryName                                 string
	Date                                                     time.Time
	ReadOnly                                                 bool
	Tags                                                     []historyTag
}

func (f draftTestFixture) saveHistoryTransaction(t *testing.T, body map[string]any) historyTransaction {
	t.Helper()
	var tx historyTransaction
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, body, http.StatusCreated, &tx)
	return tx
}

func (f draftTestFixture) historyCategory(t *testing.T) string {
	t.Helper()
	var id string
	require.NoError(t, f.pool.QueryRow(t.Context(),
		"INSERT INTO categories(user_id, name, type) VALUES($1,'Groceries','expense') RETURNING id", f.ownerID).Scan(&id))
	return id
}

func (f draftTestFixture) historyEURAccount(t *testing.T) {
	t.Helper()
	_, err := f.pool.Exec(t.Context(), "UPDATE accounts SET currency = 'EUR' WHERE id = $1", f.shared)
	require.NoError(t, err)
}

func TestMCPTransactionHistoryFiltersAndPages(t *testing.T) {
	f := newDraftTestFixture(t)
	f.historyEURAccount(t)
	category := f.historyCategory(t)
	first := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.personal, "type": "expense", "amount": 5, "currency": "RUB",
		"categoryId": category, "date": "2026-12-01T00:00:00Z", "description": "CAFÉ 100%_ voucher",
		"tags": []string{"food", "travel"},
	})
	shared := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.shared, "type": "expense", "amount": 8, "currency": "EUR",
		"date": "2026-12-04T00:00:00Z", "description": "Café 100XY meal", "tags": []string{"travel"},
	})
	income := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.personal, "type": "income", "amount": 30, "currency": "RUB", "date": "2026-12-05T00:00:00Z",
	})
	transfer := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.personal, "toAccountId": f.shared, "type": "transfer", "amount": 40, "toAmount": 3,
		"currency": "RUB", "date": "2026-12-05T00:00:00Z", "description": "Family transfer",
	})
	require.Len(t, first.Tags, 2)
	tags := []string{first.Tags[0].ID, first.Tags[1].ID}

	owner := connectFinancialMCP(t, f, f.ownerID)
	other := connectFinancialMCP(t, f, f.otherID)
	type page struct {
		Transactions []historyTransaction
		Page, Limit  int
	}
	cases := []struct {
		name string
		args map[string]any
		want []string
	}{
		{"first page", map[string]any{"limit": 2}, []string{transfer.ID, income.ID}},
		{"second page", map[string]any{"limit": 2, "page": 2}, []string{shared.ID, first.ID}},
		{"empty page", map[string]any{"limit": 2, "page": 3}, []string{}},
		{"largest page size", map[string]any{"limit": 100}, []string{transfer.ID, income.ID, shared.ID, first.ID}},
		{"largest exact page", map[string]any{"limit": 100, "page": int(min(1<<53-1, int64(math.MaxInt/100)))}, []string{}},
		{"inclusive dates", map[string]any{"dateFrom": "2026-12-04", "dateTo": "2026-12-04"}, []string{shared.ID}},
		{"upper bound", map[string]any{"dateTo": "2026-12-01"}, []string{first.ID}},
		{"either transfer account", map[string]any{"accountIds": []string{f.shared}}, []string{transfer.ID, shared.ID}},
		{"types", map[string]any{"types": []string{"expense", "income"}}, []string{income.ID, shared.ID, first.ID}},
		{"category", map[string]any{"categoryIds": []string{category}}, []string{first.ID}},
		{"any tag", map[string]any{"tagIds": tags, "tagMode": "or"}, []string{shared.ID, first.ID}},
		{"tag mode defaults to any", map[string]any{"tagIds": tags}, []string{shared.ID, first.ID}},
		{"all tags", map[string]any{"tagIds": tags, "tagMode": "and"}, []string{first.ID}},
		{"literal description substring", map[string]any{"search": "café 100%_"}, []string{first.ID}},
		{"combined before pagination", map[string]any{"dateFrom": "2026-12-01", "accountIds": []string{f.personal},
			"types": []string{"expense"}, "categoryIds": []string{category}, "tagIds": tags, "search": "voucher", "limit": 1}, []string{first.ID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := callFinancialMCP[page](t, owner, listTransactionsTool, tc.args)
			require.NotNil(t, got.Transactions)
			ids := make([]string, 0, len(got.Transactions))
			for _, tx := range got.Transactions {
				ids = append(ids, tx.ID)
			}
			require.Equal(t, tc.want, ids)
			if number, ok := tc.args["page"]; ok {
				require.Equal(t, number, got.Page)
			} else {
				require.Equal(t, 1, got.Page)
			}
			if limit, ok := tc.args["limit"]; ok {
				require.Equal(t, limit, got.Limit)
			} else {
				require.Equal(t, 50, got.Limit)
			}
		})
	}

	visible := callFinancialMCP[page](t, other, listTransactionsTool, nil)
	require.Len(t, visible.Transactions, 2)
	require.Equal(t, transfer.ID, visible.Transactions[0].ID)
	require.Equal(t, shared.ID, visible.Transactions[1].ID)
	require.NotNil(t, visible.Transactions[0].Amount)
	require.Empty(t, callFinancialMCP[page](t, other, listTransactionsTool, map[string]any{"search": "voucher"}).Transactions)
	rejectFinancialMCP(t, other, listTransactionsTool, map[string]any{"userId": f.ownerID}, "userId")
}

func TestMCPTransactionHistoryDetailsAndAccess(t *testing.T) {
	f := newDraftTestFixture(t)
	f.historyEURAccount(t)
	category := f.historyCategory(t)
	private := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.personal, "type": "expense", "amount": 19.25, "currency": "RUB", "categoryId": category,
		"date": "2026-12-03T00:00:00Z", "description": "Private purchase", "tags": []string{"food"},
	})
	shared := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.shared, "type": "expense", "amount": 100, "currency": "EUR", "categoryId": category,
		"date": "2026-12-04T00:00:00Z", "description": "Family groceries", "tags": []string{"food"},
		"defaultCurrency": "RUB", "defaultCurrencyAmount": 12000,
		"shares": []map[string]any{{"userId": f.ownerID, "amount": 75}, {"userId": f.otherID, "amount": 25}},
	})
	transfer := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.personal, "toAccountId": f.shared, "type": "transfer", "amount": 12000, "toAmount": 100,
		"currency": "RUB", "date": "2026-12-05T00:00:00Z", "description": "Family transfer", "tags": []string{"internal"},
		"exchangeRate": 0.008333, "defaultCurrency": "USD", "defaultCurrencyAmount": 125, "categoryId": category,
	})

	owner := connectFinancialMCP(t, f, f.ownerID)
	other := connectFinancialMCP(t, f, f.otherID)
	args := func(id string) map[string]string { return map[string]string{"transactionId": id} }
	purchase := callFinancialMCP[historyTransaction](t, owner, getTransactionTool, args(private.ID))
	require.Equal(t, historyTransaction{
		ID: private.ID, Type: "expense", AccountID: f.personal, AccountName: "Private", Currency: "RUB",
		Amount: ptr.To(19.25), UserShareAmount: ptr.To(19.25), Description: "Private purchase",
		DefaultCurrency: "RUB", DefaultCurrencyAmount: ptr.To(19.25),
		CategoryID: category, CategoryName: "Groceries", Date: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), Tags: private.Tags,
	}, purchase)

	family := callFinancialMCP[historyTransaction](t, other, getTransactionTool, args(shared.ID))
	require.Equal(t, shared.Amount, family.Amount)
	require.Equal(t, "EUR", family.Currency)
	require.Equal(t, ptr.To(25.0), family.UserShareAmount)
	require.Equal(t, "RUB", family.DefaultCurrency)
	require.Equal(t, ptr.To(12000.0), family.DefaultCurrencyAmount)
	require.Equal(t, category, family.CategoryID)
	require.Equal(t, "Groceries", family.CategoryName)
	require.Equal(t, shared.Tags, family.Tags)
	require.Equal(t, ptr.To(75.0), callFinancialMCP[historyTransaction](t, owner, getTransactionTool, args(shared.ID)).UserShareAmount)

	outgoing := callFinancialMCP[historyTransaction](t, owner, getTransactionTool, args(transfer.ID))
	require.Equal(t, f.personal, outgoing.AccountID)
	require.Equal(t, "Private", outgoing.AccountName)
	require.Equal(t, ptr.To(12000.0), outgoing.Amount)
	require.Equal(t, "RUB", outgoing.Currency)
	require.Equal(t, f.shared, outgoing.ToAccountID)
	require.Equal(t, "Shared", outgoing.ToAccountName)
	require.Equal(t, ptr.To(100.0), outgoing.ToAmount)
	require.Equal(t, "EUR", outgoing.ToCurrency)
	require.Equal(t, "USD", outgoing.DefaultCurrency)
	require.Equal(t, ptr.To(125.0), outgoing.DefaultCurrencyAmount)
	require.Equal(t, "Groceries", outgoing.CategoryName)
	require.Equal(t, transfer.Tags, outgoing.Tags)
	require.False(t, outgoing.ReadOnly)

	incoming := callFinancialMCP[historyTransaction](t, other, getTransactionTool, args(transfer.ID))
	require.True(t, incoming.ReadOnly)
	require.Equal(t, outgoing.AccountName, incoming.AccountName)
	require.Equal(t, outgoing.ToAccountName, incoming.ToAccountName)
	require.Equal(t, outgoing.Description, incoming.Description)
	require.Equal(t, outgoing.ToAmount, incoming.ToAmount)
	require.Equal(t, outgoing.ToCurrency, incoming.ToCurrency)
	require.Equal(t, outgoing.Amount, incoming.Amount)
	require.Equal(t, outgoing.Currency, incoming.Currency)
	require.Empty(t, incoming.DefaultCurrency)
	require.Nil(t, incoming.DefaultCurrencyAmount)
	require.Nil(t, incoming.UserShareAmount)
	require.Empty(t, incoming.CategoryID)
	require.Empty(t, incoming.CategoryName)
	require.Empty(t, incoming.Tags)

	rejectFinancialMCP(t, other, getTransactionTool, args(private.ID), "unavailable")
	rejectFinancialMCP(t, owner, getTransactionTool, args(uuid.NewString()), "unavailable")
	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	rejectFinancialMCP(t, other, getTransactionTool, args(shared.ID), "unavailable")
	rejectFinancialMCP(t, other, getTransactionTool, args(transfer.ID), "unavailable")
}

func TestMCPTransactionHistorySameCurrencyTransfer(t *testing.T) {
	f := newDraftTestFixture(t)
	transfer := f.saveHistoryTransaction(t, map[string]any{
		"accountId": f.personal, "toAccountId": f.shared, "type": "transfer", "amount": 12.50,
		"currency": "RUB", "date": "2026-12-05T00:00:00Z",
	})
	require.Nil(t, transfer.ToAmount)
	other := connectFinancialMCP(t, f, f.otherID)
	got := callFinancialMCP[historyTransaction](t, other, getTransactionTool, map[string]string{"transactionId": transfer.ID})
	require.True(t, got.ReadOnly)
	require.Equal(t, ptr.To(12.50), got.Amount)
	require.Equal(t, ptr.To(12.50), got.ToAmount)
	require.Equal(t, "RUB", got.ToCurrency)
}

func TestMCPTransactionHistoryValidatesArguments(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	for _, tc := range []struct {
		field string
		value any
	}{
		{"dateFrom", "December"}, {"dateTo", "2026-02-30"},
		{"types", []string{"unknown"}}, {"tagMode", "xor"},
		{"accountIds", []string{"wrong"}}, {"categoryIds", []string{"wrong"}}, {"tagIds", []string{"wrong"}},
		{"limit", 101}, {"limit", 0}, {"page", 0}, {"page", math.MaxInt},
	} {
		rejectFinancialMCP(t, session, listTransactionsTool, map[string]any{tc.field: tc.value}, tc.field)
	}
	rejectFinancialMCP(t, session, listTransactionsTool, map[string]any{"dateFrom": "2026-12-02", "dateTo": "2026-12-01"}, "dateFrom")
	rejectFinancialMCP(t, session, listTransactionsTool, map[string]any{
		"page": min(1<<53, int64(math.MaxInt/100)+1), "limit": 100,
	}, "page")
	rejectFinancialMCP(t, session, getTransactionTool, map[string]string{"transactionId": "invalid"}, "transactionId")
}
