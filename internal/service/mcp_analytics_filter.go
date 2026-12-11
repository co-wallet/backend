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

//go:generate mockgen -source=mcp_analytics_filter.go -destination=mocks/mock_mcp_analytics.go -package=mocks

type MCPAnalyticsSource interface {
	ByCategory(context.Context, model.AnalyticsFilter) ([]model.CategoryStat, error)
	ByTag(context.Context, model.AnalyticsFilter) ([]model.TagStat, error)
	PeriodTotals(context.Context, model.AnalyticsFilter) (model.AnalyticsPeriodTotals, error)
	PeriodSeries(context.Context, model.AnalyticsFilter, model.AnalyticsInterval) ([]model.AnalyticsBucket, error)
	Balance(context.Context, model.AnalyticsFilter) (float64, error)
}

type MCPAnalyticsAccounts interface {
	ListByUser(context.Context, string) ([]model.Account, error)
}

type MCPAnalyticsUsers interface {
	GetByID(context.Context, string) (model.User, error)
}

type MCPAnalyticsService struct {
	analytics MCPAnalyticsSource
	accounts  MCPAnalyticsAccounts
	users     MCPAnalyticsUsers
}

func NewMCPAnalyticsService(analytics MCPAnalyticsSource, accounts MCPAnalyticsAccounts, users MCPAnalyticsUsers) *MCPAnalyticsService {
	return &MCPAnalyticsService{analytics: analytics, accounts: accounts, users: users}
}

func (s *MCPAnalyticsService) Summary(ctx context.Context, userID string, req model.AnalyticsPeriodFilter) (model.CategorizedAnalytics, error) {
	f, period, err := s.periodFilter(ctx, userID, req)
	if err != nil {
		return model.CategorizedAnalytics{}, err
	}
	f.TxType = model.TransactionTypeExpense
	categories, err := s.analytics.ByCategory(ctx, f)
	if err != nil {
		return model.CategorizedAnalytics{}, fmt.Errorf("expense summary categories: %w", err)
	}
	if categories == nil {
		categories = []model.CategoryStat{}
	}
	return model.CategorizedAnalytics{AnalyticsPeriod: period, Categories: categories}, nil
}

func (s *MCPAnalyticsService) periodFilter(ctx context.Context, userID string, req model.AnalyticsPeriodFilter) (model.AnalyticsFilter, model.AnalyticsPeriod, error) {
	from, to, zone, err := analyticsCalendarPeriod(req, time.Now())
	if err != nil {
		return model.AnalyticsFilter{}, model.AnalyticsPeriod{}, err
	}
	mode, err := analyticsAmountMode(req.AmountMode)
	if err != nil {
		return model.AnalyticsFilter{}, model.AnalyticsPeriod{}, err
	}
	var ids []string
	if len(req.AccountIDs) > 0 {
		accounts, err := s.selectAccounts(ctx, userID, req.AccountIDs)
		if err != nil {
			return model.AnalyticsFilter{}, model.AnalyticsPeriod{}, err
		}
		for _, account := range accounts {
			ids = append(ids, account.ID)
		}
	}
	currency, err := s.displayCurrency(ctx, userID, req.Currency)
	if err != nil {
		return model.AnalyticsFilter{}, model.AnalyticsPeriod{}, err
	}
	return model.AnalyticsFilter{UserID: userID, DateFrom: from, DateTo: to, AccountIDs: ids,
		DisplayCurrency: currency, AmountMode: mode}, model.AnalyticsPeriod{DateFrom: from, DateTo: to, TimeZone: zone, Currency: currency}, nil
}

func (s *MCPAnalyticsService) displayCurrency(ctx context.Context, userID, raw string) (string, error) {
	currency := strings.ToUpper(strings.TrimSpace(raw))
	if currency == "" {
		user, err := s.users.GetByID(ctx, userID)
		if err != nil {
			return "", fmt.Errorf("analytics user: %w", err)
		}
		currency = user.DefaultCurrency
	}
	if !validCurrencyCode(currency) {
		return "", fmt.Errorf("currency must be a 3-letter ISO code: %w", apperr.ErrValidation)
	}
	return currency, nil
}

func analyticsAmountMode(mode model.AmountMode) (model.AmountMode, error) {
	if mode == "" {
		return model.AmountModeShare, nil
	}
	if !mode.IsValid() {
		return "", fmt.Errorf("amountMode must be share or total: %w", apperr.ErrValidation)
	}
	return mode, nil
}

func (s *MCPAnalyticsService) selectAccounts(ctx context.Context, userID string, rawIDs []string) ([]model.Account, error) {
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
		return nil, fmt.Errorf("analytics accounts: %w", err)
	}
	if len(ids) == 0 {
		return accounts, nil
	}
	selected := make([]model.Account, 0, len(ids))
	for _, account := range accounts {
		if _, ok := ids[account.ID]; ok {
			selected = append(selected, account)
		}
	}
	if len(selected) != len(ids) {
		return nil, fmt.Errorf("analytics account unavailable: %w", apperr.ErrNotFound)
	}
	return selected, nil
}

func analyticsCalendarPeriod(req model.AnalyticsPeriodFilter, now time.Time) (time.Time, time.Time, string, error) {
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
