package model

import (
	"encoding/json"
	"time"
)

type DraftProposalStatus string

const (
	DraftPending  DraftProposalStatus = "pending"
	DraftExcluded DraftProposalStatus = "excluded"
	DraftApplied  DraftProposalStatus = "applied"
	DraftSkipped  DraftProposalStatus = "skipped"
	DraftConflict DraftProposalStatus = "conflict"
)

type DraftConflictReason string

const (
	DraftAccessChanged DraftConflictReason = "access_changed"
	DraftStale         DraftConflictReason = "stale_transaction"
	DraftInvalid       DraftConflictReason = "invalid_proposal"
	DraftNotPending    DraftConflictReason = "not_pending"
	DraftCostStale     DraftConflictReason = "stale_cost_basis"
	DraftCostBusy      DraftConflictReason = "cost_history_busy"
	DraftBankDuplicate DraftConflictReason = "bank_duplicate"
)

const ExpenseCostDraftSource = "expense_cost_recalculation"
const TransactionEditDraftSource = "transaction_edit"

type TransactionEdit = UpdateTransactionReq

type DraftProposalInput struct {
	Excluded         bool
	TransactionID    string
	ExpectedRevision *int64
	Create           *CreateTransactionReq
	Delete           bool
	Update           *UpdateTransactionReq
	Diagnostics      json.RawMessage
}

type DraftProposalEdit struct {
	Version     int64
	Create      *CreateTransactionReq
	Update      *UpdateTransactionReq
	Diagnostics json.RawMessage
	Excluded    *bool
}

type DraftProposal struct {
	ID                   string
	Status               DraftProposalStatus
	Kind                 string
	Conflict             DraftConflictReason
	Change               DraftProposalInput
	Before               *Transaction
	After                *Transaction
	AppliedTransactionID string
	ExpenseCost          *DraftExpenseCost
}

type DraftPackageSummary struct {
	ID         string
	AuthorID   string
	Source     string
	Version    int64
	CreatedAt  time.Time
	UpdatedAt  time.Time
	AppliedAt  *time.Time
	RejectedAt *time.Time
}

type DraftPackageStatus string

const (
	DraftPackageOpen     DraftPackageStatus = "draft"
	DraftPackageApplied  DraftPackageStatus = "applied"
	DraftPackageRejected DraftPackageStatus = "rejected"
)

func (p DraftPackageSummary) Status() DraftPackageStatus {
	switch {
	case p.RejectedAt != nil:
		return DraftPackageRejected
	case p.AppliedAt != nil:
		return DraftPackageApplied
	default:
		return DraftPackageOpen
	}
}

type DraftListView string

const (
	DraftListActive  DraftListView = "active"
	DraftListHistory DraftListView = "history"
)

type DraftPackage struct {
	DraftPackageSummary
	Diagnostics       json.RawMessage
	Proposals         []DraftProposal
	AppliedTotals     []DraftAppliedTotal
	ExpenseCostFilter *ExpenseCostFilter
	ExpenseCostKey    *string
	ExpenseCost       *DraftExpenseCostSummary
	BankImport        *DraftBankImportState
	ScenarioCost      *DraftScenarioCost
}

type DraftAppliedTotal struct {
	Currency string
	Type     string
	Count    int
	Amount   string
}

type DraftBankImportState struct {
	InitialKey     string
	CurrentKey     string
	AccountIDs     []string
	Submission     *BankImportRequest
	SubmissionKeys []string
	Rows           map[int]BankImportRowState
	Confirmation   *BankImportConfirmation
}

type BankImportConfirmation struct {
	Version     int64
	ProposalIDs []string
}

type DraftExpenseCost struct {
	Calculation        ExpenseCost
	EvidenceAccountIDs []string
	Unchanged          bool
}

type DraftExpenseCostSummary struct {
	BaseCurrency string
	Proposed     DraftExpenseCostTotals
	Applied      DraftExpenseCostTotals
}

type DraftExpenseCostTotals struct {
	Count                   int
	WithoutComparableBefore int
	After                   string
	ComparableBefore        string
	ComparableChange        string
}

type DraftBalanceChange struct {
	AccountID string
	Date      time.Time
	Amount    float64
}

type DraftBalanceProjection struct {
	AccountID   string
	AccountName string
	Currency    string
	Current     string
	Change      string
	Projected   string
}

type DraftScenarioCost struct {
	PreparedVersion  int64
	RequestKey       string
	Filter           ExpenseCostFilter
	InputProposalIDs []string
	OpeningBalances  []OpeningBalanceAssumption
}

type OpeningBalanceAssumption struct {
	AccountID    string
	AccountName  string
	Currency     string
	Amount       float64
	Date         time.Time
	BaseCurrency string
	Rate         float64
}
