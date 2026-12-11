package service

import (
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
	Position         int                         `json:"position"`
	ProposalPosition int                         `json:"proposalPosition,omitempty"`
	Status           model.BankImportRowStatus   `json:"status"`
	Reasons          []string                    `json:"reasons"`
	Matches          []bankImportMatchDiagnostic `json:"matches"`
	Description      string                      `json:"description,omitempty"`
	Date             *time.Time                  `json:"date,omitempty"`
	SignedAmount     *float64                    `json:"signedAmount,omitempty"`
	Currency         string                      `json:"currency,omitempty"`
	Type             model.TransactionType       `json:"type,omitempty"`
	ScreenshotRow    int                         `json:"screenshotRow,omitempty"`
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
		Position: row.Position, ProposalPosition: row.ProposalPosition, Status: row.Status,
		Reasons: append([]string{}, row.Reasons...), Matches: describeBankImportMatches(row.Matches),
		SignedAmount: input.SignedAmount, ScreenshotRow: input.ScreenshotRow,
	}
	if validImportText(input.Description, 2000) {
		out.Description = input.Description
	}
	if !input.Date.IsZero() {
		out.Date = ptr.To(input.Date)
	}
	if validCurrencyCode(input.Currency) {
		out.Currency = input.Currency
	}
	if input.Type.IsValid() {
		out.Type = input.Type
	}
	return out
}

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
