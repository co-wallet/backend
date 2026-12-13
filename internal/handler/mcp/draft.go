package mcphandler

import (
	"context"
	"errors"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/handler/draftview"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/service"
)

type draftReader interface {
	List(ctx context.Context, userID string, page int, view model.DraftListView) ([]model.DraftPackageSummary, error)
	Get(ctx context.Context, userID, id string) (model.DraftPackage, error)
	ProjectBalances(ctx context.Context, userID, id string, version int64, proposalIDs []string) ([]model.DraftBalanceProjection, error)
}

type draftListRequest struct {
	Page *int                `json:"page,omitempty" jsonschema:"Page number starting at 1. Defaults to 1."`
	View model.DraftListView `json:"view,omitempty" jsonschema:"Use history for finalized packages. The default active view omits applied and rejected bank imports."`
}

type draftLookup struct {
	PackageID string `json:"packageId" jsonschema:"Draft package ID from list_draft_packages or a preparation tool."`
}

type draftSummary struct {
	draftLink
	Status     model.DraftPackageStatus `json:"status"`
	Source     string                   `json:"source"`
	CreatedAt  time.Time                `json:"createdAt"`
	UpdatedAt  time.Time                `json:"updatedAt"`
	AppliedAt  *time.Time               `json:"appliedAt,omitempty"`
	RejectedAt *time.Time               `json:"rejectedAt,omitempty"`
}

type draftList struct {
	Drafts []draftSummary `json:"drafts"`
	Page   int            `json:"page"`
}

type draftDetails struct {
	ScenarioCost *draftview.ScenarioCost `json:"scenarioCost,omitempty"`
	draftSummary
	Diagnostics   any                      `json:"diagnostics,omitempty"`
	Proposals     []draftProposal          `json:"proposals"`
	AppliedTotals []draftview.AppliedTotal `json:"appliedTotals,omitempty" jsonschema:"Totals of visible applied transactions by type and native currency. For expense cost drafts see diagnostics.applied."`
}

type draftProposal struct {
	CostRecalculation    bool                      `json:"costRecalculation,omitempty"`
	ID                   string                    `json:"id"`
	Kind                 string                    `json:"kind"`
	Status               model.DraftProposalStatus `json:"status"`
	Conflict             model.DraftConflictReason `json:"conflict,omitempty"`
	Diagnostics          any                       `json:"diagnostics,omitempty"`
	Before               *historyTransaction       `json:"before,omitempty"`
	After                *historyTransaction       `json:"after,omitempty"`
	AppliedTransactionID string                    `json:"appliedTransactionId,omitempty"`
}

type draftPreviewRequest struct {
	draftLookup
	Version     int64    `json:"version" jsonschema:"Current package version from get_draft_package."`
	ProposalIDs []string `json:"proposalIds,omitempty" jsonschema:"Nonempty selection of pending proposal IDs without duplicates. Omit for a bank import to preview its saved selection."`
}

type draftPreview struct {
	Balances  []draftview.Balance `json:"balances,omitempty" jsonschema:"Full current and projected balances in the native account currencies."`
	Conflicts []draftConflict     `json:"conflicts,omitempty" jsonschema:"Rows that prevent this selection from being applied. Refresh the package or change the selection."`
}

type draftConflict struct {
	ProposalID string                    `json:"proposalId,omitempty"`
	Position   int                       `json:"position,omitempty"`
	Reason     model.DraftConflictReason `json:"reason"`
}

func registerDraftTools(server *mcp.Server, drafts draftReader, links draftLinks) {
	registerTool(server, &mcp.Tool{
		Name: "list_draft_packages", Description: "List the connected user's draft packages, newest first, up to 50 per page. Use view history to find applied or rejected packages. Applied and rejected bank imports are absent from the default active view.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input draftListRequest) (draftList, error) {
		page := 1
		if input.Page != nil {
			page = *input.Page
		}
		packages, err := drafts.List(ctx, userID, page, input.View)
		if err != nil {
			return draftList{}, err
		}
		out := draftList{Drafts: make([]draftSummary, len(packages)), Page: page}
		for i, draft := range packages {
			out.Drafts[i] = links.summarize(draft)
		}
		return out, nil
	})
	registerTool(server, &mcp.Tool{
		Name: "get_draft_package", Description: "Get the connected user's draft package by ID even after it is applied or rejected. Returns status, readable rows and warnings, and any applied totals. Use the current version to edit a bank row or preview balances for an open package.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input draftLookup) (draftDetails, error) {
		id, err := parseToolUUID("packageId", input.PackageID)
		if err != nil {
			return draftDetails{}, err
		}
		draft, err := drafts.Get(ctx, userID, id)
		if err != nil {
			return draftDetails{}, err
		}
		return links.describe(draft, userID), nil
	})
	registerTool(server, &mcp.Tool{
		Name: "preview_draft_balances", Description: "Preview account balances if the selected rows of an open draft are applied. When a selected row is stale, unavailable, or invalid, returns row conflicts in place of balances.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input draftPreviewRequest) (draftPreview, error) {
		id, err := parseToolUUID("packageId", input.PackageID)
		if err != nil {
			return draftPreview{}, err
		}
		rows, err := drafts.ProjectBalances(ctx, userID, id, input.Version, input.ProposalIDs)
		return describeDraftPreview(rows, err)
	})
}

func (links draftLinks) summarize(draft model.DraftPackageSummary) draftSummary {
	return draftSummary{
		draftLink: links.to(draft), Status: draft.Status(), Source: draft.Source,
		CreatedAt: draft.CreatedAt, UpdatedAt: draft.UpdatedAt, AppliedAt: draft.AppliedAt, RejectedAt: draft.RejectedAt,
	}
}

func (links draftLinks) describe(draft model.DraftPackage, userID string) draftDetails {
	out := draftDetails{
		ScenarioCost: draftview.Scenario(draft), draftSummary: links.summarize(draft.DraftPackageSummary), Diagnostics: draftview.PackageDiagnostics(draft),
		Proposals: make([]draftProposal, len(draft.Proposals)), AppliedTotals: draftview.AppliedTotals(draft.AppliedTotals),
	}
	for i, proposal := range draft.Proposals {
		out.Proposals[i] = draftProposal{
			CostRecalculation: proposal.ExpenseCost != nil, ID: proposal.ID, Kind: proposal.Kind, Status: proposal.Status, Conflict: proposal.Conflict,
			Diagnostics: draftview.ProposalDiagnostics(proposal), Before: draftSnapshot(proposal.Before, userID),
			After: draftSnapshot(proposal.After, userID), AppliedTransactionID: proposal.AppliedTransactionID,
		}
	}
	return out
}

func draftSnapshot(tx *model.Transaction, userID string) *historyTransaction {
	if tx == nil {
		return nil
	}
	return ptr.To(toHistoryTransaction(*tx, userID))
}

func describeDraftPreview(rows []model.DraftBalanceProjection, err error) (draftPreview, error) {
	if err == nil {
		return draftPreview{Balances: draftview.Balances(rows)}, nil
	}
	var conflict *service.DraftConfirmationConflict
	if !errors.As(err, &conflict) {
		return draftPreview{}, err
	}
	out := draftPreview{Conflicts: make([]draftConflict, len(conflict.Proposals))}
	for i, proposal := range conflict.Proposals {
		out.Conflicts[i] = draftConflict(proposal)
	}
	return out, nil
}
