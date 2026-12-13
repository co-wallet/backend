package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

//go:generate mockgen -source=expense_cost.go -destination=mocks/mock_expense_cost.go -package=mocks

type ExpenseCostRepository interface {
	ReadExpenseCostHistory(context.Context, string, model.ExpenseCostScope) (model.ExpenseCostHistory, error)
}

type ExpenseCostService struct {
	repo                   ExpenseCostRepository
	requireVisibleEvidence bool
}

func NewExpenseCostService(repo ExpenseCostRepository) *ExpenseCostService {
	return &ExpenseCostService{repo: repo}
}

// WithVisibleEvidence restricts report references to fully visible operations.
func (s ExpenseCostService) WithVisibleEvidence() *ExpenseCostService {
	s.requireVisibleEvidence = true
	return &s
}

func (s *ExpenseCostService) Calculate(ctx context.Context, userID string, filter model.ExpenseCostFilter) (model.ExpenseCostReport, error) {
	var report model.ExpenseCostReport
	scope, err := expenseCostSelection(filter, &report)
	if err != nil {
		return model.ExpenseCostReport{}, err
	}
	history, ledger, err := s.readCostHistory(ctx, userID, scope, filter.Fees, filter.OpeningRates)
	if err != nil {
		return model.ExpenseCostReport{}, err
	}
	report.BaseCurrency = history.BaseCurrency
	report.Expenses, err = ledger.replay(ctx, history.Events, nil)
	if err != nil {
		return model.ExpenseCostReport{}, err
	}
	if len(report.Expenses) < len(scope.ExpenseIDs) {
		return model.ExpenseCostReport{}, fmt.Errorf("expense unavailable: %w", apperr.ErrNotFound)
	}
	if s.requireVisibleEvidence {
		redactExpenseCostReport(report.Expenses, history.Events)
	}
	return report, nil
}

func expenseCostSelection(filter model.ExpenseCostFilter, report *model.ExpenseCostReport) (model.ExpenseCostScope, error) {
	ids, err := expenseCostIDs(filter.ExpenseIDs)
	if err != nil {
		return model.ExpenseCostScope{}, err
	}
	accountIDs, err := expenseCostIDs(filter.AccountIDs)
	if err != nil {
		return model.ExpenseCostScope{}, err
	}
	scope := model.ExpenseCostScope{ExpenseIDs: ids, AccountIDs: accountIDs}
	if len(ids) > 0 {
		if len(accountIDs) > 0 || !filter.DateFrom.IsZero() || !filter.DateTo.IsZero() || strings.TrimSpace(filter.TimeZone) != "" {
			return model.ExpenseCostScope{}, fmt.Errorf("select expense IDs or a period and accounts: %w", apperr.ErrValidation)
		}
		return scope, nil
	}
	from, to, zone, err := analyticsCalendarPeriod(model.AnalyticsPeriodFilter{
		DateFrom: filter.DateFrom, DateTo: filter.DateTo, TimeZone: filter.TimeZone,
	}, time.Now())
	if err != nil {
		return model.ExpenseCostScope{}, err
	}
	report.DateFrom, report.DateTo, report.TimeZone = from, to, zone
	scope.DateFrom, scope.DateTo = &from, &to
	return scope, nil
}

// Use the same visibility snapshot as FIFO. An incoming transfer from an
// inaccessible account can explain unknown funds without identifying the transfer.
func redactExpenseCostReport(expenses []model.ExpenseCost, events []model.ExpenseCostEvent) {
	evidence := make(map[string][]string, len(events))
	for _, event := range events {
		if expenseCostEventVisible(event) {
			evidence[event.ID] = nil
		}
	}
	for i := range expenses {
		expenses[i] = safeDraftExpenseCost(expenses[i], evidence).Calculation
	}
}

func expenseCostEventVisible(event model.ExpenseCostEvent) bool {
	return event.AccountID != "" && (event.Type != model.TransactionTypeTransfer || event.ToAccountID != "")
}

