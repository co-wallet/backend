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
)

type DraftProposalInput struct {
	TransactionID    string
	ExpectedRevision *int64
	Create           *CreateTransactionReq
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
}

type DraftPackageSummary struct {
	ID        string
	AuthorID  string
	Source    string
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
	AppliedAt *time.Time
}

type DraftPackage struct {
	DraftPackageSummary
	Diagnostics json.RawMessage
	Proposals   []DraftProposal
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
