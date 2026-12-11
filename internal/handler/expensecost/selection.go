package expensecost

import (
	"fmt"
	"time"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

type Period struct {
	AccountIDs []string `json:"accountIds,omitempty" jsonschema:"Restrict the period to these co-wallet account IDs."`
	DateFrom   string   `json:"dateFrom,omitempty" jsonschema:"Inclusive calendar start in YYYY-MM-DD format."`
	DateTo     string   `json:"dateTo,omitempty" jsonschema:"Inclusive calendar end in YYYY-MM-DD format."`
	TimeZone   string   `json:"timeZone,omitempty" jsonschema:"IANA time zone for the calendar period. Defaults to UTC."`
}

func (p Period) Dates() (time.Time, time.Time, error) {
	if p.DateFrom == "" && p.DateTo == "" {
		return time.Time{}, time.Time{}, nil
	}
	from, fromErr := time.Parse(time.DateOnly, p.DateFrom)
	to, toErr := time.Parse(time.DateOnly, p.DateTo)
	if fromErr != nil || toErr != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("expected dateFrom and dateTo in YYYY-MM-DD format: %w", apperr.ErrValidation)
	}
	return from, to, nil
}

type Selection struct {
	Period
	ExpenseIDs []string       `json:"expenseIds,omitempty" jsonschema:"Use these saved expense IDs in place of a period and accounts."`
	Fees       []FeeSelection `json:"fees,omitempty" jsonschema:"Optional clarifications for separate fees. FIFO finds transfers automatically."`
}

type FeeSelection struct {
	TransferID    string   `json:"transferId" jsonschema:"Transfer ID to clarify."`
	FeeExpenseIDs []string `json:"feeExpenseIds,omitempty" jsonschema:"Known separate fee expense IDs. An empty array confirms no separate fees. Omit or use null to rely on saved history."`
}

func (s Selection) Filter() (model.ExpenseCostFilter, error) {
	from, to, err := s.Dates()
	if err != nil {
		return model.ExpenseCostFilter{}, err
	}
	filter := model.ExpenseCostFilter{
		ExpenseIDs: s.ExpenseIDs, AccountIDs: s.AccountIDs, DateFrom: from, DateTo: to, TimeZone: s.TimeZone,
	}
	for _, item := range s.Fees {
		filter.Fees = append(filter.Fees, model.TransferRateSelection{TransferID: item.TransferID, FeeExpenseIDs: item.FeeExpenseIDs})
	}
	return filter, nil
}
