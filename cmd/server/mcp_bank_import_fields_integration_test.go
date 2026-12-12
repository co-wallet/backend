package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

const editBankImportTool = "edit_bank_import_row"

func TestMCPBankImportPreparesTransactionFields(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	var category string
	require.NoError(t, f.pool.QueryRow(t.Context(), "INSERT INTO categories(user_id,name,type) VALUES($1,'Groceries','expense') RETURNING id", f.ownerID).Scan(&category))
	input := map[string]any{"rows": []map[string]any{
		{
			"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -45.25,
			"categoryId": category, "tags": []string{"Groceries", "Work"}, "exchangeRate": 0.015,
			"defaultCurrency": "USD", "defaultCurrencyAmount": 0.6788,
			"shares": []map[string]any{{"userId": f.ownerID, "amount": 20.25}, {"userId": f.otherID, "amount": 25}},
		},
		{"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "expense", "signedAmount": -25, "categoryId": category},
	}}
	prepared := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, input)
	require.Equal(t, prepared, callFinancialMCP[mcpBankDraft](t, session, bankImportTool, input))
	require.Equal(t, 2, prepared.NewRows)
	rows := bankRows(t, prepared.Review).Rows
	row := rows[0]
	require.Equal(t, ptr.To(category), row.CategoryID)
	require.Equal(t, []string{"Groceries", "Work"}, row.Tags)
	require.Equal(t, ptr.To(0.015), row.ExchangeRate)
	require.Equal(t, ptr.To("USD"), row.DefaultCurrency)
	require.Equal(t, ptr.To(0.6788), row.DefaultCurrencyAmount)
	require.Len(t, row.Shares, 2)
	require.Equal(t, f.ownerID, row.Shares[0].UserID)
	require.Equal(t, 20.25, row.Shares[0].Amount)
	require.Equal(t, ptr.To(category), rows[1].CategoryID)
	require.Empty(t, rows[1].Tags)
	require.Zero(t, f.count(t))

	var applied testDraft
	f.call(t, http.MethodPost, draftPath+"/"+prepared.PackageID+"/confirm", f.ownerToken, map[string]any{"version": prepared.Version}, http.StatusOK, &applied)
	require.Len(t, applied.Proposals, 2)
	var persisted struct {
		testDraftTransaction
		CategoryID, DefaultCurrency string
	}
	f.call(t, http.MethodGet, "/api/transactions/"+applied.Proposals[0].AppliedTransactionID, f.ownerToken, nil, http.StatusOK, &persisted)
	require.Equal(t, category, persisted.CategoryID)
	require.Equal(t, "USD", persisted.DefaultCurrency)
	require.Equal(t, ptr.To(0.015), persisted.ExchangeRate)
	require.Equal(t, ptr.To(0.6788), persisted.DefaultCurrencyAmount)
	require.ElementsMatch(t, []struct{ Name string }{{"groceries"}, {"work"}}, persisted.Tags)
	require.ElementsMatch(t, []struct{ Amount float64 }{{20.25}, {25}}, persisted.Shares)
}

func TestMCPBankImportKeepsIndividuallySuppliedFields(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	fields := []struct {
		name  string
		value any
	}{
		{"tags", []string{"Work"}},
		{"exchangeRate", 0.015},
		{"defaultCurrency", "USD"},
		{"defaultCurrencyAmount", 0.375},
		{"shares", []map[string]any{{"userId": f.ownerID, "amount": 25}}},
	}
	rows := make([]map[string]any, 0, len(fields))
	for _, field := range fields {
		rows = append(rows, map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-11",
			"type": "expense", "signedAmount": -25, "description": field.name, field.name: field.value})
	}
	prepared := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": rows})
	var review struct{ Rows []map[string]json.RawMessage }
	require.NoError(t, json.Unmarshal(prepared.Review, &review))
	require.Len(t, review.Rows, len(fields))
	for i, field := range fields {
		want, err := json.Marshal(field.value)
		require.NoError(t, err)
		require.JSONEq(t, string(want), string(review.Rows[i][field.name]), field.name)
	}
}

