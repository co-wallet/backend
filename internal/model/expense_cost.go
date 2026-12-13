package model

import "time"

// ExpenseCostFilter selects saved expenses by ID, or by an inclusive calendar
// period with optional accounts. With neither, it selects the current month.
type ExpenseCostFilter struct {
	OpeningRates []OpeningBalanceRate
	ExpenseIDs   []string
	AccountIDs   []string
	DateFrom     time.Time
	DateTo       time.Time
	TimeZone     string
	// Entries with a non-nil FeeExpenseIDs list override the saved evidence
	// for that transfer. An explicit empty list confirms no separate fees.
	Fees []TransferRateSelection
}

type ExpenseCostPreview struct {
	AccountID string
	Date      time.Time
	Amount    float64
	Fees      []TransferRateSelection
}

type ExpenseCostReport struct {
	DateFrom     time.Time
	DateTo       time.Time
	TimeZone     string
	BaseCurrency string
	Expenses     []ExpenseCost
}

type ExpenseCost struct {
	ExpenseID            string
	Revision             int64
	AccountID            string
	Date                 time.Time
	Currency             string
	BaseCurrency         string
	Amount               float64
	KnownBaseAmount      float64
	UnknownAmount        float64
	ShareAmount          *float64
	KnownShareBaseAmount *float64
	UnknownShareAmount   *float64
	// StorageBaseAmount is rounded once to the stored scale. It is nil if
	// any part is unknown, fees need clarification or the order is uncertain.
	StorageBaseAmount *float64
	BasisFingerprint  string
	Parts             []ExpenseCostPart
	Issues            []ExpenseCostIssue
}

type ExpenseCostPart struct {
	Amount     float64
	BaseAmount *float64
	// Rate gives units of the expense currency per unit of base currency.
	Rate    *DirectedTransferRate
	Sources []ExpenseCostSource
	Issues  []ExpenseCostIssue
}

type ExpenseCostSource struct {
	TransferID string
	Revision   int64
	Date       time.Time
	Rate       *DirectedTransferRate
	Fees       []TransferRateFee
	// FeesConfirmed is true when an explicit override states all separate fees.
	FeesConfirmed bool
}

type ExpenseCostIssueCode string

const (
	ExpenseCostOpeningBalance   ExpenseCostIssueCode = "unconfirmed_opening_balance"
	ExpenseCostUncostedIncome   ExpenseCostIssueCode = "income_without_cost"
	ExpenseCostInsufficient     ExpenseCostIssueCode = "insufficient_history"
	ExpenseCostUnavailable      ExpenseCostIssueCode = "history_unavailable"
	ExpenseCostIncomplete       ExpenseCostIssueCode = "incomplete_transfer"
	ExpenseCostOrderUncertain   ExpenseCostIssueCode = "order_uncertain"
	ExpenseCostFeeUncertain     ExpenseCostIssueCode = "fee_link_uncertain"
	ExpenseCostFeeInvalid       ExpenseCostIssueCode = "fee_cannot_be_allocated"
	ExpenseCostFeeTiming        ExpenseCostIssueCode = "fee_timing_uncertain"
	ExpenseCostAllocatedFee     ExpenseCostIssueCode = "expense_allocated_to_transfer"
	ExpenseCostAmountOutOfRange ExpenseCostIssueCode = "amount_out_of_range"
)

type ExpenseCostIssue struct {
	Code         ExpenseCostIssueCode
	TransferID   string
	FeeExpenseID string
}

// ExpenseCostScope is the normalized selection for a single history snapshot.
type ExpenseCostScope struct {
	AllVisible        bool
	OpeningAccountIDs []string
	ExpenseIDs        []string
	AccountIDs        []string
	DateFrom          *time.Time
	DateTo            *time.Time
	PreviewAccountID  *string
	PreviewDate       *time.Time
	FeeExpenseIDs     []string
}

type ExpenseCostHistory struct {
	BaseCurrency        string
	VisibleAccountCount int
	Accounts            []ExpenseCostAccount
	Events              []ExpenseCostEvent
}

type ExpenseCostAccount struct {
	Name               string
	OpeningBaseRate    *float64
	ID                 string
	Currency           string
	InitialBalance     float64
	InitialBalanceDate time.Time
}

type OpeningBalanceRate struct {
	AccountID    string
	BaseCurrency string
	Rate         float64
}

// ExpenseCostEvent includes only the visible sides of a movement. ToAmount
// includes the server's same-currency fallback, when applicable.
type ExpenseCostEvent struct {
	ID          string
	Revision    int64
	Date        time.Time
	CreatedAt   time.Time
	Type        TransactionType
	AccountID   string
	ToAccountID string
	Amount      float64
	Currency    string
	ToCurrency  string
	ToAmount    *float64
	ShareAmount *float64
	Selected    bool
	Description string
	Category    string
}
