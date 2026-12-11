package main

import (
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

const accountBalancesTool = "get_account_balances"

type testMCPBalance struct {
	Native          float64
	Display         float64
	TotalNative     float64
	TotalDisplay    float64
	DisplayCurrency string
}

type testMCPAccountBalance struct {
	ID         string
	Name       string
	Currency   string
	AccessMode string
	Kind       string
	Balance    *testMCPBalance
}

func TestMCPAccountBalances(t *testing.T) {
	f := newDraftTestFixture(t)
	ctx := t.Context()
	_, err := f.pool.Exec(ctx, "UPDATE users SET default_currency = 'EUR' WHERE id = $1", f.otherID)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, "UPDATE accounts SET currency = 'EUR', initial_balance = 50 WHERE id = $1", f.personal)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, "UPDATE accounts SET initial_balance = 1000 WHERE id = $1", f.shared)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, "INSERT INTO exchange_rates (base_currency, quote_currency, rate) VALUES ('USD', 'EUR', 0.8), ('USD', 'RUB', 80)")
	require.NoError(t, err)
	owner := connectFinancialMCP(t, f, f.ownerID)
	other := connectFinancialMCP(t, f, f.otherID)
	read := func(session *mcp.ClientSession, webToken, currency string) map[string]testMCPBalance {
		t.Helper()
		path := "/api/accounts"
		var args map[string]string
		if currency != "" {
			path += "?currency=" + currency
			args = map[string]string{"currency": currency}
		}
		var web []testMCPAccountBalance
		f.call(t, http.MethodGet, path, webToken, nil, http.StatusOK, &web)
		payload := callFinancialMCP[struct{ Accounts []testMCPAccountBalance }](t, session, accountBalancesTool, args)
		require.NotNil(t, payload.Accounts)
		require.Equal(t, web, payload.Accounts)
		balances := make(map[string]testMCPBalance, len(web))
		for _, account := range payload.Accounts {
			require.NotNil(t, account.Balance)
			balances[account.ID] = *account.Balance
		}
		return balances
	}

	require.Equal(t, map[string]testMCPBalance{
		f.personal: {Native: 50, Display: 50, TotalNative: 50, TotalDisplay: 50, DisplayCurrency: "EUR"},
		f.shared:   {Native: 500, Display: 5, TotalNative: 1000, TotalDisplay: 10, DisplayCurrency: "EUR"},
	}, read(owner, f.ownerToken, "EUR"))
	require.Equal(t, map[string]testMCPBalance{
		f.shared: {Native: 500, Display: 5, TotalNative: 1000, TotalDisplay: 10, DisplayCurrency: "EUR"},
	}, read(other, f.otherToken, ""))
	require.Equal(t, map[string]testMCPBalance{
		f.shared: {Native: 500, Display: 6.25, TotalNative: 1000, TotalDisplay: 12.5, DisplayCurrency: "USD"},
	}, read(other, f.otherToken, "USD"))
	rejectFinancialMCP(t, other, accountBalancesTool, map[string]string{"currency": "invalid"}, "3-letter ISO code")
	rejectFinancialMCP(t, other, accountBalancesTool, map[string]string{"userId": f.ownerID}, "userId")

	f.createTransaction(t, f.shared, 200)
	require.Equal(t, map[string]testMCPBalance{
		f.shared: {Native: 400, Display: 4, TotalNative: 800, TotalDisplay: 8, DisplayCurrency: "EUR"},
	}, read(other, f.otherToken, ""))

	require.NoError(t, f.accounts.RemoveMember(ctx, f.shared, f.otherID))
	require.Empty(t, read(other, f.otherToken, ""))
	f.call(t, http.MethodDelete, "/api/accounts/"+f.personal, f.ownerToken, nil, http.StatusNoContent, nil)
	require.Equal(t, map[string]testMCPBalance{
		f.shared: {Native: 400, Display: 4, TotalNative: 800, TotalDisplay: 8, DisplayCurrency: "EUR"},
	}, read(owner, f.ownerToken, "EUR"))
}
