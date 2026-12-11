package model

import "time"

// TransferRateSelection identifies a saved transfer and its separate fee expenses.
// Nil FeeExpenseIDs leaves fee coverage unknown. An explicit empty list declares
// that there are no separate fees for this transfer.
type TransferRateSelection struct {
	TransferID    string
	FeeExpenseIDs []string
}

// TransferRateEntry contains the persisted facts needed to calculate a rate.
type TransferRateEntry struct {
	ID            string
	Revision      int64
	Type          TransactionType
	Date          time.Time
	FromAccountID string
	FromCurrency  string
	Amount        float64
	ToAccountID   string
	ToCurrency    string
	ToAmount      *float64
}

// DirectedTransferRate expresses units of ToCurrency per one unit of FromCurrency.
type DirectedTransferRate struct {
	FromCurrency string
	ToCurrency   string
	ToPerFrom    float64
}

type TransferRateFeeSide string

const (
	TransferRateFeeDebit  TransferRateFeeSide = "debit"
	TransferRateFeeCredit TransferRateFeeSide = "credit"
)

type TransferRateFee struct {
	ExpenseID string
	Revision  int64
	AccountID string
	Currency  string
	Amount    *float64
	Side      TransferRateFeeSide
}

type TransferRateStage struct {
	TransferID      string
	Revision        int64
	Date            time.Time
	FromAccountID   string
	FromCurrency    string
	ToAccountID     string
	ToCurrency      string
	RecordedDebit   *float64
	RecordedCredit  *float64
	DebitWithFees   *float64
	CreditAfterFees *float64
	FeesConfirmed   bool
	Fees            []TransferRateFee
	Rate            *DirectedTransferRate
}

type TransferRateIssueCode string

const (
	TransferRateFeesUnconfirmed  TransferRateIssueCode = "fees_unconfirmed"
	TransferRateFeeUnallocated   TransferRateIssueCode = "fee_cannot_be_allocated"
	TransferRateMissingDebit     TransferRateIssueCode = "missing_debit"
	TransferRateMissingCredit    TransferRateIssueCode = "missing_credit"
	TransferRateMissingTarget    TransferRateIssueCode = "missing_destination"
	TransferRateNonPositiveNet   TransferRateIssueCode = "non_positive_net_credit"
	TransferRateAmbiguousChain   TransferRateIssueCode = "ambiguous_chain"
	TransferRateDifferentDates   TransferRateIssueCode = "chain_out_of_date_order"
	TransferRateUnmatchedAmounts TransferRateIssueCode = "unmatched_intermediate_amounts"
)

type TransferRateIssue struct {
	Code         TransferRateIssueCode
	TransferIDs  []string
	FeeExpenseID string
}

// The totals include saved transfers and explicitly selected fees. Stages are in
// chain order when the account links identify a single path. A nil rate means the
// recorded facts do not support a rate. FeesConfirmed describes separate fees only.
type TransferRateResult struct {
	Stages        []TransferRateStage
	Issues        []TransferRateIssue
	Debited       *float64
	Credited      *float64
	Rate          *DirectedTransferRate
	FeesConfirmed bool
}
