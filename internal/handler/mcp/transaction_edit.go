package mcphandler

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/ptr"
)

type transactionEditRequest struct {
	transactionLookup
	transactionFields
}

func registerTransactionEditTool(server *mcp.Server, drafts draftPreparer, links draftLinks) {
	registerTool(server, &mcp.Tool{
		Name:        "prepare_transaction_edit",
		Description: "Prepare a review draft for one saved transaction. Find its exact UUID with list_transactions. If more than one transaction could match, ask the user to choose before calling this tool. Supply only the fields the user wants to edit, including toAmount, defaultCurrencyAmount, dates, accounts, tags and shares. Use prepare_transaction_batch for mixed bulk changes. Returns before and after snapshots and a link to review and confirm in co-wallet.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(false), IdempotentHint: true},
	}, func(ctx context.Context, userID string, input transactionEditRequest) (draftDetails, error) {
		id, err := parseToolUUID("transactionId", input.ID)
		if err != nil {
			return draftDetails{}, err
		}
		edit, err := input.update()
		if err != nil {
			return draftDetails{}, err
		}
		draft, err := drafts.PrepareTransactionEdit(ctx, userID, id, edit)
		if err != nil {
			return draftDetails{}, err
		}
		return links.describe(draft, userID), nil
	})
}
