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
	require.Equal(t, 3, link.NewRows)
	require.Equal(t, model.BankImportSelected, report.Rows[0].Status)
	require.Equal(t, ptr.To(155.0), report.Rows[0].SignedAmount)
	require.Equal(t, model.BankImportSelected, report.Rows[1].Status)
	require.Equal(t, ptr.To(-75.0), report.Rows[1].SignedAmount)
	require.Equal(t, f.personal, report.Rows[1].ToAccountID)
	require.Equal(t, []string{"destination_account_required"}, report.Rows[2].Reasons)
	require.Equal(t, model.BankImportNeedsClarification, report.Rows[3].Status)
	require.True(t, *report.Rows[3].Selected)
	require.Equal(t, "page-b", report.Rows[3].ScreenshotID)
	require.Equal(t, 2, report.Rows[3].ScreenshotRow)
	require.Equal(t, f.shared, report.Rows[3].AccountID)
	require.Equal(t, "Нечитаемая дата", report.Rows[3].Description)
	require.ElementsMatch(t, []string{"invalid_currency", "invalid_type", "invalid_date", "invalid_amount"}, report.Rows[3].Reasons)
	require.Equal(t, []string{"sign_mismatch"}, report.Rows[4].Reasons)
	require.Equal(t, ptr.To(11.0), report.Rows[4].SignedAmount)
	require.Equal(t, model.BankImportAlreadyAccounted, report.Rows[5].Status)
	require.False(t, *report.Rows[5].Selected)
	require.Equal(t, "same_bank_operation", report.Rows[5].Matches[0].Reason)
	require.Equal(t, model.BankImportPossibleDuplicate, report.Rows[6].Status)
	require.True(t, *report.Rows[6].Selected)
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

	for _, position := range []string{"3", "4", "5"} {
		corrected = patch(position, corrected.Version, "excluded", true)
	}
	selection := confirmDraftBody(corrected, 0, 1)
	var applied, repeated testDraft
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, selection, http.StatusOK, &applied)
	require.Equal(t, "applied", applied.Status)
	require.Len(t, applied.Proposals, 2)
	require.Equal(t, model.BankImportApplied, bankRows(t, applied.Diagnostics).Rows[0].Status)
	require.Equal(t, model.BankImportSkipped, bankRows(t, applied.Diagnostics).Rows[6].Status)
	require.Equal(t, 2, f.count(t))
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, selection, http.StatusOK, &repeated)
	require.Equal(t, applied.Version, repeated.Version)
	require.Equal(t, applied.Proposals, repeated.Proposals)
	require.JSONEq(t, string(applied.Diagnostics), string(repeated.Diagnostics))
	require.Equal(t, 2, f.count(t))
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

func TestBankImportRevalidatesLegacyExclusionWhenSaving(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	row := map[string]any{"accountId": f.shared, "currency": "RUB", "type": "income", "date": "2026-12-04",
		"signedAmount": 150, "description": "Выплата", "screenshotId": "old-statement", "screenshotRow": 1}
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{row}})
	_, err := f.pool.Exec(t.Context(), `UPDATE transaction_draft_packages SET
		bank_import_state = jsonb_set(bank_import_state, '{Rows}', '{"1":{"Decision":"legacy_review"}}'),
		diagnostics = jsonb_set(diagnostics, '{rows,0}', (diagnostics#>'{rows,0}') - 'proposalPosition' ||
			'{"status":"needs_clarification","selected":true,"reasons":["legacy_exclusion_needs_decision"]}'::jsonb),
		proposals = '[]'
		WHERE id = $1`, link.PackageID)
	require.NoError(t, err)
	path := draftPath + "/" + link.PackageID
	var draft testDraft
	delete(row, "screenshotId")
	delete(row, "screenshotRow")
	f.call(t, http.MethodPatch, path+"/bank-rows/1", f.ownerToken, map[string]any{"version": link.Version, "row": row}, http.StatusOK, &draft)
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &draft)
	saved := bankRows(t, draft.Diagnostics).Rows[0]
	require.Equal(t, model.BankImportSelected, saved.Status)
	require.True(t, *saved.Selected)
	require.Empty(t, saved.Reasons)
	require.Equal(t, 1, saved.ProposalPosition)
	f.call(t, http.MethodPost, path+"/balance-preview", f.ownerToken, map[string]any{"version": draft.Version}, http.StatusOK, nil)
	require.Zero(t, f.count(t))
}

func TestBankImportManuallyIncludedSavedDuplicate(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	input := func(description string) map[string]any {
		return map[string]any{"rows": []map[string]any{{"accountId": f.shared, "date": "2026-12-11", "currency": "RUB",
			"type": "expense", "description": description, "signedAmount": -90, "screenshotId": "same-image", "screenshotRow": 1}}}
	}
	var restored, applied, replay testDraft
	a := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, input("Market"))
	f.call(t, http.MethodPost, draftPath+"/"+a.PackageID+"/confirm", f.ownerToken,
		map[string]any{"version": a.Version}, http.StatusOK, nil)
	b := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, input("Market shop"))
	pathB := draftPath + "/" + b.PackageID
	require.Equal(t, model.BankImportAlreadyAccounted, bankRows(t, b.Review).Rows[0].Status)
	f.call(t, http.MethodPatch, pathB+"/bank-rows/1", f.ownerToken, map[string]any{"version": b.Version, "excluded": false}, http.StatusOK, &restored)
	f.call(t, http.MethodGet, pathB, f.ownerToken, nil, http.StatusOK, &restored)
	row := bankRows(t, restored.Diagnostics).Rows[0]
	require.True(t, *row.Selected)
	require.NotEmpty(t, row.Matches)
	body := map[string]any{"version": restored.Version}
	f.call(t, http.MethodPost, pathB+"/balance-preview", f.ownerToken, body, http.StatusOK, nil)
	f.call(t, http.MethodPost, pathB+"/confirm", f.ownerToken, body, http.StatusOK, &applied)
	f.call(t, http.MethodPost, pathB+"/confirm", f.ownerToken, body, http.StatusOK, &replay)
	require.Equal(t, applied.Proposals, replay.Proposals)
	require.Equal(t, 2, f.count(t))
}

func TestBankImportManuallyIncludesExactRowsInOneSelection(t *testing.T) {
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
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": restored.Version}, http.StatusOK, &applied)
	require.Equal(t, "applied", applied.Status)
	require.Len(t, applied.Proposals, 2)
	f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(applied, 1), http.StatusConflict, nil)
	require.Equal(t, 2, f.count(t))
}
