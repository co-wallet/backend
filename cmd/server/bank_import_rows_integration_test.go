package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/service"
)

func bankRows(t *testing.T, data json.RawMessage) service.BankImportDiagnostics {
	t.Helper()
	var report service.BankImportDiagnostics
	require.NoError(t, json.Unmarshal(data, &report))
	return report
}

func TestMCPBankImportKeepsRowsAndReviewDecisions(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := func(kind, name, screen string, pos, amount int) map[string]any {
		return map[string]any{"accountId": f.shared, "date": "2026-12-11", "currency": "RUB", "type": kind,
			"description": name, "signedAmount": amount, "screenshotId": screen, "screenshotRow": pos}
	}
	income := row("income", "Поступление", "page-a", 1, 155)
	income["bank"], income["bankOperationId"], income["excluded"] = "Bank", "income-155", true
	cash := row("transfer", "Выдача наличных", "page-a", 2, -75)
	cash["toAccountId"] = f.personal
	transfer := row("transfer", "Между счетами", "page-b", 1, -45)
	unreadable := map[string]any{"accountId": f.shared, "description": "Нечитаемая дата", "screenshotId": "page-b", "screenshotRow": 2, "excluded": true}
	contradictory := row("expense", "Спорный тип", "page-b", 3, 11)
	exact := row("income", "Поступление", "page-c", 1, 155)
	exact["bank"], exact["bankOperationId"] = "Bank", "income-155"
	possible := row("income", "Поступление", "page-d", 1, 155)
	possible["includePossibleDuplicate"] = true
	rows := []map[string]any{income, cash, transfer, unreadable, contradictory, exact, possible}
	args := map[string]any{"rows": rows}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	path := draftPath + "/" + link.PackageID
	report := bankRows(t, link.Review)
	require.Len(t, report.Rows, len(rows))
	require.Equal(t, 2, link.NewRows)
	require.Equal(t, model.BankImportSelected, report.Rows[0].Status)
	require.Equal(t, ptr.To(155.0), report.Rows[0].SignedAmount)
	require.Equal(t, model.BankImportSelected, report.Rows[1].Status)
	require.Equal(t, ptr.To(-75.0), report.Rows[1].SignedAmount)
	require.Equal(t, f.personal, report.Rows[1].ToAccountID)
	require.Equal(t, []string{"destination_account_required"}, report.Rows[2].Reasons)
	require.Equal(t, model.BankImportNeedsClarification, report.Rows[3].Status)
	require.Equal(t, "page-b", report.Rows[3].ScreenshotID)
	require.Equal(t, 2, report.Rows[3].ScreenshotRow)
	require.Equal(t, f.shared, report.Rows[3].AccountID)
	require.Equal(t, "Нечитаемая дата", report.Rows[3].Description)
	require.ElementsMatch(t, []string{"invalid_currency", "invalid_type", "invalid_date", "invalid_amount"}, report.Rows[3].Reasons)
	require.Equal(t, []string{"sign_mismatch"}, report.Rows[4].Reasons)
	require.Equal(t, ptr.To(11.0), report.Rows[4].SignedAmount)
	require.Equal(t, model.BankImportAlreadyAccounted, report.Rows[5].Status)
	require.Equal(t, "same_bank_operation", report.Rows[5].Matches[0].Reason)
	require.Equal(t, model.BankImportPossibleDuplicate, report.Rows[6].Status)
	require.Equal(t, "same_details", report.Rows[6].Matches[0].Reason)

	patch := func(pos string, version int64, field string, value any) testDraft {
		t.Helper()
		var out testDraft
		f.call(t, http.MethodPatch, path+"/bank-rows/"+pos, f.ownerToken, map[string]any{"version": version, field: value}, http.StatusOK, &out)
		return out
	}
	excluded := patch("3", link.Version, "excluded", true)
	require.Equal(t, model.BankImportExcluded, bankRows(t, excluded.Diagnostics).Rows[2].Status)
	restored := patch("3", excluded.Version, "excluded", false)
	require.Equal(t, model.BankImportNeedsClarification, bankRows(t, restored.Diagnostics).Rows[2].Status)
	restored = patch("7", restored.Version, "excluded", false)
	require.Equal(t, model.BankImportSelected, bankRows(t, restored.Diagnostics).Rows[6].Status)
	correction := map[string]any{"accountId": f.shared, "type": "income", "currency": "RUB", "description": "Отдельное поступление", "signedAmount": 155}
	corrected := patch("7", restored.Version, "row", correction)
	require.Equal(t, model.BankImportNeedsClarification, bankRows(t, corrected.Diagnostics).Rows[6].Status)
	correction["date"] = "2026-12-11"
	corrected = patch("7", corrected.Version, "row", correction)
	income["excluded"] = false
	retry := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, args)
	require.Equal(t, corrected.Version, retry.Version)
	require.Equal(t, link.PackageID, retry.PackageID)
	current := bankRows(t, retry.Review)
	require.Equal(t, "Отдельное поступление", current.Rows[6].Description)
	require.Equal(t, model.BankImportSelected, current.Rows[6].Status)
	require.Equal(t, model.BankImportNeedsClarification, current.Rows[2].Status)

	unreadable["description"] = "Добавлен читаемый текст"
	revisionArgs := map[string]any{"packageId": link.PackageID, "version": corrected.Version, "rows": rows}
	revised := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, revisionArgs)
	require.Equal(t, corrected.Version+1, revised.Version)
	current = bankRows(t, revised.Review)
	require.Equal(t, "Добавлен читаемый текст", current.Rows[3].Description)
	require.Equal(t, "Отдельное поступление", current.Rows[6].Description)
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &corrected)

	selection := confirmDraftBody(corrected, 0, 1)
	var applied, repeated testDraft
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, selection, http.StatusOK, &applied)
	require.Equal(t, "draft", applied.Status)
	require.Equal(t, model.DraftPending, applied.Proposals[2].Status)
	require.Equal(t, model.BankImportApplied, bankRows(t, applied.Diagnostics).Rows[0].Status)
	require.Equal(t, 2, f.count(t))
	corrected = patch("3", applied.Version, "row", map[string]any{"accountId": f.shared, "type": "transfer", "currency": "RUB",
		"date": "2026-12-11", "description": "Между счетами", "signedAmount": -45, "toAccountId": f.personal})
	require.Equal(t, model.BankImportSelected, bankRows(t, corrected.Diagnostics).Rows[2].Status)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, selection, http.StatusOK, &repeated)
	require.Equal(t, corrected.Version, repeated.Version)
	require.Equal(t, corrected.Proposals[0].AppliedTransactionID, repeated.Proposals[0].AppliedTransactionID)
	require.Equal(t, corrected.Proposals[1].AppliedTransactionID, repeated.Proposals[1].AppliedTransactionID)
	require.JSONEq(t, string(corrected.Diagnostics), string(repeated.Diagnostics))
	require.Equal(t, 2, f.count(t))
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(corrected, 2, 3), http.StatusOK, &applied)
	require.Equal(t, 4, f.count(t))
	require.Equal(t, "draft", applied.Status)
}

