package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/service"
)

func TestMCPWorkflowBankImportFromTwoScreens(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	existing := f.createTransaction(t, f.shared, 90)
	row := func(screen string, position int, date, label string, amount int) map[string]any {
		return map[string]any{"accountId": f.shared, "type": "expense", "currency": "RUB", "date": date,
			"description": label, "signedAmount": -amount, "screenshotId": screen, "screenshotRow": position}
	}
	rows := []map[string]any{
		row("statement-page-1", 1, "2026-12-10", "Transit", 90),
		row("statement-page-1", 2, "2026-12-11", "Books", 500),
		row("statement-page-2", 1, "", "Coffee", 225),
		row("statement-page-2", 2, "2026-12-12", "Stationery", 70),
	}
	controls := []map[string]any{
		{"type": "expense", "currency": "RUB", "amount": "910"},
		{"type": "expense", "currency": "RUB", "amount": "590", "screenshotId": "statement-page-1"},
		{"type": "expense", "currency": "RUB", "amount": "320", "screenshotId": "statement-page-2"},
	}
	start := map[string]any{"rows": rows, "controls": controls}
	initial := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, start)
	require.NotEmpty(t, initial.PackageID)
	require.Equal(t, "https://wallet.example/transaction-draft-packages/"+initial.PackageID, initial.ReviewURL)
	require.Equal(t, 2, initial.NewRows)
	require.Equal(t, 2, initial.DisputedRows)
	path := draftPath + "/" + initial.PackageID
	var draft testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	require.JSONEq(t, string(initial.Review), string(draft.Diagnostics))
	var review service.BankImportDiagnostics
	require.NoError(t, json.Unmarshal(draft.Diagnostics, &review))
	require.Len(t, review.Rows, 4)
	require.Equal(t, model.BankImportPossibleDuplicate, review.Rows[0].Status)
	require.Len(t, review.Rows[0].Matches, 1)
	require.Equal(t, "transaction", review.Rows[0].Matches[0].Kind)
	require.Equal(t, model.BankImportNeedsClarification, review.Rows[2].Status)
	require.Equal(t, "statement-page-2", review.Rows[2].ScreenshotID)
	require.Equal(t, 1, review.Rows[2].ScreenshotRow)
	require.Len(t, review.Reconciliation, 3)
	require.Equal(t, "mismatch", review.Reconciliation[2].Status)
	require.Equal(t, "-25.0000", review.Reconciliation[2].Difference)

	correctedRows := append([]map[string]any(nil), rows...)
	correctedRows[2] = row("statement-page-2", 1, "2026-12-12", "Coffee", 250)
	refine := map[string]any{"packageId": initial.PackageID, "version": initial.Version, "rows": correctedRows, "controls": controls}
	refined := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, refine)
	require.Equal(t, initial.PackageID, refined.PackageID)
	require.Equal(t, initial.ReviewURL, refined.ReviewURL)
	require.Equal(t, initial.Version+1, refined.Version)
	require.Equal(t, 3, refined.NewRows)
	require.Equal(t, 1, refined.DisputedRows)
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	require.JSONEq(t, string(refined.Review), string(draft.Diagnostics))
	require.NoError(t, json.Unmarshal(draft.Diagnostics, &review))
	require.Len(t, review.Reconciliation, 3)
	require.Equal(t, "matched", review.Reconciliation[0].Status)
	require.Equal(t, "910.0000", review.Reconciliation[0].RecognizedAmount)
	require.Equal(t, "matched", review.Reconciliation[2].Status)
	require.Equal(t, 1, f.count(t))

	require.Len(t, draft.Proposals, 3)
	selection := confirmDraftBody(draft, 0, 1)
	var applied, repeated testDraft
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, selection, http.StatusOK, &applied)
	require.Equal(t, "draft", applied.Status)
	require.Len(t, applied.Proposals, 3)
	require.Equal(t, model.DraftApplied, applied.Proposals[0].Status)
	require.Equal(t, model.DraftApplied, applied.Proposals[1].Status)
	require.Equal(t, model.DraftPending, applied.Proposals[2].Status)
	require.Empty(t, applied.Proposals[2].AppliedTransactionID)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, selection, http.StatusOK, &repeated)
	require.Equal(t, applied.Version, repeated.Version)
	require.Equal(t, applied.Proposals, repeated.Proposals)
	require.JSONEq(t, string(applied.Diagnostics), string(repeated.Diagnostics))
	for _, args := range []map[string]any{start, refine} {
		retry := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
		require.Equal(t, initial.PackageID, retry.PackageID)
		require.Equal(t, applied.Version, retry.Version)
	}
	var written []testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions?account_ids="+f.shared, f.otherToken, nil, http.StatusOK, &written)
	require.Len(t, written, 3)
	require.Equal(t, 3, f.count(t))
	amounts := make(map[string]float64, len(written))
	for _, tx := range written {
		amounts[tx.ID] = tx.Amount
	}
	require.Equal(t, map[string]float64{
		existing.ID: 90, applied.Proposals[0].AppliedTransactionID: 500, applied.Proposals[1].AppliedTransactionID: 250,
	}, amounts)
}

