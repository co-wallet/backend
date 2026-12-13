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
	Rows      []bankImportRow     `json:"rows" jsonschema:"Send every visible operation from every screenshot in order, including unreadable and duplicate rows. Send at most 250 rows."`
	Controls  []bankImportControl `json:"controls,omitempty" jsonschema:"Optional totals printed by the bank for reconciliation."`
}

type bankDraftWriter interface {
	PrepareBankImport(context.Context, string, model.BankImportRequest, int64) (model.DraftPackage, error)
	EditBankImportRow(context.Context, string, string, model.BankImportRowEdit) (model.DraftPackage, error)
}

type bankImportRow struct {
	bankTransactionFields
	Bank                     string `json:"bank,omitempty" jsonschema:"Bank name paired with bankOperationId."`
	BankOperationID          string `json:"bankOperationId,omitempty" jsonschema:"Stable operation ID issued by the bank, if available."`
	ScreenshotID             string `json:"screenshotId,omitempty" jsonschema:"For every screenshot row, send its original image's stable opaque identifier. Reuse it on repeat submissions."`
	ScreenshotRow            int    `json:"screenshotRow,omitempty" jsonschema:"One-based row position on that screenshot. Count unreadable rows too."`
	Excluded                 *bool  `json:"excluded,omitempty" jsonschema:"Set true to deselect this row; false to explicitly select it even when duplicate. Omit for automatic duplicate selection."`
	IncludePossibleDuplicate bool   `json:"includePossibleDuplicate,omitempty" jsonschema:"Deprecated and ignored. Use excluded=false to select a duplicate."`
}

type bankTransactionFields struct {
	AccountID             string                `json:"accountId,omitempty" jsonschema:"Source account ID from list_accounts, or list_transfer_accounts for an external transfer source. External sources allow transfers only; omit category, tags, shares and reporting currency fields."`
	AccountName           string                `json:"accountName,omitempty" jsonschema:"Source account name when its ID is unknown."`
	Date                  string                `json:"date,omitempty" jsonschema:"Recognized calendar date in YYYY-MM-DD format. Omit if unknown."`
	Type                  model.TransactionType `json:"type,omitempty" jsonschema:"Known expense, income, or transfer. Omit if unclear. A cash withdrawal to a known cash account is a transfer. Never guess the destination account."`
	SignedAmount          *float64              `json:"signedAmount,omitempty" jsonschema:"Keep the readable sign as printed for the shown account, including positive credits and negative debits. Omit only when unreadable."`
	Currency              string                `json:"currency,omitempty"`
	ToAccountID           string                `json:"toAccountId,omitempty" jsonschema:"Transfer destination ID from list_accounts or list_transfer_accounts. An external source requires your own personal or shared destination; an external destination requires your own personal source."`
	ToAccountName         string                `json:"toAccountName,omitempty"`
	ToCurrency            string                `json:"toCurrency,omitempty"`
	ToAmount              *float64              `json:"toAmount,omitempty" jsonschema:"Positive amount credited to the destination account for a transfer."`
	Description           string                `json:"description,omitempty"`
	CategoryID            *string               `json:"categoryId,omitempty" jsonschema:"Category UUID from list_categories matching the transaction type. Omit if unclear."`
	Tags                  []string              `json:"tags,omitempty" jsonschema:"Up to 10 tag names."`
	ExchangeRate          *float64              `json:"exchangeRate,omitempty" jsonschema:"Explicit exchange rate with up to six decimal places."`
	DefaultCurrency       *string               `json:"defaultCurrency,omitempty" jsonschema:"Reporting currency as a three-letter ISO code."`
	DefaultCurrencyAmount *float64              `json:"defaultCurrencyAmount,omitempty" jsonschema:"Transaction amount in defaultCurrency, with up to four decimal places."`
	Shares                []bankImportShare     `json:"shares,omitempty" jsonschema:"Manual shares for account members. Omit for the default split."`
}

type bankImportShare struct {
	UserID string  `json:"userId" jsonschema:"User ID from list_account_members."`
	Amount float64 `json:"amount" jsonschema:"Share in the source currency. Shares must sum to the transaction amount."`
}

type bankImportEditRequest struct {
	draftLookup
	Version  int64                  `json:"version" jsonschema:"Current package version from get_draft_package."`
	Position int                    `json:"position" jsonschema:"One-based diagnostics.rows position. Do not use proposalPosition."`
	Excluded *bool                  `json:"excluded,omitempty" jsonschema:"Set true to deselect the row or false to select it even when duplicate. Provide either excluded or row."`
	Row      *bankTransactionFields `json:"row,omitempty" jsonschema:"Complete replacement of the editable transaction fields. Copy fields to keep from get_draft_package. Omit optional fields to clear them. Original bank and screenshot identifiers are preserved."`
}

type bankImportControl struct {
	Currency     string                `json:"currency"`
	Type         model.TransactionType `json:"type"`
	ScreenshotID string                `json:"screenshotId,omitempty" jsonschema:"Limit this control to one screenshot. Omit for a total across the batch."`
	Amount       string                `json:"amount" jsonschema:"Unsigned decimal total, without grouping or a currency symbol."`
}

