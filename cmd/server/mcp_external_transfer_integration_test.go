package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/service"
)

const transferAccountsTool = "list_transfer_accounts"

func externalTransferAccount(t *testing.T, f draftTestFixture, currency string) string {
	t.Helper()
	var id string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,accept_transfers,initial_balance,initial_balance_date)
		VALUES($1,'External','personal',$2,true,98765,'2026-01-01') RETURNING id`, f.otherID, currency).Scan(&id))
	_, err := f.pool.Exec(t.Context(), `INSERT INTO account_members(account_id,user_id,default_share) VALUES($1,$2,1)`, id, f.otherID)
	require.NoError(t, err)
	return id
}

func TestMCPTransferAccountCatalog(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	external := externalTransferAccount(t, f, "EUR")
	closed := externalTransferAccount(t, f, "RUB")
	_, err := f.pool.Exec(t.Context(), `UPDATE accounts SET accept_transfers=false WHERE id=$1`, closed)
	require.NoError(t, err)
	catalog := callFinancialMCP[struct{ Accounts []map[string]any }](t, session, transferAccountsTool, nil)
	var web []map[string]any
	f.call(t, http.MethodGet, "/api/transfer-accounts", f.ownerToken, nil, http.StatusOK, &web)
	require.Equal(t, web, catalog.Accounts)
	require.Len(t, catalog.Accounts, 1)
	require.Equal(t, external, catalog.Accounts[0]["id"])
	require.Equal(t, "other", catalog.Accounts[0]["ownerUsername"])
	require.Len(t, catalog.Accounts[0], 5)
	owned := callFinancialMCP[struct{ Accounts []struct{ ID string } }](t, session, "list_accounts", nil)
	for _, account := range owned.Accounts {
		require.NotEqual(t, external, account.ID)
	}
	rejectFinancialMCP(t, session, accountMembersTool, map[string]any{"accountId": external}, "unavailable")
	_, err = f.pool.Exec(t.Context(), `UPDATE accounts SET accept_transfers=false WHERE id=$1`, external)
	require.NoError(t, err)
	require.Empty(t, callFinancialMCP[struct{ Accounts []map[string]any }](t, session, transferAccountsTool, nil).Accounts)
}

func TestMCPExternalTransferWorkflow(t *testing.T) {
	for _, direction := range []string{"outgoing", "incoming", "incoming_shared"} {
		t.Run(direction, func(t *testing.T) {
			f := newDraftTestFixture(t)
			session := connectFinancialMCP(t, f, f.ownerID)
			external := externalTransferAccount(t, f, "EUR")
			source, destination, currency, toCurrency, visible := f.personal, external, "RUB", "EUR", f.personal
			if direction != "outgoing" {
				source, destination, currency, toCurrency = external, f.personal, "EUR", "RUB"
			}
			if direction == "incoming_shared" {
				destination, visible = f.shared, f.shared
			}
			row := map[string]any{"accountId": source, "toAccountId": destination, "currency": currency, "toCurrency": toCurrency,
				"type": "transfer", "signedAmount": -100, "toAmount": 40, "date": "2026-12-11", "description": "External transfer"}
			link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{row}})
			path := draftPath + "/" + link.PackageID
			var draft testDraft
			f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &draft)
			require.Len(t, draft.Proposals, 1)
			require.NotNil(t, draft.Proposals[0].After)
			require.Equal(t, model.DraftPending, draft.Proposals[0].Status)
			require.Zero(t, f.count(t))
			preview := callFinancialMCP[struct {
				Balances []struct{ AccountID string }
			}](t, session, previewDraftTool, map[string]any{"packageId": draft.ID, "version": draft.Version})
			require.Len(t, preview.Balances, 1)
			require.Equal(t, visible, preview.Balances[0].AccountID)
			if direction != "outgoing" {
				require.Empty(t, draft.Proposals[0].After.Shares)
			}
			f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, map[string]any{"version": draft.Version}, http.StatusOK, &draft)
			require.Equal(t, "applied", draft.Status)
			require.Equal(t, 1, f.count(t))
			var saved struct {
				AccountID, ToAccountID string
				Amount, ToAmount       float64
				ReadOnly               bool
			}
			id := draft.Proposals[0].AppliedTransactionID
			f.call(t, http.MethodGet, "/api/transactions/"+id, f.ownerToken, nil, http.StatusOK, &saved)
			require.Equal(t, source, saved.AccountID)
			require.Equal(t, destination, saved.ToAccountID)
			require.Equal(t, 100.0, saved.Amount)
			require.Equal(t, 40.0, saved.ToAmount)
			require.Equal(t, direction != "outgoing", saved.ReadOnly)
			row["screenshotId"], row["screenshotRow"] = "second-statement", 1
			repeated := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{row}})
			var review service.BankImportDiagnostics
			require.NoError(t, json.Unmarshal(repeated.Review, &review))
			require.Equal(t, model.BankImportPossibleDuplicate, review.Rows[0].Status)
			require.Len(t, review.Rows[0].Matches, 1)
			require.Equal(t, "transaction", review.Rows[0].Matches[0].Kind)
			var matches []struct{ Transaction struct{ ID string } }
			f.call(t, http.MethodGet, draftPath+"/"+repeated.PackageID+"/bank-rows/1/saved-matches", f.ownerToken, nil, http.StatusOK, &matches)
			require.Len(t, matches, 1)
			require.Equal(t, id, matches[0].Transaction.ID)
			if direction == "outgoing" {
				_, err := f.pool.Exec(t.Context(), `UPDATE accounts SET accept_transfers=false WHERE id=$1`, external)
				require.NoError(t, err)
				edit := callFinancialMCP[mcpDraftLink](t, session, transactionEditTool, map[string]any{"transactionId": id, "description": "Edited transfer"})
				f.call(t, http.MethodPost, draftPath+"/"+edit.PackageID+"/confirm", f.ownerToken,
					map[string]any{"version": edit.Version, "proposalIds": []string{editProposalID(t, f, edit.PackageID)}}, http.StatusOK, nil)
			} else {
				rejectFinancialMCP(t, session, transactionEditTool, map[string]any{"transactionId": id, "description": "Forbidden edit"}, "unavailable")
			}
		})
	}
}

func TestMCPExternalTransferRestrictions(t *testing.T) {
	for _, scenario := range []string{"shared_source", "both_external", "expense", "income", "closed", "deleted", "metadata"} {
		t.Run(scenario, func(t *testing.T) {
			f := newDraftTestFixture(t)
			session := connectFinancialMCP(t, f, f.ownerID)
			external := externalTransferAccount(t, f, "RUB")
			row := map[string]any{"accountId": f.personal, "toAccountId": external, "currency": "RUB", "type": "transfer",
				"signedAmount": -10, "date": "2026-12-11"}
			switch scenario {
			case "shared_source":
				row["accountId"] = f.shared
			case "both_external":
				row["accountId"] = externalTransferAccount(t, f, "RUB")
			case "expense", "income":
				row["accountId"], row["type"] = external, scenario
				delete(row, "toAccountId")
				if scenario == "income" {
					row["signedAmount"] = 10
				}
			case "closed":
				_, err := f.pool.Exec(t.Context(), `UPDATE accounts SET accept_transfers=false WHERE id=$1`, external)
				require.NoError(t, err)
			case "deleted":
				require.NoError(t, f.accounts.SoftDelete(t.Context(), external))
			case "metadata":
				row["accountId"], row["toAccountId"], row["tags"] = external, f.personal, []string{"private"}
			}
			if scenario == "shared_source" || scenario == "both_external" {
				rejectFinancialMCP(t, session, bankImportTool, map[string]any{"rows": []map[string]any{row}}, "unavailable")
				require.Zero(t, f.count(t))
				return
			}
			link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{row}})
			var draft testDraft
			f.call(t, http.MethodGet, draftPath+"/"+link.PackageID, f.ownerToken, nil, http.StatusOK, &draft)
			require.Empty(t, draft.Proposals)
			f.call(t, http.MethodPost, draftPath+"/"+link.PackageID+"/confirm", f.ownerToken,
				map[string]any{"version": link.Version}, http.StatusConflict, nil)
			require.Zero(t, f.count(t))
		})
	}
}

func editProposalID(t *testing.T, f draftTestFixture, id string) string {
	t.Helper()
	var draft testDraft
	f.call(t, http.MethodGet, draftPath+"/"+id, f.ownerToken, nil, http.StatusOK, &draft)
	require.Len(t, draft.Proposals, 1)
	return draft.Proposals[0].ID
}

func TestMCPExternalTransferRevocation(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	external := externalTransferAccount(t, f, "RUB")
	link := callFinancialMCP[mcpBankDraft](t, session, bankImportTool, map[string]any{"rows": []map[string]any{{
		"accountId": external, "toAccountId": f.personal, "currency": "RUB", "type": "transfer",
		"signedAmount": -10, "date": "2026-12-11",
	}}})
	var draft testDraft
	f.call(t, http.MethodGet, draftPath+"/"+link.PackageID, f.ownerToken, nil, http.StatusOK, &draft)
	require.Len(t, draft.Proposals, 1)
	_, err := f.pool.Exec(t.Context(), `UPDATE accounts SET accept_transfers=false WHERE id=$1`, external)
	require.NoError(t, err)
	w := f.call(t, http.MethodPost, draftPath+"/"+link.PackageID+"/confirm", f.ownerToken,
		map[string]any{"version": link.Version}, http.StatusConflict, nil)
	require.Contains(t, w.Body.String(), "access_changed")
	require.Zero(t, f.count(t))
	preview := callFinancialMCP[json.RawMessage](t, session, previewDraftTool, map[string]any{"packageId": link.PackageID, "version": link.Version})
	require.Contains(t, string(preview), "access_changed")
	require.NotContains(t, string(preview), "balances")
	get := callFinancialMCP[json.RawMessage](t, session, getDraftTool, map[string]any{"packageId": link.PackageID})
	require.NotContains(t, string(get), `"diagnostics"`)
}
