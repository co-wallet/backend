package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

// BankImportDiagnostics is the stored review shared by MCP and the package API.
type BankImportDiagnostics struct {
	SchemaVersion  int                           `json:"schemaVersion"`
	NewRows        int                           `json:"newRows"`
	DisputedRows   int                           `json:"disputedRows"`
	Rows           []bankImportRowDiagnostic     `json:"rows"`
	Totals         []bankImportTotalsDiagnostic  `json:"totals"`
	Reconciliation []bankImportControlDiagnostic `json:"reconciliation"`
}

type bankImportRowDiagnostic struct {
	Position              int                         `json:"position"`
	ProposalPosition      int                         `json:"proposalPosition,omitempty"`
	Status                model.BankImportRowStatus   `json:"status"`
	Selected              *bool                       `json:"selected"`
	Reasons               []string                    `json:"reasons"`
	Matches               []bankImportMatchDiagnostic `json:"matches"`
	Description           string                      `json:"description,omitempty"`
	Date                  *time.Time                  `json:"date,omitempty"`
	SignedAmount          *float64                    `json:"signedAmount,omitempty"`
	Currency              string                      `json:"currency,omitempty"`
	Type                  model.TransactionType       `json:"type,omitempty"`
	ScreenshotID          string                      `json:"screenshotId,omitempty"`
	ScreenshotRow         int                         `json:"screenshotRow,omitempty"`
	AccountID             string                      `json:"accountId,omitempty"`
	AccountName           string                      `json:"accountName,omitempty"`
	ToAccountID           string                      `json:"toAccountId,omitempty"`
	ToAccountName         string                      `json:"toAccountName,omitempty"`
	ToCurrency            string                      `json:"toCurrency,omitempty"`
	ToAmount              *float64                    `json:"toAmount,omitempty"`
	Bank                  string                      `json:"bank,omitempty"`
	BankOperationID       string                      `json:"bankOperationId,omitempty"`
	CategoryID            *string                     `json:"categoryId,omitempty"`
	Tags                  []string                    `json:"tags,omitempty"`
	ExchangeRate          *float64                    `json:"exchangeRate,omitempty"`
	DefaultCurrency       *string                     `json:"defaultCurrency,omitempty"`
	DefaultCurrencyAmount *float64                    `json:"defaultCurrencyAmount,omitempty"`
	Shares                []bankImportShareDiagnostic `json:"shares,omitempty"`
}

type bankImportShareDiagnostic struct {
	UserID string  `json:"userId"`
	Amount float64 `json:"amount"`
}

type bankImportMatchDiagnostic struct {
	Position int    `json:"position,omitempty"`
	Kind     string `json:"kind"`
	Reason   string `json:"reason"`
}

type bankImportTotalsDiagnostic struct {
	Currency         string                     `json:"currency"`
	Type             model.TransactionType      `json:"type"`
	Recognized       bankImportAmountDiagnostic `json:"recognized"`
	AlreadyAccounted bankImportAmountDiagnostic `json:"alreadyAccounted"`
	Excluded         bankImportAmountDiagnostic `json:"excluded"`
	Selected         bankImportAmountDiagnostic `json:"selected"`
}

type bankImportAmountDiagnostic struct {
	Count  int    `json:"count"`
	Amount string `json:"amount"`
}

type bankImportControlDiagnostic struct {
	Currency         string                `json:"currency"`
	Type             model.TransactionType `json:"type"`
	ScreenshotID     string                `json:"screenshotId,omitempty"`
	Status           string                `json:"status"`
	BankAmount       string                `json:"bankAmount,omitempty"`
	RecognizedAmount string                `json:"recognizedAmount,omitempty"`
	Difference       string                `json:"difference,omitempty"`
}

func bankImportDiagnostics(input []model.BankImportRow, review model.BankImportReview) BankImportDiagnostics {
	out := BankImportDiagnostics{
		SchemaVersion: 1, NewRows: len(review.Proposals), Rows: make([]bankImportRowDiagnostic, len(review.Rows)),
		Totals:         make([]bankImportTotalsDiagnostic, 0, len(review.Totals)),
		Reconciliation: make([]bankImportControlDiagnostic, 0, len(review.Reconciliation)),
	}
	for i, row := range review.Rows {
		out.Rows[i] = describeBankImportRow(input[i], row)
		if row.Status == model.BankImportNeedsClarification || row.Status == model.BankImportPossibleDuplicate {
			out.DisputedRows++
		}
	}
	for _, row := range review.Totals {
		out.Totals = append(out.Totals, bankImportTotalsDiagnostic{
			Currency: row.Currency, Type: row.Type, Recognized: bankImportAmountDiagnostic(row.Recognized),
			AlreadyAccounted: bankImportAmountDiagnostic(row.AlreadyAccounted), Excluded: bankImportAmountDiagnostic(row.Excluded),
			Selected: bankImportAmountDiagnostic(row.Selected),
		})
	}
	for _, row := range review.Reconciliation {
		out.Reconciliation = append(out.Reconciliation, bankImportControlDiagnostic{
			Currency: row.Currency, Type: row.Type, ScreenshotID: row.ScreenshotID, Status: row.Status,
			BankAmount: row.BankAmount, RecognizedAmount: row.RecognizedAmount, Difference: row.Difference,
		})
	}
	return out
}

