package model

import (
	"encoding/json"
	"time"
)

const BankImportDraftSource = "bank_import"

type BankImportRequest struct {
	Rows     []BankImportRow
	Controls []BankImportControl
	// An open package being revised is omitted from the match search.
	ExistingPackageID string
}

type BankImportRowEdit struct {
	Version  int64
	Position int
	Row      *BankImportRow
	Excluded *bool
}

type BankImportRow struct {
	AccountID, AccountName string
	Date                   time.Time
	Type                   TransactionType
	// Bank signs apply to the source account. An outgoing transfer is negative.
	SignedAmount                           *float64
	Currency                               string
	ToAccountID, ToAccountName, ToCurrency string
	ToAmount                               *float64
	Description                            string
	// Bank and BankOperationID must both be present to identify a bank operation.
	Bank, BankOperationID string
	// ScreenshotID is a stable caller-provided identifier, and ScreenshotRow is one-based.
	ScreenshotID                       string
	ScreenshotRow                      int
	Excluded, IncludePossibleDuplicate bool
}

type BankImportGroup struct {
	Currency string
	Type     TransactionType
}

type BankImportControl struct {
	BankImportGroup
	// A control covers all distinct rows in the batch, or the visible rows of one screenshot.
	ScreenshotID string
	// Amount is a non-negative decimal string without grouping or a currency sign.
	Amount string
}

type BankImportCandidate struct {
	TransactionID, PackageID, ProposalID string
	AccountID, ToAccountID               string
	Date                                 time.Time
	Type                                 TransactionType
	Amount, ToAmount                     float64
	Currency, Description                string
	Diagnostics                          json.RawMessage
}

type BankImportRowStatus string

const (
	BankImportSelected           BankImportRowStatus = "selected"
	BankImportNeedsClarification BankImportRowStatus = "needs_clarification"
	BankImportPossibleDuplicate  BankImportRowStatus = "possible_duplicate"
	BankImportAlreadyAccounted   BankImportRowStatus = "already_accounted"
	BankImportExcluded           BankImportRowStatus = "excluded"
)

type BankImportMatch struct {
	// Position is one-based for a match within the current batch.
	Position                             int
	TransactionID, PackageID, ProposalID string
	Reason                               string
	DestinationAccountID                 string
}

type BankImportRowReview struct {
	Position int
	// ProposalPosition is one-based for selected rows, and zero otherwise.
	ProposalPosition int
	Status           BankImportRowStatus
	Reasons          []string
	Matches          []BankImportMatch
}

type BankImportAmount struct {
	Count int
	// Totals use unsigned magnitudes with four decimal places.
	Amount string
}

type BankImportTotals struct {
	BankImportGroup
	Recognized, AlreadyAccounted, Excluded, Selected BankImportAmount
}

type BankImportReconciliation struct {
	BankImportGroup
	ScreenshotID                             string
	Status                                   string
	BankAmount, RecognizedAmount, Difference string
}

type BankImportReview struct {
	Rows               []BankImportRowReview
	Totals             []BankImportTotals
	Reconciliation     []BankImportReconciliation
	Proposals          []DraftProposalInput
	EvidenceAccountIDs []string
}