// Preview inserts a prospective expense after the saved operations of its
// calendar date for replay. The repository is only used for reads.
func (s *ExpenseCostService) Preview(ctx context.Context, userID string, input model.ExpenseCostPreview) (model.ExpenseCost, error) {
	ids, err := expenseCostIDs([]string{input.AccountID})
	if err != nil {
		return model.ExpenseCost{}, err
	}
	date := calendarDate(input.Date)
	if date.IsZero() || !validExpensePreviewAmount(input.Amount) {
		return model.ExpenseCost{}, fmt.Errorf("expense preview requires a calendar date and a positive amount with up to four decimal places: %w", apperr.ErrValidation)
	}
	scope := model.ExpenseCostScope{PreviewAccountID: &ids[0], PreviewDate: &date}
	history, ledger, err := s.readCostHistory(ctx, userID, scope, input.Fees, nil)
	if err != nil {
		return model.ExpenseCost{}, err
	}
	account := ledger.accounts[ids[0]]
	if account == nil {
		return model.ExpenseCost{}, fmt.Errorf("expense account unavailable: %w", apperr.ErrNotFound)
	}
	preview := model.ExpenseCostEvent{
		Type: model.TransactionTypeExpense, AccountID: ids[0], Currency: account.account.Currency, Date: date, Amount: input.Amount,
	}
	results, err := ledger.replay(ctx, history.Events, &preview)
	if err != nil {
		return model.ExpenseCost{}, err
	}
	if s.requireVisibleEvidence {
		redactExpenseCostReport(results, history.Events)
	}
	return results[0], nil
}

func validExpensePreviewAmount(amount float64) bool {
	return positiveTransferAmount(amount) && amount <= 99999999999.9999 && moneyFloat(moneyRat(amount)) == amount
}

func (s *ExpenseCostService) readCostHistory(ctx context.Context, userID string, scope model.ExpenseCostScope, inputFees []model.TransferRateSelection, inputOpening []model.OpeningBalanceRate) (model.ExpenseCostHistory, *expenseCostLedger, error) {
	opening, err := normalizeOpeningRates(inputOpening)
	if err != nil {
		return model.ExpenseCostHistory{}, nil, err
	}
	for _, rate := range opening {
		scope.OpeningAccountIDs = append(scope.OpeningAccountIDs, rate.AccountID)
	}

	var fees []model.TransferRateSelection
	if len(inputFees) > 0 {
		var err error
		fees, _, err = validateTransferRateSelection(inputFees)
		if err != nil {
			return model.ExpenseCostHistory{}, nil, err
		}
		for _, step := range fees {
			scope.FeeExpenseIDs = append(scope.FeeExpenseIDs, step.FeeExpenseIDs...)
		}
	}
	history, err := s.repo.ReadExpenseCostHistory(ctx, userID, scope)
	if err != nil {
		return model.ExpenseCostHistory{}, nil, fmt.Errorf("expense cost history: %w", err)
	}
	if history.VisibleAccountCount != len(scope.AccountIDs) {
		return model.ExpenseCostHistory{}, nil, fmt.Errorf("expense account unavailable: %w", apperr.ErrNotFound)
	}
	if err := applyOpeningRates(&history, opening); err != nil {
		return model.ExpenseCostHistory{}, nil, err
	}
	sort.Slice(history.Events, func(i, j int) bool {
		return expenseEventBefore(history.Events[i], history.Events[j])
	})
	ledger, err := newExpenseCostLedger(history, fees)
	return history, ledger, err
}

func expenseCostIDs(rawIDs []string) ([]string, error) {
	if len(rawIDs) > maxDraftProposals {
		return nil, fmt.Errorf("select at most %d IDs: %w", maxDraftProposals, apperr.ErrValidation)
	}
	seen := make(map[uuid.UUID]bool, len(rawIDs))
	ids := make([]string, 0, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || seen[id] {
			return nil, fmt.Errorf("select valid, distinct IDs: %w", apperr.ErrValidation)
		}
		seen[id] = true
		ids = append(ids, id.String())
	}
	return ids, nil
}

func expenseEventBefore(first, second model.ExpenseCostEvent) bool {
	if !first.Date.Equal(second.Date) {
		return first.Date.Before(second.Date)
	}
	if !first.CreatedAt.Equal(second.CreatedAt) {
		return first.CreatedAt.Before(second.CreatedAt)
	}
	return first.ID < second.ID
}

func expenseTransferRate(from, to string, ratio float64) *model.DirectedTransferRate {
	return &model.DirectedTransferRate{FromCurrency: from, ToCurrency: to, ToPerFrom: ratio}
}

func expenseMoneyPointer(amount int64) *float64 {
	return ptr.To(float64(amount) / 10000)
}