func TestBankImportLegacyExclusionRequiresDecision(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{{
		"accountId": f.shared, "screenshotId": "old-screen", "screenshotRow": 2, "description": "Old receipt",
	}}})
	_, err := f.pool.Exec(t.Context(), `UPDATE transaction_draft_packages SET
		bank_import_state = jsonb_set(bank_import_state - 'Rows', '{Submission,Rows,0,Excluded}', 'true'),
		diagnostics = jsonb_set(diagnostics, '{rows,0}', (diagnostics#>'{rows,0}') - 'screenshotId' ||
			'{"status":"excluded","reasons":["invalid_date","excluded_by_user"]}'::jsonb)
		WHERE id = $1`, link.PackageID)
	require.NoError(t, err)
	path := draftPath + "/" + link.PackageID
	var draft testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	legacy := bankRows(t, draft.Diagnostics).Rows[0]
	require.Equal(t, model.BankImportNeedsClarification, legacy.Status)
	require.Contains(t, legacy.Reasons, "legacy_exclusion_needs_decision")
	require.Equal(t, "old-screen", legacy.ScreenshotID)
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.otherToken, map[string]any{"version": draft.Version, "excluded": false}, http.StatusOK, &draft)
	restored := bankRows(t, draft.Diagnostics).Rows[0]
	require.Equal(t, model.BankImportNeedsClarification, restored.Status)
	require.Contains(t, restored.Reasons, "invalid_date")
	require.NotContains(t, restored.Reasons, "legacy_exclusion_needs_decision")
}