func describeBankImportRow(input model.BankImportRow, row model.BankImportRowReview) bankImportRowDiagnostic {
	out := bankImportRowDiagnostic{
		Position: row.Position, ProposalPosition: row.ProposalPosition, Status: row.Status, Selected: ptr.To(row.Selected),
		Reasons: append([]string{}, row.Reasons...), Matches: describeBankImportMatches(row.Matches),
		SignedAmount: input.SignedAmount, Currency: row.RecognizedCurrency, ToAmount: input.ToAmount,
		AccountID: row.SourceAccount.ID, AccountName: row.SourceAccount.Name, ToAccountID: row.DestinationAccount.ID,
		ToAccountName: row.DestinationAccount.Name, ToCurrency: row.DestinationAccount.Currency,
	}
	if validImportText(input.Description, 2000) {
		out.Description = input.Description
	}
	if !input.Date.IsZero() {
		out.Date = ptr.To(input.Date)
	}
	if input.Type.IsValid() {
		out.Type = input.Type
	}
	if details := row.Details; details != nil {
		out.CategoryID, out.Tags = details.CategoryID, details.Tags
		out.ExchangeRate, out.DefaultCurrency, out.DefaultCurrencyAmount = details.ExchangeRate, details.DefaultCurrency, details.DefaultCurrencyAmount
		for _, share := range details.Shares {
			out.Shares = append(out.Shares, bankImportShareDiagnostic(share))
		}
	}
	out.addSourceFacts(input)
	return out
}

func (row *bankImportRowDiagnostic) addSourceFacts(input model.BankImportRow) {
	if validBankImportIdentity(input) {
		row.Bank, row.BankOperationID = input.Bank, input.BankOperationID
	}
	row.ScreenshotRow = input.ScreenshotRow
	if validImportText(input.ScreenshotID, 128) {
		row.ScreenshotID = input.ScreenshotID
	}
	if row.AccountName == "" && validImportText(input.AccountName, 2000) {
		row.AccountName = input.AccountName
	}
	if row.ToAccountName == "" && validImportText(input.ToAccountName, 2000) {
		row.ToAccountName = input.ToAccountName
	}
	currency := strings.ToUpper(strings.TrimSpace(input.ToCurrency))
	if row.ToCurrency == "" && validCurrencyCode(currency) {
		row.ToCurrency = currency
	}
}

func readBankImportReport(draft model.DraftPackage) (BankImportDiagnostics, error) {
	var report BankImportDiagnostics
	err := json.Unmarshal(draft.Diagnostics, &report)
	if err != nil {
		return report, fmt.Errorf("decode bank import diagnostics: %w", err)
	}
	return report, nil
}

func setBankImportReport(draft *model.DraftPackage, report BankImportDiagnostics) error {
	data, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("encode bank import diagnostics: %w", err)
	}
	draft.Diagnostics = data
	return nil
}

func describeLegacyBankImport(draft *model.DraftPackage) error {
	state := draft.BankImport
	if state == nil || state.Submission == nil || len(draft.Diagnostics) == 0 {
		return nil
	}
	report, err := readBankImportReport(*draft)
	if err != nil {
		return err
	}
	legacyDecisions := state.Rows == nil
	states := bankImportRowStates(state)
	changed := false
	for i := range report.Rows {
		row := &report.Rows[i]
		if legacyDecisions {
			row.addSourceFacts(state.Submission.Rows[i])
			changed = true
		}
		if legacyDecisions && draft.Status() == model.DraftPackageOpen && describeLegacyBankExclusion(row, draft.Proposals, states) {
			report.DisputedRows++
			row.Selected = nil
		}
		if row.Selected == nil {
			row.Selected = ptr.To(legacyBankRowSelected(row.Status))
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return setBankImportReport(draft, report)
}

func legacyBankRowSelected(status model.BankImportRowStatus) bool {
	return status == model.BankImportSelected || status == model.BankImportPossibleDuplicate || status == model.BankImportNeedsClarification
}

func describeLegacyBankExclusion(row *bankImportRowDiagnostic, proposals []model.DraftProposal, states map[int]model.BankImportRowState) bool {
	if row.Status != model.BankImportExcluded && (row.ProposalPosition == 0 || proposals[row.ProposalPosition-1].Status != model.DraftExcluded) {
		return false
	}
	if slices.Contains(row.Reasons, "repeated_input") {
		row.Status = model.BankImportAlreadyAccounted
		return false
	}
	states[row.Position] = model.BankImportRowState{Decision: model.BankImportLegacyReview}
	row.Status = model.BankImportNeedsClarification
	row.ProposalPosition = 0
	row.Reasons = slices.DeleteFunc(row.Reasons, func(reason string) bool { return reason == "excluded_by_user" })
	row.Reasons = append(row.Reasons, legacyBankExclusionReason)
	return true
}

const legacyBankExclusionReason = "legacy_exclusion_needs_decision"

func describeBankImportMatches(matches []model.BankImportMatch) []bankImportMatchDiagnostic {
	out := make([]bankImportMatchDiagnostic, 0, len(matches))
	for _, match := range matches {
		item := bankImportMatchDiagnostic{Position: match.Position, Kind: "row", Reason: match.Reason}
		switch {
		case match.TransactionID != "":
			item.Kind = "transaction"
		case match.PackageID != "":
			item.Kind = "draft"
		}
		out = append(out, item)
	}
	return out
}
