package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/service"
	"github.com/co-wallet/backend/internal/service/mocks"
)

type ExpenseSummarySuite struct {
	suite.Suite
	analytics *mocks.MockMCPAnalyticsSource
	accounts  *mocks.MockMCPAnalyticsAccounts
	users     *mocks.MockMCPAnalyticsUsers
	svc       *service.MCPAnalyticsService
}

func TestExpenseSummarySuite(t *testing.T) { suite.Run(t, new(ExpenseSummarySuite)) }

func (s *ExpenseSummarySuite) SetupTest() {
	ctrl := gomock.NewController(s.T())
	s.analytics = mocks.NewMockMCPAnalyticsSource(ctrl)
	s.accounts = mocks.NewMockMCPAnalyticsAccounts(ctrl)
	s.users = mocks.NewMockMCPAnalyticsUsers(ctrl)
	s.svc = service.NewMCPAnalyticsService(s.analytics, s.accounts, s.users)
}

func (s *ExpenseSummarySuite) TestCurrentCalendarMonthAndProfileCurrency() {
	zone := "Pacific/Kiritimati"
	loc, err := time.LoadLocation(zone)
	s.Require().NoError(err)
	before := time.Now().In(loc)
	s.users.EXPECT().GetByID(gomock.Any(), "user").Return(model.User{DefaultCurrency: "AMD"}, nil)
	s.analytics.EXPECT().ByCategory(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, f model.AnalyticsFilter) ([]model.CategoryStat, error) {
		// The call could straddle the local month boundary.
		after := time.Now().In(loc)
		s.Contains([]string{before.Format("2006-01"), after.Format("2006-01")}, f.DateFrom.Format("2006-01"))
		s.Equal(time.UTC, f.DateFrom.Location())
		s.Equal(1, f.DateFrom.Day())
		s.Equal(f.DateFrom.AddDate(0, 1, -1), f.DateTo)
		s.Equal("AMD", f.DisplayCurrency)
		s.Equal("user", f.UserID)
		s.Equal(model.AmountModeShare, f.AmountMode)
		s.Equal(model.TransactionTypeExpense, f.TxType)
		s.Empty(f.AccountIDs)
		s.Empty(f.AccountKinds)
		s.False(f.IncludeTransferExpenses)
		return []model.CategoryStat{}, nil
	})
	result, err := s.svc.Summary(context.Background(), "user", model.AnalyticsPeriodFilter{TimeZone: zone})
	s.Require().NoError(err)
	s.Equal(zone, result.TimeZone)
	s.Equal("AMD", result.Currency)
	s.NotNil(result.Categories)
	s.Empty(result.Categories)
}

func (s *ExpenseSummarySuite) TestRequestedDatesAndAccountFilters() {
	const accountID = "7e2463bc-a88b-4a03-9889-7b8a3bc7aaf2"
	from := time.Date(2026, 2, 11, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 5)
	s.accounts.EXPECT().ListByUser(gomock.Any(), "user").Return([]model.Account{{ID: accountID}}, nil)
	want := []model.CategoryStat{{CategoryID: "a", Amount: 25}, {CategoryID: "b", Amount: 10, MissingAmounts: 1}}
	s.analytics.EXPECT().ByCategory(gomock.Any(), model.AnalyticsFilter{
		UserID: "user", DateFrom: from, DateTo: to, AccountIDs: []string{accountID},
		DisplayCurrency: "EUR", TxType: model.TransactionTypeExpense, AmountMode: model.AmountModeShare,
	}).Return(want, nil)
	result, err := s.svc.Summary(context.Background(), "user", model.AnalyticsPeriodFilter{
		DateFrom: from, DateTo: to, AccountIDs: []string{accountID, accountID}, Currency: " eur ",
	})
	s.Require().NoError(err)
	s.Equal(model.CategorizedAnalytics{AnalyticsPeriod: model.AnalyticsPeriod{
		DateFrom: from, DateTo: to, TimeZone: "UTC", Currency: "EUR",
	}, Categories: want}, result)
}

func (s *ExpenseSummarySuite) TestRejectsUnavailableAccount() {
	s.accounts.EXPECT().ListByUser(gomock.Any(), "user").Return([]model.Account{}, nil)
	_, err := s.svc.Summary(context.Background(), "user", model.AnalyticsPeriodFilter{
		AccountIDs: []string{"7e2463bc-a88b-4a03-9889-7b8a3bc7aaf2"},
	})
	s.ErrorIs(err, apperr.ErrNotFound)
}

func (s *ExpenseSummarySuite) TestRejectsInvalidFilters() {
	for name, filter := range map[string]model.AnalyticsPeriodFilter{
		"timezone": {TimeZone: "Unknown/Zone"},
		"currency": {Currency: "12!"},
		"account":  {AccountIDs: []string{"invalid"}},
		"period":   {DateFrom: time.Date(2026, 2, 11, 0, 0, 0, 0, time.UTC)},
	} {
		s.Run(name, func() {
			_, err := s.svc.Summary(context.Background(), "user", filter)
			s.ErrorIs(err, apperr.ErrValidation)
		})
	}
}