func TestBankImportRestoredExactSourceCannotBeConfirmedTwice(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	input := func(description string) map[string]any {
		return map[string]any{"rows": []map[string]any{{"accountId": f.shared, "date": "2026-12-11", "currency": "RUB",
			"type": "expense", "description": description, "signedAmount": -90, "screenshotId": "same-image", "screenshotRow": 1}}}
	}
	var first, restored testDraft
	a := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, input("Market"))
	b := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, input("Market shop"))
	pathA, pathB := draftPath+"/"+a.PackageID, draftPath+"/"+b.PackageID
	require.Equal(t, model.BankImportAlreadyAccounted, bankRows(t, b.Review).Rows[0].Status)
	f.call(t, http.MethodGet, pathA, f.ownerToken, nil, http.StatusOK, &first)
	f.call(t, http.MethodPatch, pathB+"/bank-rows/1", f.ownerToken, map[string]any{"version": b.Version, "excluded": false}, http.StatusOK, &restored)
	require.Equal(t, model.BankImportSelected, bankRows(t, restored.Diagnostics).Rows[0].Status)
	type response struct {
		path  string
		draft testDraft
		code  int
	}
	done := make(chan response, 2)
	for path, draft := range map[string]testDraft{pathA: first, pathB: restored} {
		body, err := json.Marshal(confirmDraftBody(draft, 0))
		require.NoError(t, err)
		go func() {
			result := f.request(http.MethodPost, path+"/confirm", f.ownerToken, body)
			done <- response{path, draft, result.Code}
		}()
	}
	firstResult, secondResult := <-done, <-done
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, []int{firstResult.code, secondResult.code})
	loser := firstResult
	if firstResult.code == http.StatusOK {
		loser = secondResult
	}
	conflict := f.call(t, http.MethodPost, loser.path+"/balance-preview", f.ownerToken, confirmDraftBody(loser.draft, 0), http.StatusConflict, nil)
	require.Contains(t, conflict.Body.String(), "bank_duplicate")
	require.Equal(t, 1, f.count(t))
}

func TestBankImportExactRowsInOneSelectionConflict(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "date": "2026-12-11", "type": "expense",
		"signedAmount": -45, "bank": "Example", "bankOperationId": "source-45"}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []any{row, row},
		"controls": []map[string]any{{"currency": "RUB", "type": "expense", "amount": "45"}}})
	path := draftPath + "/" + link.PackageID
	require.Equal(t, model.BankImportAlreadyAccounted, bankRows(t, link.Review).Rows[1].Status)
	var excluded, restored, applied testDraft
	f.call(t, http.MethodPatch, path+"/bank-rows/2", f.ownerToken, map[string]any{"version": link.Version, "excluded": true}, http.StatusOK, &excluded)
	require.Equal(t, "matched", bankRows(t, excluded.Diagnostics).Reconciliation[0].Status)
	f.call(t, http.MethodPatch, path+"/bank-rows/2", f.ownerToken, map[string]any{"version": excluded.Version, "excluded": false}, http.StatusOK, &restored)
	require.Len(t, restored.Proposals, 2)
	selection := confirmDraftBody(restored, 0, 1)
	conflict := f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, selection, http.StatusConflict, nil)
	require.Contains(t, conflict.Body.String(), "bank_duplicate")
	require.Zero(t, f.count(t))
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(restored, 0), http.StatusOK, &applied)
	conflict = f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(applied, 1), http.StatusConflict, nil)
	require.Contains(t, conflict.Body.String(), "bank_duplicate")
	require.Equal(t, 1, f.count(t))
}
