package mcphandler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/middleware"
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

func registerAccountTools(server *mcp.Server, accounts accountLister) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_accounts",
		Description: "List the co-wallet accounts currently owned by or shared with the connected user.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, listAccountsResult, error) {
		userID := middleware.UserIDFromCtx(ctx)
		if userID == "" {
			return nil, listAccountsResult{}, errors.New("MCP connection is required")
		}
		visible, err := accounts.ListByUser(ctx, userID)
		if err != nil {
			slog.ErrorContext(ctx, "list accounts for MCP", "err", err)
			return nil, listAccountsResult{}, errors.New("could not list accounts")
		}
		result := listAccountsResult{Accounts: make([]account, len(visible))}
		for i, a := range visible {
			result.Accounts[i] = account{ID: a.ID, Name: a.Name, Currency: a.Currency, AccessMode: a.AccessMode, Kind: a.Kind}
		}
		return nil, result, nil
	})
}
