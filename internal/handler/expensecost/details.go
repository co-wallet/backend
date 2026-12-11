package expensecost

import (
	"time"

	"github.com/co-wallet/backend/internal/model"
)

type Details struct {
	BaseCurrency      string   `json:"baseCurrency"`
	Currency          string   `json:"currency"`
	NativeAmount      float64  `json:"nativeAmount"`
	KnownBaseAmount   float64  `json:"knownBaseAmount"`
	UnknownAmount     float64  `json:"unknownAmount"`
	StorageBaseAmount *float64 `json:"storageBaseAmount,omitempty"`
	Parts             []part   `json:"parts"`
	Issues            []issue  `json:"issues"`
}

type issue struct {
	Code         model.ExpenseCostIssueCode `json:"code"`
	TransferID   string                     `json:"transferId,omitempty"`
	FeeExpenseID string                     `json:"feeExpenseId,omitempty"`
}

type part struct {
	Amount     float64  `json:"amount"`
	BaseAmount *float64 `json:"baseAmount,omitempty"`
	Rate       *rate    `json:"rate,omitempty"`
	Sources    []source `json:"sources"`
	Issues     []issue  `json:"issues"`
}

type rate struct {
	FromCurrency string  `json:"fromCurrency"`
	ToCurrency   string  `json:"toCurrency"`
	ToPerFrom    float64 `json:"toPerFrom"`
}

type source struct {
	TransferID    string    `json:"transferId"`
	Date          time.Time `json:"date"`
	Rate          *rate     `json:"rate,omitempty"`
	FeesConfirmed bool      `json:"feesConfirmed"`
	Fees          []fee     `json:"fees"`
}

type fee struct {
	ExpenseID string                    `json:"expenseId"`
	Currency  string                    `json:"currency"`
	Amount    *float64                  `json:"amount,omitempty"`
	Side      model.TransferRateFeeSide `json:"side"`
}

func Describe(cost model.ExpenseCost) Details {
	out := Details{
		BaseCurrency: cost.BaseCurrency, Currency: cost.Currency, NativeAmount: cost.Amount, KnownBaseAmount: cost.KnownBaseAmount,
		UnknownAmount: cost.UnknownAmount, StorageBaseAmount: cost.StorageBaseAmount,
		Parts: make([]part, 0, len(cost.Parts)), Issues: describeIssues(cost.Issues),
	}
	for _, item := range cost.Parts {
		row := part{Amount: item.Amount, BaseAmount: item.BaseAmount, Rate: (*rate)(item.Rate),
			Sources: make([]source, 0, len(item.Sources)), Issues: describeIssues(item.Issues)}
		for _, stage := range item.Sources {
			fees := make([]fee, 0, len(stage.Fees))
			for _, f := range stage.Fees {
				fees = append(fees, fee{f.ExpenseID, f.Currency, f.Amount, f.Side})
			}
			row.Sources = append(row.Sources, source{stage.TransferID, stage.Date, (*rate)(stage.Rate), stage.FeesConfirmed, fees})
		}
		out.Parts = append(out.Parts, row)
	}
	return out
}

func describeIssues(issues []model.ExpenseCostIssue) []issue {
	out := make([]issue, 0, len(issues))
	for _, item := range issues {
		out = append(out, issue(item))
	}
	return out
}
