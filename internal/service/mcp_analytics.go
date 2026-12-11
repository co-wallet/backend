package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (s *MCPAnalyticsService) IncomeSummary(ctx context.Context, userID string, req model.AnalyticsPeriodFilter) (model.IncomeSummary, error) {
	filter, period, err := s.periodFilter(ctx, userID, req)
	if err != nil {
		return model.IncomeSummary{}, err
	}
	filter.TxType = model.TransactionTypeIncome
	totals, err := s.analytics.PeriodTotals(ctx, filter)
	if err != nil {
		return model.IncomeSummary{}, err
	}
	categories, err := s.analytics.ByCategory(ctx, filter)
	if err != nil {
		return model.IncomeSummary{}, err
	}
	return model.IncomeSummary{CategorizedAnalytics: model.CategorizedAnalytics{AnalyticsPeriod: period, Categories: categories},
		Income: totals.Income, IncomeMissingAmounts: totals.IncomeMissingAmounts}, nil
}

func (s *MCPAnalyticsService) TagBreakdown(ctx context.Context, userID string, req model.AnalyticsPeriodFilter, kind model.TransactionType) (model.TagBreakdown, error) {
	if kind != model.TransactionTypeIncome && kind != model.TransactionTypeExpense {
		return model.TagBreakdown{}, fmt.Errorf("type must be income or expense: %w", apperr.ErrValidation)
	}
	filter, period, err := s.periodFilter(ctx, userID, req)
	if err != nil {
		return model.TagBreakdown{}, err
	}
	filter.TxType = kind
	tags, err := s.analytics.ByTag(ctx, filter)
	if err != nil {
		return model.TagBreakdown{}, err
	}
	return model.TagBreakdown{AnalyticsPeriod: period, Type: kind, Tags: tags}, nil
}

func (s *MCPAnalyticsService) CashFlow(ctx context.Context, userID string, req model.AnalyticsPeriodFilter, interval model.AnalyticsInterval) (model.CashFlow, error) {
	if interval == "" {
		interval = model.AnalyticsIntervalDay
	}
	filter, period, err := s.periodFilter(ctx, userID, req)
	if err != nil {
		return model.CashFlow{}, err
	}
	starts, err := bucketStarts(period, interval)
	if err != nil {
		return model.CashFlow{}, err
	}
	stats, err := s.analytics.PeriodSeries(ctx, filter, interval)
	if err != nil {
		return model.CashFlow{}, err
	}
	return model.CashFlow{AnalyticsPeriod: period, Interval: interval, Buckets: cashFlowBuckets(period, starts, stats)}, nil
}

func bucketStarts(period model.AnalyticsPeriod, interval model.AnalyticsInterval) ([]time.Time, error) {
	const maxBuckets = 366
	start := period.DateFrom
	var months, days int
	switch interval {
	case model.AnalyticsIntervalDay:
		days = 1
	case model.AnalyticsIntervalWeek:
		start = start.AddDate(0, 0, -(int(start.Weekday())+6)%7)
		days = 7
	case model.AnalyticsIntervalMonth:
		start = start.AddDate(0, 0, 1-start.Day())
		months = 1
	default:
		return nil, fmt.Errorf("interval must be day, week or month: %w", apperr.ErrValidation)
	}
	var starts []time.Time
	for !start.After(period.DateTo) {
		if len(starts) == maxBuckets {
			return nil, fmt.Errorf("period exceeds %d intervals; select a shorter period or a larger interval: %w", maxBuckets, apperr.ErrValidation)
		}
		starts = append(starts, start)
		start = start.AddDate(0, months, days)
	}
	return append(starts, start), nil
}

func cashFlowBuckets(period model.AnalyticsPeriod, starts []time.Time, stats []model.AnalyticsBucket) []model.AnalyticsBucket {
	byStart := make(map[time.Time]model.AnalyticsPeriodTotals, len(stats))
	for _, stat := range stats {
		byStart[stat.DateFrom] = stat.AnalyticsPeriodTotals
	}
	buckets := make([]model.AnalyticsBucket, len(starts)-1)
	for i, start := range starts[:len(buckets)] {
		from, to := start, starts[i+1].AddDate(0, 0, -1)
		if from.Before(period.DateFrom) {
			from = period.DateFrom
		}
		if to.After(period.DateTo) {
			to = period.DateTo
		}
		buckets[i] = model.AnalyticsBucket{DateFrom: from, DateTo: to, AnalyticsPeriodTotals: byStart[start]}
	}
	return buckets
}

func (s *MCPAnalyticsService) TotalBalance(ctx context.Context, userID string, req model.TotalBalanceFilter) (model.TotalBalance, error) {
	mode, err := analyticsAmountMode(req.AmountMode)
	if err != nil {
		return model.TotalBalance{}, err
	}
	currency, err := s.displayCurrency(ctx, userID, req.Currency)
	if err != nil {
		return model.TotalBalance{}, err
	}
	kinds, err := dashboardAccountKinds(req.AccountKinds)
	if err != nil {
		return model.TotalBalance{}, err
	}
	accounts, err := s.selectAccounts(ctx, userID, req.AccountIDs)
	if err != nil {
		return model.TotalBalance{}, err
	}
	ids := dashboardAccountIDs(accounts, kinds, req.IncludeShared)
	result := model.TotalBalance{AccountIDs: ids, Currency: currency, AmountMode: mode}
	if len(ids) > 0 {
		result.Balance, err = s.analytics.Balance(ctx, model.AnalyticsFilter{
			UserID: userID, AccountIDs: ids, DisplayCurrency: currency, AmountMode: mode,
		})
	}
	return result, err
}

func dashboardAccountKinds(kinds []model.AccountKind) ([]model.AccountKind, error) {
	if kinds == nil {
		return []model.AccountKind{model.AccountKindSpending}, nil
	}
	for _, kind := range kinds {
		if !kind.IsValid() {
			return nil, fmt.Errorf("invalid accountKind: %w", apperr.ErrValidation)
		}
	}
	return kinds, nil
}

func dashboardAccountIDs(accounts []model.Account, kinds []model.AccountKind, includeShared bool) []string {
	ids := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if (includeShared || account.AccessMode != model.AccountAccessModeShared) && (len(kinds) == 0 || slices.Contains(kinds, account.Kind)) {
			ids = append(ids, account.ID)
		}
	}
	return ids
}
