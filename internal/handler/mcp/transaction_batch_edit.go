package mcphandler

import (
	"context"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type transactionBatchEditor interface {
	EditTransactionBatch(context.Context, string, string, int64, []service.TransactionProposalEdit) (model.DraftPackage, error)
}

type transactionProposalEdit struct {
	ProposalID string             `json:"proposalId" jsonschema:"Proposal UUID from get_draft_package, not a saved transaction ID."`
	Create     *transactionFields `json:"create,omitempty" jsonschema:"Complete replacement for a planned new transaction."`
	Update     *transactionFields `json:"update,omitempty" jsonschema:"Fields to merge into a planned edit; other planned changes are preserved."`
	Excluded   *bool              `json:"excluded,omitempty" jsonschema:"true deselects this proposal; false restores it. FIFO proposals only permit this selection change."`
}
type transactionBatchEditRequest struct {
	draftLookup
	Version int64                     `json:"version" jsonschema:"Current package version."`
	Edits   []transactionProposalEdit `json:"edits" jsonschema:"Between 1 and 250 proposal changes, applied atomically to the draft."`
}

func registerTransactionBatchEditTool(server *mcp.Server, drafts transactionBatchEditor, links draftLinks) {
	registerTool(server, &mcp.Tool{Name: "edit_transaction_batch", Description: "Edit fields or selection in an open mixed transaction draft. Read the current version and proposal IDs with get_draft_package. update merges supplied fields into the planned patch, while create replaces the planned new transaction. No saved transaction changes until confirmation in co-wallet.", Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(false), IdempotentHint: true}}, func(ctx context.Context, userID string, input transactionBatchEditRequest) (draftDetails, error) {
		edits := make([]service.TransactionProposalEdit, len(input.Edits))
		for i, item := range input.Edits {
			edit := service.TransactionProposalEdit{ProposalID: item.ProposalID, Excluded: item.Excluded}
			if item.Create != nil {
				value, err := item.Create.create()
				if err != nil {
					return draftDetails{}, err
				}
				edit.Create = &value
			}
			if item.Update != nil {
				value, err := item.Update.update()
				if err != nil {
					return draftDetails{}, err
				}
				edit.Update = &value
			}
			edits[i] = edit
		}
		draft, err := drafts.EditTransactionBatch(ctx, userID, input.PackageID, input.Version, edits)
		if err != nil {
			return draftDetails{}, err
		}
		return links.describe(draft, userID), nil
	})
}
