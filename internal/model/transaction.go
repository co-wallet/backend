package model

import "time"

type TransactionType string

const (
	TransactionTypeExpense  TransactionType = "expense"
	TransactionTypeIncome   TransactionType = "income"
	TransactionTypeTransfer TransactionType = "transfer"
)

func (t TransactionType) IsValid() bool {
	return t == TransactionTypeExpense || t == TransactionTypeIncome || t == TransactionTypeTransfer
}

type Transaction struct {
	Account               Account
	AccountTo             *Account // nil for transactions without a destination
	ReadOnly              bool
	ID                    string
	AccountID             string
	ToAccountID           *string
	ToAmount              *float64
	Type                  TransactionType
	Amount                float64
	Currency              string
	ExchangeRate          *float64
	DefaultCurrency       *string
	DefaultCurrencyAmount *float64
	CategoryID            *string
	CategoryName          *string
	Description           *string
	Date                  time.Time
	CreatedBy             string
	CreatedAt             time.Time
	UpdatedAt             time.Time
	Revision              int64
	Shares                []TransactionShare
	Tags                  []Tag
}

type TransactionShare struct {
	ID            string
	TransactionID string
	UserID        string
	Amount        float64
	IsCustom      bool
}

type CreateTransactionReq struct {
	AccountID             string
	ToAccountID           *string
	ToAmount              *float64
	Type                  TransactionType
	Amount                float64
	Currency              string
	ExchangeRate          *float64
	DefaultCurrency       *string
	DefaultCurrencyAmount *float64
	CategoryID            *string
	Description           *string
	Date                  time.Time
	Shares                []ShareReq // nil = auto-calculate from member defaults
	Tags                  []string   // tag names; upserted on create
}

type UpdateTransactionReq struct {
	Type                  *TransactionType
	Currency              *string
	ClearFields           []string
	AccountID             *string
	ToAccountID           *string
	Amount                *float64
	ToAmount              *float64
	ExchangeRate          *float64
	DefaultCurrency       *string
	DefaultCurrencyAmount *float64
	CategoryID            *string
	Description           *string
	Date                  *time.Time
	Shares                []ShareReq
	Tags                  []string // nil = don't change; []string{} = clear all tags
}

type ShareReq struct {
	UserID string
	Amount float64
}

type TransactionFilter struct {
	AccountIDs      []string
	Types           []TransactionType
	CategoryIDs     []string
	TagIDs          []string
	TagMode         string // "or" (default) or "and"
	WithoutCategory bool
	WithoutTags     bool
	Search          string
	DateFrom        *time.Time
	DateTo          *time.Time
	Page            int
	Limit           int
}