func TestMCPEditsBankImportRowFields(t *testing.T) {
	f := newDraftTestFixture(t)
	owner := connectFinancialMCP(t, f, f.ownerID)
	other := connectFinancialMCP(t, f, f.otherID)
	var category string
	require.NoError(t, f.pool.QueryRow(t.Context(), "INSERT INTO categories(user_id,name,type) VALUES($1,'Wages','income') RETURNING id", f.ownerID).Scan(&category))
	submission := map[string]any{"rows": []map[string]any{{
		"accountId": f.personal, "currency": "RUB", "date": "2026-12-10", "type": "expense", "signedAmount": -20,
		"bank": "Example", "bankOperationId": "operation-1", "screenshotId": "sheet", "screenshotRow": 4, "tags": []string{"Original"},
	}}}
	prepared := callFinancialMCP[mcpBankDraft](t, owner, bankImportTool, submission)
	patch := map[string]any{"packageId": prepared.PackageID, "version": prepared.Version, "position": 1,
		"row": map[string]any{
			"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "income", "signedAmount": 55,
			"description": "Salary", "categoryId": category, "tags": []string{"Work"}, "exchangeRate": 0.02,
			"defaultCurrency": "USD", "defaultCurrencyAmount": 1.1,
			"shares": []map[string]any{{"userId": f.ownerID, "amount": 35}, {"userId": f.otherID, "amount": 20}},
		},
	}
	updated := callFinancialMCP[mcpBankDraft](t, owner, editBankImportTool, patch)
	require.Equal(t, prepared.Version+1, updated.Version)
	require.Equal(t, prepared.ReviewURL, updated.ReviewURL)
	require.Equal(t, updated, callFinancialMCP[mcpBankDraft](t, owner, bankImportTool, submission))
	rejectFinancialMCP(t, owner, editBankImportTool, patch, "changed")
	patch["version"] = updated.Version
	rejectFinancialMCP(t, other, editBankImportTool, patch, "unavailable")
	read := callFinancialMCP[struct{ Diagnostics json.RawMessage }](t, owner, getDraftTool, map[string]any{"packageId": updated.PackageID})
	saved := bankRows(t, read.Diagnostics).Rows[0]
	require.Equal(t, f.shared, saved.AccountID)
	require.Equal(t, model.TransactionTypeIncome, saved.Type)
	require.Equal(t, "2026-12-11", saved.Date.Format("2006-01-02"))
	require.Equal(t, ptr.To(55.0), saved.SignedAmount)
	require.Equal(t, "Salary", saved.Description)
	require.Equal(t, ptr.To(category), saved.CategoryID)
	require.Equal(t, []string{"Work"}, saved.Tags)
	require.Equal(t, ptr.To(0.02), saved.ExchangeRate)
	require.Equal(t, ptr.To("USD"), saved.DefaultCurrency)
	require.Equal(t, ptr.To(1.1), saved.DefaultCurrencyAmount)
	require.Len(t, saved.Shares, 2)
	require.Equal(t, "operation-1", saved.BankOperationID)
	require.Equal(t, "sheet", saved.ScreenshotID)
	require.Equal(t, 4, saved.ScreenshotRow)
	require.Zero(t, f.count(t))

	patch["row"] = map[string]any{
		"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "transfer", "signedAmount": -55,
		"toAccountId": f.personal, "toCurrency": "RUB", "toAmount": 55,
	}
	transferred := callFinancialMCP[mcpBankDraft](t, owner, editBankImportTool, patch)
	transfer := bankRows(t, transferred.Review).Rows[0]
	require.Equal(t, model.TransactionTypeTransfer, transfer.Type)
	require.Equal(t, f.personal, transfer.ToAccountID)
	require.Equal(t, "RUB", transfer.ToCurrency)
	require.Equal(t, ptr.To(55.0), transfer.ToAmount)
	require.Nil(t, transfer.CategoryID)
	require.Empty(t, transfer.Tags)
	require.Nil(t, transfer.ExchangeRate)
	require.Nil(t, transfer.DefaultCurrency)
	require.Nil(t, transfer.DefaultCurrencyAmount)
	require.Empty(t, transfer.Shares)
	require.Equal(t, "operation-1", transfer.BankOperationID)
	require.Zero(t, f.count(t))

	var applied testDraft
	f.call(t, http.MethodPost, draftPath+"/"+transferred.PackageID+"/confirm", f.ownerToken, map[string]any{"version": transferred.Version}, http.StatusOK, &applied)
	patch["version"] = applied.Version
	rejectFinancialMCP(t, owner, editBankImportTool, patch, "changed")
	require.Equal(t, 1, f.count(t))
}
