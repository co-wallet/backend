package mcphandler

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

type transactionEditRequest struct {
	transactionLookup
	Description *string  `json:"description,omitempty" jsonschema:"New description. Use an empty string to clear it."`
	CategoryID  *string  `json:"categoryId,omitempty" jsonschema:"UUID of the new category from list_categories; the category type must match the transaction."`
	Amount      *float64 `json:"amount,omitempty" jsonschema:"New positive amount in the transaction's source currency, up to four decimal places."`
}

func registerTransactionEditTool(server *mcp.Server, drafts draftPreparer, links draftLinks) {
	registerTool(server, &mcp.Tool{
		Name:        "prepare_transaction_edit",
		Description: "Prepare a review draft for one saved transaction. Find its exact UUID with list_transactions. If more than one transaction could match, ask the user to choose before calling this tool. Supply only the fields the user wants to edit. Returns before and after snapshots and a link to review and confirm in co-wallet.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(false), IdempotentHint: true},
	}, func(ctx context.Context, userID string, input transactionEditRequest) (draftDetails, error) {
		id, err := parseToolUUID("transactionId", input.ID)
		if err != nil {
			return draftDetails{}, err
		}
		if input.CategoryID != nil {
			categoryID, err := parseToolUUID("categoryId", *input.CategoryID)
			if err != nil {
				return draftDetails{}, err
			}
			input.CategoryID = &categoryID
		}
		draft, err := drafts.PrepareTransactionEdit(ctx, userID, id,
			model.TransactionEdit{Description: input.Description, CategoryID: input.CategoryID, Amount: input.Amount})
		if err != nil {
			return draftDetails{}, err
		}
		return links.describe(draft, userID), nil
	})
}