func TestMCPWorkflowExpenseCostThroughConfirmation(t *testing.T) {
	f := newCostDraftFixture(t)
	session := connectFinancialMCP(t, f.draftTestFixture, f.otherID)
	var eur string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,initial_balance_date)
		VALUES($1,'EUR','personal','EUR','2026-01-01') RETURNING id`, f.otherID).Scan(&eur))
	transferToEUR := f.operation(t, f.amd, &eur, "transfer", "AMD", 5000, ptr.To(50.0), 4, 11, "")
	selected := f.operation(t, eur, nil, "expense", "EUR", 40, nil, 5, 10, "Museum and tour")
	unselected := f.operation(t, eur, nil, "expense", "EUR", 10, nil, 6, 10, "Lunch")
	partial := f.operation(t, eur, nil, "expense", "EUR", 5, nil, 7, 10, "Unfunded expense")
	_, err := f.pool.Exec(t.Context(), `UPDATE transactions SET default_currency='RUB',default_currency_amount=amount*50,
		exchange_rate=.02 WHERE id IN ($1,$2,$3)`, selected, unselected, partial)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `INSERT INTO transaction_shares(transaction_id,user_id,amount,is_custom)
		VALUES ($1,$4,40,true),($2,$4,10,true),($3,$4,5,true)`, selected, unselected, partial, f.otherID)
	require.NoError(t, err)
	period := map[string]any{"dateFrom": "2026-12-01", "dateTo": "2026-12-31", "accountIds": []string{eur}}
	type category struct {
		Amount         float64
		MissingAmounts int
	}
	summary := callFinancialMCP[struct {
		Currency   string
		DateFrom   time.Time
		DateTo     time.Time
		Categories []category
	}](t, session, summaryTool, period)
	require.Equal(t, "RUB", summary.Currency)
	require.Equal(t, time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC), summary.DateFrom)
	require.Equal(t, time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC), summary.DateTo)
	require.Equal(t, []category{{Amount: 2750}}, summary.Categories)
	assertMCPWorkflowCost(t, f, session, period, transferToEUR, selected, partial)

	link := callFinancialMCP[mcpDraftLink](t, session, prepareTool, period)
	require.Equal(t, "https://wallet.example/transaction-draft-packages/"+link.PackageID, link.ReviewURL)
	path := draftPath + "/" + link.PackageID
	var draft testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	require.Len(t, draft.Proposals, 3)
	require.NotNil(t, draft.Proposals[0].After)
	require.NotNil(t, draft.Proposals[1].After)
	require.Equal(t, ptr.To(1275.2941), draft.Proposals[0].After.DefaultCurrencyAmount)
	require.Equal(t, ptr.To(294.1176), draft.Proposals[1].After.DefaultCurrencyAmount)
	require.Equal(t, model.DraftSkipped, draft.Proposals[2].Status)
	readExpense := func(id string) testDraftTransaction {
		t.Helper()
		var tx testDraftTransaction
		f.call(t, http.MethodGet, "/api/transactions/"+id, f.otherToken, nil, http.StatusOK, &tx)
		return tx
	}
	before, otherBefore, partialBefore := readExpense(selected), readExpense(unselected), readExpense(partial)
	require.Equal(t, ptr.To(2000.0), before.DefaultCurrencyAmount)

	f.call(t, http.MethodPatch, "/api/transactions/"+f.firstTransfer, f.otherToken,
		map[string]any{"amount": 1120}, http.StatusOK, nil)
	var rejected struct {
		Conflicts []struct {
			ProposalID string
			Reason     model.DraftConflictReason
		}
	}
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, &rejected)
	require.Len(t, rejected.Conflicts, 1)
	require.Equal(t, draft.Proposals[0].ID, rejected.Conflicts[0].ProposalID)
	require.Equal(t, model.DraftCostStale, rejected.Conflicts[0].Reason)
	require.Equal(t, before, readExpense(selected))

	var refreshed, applied, historyItem testDraft
	f.call(t, http.MethodPost, path+"/refresh-expense-cost", f.otherToken,
		map[string]any{"version": draft.Version}, http.StatusOK, &refreshed)
	require.NotEqual(t, draft.ID, refreshed.ID)
	require.Len(t, refreshed.Proposals, 3)
	require.NotNil(t, refreshed.Proposals[0].After)
	require.Equal(t, ptr.To(1395.2941), refreshed.Proposals[0].After.DefaultCurrencyAmount)
	require.Equal(t, model.DraftPending, refreshed.Proposals[1].Status)
	require.Equal(t, before, readExpense(selected))
	path = draftPath + "/" + refreshed.ID
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirmDraftBody(refreshed, 0), http.StatusOK, &applied)
	require.Equal(t, "applied", applied.Status)
	require.Len(t, applied.Proposals, 3)
	require.Equal(t, selected, applied.Proposals[0].AppliedTransactionID)
	require.Equal(t, model.DraftSkipped, applied.Proposals[1].Status)
	var totals struct {
		Applied struct {
			Count int
			After string
		}
	}
	require.NoError(t, json.Unmarshal(applied.Diagnostics, &totals))
	require.Equal(t, 1, totals.Applied.Count)
	require.Equal(t, "1395.2941", totals.Applied.After)
	require.Equal(t, otherBefore, readExpense(unselected))
	require.Equal(t, partialBefore, readExpense(partial))
	before.DefaultCurrencyAmount = ptr.To(1395.2941)
	before.Revision++
	require.Equal(t, before, readExpense(selected))

	var history []testDraft
	f.call(t, http.MethodGet, draftPath, f.otherToken, nil, http.StatusOK, &history)
	require.Len(t, history, 2)
	require.Equal(t, refreshed.ID, history[0].ID)
	require.Equal(t, "applied", history[0].Status)
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &historyItem)
	require.Equal(t, applied, historyItem)
}

func assertMCPWorkflowCost(t *testing.T, f costDraftFixture, session *mcp.ClientSession, period map[string]any, transferToEUR, selected, partial string) {
	t.Helper()
	type expense struct {
		expensecost.Details
		ExpenseID string
	}
	report := callFinancialMCP[struct {
		BaseCurrency string
		Expenses     []expense
	}](t, session, costTool, period)
	require.Equal(t, "RUB", report.BaseCurrency)
	require.Len(t, report.Expenses, 3)
	first, missing := report.Expenses[0], report.Expenses[2]
	require.Equal(t, selected, first.ExpenseID)
	require.Equal(t, 40.0, first.NativeAmount)
	require.Equal(t, ptr.To(1275.2941), first.StorageBaseAmount)
	require.Len(t, first.Parts, 2)
	for index, want := range []struct {
		amount, cost, rubToAMD float64
		funding                string
	}{
		{32, 1040, 3200.0 / 1040, f.firstTransfer},
		{8, 800.0 / 3.4, 3.4, f.secondTransfer},
	} {
		part := first.Parts[index]
		require.Equal(t, want.amount, part.Amount)
		require.NotNil(t, part.BaseAmount)
		require.InDelta(t, want.cost, *part.BaseAmount, 0.000001)
		require.Len(t, part.Sources, 2)
		funding, onward := part.Sources[0], part.Sources[1]
		require.Equal(t, want.funding, funding.TransferID)
		require.Equal(t, transferToEUR, onward.TransferID)
		require.NotNil(t, funding.Rate)
		require.Equal(t, "RUB", funding.Rate.FromCurrency)
		require.Equal(t, "AMD", funding.Rate.ToCurrency)
		require.InDelta(t, want.rubToAMD, funding.Rate.ToPerFrom, 0.000001)
		require.NotNil(t, onward.Rate)
		require.Equal(t, "AMD", onward.Rate.FromCurrency)
		require.Equal(t, "EUR", onward.Rate.ToCurrency)
		require.Equal(t, 0.01, onward.Rate.ToPerFrom)
	}
	fees := first.Parts[0].Sources[0].Fees
	require.Len(t, fees, 1)
	require.Equal(t, f.fee, fees[0].ExpenseID)
	require.Equal(t, "RUB", fees[0].Currency)
	require.Equal(t, ptr.To(40.0), fees[0].Amount)
	require.Empty(t, first.Parts[1].Sources[0].Fees)
	require.Equal(t, partial, missing.ExpenseID)
	require.Equal(t, 5.0, missing.UnknownAmount)
	require.Nil(t, missing.StorageBaseAmount)
	require.Len(t, missing.Issues, 1)
	require.Equal(t, model.ExpenseCostInsufficient, missing.Issues[0].Code)
}
