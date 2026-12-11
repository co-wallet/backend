package mcphandler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/service"
)

type bankImportRequest struct {
	PackageID string              `json:"packageId,omitempty" jsonschema:"Existing package ID to revise. Resend all rows and controls with its current version."`
	Version   int64               `json:"version,omitempty" jsonschema:"Version of the existing package to revise."`
	Rows      []bankImportRow     `json:"rows" jsonschema:"Recognized operations. Keep one entry even for an incomplete row. Send at most 100 rows."`
	Controls  []bankImportControl `json:"controls,omitempty" jsonschema:"Optional totals printed by the bank for reconciliation."`
}

type bankImportRow struct {
	AccountID                string                `json:"accountId,omitempty" jsonschema:"Source account ID from list_accounts."`
	AccountName              string                `json:"accountName,omitempty" jsonschema:"Source account name when its ID is unknown."`
	Date                     string                `json:"date,omitempty" jsonschema:"Recognized calendar date in YYYY-MM-DD format. Omit if unknown."`
	Type                     model.TransactionType `json:"type,omitempty" jsonschema:"expense, income, or transfer."`
	SignedAmount             *float64              `json:"signedAmount,omitempty" jsonschema:"Amount signed as on the source account. Expenses and outgoing transfers are negative."`
	Currency                 string                `json:"currency,omitempty"`
	ToAccountID              string                `json:"toAccountId,omitempty"`
	ToAccountName            string                `json:"toAccountName,omitempty"`
	ToCurrency               string                `json:"toCurrency,omitempty"`
	ToAmount                 *float64              `json:"toAmount,omitempty" jsonschema:"Positive amount credited to the destination account for a transfer."`
	Description              string                `json:"description,omitempty"`
	Bank                     string                `json:"bank,omitempty" jsonschema:"Bank name paired with bankOperationId."`
	BankOperationID          string                `json:"bankOperationId,omitempty" jsonschema:"Stable operation ID issued by the bank, if available."`
	ScreenshotID             string                `json:"screenshotId,omitempty" jsonschema:"Stable opaque identifier for the original screenshot, reused on repeat submissions."`
	ScreenshotRow            int                   `json:"screenshotRow,omitempty" jsonschema:"One-based row position on that screenshot."`
	Excluded                 bool                  `json:"excluded,omitempty"`
	IncludePossibleDuplicate bool                  `json:"includePossibleDuplicate,omitempty" jsonschema:"Include a possible duplicate in the draft after the user clarifies that it is a distinct operation."`
}

type bankImportControl struct {
	Currency     string                `json:"currency"`
	Type         model.TransactionType `json:"type"`
	ScreenshotID string                `json:"screenshotId,omitempty" jsonschema:"Limit this control to one screenshot. Omit for a total across the batch."`
	Amount       string                `json:"amount" jsonschema:"Unsigned decimal total, without grouping or a currency symbol."`
}

type bankImportResult struct {
	draftLink
	NewRows      int                            `json:"newRows"`
	DisputedRows int                            `json:"disputedRows"`
	Review       *service.BankImportDiagnostics `json:"review,omitempty"`
}

func registerBankImportTool(server *mcp.Server, drafts draftPreparer, links draftLinks) {
	registerTool(server, &mcp.Tool{
		Name: "prepare_bank_import", Description: "Review structured rows recognized from bank screenshots. Prepare or revise a co-wallet draft with potential duplicates, unclear rows, and reconciliation. Return its review link.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(true), IdempotentHint: true},
	}, func(ctx context.Context, userID string, input bankImportRequest) (bankImportResult, error) {
		draft, err := drafts.PrepareBankImport(ctx, userID, input.request(), input.Version)
		if err != nil {
			return bankImportResult{}, err
		}
		result := bankImportResult{draftLink: links.to(draft.DraftPackageSummary)}
		if len(draft.Diagnostics) != 0 {
			var review service.BankImportDiagnostics
			if err := json.Unmarshal(draft.Diagnostics, &review); err != nil {
				return bankImportResult{}, fmt.Errorf("decode bank import diagnostics: %w", err)
			}
			result.NewRows, result.DisputedRows, result.Review = review.NewRows, review.DisputedRows, &review
		}
		return result, nil
	})
}

func (in bankImportRequest) request() model.BankImportRequest {
	out := model.BankImportRequest{ExistingPackageID: in.PackageID, Rows: make([]model.BankImportRow, 0, len(in.Rows))}
	for _, row := range in.Rows {
		// Review treats an unparseable date as missing and reports it on that row.
		date, _ := time.Parse(time.DateOnly, row.Date)
		out.Rows = append(out.Rows, model.BankImportRow{
			AccountID: row.AccountID, AccountName: row.AccountName, Date: date, Type: row.Type,
			SignedAmount: row.SignedAmount, Currency: row.Currency, ToAmount: row.ToAmount,
			ToAccountID: row.ToAccountID, ToAccountName: row.ToAccountName, ToCurrency: row.ToCurrency,
			Description: row.Description, Bank: row.Bank, BankOperationID: row.BankOperationID,
			ScreenshotID: row.ScreenshotID, ScreenshotRow: row.ScreenshotRow, Excluded: row.Excluded,
			IncludePossibleDuplicate: row.IncludePossibleDuplicate,
		})
	}
	for _, control := range in.Controls {
		out.Controls = append(out.Controls, model.BankImportControl{
			BankImportGroup: model.BankImportGroup{Currency: control.Currency, Type: control.Type},
			ScreenshotID:    control.ScreenshotID, Amount: control.Amount,
		})
	}
	return out
}
