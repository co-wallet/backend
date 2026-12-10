package transactionhandler

import (
	"time"

	"github.com/co-wallet/backend/internal/model"
)

type ShareResponse struct {
	UserID   string  `json:"userId"`
	Amount   float64 `json:"amount"`
	IsCustom bool    `json:"isCustom"`
}

type TagResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type TransactionResponse struct {
	AccountOwnerUsername   string          `json:"accountOwnerUsername,omitempty"`
	ToAccountOwnerUsername string          `json:"toAccountOwnerUsername,omitempty"`
	AccountName            string          `json:"accountName"`
	ToAccountName          string          `json:"toAccountName"`
	ToCurrency             string          `json:"toCurrency"`
	ReadOnly               bool            `json:"readOnly"`
	ID                     string          `json:"id"`
	AccountID              string          `json:"accountId"`
	ToAccountID            *string         `json:"toAccountId"`
	ToAmount               *float64        `json:"toAmount"`
	Type                   string          `json:"type"`
	Amount                 float64         `json:"amount"`
	Currency               string          `json:"currency"`
	ExchangeRate           *float64        `json:"exchangeRate"`
	DefaultCurrency        *string         `json:"defaultCurrency"`
	DefaultCurrencyAmount  *float64        `json:"defaultCurrencyAmount"`
	CategoryID             *string         `json:"categoryId"`
	Description            *string         `json:"description"`
	Date                   time.Time       `json:"date"`
	CreatedBy              string          `json:"createdBy"`
	CreatedAt              time.Time       `json:"createdAt"`
	Revision               int64           `json:"revision"`
	Shares                 []ShareResponse `json:"shares"`
	Tags                   []TagResponse   `json:"tags"`
}

func toTransactionResponse(tx model.Transaction) TransactionResponse {
	shares := make([]ShareResponse, len(tx.Shares))
	for i, s := range tx.Shares {
		shares[i] = ShareResponse{UserID: s.UserID, Amount: s.Amount, IsCustom: s.IsCustom}
	}
	tags := make([]TagResponse, len(tx.Tags))
	for i, t := range tx.Tags {
		tags[i] = TagResponse{ID: t.ID, Name: t.Name}
	}
	toAccountName, toCurrency, toAccountOwnerUsername := "", "", ""
	if tx.AccountTo != nil {
		toAccountName, toCurrency = tx.AccountTo.Name, tx.AccountTo.Currency
		toAccountOwnerUsername = tx.AccountTo.OwnerUsername
	}
	return TransactionResponse{
		AccountOwnerUsername:   tx.Account.OwnerUsername,
		ToAccountOwnerUsername: toAccountOwnerUsername,
		ID:                     tx.ID,
		AccountName:            tx.Account.Name,
		ToAccountName:          toAccountName,
		ToCurrency:             toCurrency,
		ReadOnly:               tx.ReadOnly,
		AccountID:              tx.AccountID,
		ToAccountID:            tx.ToAccountID,
		ToAmount:               tx.ToAmount,
		Type:                   string(tx.Type),
		Amount:                 tx.Amount,
		Currency:               tx.Currency,
		ExchangeRate:           tx.ExchangeRate,
		DefaultCurrency:        tx.DefaultCurrency,
		DefaultCurrencyAmount:  tx.DefaultCurrencyAmount,
		CategoryID:             tx.CategoryID,
		Description:            tx.Description,
		Date:                   tx.Date,
		CreatedBy:              tx.CreatedBy,
		CreatedAt:              tx.CreatedAt,
		Revision:               tx.Revision,
		Shares:                 shares,
		Tags:                   tags,
	}
}
