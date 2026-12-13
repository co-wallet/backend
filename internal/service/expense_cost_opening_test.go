package service_test

import (
	"github.com/co-wallet/backend/internal/model"
	"go.uber.org/mock/gomock"
)

func (s *ExpenseCostSuite) TestExplicitOpeningRate() {
	expense := fifoExpense(9, 4, 2, "AMD", 3, true)
	history := fifoHistory(expense)
	history.Accounts[1].InitialBalance = 10
	filter := model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}, OpeningRates: []model.OpeningBalanceRate{{AccountID: fifoID(2), BaseCurrency: "RUB", Rate: 100.123456}}}
	priced := s.calculate(history, filter).Expenses[0]
	s.Require().NotNil(priced.StorageBaseAmount)
	s.Equal(300.3704, *priced.StorageBaseAmount)
	s.Empty(priced.Issues)
}

func (s *ExpenseCostSuite) TestOpeningRateRequiresVisibleAccountAndMatchingBase() {
	for _, rate := range []model.OpeningBalanceRate{
		{AccountID: fifoID(99), BaseCurrency: "RUB", Rate: 100},
		{AccountID: fifoID(2), BaseCurrency: "USD", Rate: 100},
	} {
		s.SetupTest()
		expense := fifoExpense(9, 4, 2, "AMD", 3, true)
		s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", gomock.Any()).Return(fifoHistory(expense), nil)
		_, err := s.svc.Calculate(s.T().Context(), "user", model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}, OpeningRates: []model.OpeningBalanceRate{rate}})
		s.Error(err)
	}
}

func (s *ExpenseCostSuite) TestOpeningRateRejectsInvalidCurrencyOrAmount() {
	for _, rate := range []model.OpeningBalanceRate{
		{AccountID: fifoID(2), BaseCurrency: "RUB", Rate: 0},
		{AccountID: fifoID(2), BaseCurrency: "RUB", Rate: -1},
		{AccountID: fifoID(2), BaseCurrency: "RUB", Rate: 1.1234567},
		{AccountID: fifoID(2), BaseCurrency: "invalid", Rate: 100},
	} {
		s.SetupTest()
		_, err := s.svc.Calculate(s.T().Context(), "user", model.ExpenseCostFilter{ExpenseIDs: []string{fifoID(9)}, OpeningRates: []model.OpeningBalanceRate{rate}})
		s.Error(err)
	}
}

func (s *ExpenseCostSuite) TestNativeOpeningRateMustBeOne() {
	expense := fifoExpense(9, 4, 1, "RUB", 3, true)
	history := fifoHistory(expense)
	history.Accounts[0].InitialBalance = 10
	for _, rate := range []float64{1, 2} {
		s.SetupTest()
		s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", gomock.Any()).Return(history, nil)
		result, err := s.svc.Calculate(s.T().Context(), "user", model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}, OpeningRates: []model.OpeningBalanceRate{{AccountID: fifoID(1), BaseCurrency: "RUB", Rate: rate}}})
		if rate == 1 {
			s.Require().NoError(err)
			s.Require().NotNil(result.Expenses[0].StorageBaseAmount)
			s.Equal(3.0, *result.Expenses[0].StorageBaseAmount)
		} else {
			s.Error(err)
		}
	}
}
