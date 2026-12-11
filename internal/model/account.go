package model

import "time"

type AccountAccessMode string

const (
	AccountAccessModePersonal AccountAccessMode = "personal"
	AccountAccessModeShared   AccountAccessMode = "shared"
)

func (m AccountAccessMode) IsValid() bool {
	return m == AccountAccessModePersonal || m == AccountAccessModeShared
}

type AccountKind string

const (
	AccountKindSpending       AccountKind = "spending"
	AccountKindSavings        AccountKind = "savings"
	AccountKindSavingsAccount AccountKind = "savings_account"
	AccountKindDeposit        AccountKind = "deposit"
	AccountKindInvestment     AccountKind = "investment"
)

func (k AccountKind) IsValid() bool {
	return k == AccountKindSpending || k == AccountKindSavings || k == AccountKindDeposit ||
		k == AccountKindSavingsAccount || k == AccountKindInvestment
}

type Account struct {
	OwnerUsername      string
	AcceptTransfers    bool
	ID                 string
	OwnerID            string
	Name               string
	AccessMode         AccountAccessMode
	Kind               AccountKind
	Currency           string
	Icon               *string
	InitialBalance     float64
	InitialBalanceDate time.Time
	DeletedAt          *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time

	// Populated on demand
	Members []AccountMember
}

type AccountMember struct {
	AccountID    string
	UserID       string
	Username     string
	DefaultShare float64
}

// AccountBalance holds computed balance fields for one account.
type AccountBalance struct {
	AccountID      string
	BalanceNative  float64 // user's share in account's native currency
	BalanceDisplay float64 // user's share in display currency
	TotalNative    float64 // all-member total in account's native currency
	TotalDisplay   float64 // all-member total in display currency
}

type AccountWithBalance struct {
	Account         Account
	Balance         AccountBalance
	DisplayCurrency string
}

// Service-level DTOs

type CreateAccountMemberReq struct {
	Username     string
	DefaultShare float64
}

type CreateAccountReq struct {
	Members            []CreateAccountMemberReq
	AcceptTransfers    bool
	Name               string
	AccessMode         AccountAccessMode
	Kind               AccountKind
	Currency           string
	Icon               *string
	InitialBalance     float64
	InitialBalanceDate time.Time
}

type UpdateAccountReq struct {
	AcceptTransfers    *bool
	Name               *string
	AccessMode         *AccountAccessMode
	Icon               *string
	InitialBalance     *float64
	InitialBalanceDate *time.Time // nil = don't update
}

// TransferAccount contains only the information needed to choose a source or destination.
type TransferAccount struct {
	OwnerUsername string
	ID            string
	Name          string
	Icon          *string
	Currency      string
}
