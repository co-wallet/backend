package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

//go:generate mockgen -source=expense_summary.go -destination=mocks/mock_expense_summary.go -package=mocks

type ExpenseSummaryAnalytics interface {
	ByCategory(context.Context, model.AnalyticsFilter) ([]model.CategoryStat, error)
}

type ExpenseSummaryAccounts interface {
	ListByUser(context.Context, string) ([]model.Account, error)
}

type ExpenseSummaryUsers interface {
	GetByID(context.Context, string) (model.User, error)
}

type ExpenseSummaryService struct {
	analytics ExpenseSummaryAnalytics
	accounts  ExpenseSummaryAccounts
	users     ExpenseSummaryUsers
}

func NewExpenseSummaryService(analytics ExpenseSummaryAnalytics, accounts ExpenseSummaryAccounts, users ExpenseSummaryUsers) *ExpenseSummaryService {
	return &ExpenseSummaryService{analytics: analytics, accounts: accounts, users: users}
}

func (s *ExpenseSummaryService) Summary(ctx context.Context, userID string, req model.ExpenseSummaryFilter) (model.ExpenseSummary, error) {
	from, to, zone, err := expenseSummaryPeriod(req, time.Now())
	if err != nil {
		return model.ExpenseSummary{}, err
	}
	ids, err := s.checkExpenseAccounts(ctx, userID, req.AccountIDs)
	if err != nil {
		return model.ExpenseSummary{}, err
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		user, err := s.users.GetByID(ctx, userID)
		if err != nil {
			return model.ExpenseSummary{}, fmt.Errorf("expense summary user: %w", err)
		}
		currency = user.DefaultCurrency
	}
	if len(currency) != 3 || strings.IndexFunc(currency, func(r rune) bool { return r < 'A' || r > 'Z' }) >= 0 {
		return model.ExpenseSummary{}, fmt.Errorf("currency must be a 3-letter ISO code: %w", apperr.ErrValidation)
	}
	categories, err := s.analytics.ByCategory(ctx, model.AnalyticsFilter{
		UserID: userID, DateFrom: from, DateTo: to, AccountIDs: ids, DisplayCurrency: currency,
		TxType: model.TransactionTypeExpense, AmountMode: model.AmountModeShare,
	})
	if err != nil {
		return model.ExpenseSummary{}, fmt.Errorf("expense summary categories: %w", err)
	}
	return model.ExpenseSummary{DateFrom: from, DateTo: to, TimeZone: zone, Currency: currency, Categories: categories}, nil
}

func (s *ExpenseSummaryService) checkExpenseAccounts(ctx context.Context, userID string, rawIDs []string) ([]string, error) {
	if len(rawIDs) == 0 {
		return nil, nil
	}
	ids := make(map[string]struct{}, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			return nil, fmt.Errorf("invalid account ID: %w", apperr.ErrValidation)
		}
		ids[id.String()] = struct{}{}
	}
	accounts, err := s.accounts.ListByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("expense summary accounts: %w", err)
	}
	selected := make([]string, 0, len(ids))
	for _, account := range accounts {
		if _, ok := ids[account.ID]; ok {
			selected = append(selected, account.ID)
		}
	}
	if len(selected) != len(ids) {
		return nil, fmt.Errorf("expense summary account unavailable: %w", apperr.ErrNotFound)
	}
	return selected, nil
}

func expenseSummaryPeriod(req model.ExpenseSummaryFilter, now time.Time) (time.Time, time.Time, string, error) {
	zone := strings.TrimSpace(req.TimeZone)
	if zone == "" {
		zone = "UTC"
	}
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		return time.Time{}, time.Time{}, "", fmt.Errorf("time zone must be an IANA name: %w", apperr.ErrValidation)
	}
	if req.DateFrom.IsZero() && req.DateTo.IsZero() {
		year, month, _ := now.In(loc).Date()
		first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
		return first, first.AddDate(0, 1, -1), zone, nil
	}
	from, to := calendarDate(req.DateFrom), calendarDate(req.DateTo)
	if from.IsZero() || to.IsZero() || from.After(to) {
		return time.Time{}, time.Time{}, "", fmt.Errorf("a calendar period requires both dates in order: %w", apperr.ErrValidation)
	}
	return from, to, zone, nil
}

func calendarDate(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
