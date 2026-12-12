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
	Version                  int64
	Position                 int
	Row                      *BankImportRow
	Details                  *BankImportTransactionDetails
	Excluded                 *bool
	RestorePossibleDuplicate bool
}

type BankImportDecision string

const (
	BankImportExclude      BankImportDecision = "exclude"
	BankImportRestore      BankImportDecision = "restore"
	BankImportLegacyReview BankImportDecision = "legacy_review"
)

type BankImportRowState struct {
	Decision          BankImportDecision
	Corrected         bool
	AppliedProposalID string
	SourceAccountID   string
	Details           *BankImportTransactionDetails
}

type BankImportTransactionDetails struct {
	CategoryID            *string
	Tags                  []string
	ExchangeRate          *float64
	DefaultCurrency       *string
	DefaultCurrencyAmount *float64
	Shares                []ShareReq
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
	ScreenshotID  string
	ScreenshotRow int
	// Legacy fields retained to recognize previously saved submissions.
	Excluded, IncludePossibleDuplicate bool
	// Optional transaction fields supplied when preparing the row.
	*BankImportTransactionDetails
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
	BankImportApplied            BankImportRowStatus = "applied"
	BankImportSkipped            BankImportRowStatus = "skipped"
)

type BankImportMatch struct {
	// Position is one-based for a match within the current batch.
	Position                              int
	TransactionID, PackageID, ProposalID  string
	Reason                                string
	SourceAccountID, DestinationAccountID string
}

type SavedBankImportMatch struct {
	Reason      string
	Transaction Transaction
}

type BankImportRowReview struct {
	Position int
	// ProposalPosition is one-based for rows with a pending or applied proposal.
	ProposalPosition                  int
	Status                            BankImportRowStatus
	Selected                          bool
	Details                           *BankImportTransactionDetails
	Reasons                           []string
	Matches                           []BankImportMatch
	SourceAccount, DestinationAccount Account
	RecognizedCurrency                string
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
