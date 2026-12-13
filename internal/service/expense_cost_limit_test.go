package service_test

import (
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (s *ExpenseCostSuite) TestAccepts250ExpenseIDsAndRejects251() {
	ids := make([]string, 250)
	expenses := make([]model.ExpenseCostEvent, 250)
	for i := range ids {
		expenses[i] = fifoExpense(i+10, 2, 1, "RUB", 1, true)
		ids[i] = expenses[i].ID
	}
	history := fifoHistory(expenses...)
	history.Accounts[0].InitialBalance = 500
	report := s.calculate(history, model.ExpenseCostFilter{ExpenseIDs: ids})
	s.Len(report.Expenses, 250)
	_, err := s.svc.Calculate(s.T().Context(), "user", model.ExpenseCostFilter{ExpenseIDs: append(ids, fifoID(999))})
	s.ErrorIs(err, apperr.ErrValidation)
}
