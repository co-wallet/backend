package mcphandler

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	accounthandler "github.com/co-wallet/backend/internal/handler/account"
	"github.com/co-wallet/backend/internal/model"
)

type account struct {
	ID         string                  `json:"id"`
	Name       string                  `json:"name"`
	Currency   string                  `json:"currency"`
	AccessMode model.AccountAccessMode `json:"accessMode"`
	Kind       model.AccountKind       `json:"kind"`
}

type listAccountsResult struct {
	Accounts []account `json:"accounts"`
}

type accountBalanceFilter struct {
	Currency string `json:"currency,omitempty" jsonschema:"Three-letter display currency. Defaults to the connected user's base currency."`
}

type accountWithBalance struct {
	account
	Balance accounthandler.BalanceResponse `json:"balance"`
}

type accountBalancesResult struct {
	Accounts []accountWithBalance `json:"accounts"`
}

type accountMembersInput struct {
	AccountID string `json:"accountId" jsonschema:"Account UUID from list_accounts."`
}

type accountMembersResult struct {
	Members []accounthandler.MemberResponse `json:"members"`
}

func toAccount(a model.Account) account {
	return account{ID: a.ID, Name: a.Name, Currency: a.Currency, AccessMode: a.AccessMode, Kind: a.Kind}
}

func registerAccountTools(server *mcp.Server, accounts accountReader) {
	registerTool(server, &mcp.Tool{
		Name:        "list_accounts",
		Description: "List the co-wallet accounts currently owned by or shared with the connected user. Use list_transfer_accounts for other users' personal accounts open to transfers.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, _ struct{}) (listAccountsResult, error) {
		visible, err := accounts.ListByUser(ctx, userID)
		if err != nil {
			return listAccountsResult{}, err
		}
		result := listAccountsResult{Accounts: make([]account, len(visible))}
		for i, a := range visible {
			result.Accounts[i] = toAccount(a)
		}
		return result, nil
	})
	registerTool(server, &mcp.Tool{
		Name:        "get_account_balances",
		Description: "Get current balances for the connected user's accessible co-wallet accounts, including the user's share and full balance of each shared account.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input accountBalanceFilter) (accountBalancesResult, error) {
		visible, err := accounts.ListWithBalances(ctx, userID, input.Currency)
		if err != nil {
			return accountBalancesResult{}, err
		}
		result := accountBalancesResult{Accounts: make([]accountWithBalance, len(visible))}
		for i, a := range visible {
			result.Accounts[i] = accountWithBalance{
				account: toAccount(a.Account),
				Balance: accounthandler.NewBalanceResponse(a.Balance, a.DisplayCurrency),
			}
		}
		return result, nil
	})
	registerTool(server, &mcp.Tool{
		Name:        "list_account_members",
		Description: "List members and their current default shares for an account accessible to the connected user. A share of 1 means 100 percent.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input accountMembersInput) (accountMembersResult, error) {
		id, err := parseToolUUID("accountId", input.AccountID)
		if err != nil {
			return accountMembersResult{}, err
		}
		members, err := accounts.GetMembers(ctx, userID, id)
		if err != nil {
			return accountMembersResult{}, err
		}
		return accountMembersResult{Members: accounthandler.MemberResponses(members)}, nil
	})
}
