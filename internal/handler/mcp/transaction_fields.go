package mcphandler

import (
	"fmt"
	"strings"
	"time"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

type transactionFields struct {
	AccountID             *string                `json:"accountId,omitempty" jsonschema:"Source account UUID."`
	ToAccountID           *string                `json:"toAccountId,omitempty" jsonschema:"Destination account UUID for a transfer."`
	Type                  *model.TransactionType `json:"type,omitempty" jsonschema:"expense, income or transfer."`
	Currency              *string                `json:"currency,omitempty" jsonschema:"Source account currency as a three-letter code."`
	Amount                *float64               `json:"amount,omitempty" jsonschema:"Positive source-currency amount, at most four decimal places."`
	ToAmount              *float64               `json:"toAmount,omitempty" jsonschema:"Actual positive amount credited in the destination currency."`
	DefaultCurrency       *string                `json:"defaultCurrency,omitempty" jsonschema:"Reporting currency, for example RUB."`
	DefaultCurrencyAmount *float64               `json:"defaultCurrencyAmount,omitempty" jsonschema:"Actual reporting-currency equivalent, for example the amount in rubles."`
	ExchangeRate          *float64               `json:"exchangeRate,omitempty" jsonschema:"Explicit exchange rate with at most six decimal places."`
	CategoryID            *string                `json:"categoryId,omitempty" jsonschema:"Category UUID matching the transaction type."`
	Description           *string                `json:"description,omitempty" jsonschema:"Description; an empty string clears the text."`
	Date                  *string                `json:"date,omitempty" jsonschema:"Calendar date YYYY-MM-DD or an RFC3339 timestamp."`
	Tags                  []string               `json:"tags,omitempty" jsonschema:"Tag names. An empty list removes all tags."`
	Shares                []bankImportShare      `json:"shares,omitempty" jsonschema:"Manual source-account member shares."`
	ClearFields           []string               `json:"clearFields,omitempty" jsonschema:"Explicitly clear optional fields: description, categoryId, toAccountId, toAmount, exchangeRate, defaultCurrency, defaultCurrencyAmount, tags or shares. Clearing shares restores defaults."`
}

func optionalToolID(field string, raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	id, err := parseToolUUID(field, *raw)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (r transactionFields) update() (model.UpdateTransactionReq, error) {
	source, err := optionalToolID("accountId", r.AccountID)
	if err != nil {
		return model.UpdateTransactionReq{}, err
	}
	destination, err := optionalToolID("toAccountId", r.ToAccountID)
	if err != nil {
		return model.UpdateTransactionReq{}, err
	}
	category, err := optionalToolID("categoryId", r.CategoryID)
	if err != nil {
		return model.UpdateTransactionReq{}, err
	}
	date, err := transactionToolDate(r.Date)
	if err != nil {
		return model.UpdateTransactionReq{}, err
	}
	req := model.UpdateTransactionReq{AccountID: source, ToAccountID: destination, Type: r.Type, Currency: normalizedCurrency(r.Currency), Amount: r.Amount, ToAmount: r.ToAmount, DefaultCurrency: normalizedCurrency(r.DefaultCurrency), DefaultCurrencyAmount: r.DefaultCurrencyAmount, ExchangeRate: r.ExchangeRate, CategoryID: category, Description: r.Description, Date: date, Tags: r.Tags, ClearFields: r.ClearFields}
	if r.Shares != nil {
		req.Shares = make([]model.ShareReq, len(r.Shares))
		for i, share := range r.Shares {
			req.Shares[i] = model.ShareReq(share)
		}
	}
	return req, nil
}

func normalizedCurrency(raw *string) *string {
	if raw == nil {
		return nil
	}
	return ptr.To(strings.ToUpper(strings.TrimSpace(*raw)))
}

func transactionToolDate(raw *string) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	value, err := time.Parse(time.RFC3339, *raw)
	if err != nil {
		value, err = time.Parse(time.DateOnly, *raw)
	}
	if err != nil {
		return nil, fmt.Errorf("invalid date: %w", apperr.ErrValidation)
	}
	return &value, nil
}

func (r transactionFields) create() (model.CreateTransactionReq, error) {
	req, err := r.update()
	if err != nil {
		return model.CreateTransactionReq{}, err
	}
	if req.AccountID == nil || req.Type == nil || req.Amount == nil || req.Currency == nil || req.Date == nil || len(req.ClearFields) > 0 {
		return model.CreateTransactionReq{}, fmt.Errorf("create requires accountId, type, amount, currency and date: %w", apperr.ErrValidation)
	}
	return model.CreateTransactionReq{AccountID: *req.AccountID, ToAccountID: req.ToAccountID, Type: *req.Type, Amount: *req.Amount, Currency: *req.Currency, Date: *req.Date, ToAmount: req.ToAmount, DefaultCurrency: req.DefaultCurrency, DefaultCurrencyAmount: req.DefaultCurrencyAmount, ExchangeRate: req.ExchangeRate, CategoryID: req.CategoryID, Description: req.Description, Tags: req.Tags, Shares: req.Shares}, nil
}
