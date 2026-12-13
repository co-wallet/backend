package mcphandler

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	accounthandler "github.com/co-wallet/backend/internal/handler/account"
)

type transferAccountsResult struct {
	Accounts []accounthandler.TransferAccountResponse `json:"accounts"`
}

func registerTransferAccountTool(server *mcp.Server, accounts accountReader) {
	registerTool(server, &mcp.Tool{
		Name: "list_transfer_accounts",
		Description: "List other users' personal accounts open to transfers, with owner usernames and currencies but no balances or history. " +
			"Use these IDs in prepare_bank_import: transfer from your personal account to an external account, or from an external account to your personal or shared account. " +
			"Transfers between two external accounts and from a shared account to an external account are unavailable.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, _ struct{}) (transferAccountsResult, error) {
		available, err := accounts.ListAvailableTransferAccounts(ctx, userID)
		if err != nil {
			return transferAccountsResult{}, err
		}
		result := transferAccountsResult{Accounts: make([]accounthandler.TransferAccountResponse, len(available))}
		for i, a := range available {
			result.Accounts[i] = accounthandler.TransferAccountResponse{ID: a.ID, Name: a.Name, Currency: a.Currency, Icon: a.Icon, OwnerUsername: a.OwnerUsername}
		}
		return result, nil
	})
}
