package mcphandler

import (
	"context"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type transactionBatchWriter interface {
	PrepareTransactionBatch(context.Context, string, string, []model.DraftProposalInput) (model.DraftPackage, error)
}

type batchOperation struct {
	Excluded         bool               `json:"excluded,omitempty" jsonschema:"Start with this proposal deselected; the user or agent can restore its selection later."`
	TransactionID    string             `json:"transactionId,omitempty" jsonschema:"Saved transaction UUID for update or delete."`
	ExpectedRevision *int64             `json:"expectedRevision,omitempty" jsonschema:"Optional known revision to protect against intervening edits."`
	Create           *transactionFields `json:"create,omitempty" jsonschema:"New transaction with accountId, type, amount, currency and date."`
	Update           *transactionFields `json:"update,omitempty" jsonschema:"Only fields to change on the saved transaction."`
	Delete           bool               `json:"delete,omitempty" jsonschema:"Propose deleting the saved transaction. Never combined with create or update."`
}
type transactionBatchRequest struct {
	RequestKey string           `json:"requestKey" jsonschema:"Unique stable key for this exact request. Reuse it for retries; use a new key for a different package."`
	Operations []batchOperation `json:"operations" jsonschema:"Between 1 and 250 create, update and delete proposals, freely mixed."`
}

func registerTransactionBatchTool(server *mcp.Server, drafts transactionBatchWriter, links draftLinks) {
	registerTool(server, &mcp.Tool{Name: "prepare_transaction_batch", Description: "Prepare one review package mixing additions, arbitrary editable transaction fields and deletions. Use saved UUIDs from list_transactions. Source/destination amounts, reporting equivalents, dates, accounts, type, category, tags, shares and optional-field clearing are supported subject to access rules. No saved operation changes until the user confirms selected proposals in co-wallet. Reuse requestKey only for an identical retry.", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(false), IdempotentHint: true}}, func(ctx context.Context, userID string, input transactionBatchRequest) (draftDetails, error) {
		operations, err := input.proposals()
		if err != nil {
			return draftDetails{}, err
		}
		draft, err := drafts.PrepareTransactionBatch(ctx, userID, input.RequestKey, operations)
		if err != nil {
			return draftDetails{}, err
		}
		return links.describe(draft, userID), nil
	})
}

func (input transactionBatchRequest) proposals() ([]model.DraftProposalInput, error) {
	result := make([]model.DraftProposalInput, len(input.Operations))
	for i, operation := range input.Operations {
		row := model.DraftProposalInput{Excluded: operation.Excluded, TransactionID: operation.TransactionID, ExpectedRevision: operation.ExpectedRevision, Delete: operation.Delete}
		if operation.TransactionID != "" {
			id, err := parseToolUUID("transactionId", operation.TransactionID)
			if err != nil {
				return nil, err
			}
			row.TransactionID = id
		}
		if operation.Create != nil {
			value, err := operation.Create.create()
			if err != nil {
				return nil, err
			}
			row.Create = &value
		}
		if operation.Update != nil {
			value, err := operation.Update.update()
			if err != nil {
				return nil, err
			}
			row.Update = &value
		}
		result[i] = row
	}
	return result, nil
}