type bankImportResult struct {
	draftLink
	Status       model.DraftPackageStatus       `json:"status"`
	NewRows      int                            `json:"newRows"`
	DisputedRows int                            `json:"disputedRows"`
	Review       *service.BankImportDiagnostics `json:"review,omitempty"`
}

func registerBankImportTools(server *mcp.Server, drafts bankDraftWriter, links draftLinks) {
	registerTool(server, &mcp.Tool{
		Name: "prepare_bank_import", Description: "Prepare a co-wallet draft from all visible bank statement rows. Preserve each screenshot and row number, readable fields and signs. Use list_categories to resolve known categories and list_transactions to inspect similar saved transactions. Leave unknown fields empty. The user reviews and confirms the selected operations in co-wallet.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(true), IdempotentHint: true},
	}, func(ctx context.Context, userID string, input bankImportRequest) (bankImportResult, error) {
		draft, err := drafts.PrepareBankImport(ctx, userID, input.request(), input.Version)
		if err != nil {
			return bankImportResult{}, err
		}
		return links.bankImportResult(draft)
	})
	registerTool(server, &mcp.Tool{
		Name: "edit_bank_import_row", Description: "Replace the editable transaction fields of one row in the connected user's open bank draft. Load the row and version with get_draft_package first. The user confirms the selected operations in co-wallet.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr.To(true), IdempotentHint: true},
	}, func(ctx context.Context, userID string, input bankImportEditRequest) (bankImportResult, error) {
		id, err := parseToolUUID("packageId", input.PackageID)
		if err != nil {
			return bankImportResult{}, err
		}
		var row *model.BankImportRow
		var details *model.BankImportTransactionDetails
		if input.Row != nil {
			value := input.Row.modelRow()
			row = &value
			details = input.Row.details()
		}
		draft, err := drafts.EditBankImportRow(ctx, userID, id, model.BankImportRowEdit{
			Version: input.Version, Position: input.Position, Row: row, Details: details, Excluded: input.Excluded,
		})
		if err != nil {
			return bankImportResult{}, err
		}
		return links.bankImportResult(draft)
	})
}

func (links draftLinks) bankImportResult(draft model.DraftPackage) (bankImportResult, error) {
	result := bankImportResult{draftLink: links.to(draft.DraftPackageSummary), Status: draft.Status()}
	if len(draft.Diagnostics) != 0 {
		var review service.BankImportDiagnostics
		if err := json.Unmarshal(draft.Diagnostics, &review); err != nil {
			return bankImportResult{}, fmt.Errorf("decode bank import diagnostics: %w", err)
		}
		result.NewRows, result.DisputedRows, result.Review = review.NewRows, review.DisputedRows, &review
	}
	return result, nil
}

func (in bankImportRequest) request() model.BankImportRequest {
	out := model.BankImportRequest{ExistingPackageID: in.PackageID, Rows: make([]model.BankImportRow, 0, len(in.Rows))}
	for _, row := range in.Rows {
		item := row.modelRow()
		item.Bank, item.BankOperationID = row.Bank, row.BankOperationID
		item.ScreenshotID, item.ScreenshotRow = row.ScreenshotID, row.ScreenshotRow
		if row.Excluded != nil {
			if out.Selection == nil {
				out.Selection = make(map[int]bool)
			}
			out.Selection[len(out.Rows)+1] = !*row.Excluded
		}
		item.IncludePossibleDuplicate = row.IncludePossibleDuplicate
		item.BankImportTransactionDetails = row.details()
		out.Rows = append(out.Rows, item)
	}
	for _, control := range in.Controls {
		out.Controls = append(out.Controls, model.BankImportControl{
			BankImportGroup: model.BankImportGroup{Currency: control.Currency, Type: control.Type},
			ScreenshotID:    control.ScreenshotID, Amount: control.Amount,
		})
	}
	return out
}

func (r bankTransactionFields) modelRow() model.BankImportRow {
	// An unparseable date remains a diagnostic on the row.
	date, _ := time.Parse(time.DateOnly, r.Date)
	return model.BankImportRow{
		AccountID: r.AccountID, AccountName: r.AccountName, Date: date, Type: r.Type,
		SignedAmount: r.SignedAmount, Currency: r.Currency, ToAmount: r.ToAmount,
		ToAccountID: r.ToAccountID, ToAccountName: r.ToAccountName, ToCurrency: r.ToCurrency,
		Description: r.Description,
	}
}

func (r bankTransactionFields) details() *model.BankImportTransactionDetails {
	if r.CategoryID == nil && r.ExchangeRate == nil && r.DefaultCurrency == nil && r.DefaultCurrencyAmount == nil && len(r.Tags) == 0 && len(r.Shares) == 0 {
		return nil
	}
	var shares []model.ShareReq
	for _, share := range r.Shares {
		shares = append(shares, model.ShareReq(share))
	}
	return &model.BankImportTransactionDetails{
		CategoryID: r.CategoryID, Tags: r.Tags, ExchangeRate: r.ExchangeRate,
		DefaultCurrency: r.DefaultCurrency, DefaultCurrencyAmount: r.DefaultCurrencyAmount, Shares: shares,
	}
}
