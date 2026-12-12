package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBankDraftEstimateUsesKnownMovementsWithoutApplying(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{
		{"accountId": f.shared, "currency": "RUB", "type": "expense", "signedAmount": -20},
		{"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "income", "signedAmount": 10},
		{"accountId": f.shared, "currency": "RUB", "type": "expense"},
		{"accountId": f.shared, "toAccountId": f.personal, "currency": "RUB", "type": "transfer", "signedAmount": -50},
	}})
	path := draftPath + "/" + link.PackageID
	version := map[string]any{"version": link.Version}
	estimate := func(want map[string]string) {
		t.Helper()
		var rows []struct{ AccountID, Projected string }
		f.call(t, http.MethodPost, path+"/balance-estimate", f.ownerToken, version, http.StatusOK, &rows)
		projected := make(map[string]string, len(rows))
		for _, row := range rows {
			projected[row.AccountID] = row.Projected
		}
		require.Equal(t, want, projected)
	}
	estimate(map[string]string{f.shared: "-60.0000", f.personal: "50.0000"})
	f.call(t, http.MethodPost, path+"/balance-estimate", f.otherToken, version, http.StatusNotFound, nil)
	f.call(t, http.MethodPost, path+"/balance-preview", f.ownerToken, version, http.StatusConflict, nil)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, version, http.StatusConflict, nil)
	require.Zero(t, f.count(t))

	var updated testDraft
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.ownerToken, map[string]any{"version": link.Version, "excluded": true}, http.StatusOK, &updated)
	f.call(t, http.MethodPost, path+"/balance-estimate", f.ownerToken, version, http.StatusConflict, nil)
	version["version"] = updated.Version
	estimate(map[string]string{f.shared: "-40.0000", f.personal: "50.0000"})
	require.Zero(t, f.count(t))
}

func TestBankDraftValidatesPreviouslyExcludedRowFromCurrentFields(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{
		{"accountId": f.shared, "currency": "RUB", "type": "income", "date": "2026-12-04", "signedAmount": 150},
		{"accountId": f.shared, "currency": "RUB", "type": "income", "date": "2026-12-04", "signedAmount": 20},
	}})
	_, err := f.pool.Exec(t.Context(), `UPDATE transaction_draft_packages SET
		bank_import_state = jsonb_set(bank_import_state, '{Rows}', '{"1":{"Decision":"legacy_review"}}'),
		diagnostics = jsonb_set(jsonb_set(diagnostics, '{rows,1,proposalPosition}', '1'), '{rows,0}', (diagnostics#>'{rows,0}') - 'proposalPosition' ||
			'{"status":"needs_clarification","selected":true,"reasons":["legacy_exclusion_needs_decision"]}'::jsonb),
		proposals = proposals - 0
		WHERE id = $1`, link.PackageID)
	require.NoError(t, err)
	path := draftPath + "/" + link.PackageID
	body := map[string]any{"version": link.Version}
	f.call(t, http.MethodPost, path+"/balance-preview", f.ownerToken, body, http.StatusOK, nil)
	require.Zero(t, f.count(t))
	var open testDraft
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &open)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(open, 0), http.StatusOK, nil)
	require.Equal(t, 2, f.count(t))
}

func TestBankDraftEstimateUsesOnlyKnownCrossCurrencyTransferSides(t *testing.T) {
	f := newDraftTestFixture(t)
	_, err := f.pool.Exec(t.Context(), "UPDATE accounts SET currency = 'USD' WHERE id = $1", f.personal)
	require.NoError(t, err)
	session := connectFinancialMCP(t, f, f.ownerID)
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{
		{"accountId": f.shared, "toAccountId": f.personal, "currency": "RUB", "toCurrency": "USD", "type": "transfer", "signedAmount": -100},
		{"accountId": f.shared, "toAccountId": f.personal, "currency": "RUB", "toCurrency": "USD", "type": "transfer", "signedAmount": -200, "toAmount": 2.5},
		{"accountId": f.shared, "toAccountId": f.personal, "currency": "RUB", "toCurrency": "USD", "type": "transfer", "signedAmount": -30, "toAmount": -1},
		{"accountId": f.shared, "toAccountId": f.personal, "currency": "RUB", "toCurrency": "USD", "type": "transfer", "toAmount": 5},
	}})
	var balances []struct{ AccountID, Currency, Projected string }
	f.call(t, http.MethodPost, draftPath+"/"+link.PackageID+"/balance-estimate", f.ownerToken, map[string]any{"version": link.Version}, http.StatusOK, &balances)
	require.ElementsMatch(t, []struct{ AccountID, Currency, Projected string }{
		{f.shared, "RUB", "-330.0000"}, {f.personal, "USD", "7.5000"},
	}, balances)
}
