package service_test

import (
	"context"
	"fmt"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"go.uber.org/mock/gomock"
)

func (s *ExpenseCostSuite) TestOrderIndependentPreviewAfterImportedOperations() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 1000)
	second := fifoTransfer(2, 3, 1, 2, "RUB", "AMD", 2000, 1000)
	income := model.ExpenseCostEvent{ID: fifoID(3), Type: model.TransactionTypeIncome, AccountID: fifoID(2), Currency: "AMD", Amount: 0.01, Date: second.Date, CreatedAt: second.CreatedAt}
	old := fifoExpense(4, 3, 2, "AMD", 50, false)
	old.CreatedAt = second.CreatedAt
	spent := fifoExpense(5, 4, 2, "AMD", 1200, false)
	left, right := fifoExpense(6, 5, 2, "AMD", 100, false), fifoExpense(7, 5, 2, "AMD", 200, false)
	history := fifoHistory(first, second, income, old, spent, left, right)
	s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", gomock.Any()).Return(history, nil)
	result, err := s.svc.Preview(s.T().Context(), "user", model.ExpenseCostPreview{AccountID: fifoID(2), Date: fifoDate(6), Amount: 169.98})
	s.Require().NoError(err)
	s.Empty(result.Issues)
	s.Equal(ptr.To(339.96), result.StorageBaseAmount)
	s.Require().Len(result.Parts, 1)
	s.Empty(result.Parts[0].Issues)
	s.Equal(second.ID, result.Parts[0].Sources[0].TransferID)
}

func (s *ExpenseCostSuite) TestOrderIndependentSavedExpenses() {
	transfer := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 2000)
	first, second := fifoExpense(2, 3, 2, "AMD", 100, true), fifoExpense(3, 3, 2, "AMD", 200, true)
	result := s.calculate(fifoHistory(transfer, first, second), model.ExpenseCostFilter{ExpenseIDs: []string{first.ID, second.ID}})
	s.Require().Len(result.Expenses, 2)
	s.Equal(ptr.To(50.0), result.Expenses[0].StorageBaseAmount)
	s.Equal(ptr.To(100.0), result.Expenses[1].StorageBaseAmount)
	s.Empty(result.Expenses[0].Issues)
	s.Empty(result.Expenses[1].Issues)
}

func (s *ExpenseCostSuite) TestOrderIndependentAfterTiedDebitsCrossDifferentLots() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
	second := fifoTransfer(2, 3, 1, 2, "RUB", "AMD", 400, 200)
	left, right := fifoExpense(3, 4, 2, "AMD", 80, true), fifoExpense(4, 4, 2, "AMD", 80, true)
	later := fifoExpense(5, 5, 2, "AMD", 50, true)
	result := s.calculate(fifoHistory(first, second, left, right, later), model.ExpenseCostFilter{ExpenseIDs: []string{left.ID, right.ID, later.ID}})
	s.Nil(result.Expenses[0].StorageBaseAmount)
	s.Nil(result.Expenses[1].StorageBaseAmount)
	s.Equal(ptr.To(100.0), result.Expenses[2].StorageBaseAmount)
	s.Empty(result.Expenses[2].Issues)
}

func (s *ExpenseCostSuite) TestOrderDependentTransfersRemainUncertain() {
	for _, received := range []float64{50, 200} {
		s.Run(fmt.Sprint(received), func() {
			first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
			second := fifoTransfer(2, 2, 1, 2, "RUB", "AMD", 200, 100)
			transfer := fifoTransfer(3, 3, 2, 4, "AMD", "EUR", received, received)
			expense := fifoExpense(4, 4, 4, "EUR", 50, true)
			result := s.calculate(fifoHistory(first, second, transfer, expense), model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
			s.Nil(result.StorageBaseAmount)
			s.Contains(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
		})
	}
}

func (s *ExpenseCostSuite) TestOrderDependentMiddleFundingRateRemainsVisible() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
	middle := fifoTransfer(2, 2, 1, 2, "RUB", "AMD", 200, 100)
	last := fifoTransfer(3, 2, 1, 2, "RUB", "AMD", 100, 100)
	expense := fifoExpense(4, 3, 2, "AMD", 50, true)
	result := s.calculate(fifoHistory(first, middle, last, expense), model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Nil(result.StorageBaseAmount)
	s.Contains(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
}

func (s *ExpenseCostSuite) TestOrderIndependentBaseFunding() {
	income := model.ExpenseCostEvent{ID: fifoID(1), Type: model.TransactionTypeIncome, AccountID: fifoID(1), Currency: "RUB", Amount: 2000, Date: fifoDate(2), CreatedAt: fifoDate(2)}
	move := fifoTransfer(2, 2, 1, 5, "RUB", "RUB", 1000, 1000)
	back := fifoTransfer(3, 2, 5, 1, "RUB", "RUB", 500, 500)
	exchange := fifoTransfer(4, 2, 1, 2, "RUB", "AMD", 1000, 2000)
	expense := fifoExpense(5, 3, 2, "AMD", 200, true)
	history := fifoHistory(income, move, back, exchange, expense)
	history.Accounts = append(history.Accounts, model.ExpenseCostAccount{ID: fifoID(5), Currency: "RUB", InitialBalanceDate: fifoDate(1)})
	result := s.calculate(history, model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Empty(result.Issues)
	s.Equal(ptr.To(100.0), result.StorageBaseAmount)
}

func (s *ExpenseCostSuite) TestOrderProofKeepsDebtBranchesIndependent() {
	transfer := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
	before := fifoExpense(2, 2, 2, "AMD", 50, true)
	before.CreatedAt = transfer.CreatedAt
	after := fifoExpense(3, 3, 2, "AMD", 25, true)
	result := s.calculate(fifoHistory(transfer, before, after), model.ExpenseCostFilter{ExpenseIDs: []string{before.ID, after.ID}})
	s.Nil(result.Expenses[0].StorageBaseAmount)
	s.Equal(ptr.To(25.0), result.Expenses[1].StorageBaseAmount)
	s.Empty(result.Expenses[1].Issues)
}

func (s *ExpenseCostSuite) TestOrderProofDoesNotHideOtherProblems() {
	transfer := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
	left, right := fifoExpense(2, 3, 2, "AMD", 100, true), fifoExpense(3, 3, 2, "AMD", 100, true)
	result := s.calculate(fifoHistory(transfer, left, right), model.ExpenseCostFilter{ExpenseIDs: []string{left.ID, right.ID}})
	for _, cost := range result.Expenses {
		s.Nil(cost.StorageBaseAmount)
		s.Contains(cost.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
	}
}

func (s *ExpenseCostSuite) TestOrderProofPreservesUnknownOpeningBalance() {
	left, right := fifoExpense(1, 2, 2, "AMD", 10, true), fifoExpense(2, 2, 2, "AMD", 20, true)
	history := fifoHistory(left, right)
	history.Accounts[1].InitialBalance = 100
	result := s.calculate(history, model.ExpenseCostFilter{ExpenseIDs: []string{left.ID, right.ID}})
	for _, cost := range result.Expenses {
		s.Nil(cost.StorageBaseAmount)
		s.Equal([]model.ExpenseCostIssue{{Code: model.ExpenseCostOpeningBalance}}, cost.Issues)
	}
}

func (s *ExpenseCostSuite) TestOrderProofRetainsUnequalBaseTransferCosts() {
	for _, feeCase := range []struct {
		received float64
		account  int
	}{{90, 1}, {100, 1}, {90, 5}} {
		s.Run(fmt.Sprint(feeCase), func() {
			topup := fifoTransfer(1, 2, 1, 5, "RUB", "RUB", 100, feeCase.received)
			fee := fifoExpense(2, 2, feeCase.account, "RUB", 10, false)
			fee.Description = "transfer-fee: " + topup.ID
			exchange := fifoTransfer(3, 2, 5, 2, "RUB", "AMD", 50, 100)
			expense := fifoExpense(4, 3, 2, "AMD", 100, true)
			history := fifoHistory(topup, fee, exchange, expense)
			history.Accounts = append(history.Accounts, model.ExpenseCostAccount{ID: fifoID(5), Currency: "RUB", InitialBalanceDate: fifoDate(1)})
			result := s.calculate(history, model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
			s.Nil(result.StorageBaseAmount)
			s.Contains(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
		})
	}
}

func (s *ExpenseCostSuite) TestOrderProofRespectsRecordedOrdering() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
	second := fifoTransfer(2, 2, 1, 2, "RUB", "AMD", 200, 100)
	second.CreatedAt = second.CreatedAt.AddDate(0, 0, 1)
	left, right := fifoExpense(3, 3, 2, "AMD", 10, false), fifoExpense(4, 3, 2, "AMD", 10, false)
	expense := fifoExpense(5, 4, 2, "AMD", 50, true)
	result := s.calculate(fifoHistory(first, second, left, right, expense), model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Empty(result.Issues)
	s.Equal(ptr.To(50.0), result.StorageBaseAmount)
}

func (s *ExpenseCostSuite) TestOrderProofLimitsCombinatorialWork() {
	var events []model.ExpenseCostEvent
	for i := 1; i <= 13; i++ {
		events = append(events, fifoTransfer(i, 2, 1, 2, "RUB", "AMD", 100, 100))
	}
	expense := fifoExpense(14, 2, 2, "AMD", 50, true)
	expense.CreatedAt = events[0].CreatedAt
	events = append(events, expense)
	result := s.calculate(fifoHistory(events...), model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Nil(result.StorageBaseAmount)
	s.Contains(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
}

func (s *ExpenseCostSuite) TestOrderProofKeepsImportedCalendarDates() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
	second := fifoTransfer(2, 3, 1, 2, "RUB", "AMD", 200, 100)
	second.CreatedAt = first.CreatedAt
	left, right := fifoExpense(3, 4, 2, "AMD", 10, false), fifoExpense(4, 4, 2, "AMD", 10, false)
	later := fifoExpense(5, 8, 2, "AMD", 10, false)
	history := fifoHistory(first, second, left, right, later)
	s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", gomock.Any()).Return(history, nil)
	result, err := s.svc.Preview(s.T().Context(), "user", model.ExpenseCostPreview{AccountID: fifoID(2), Date: fifoDate(6), Amount: 50})
	s.Require().NoError(err)
	s.Empty(result.Issues)
	s.Equal(ptr.To(50.0), result.StorageBaseAmount)
}

func (s *ExpenseCostSuite) TestOrderProofPreservesExistingBaseCurrencyFeeCost() {
	topup := fifoTransfer(1, 2, 1, 5, "RUB", "RUB", 100, 100)
	fee := fifoExpense(2, 2, 1, "RUB", 10, false)
	fee.Description = "transfer-fee: " + topup.ID
	income := model.ExpenseCostEvent{ID: fifoID(3), Type: model.TransactionTypeIncome, AccountID: fifoID(5), Currency: "RUB", Amount: 100, Date: fifoDate(3), CreatedAt: fifoDate(3)}
	spent := fifoExpense(4, 3, 5, "RUB", 100, false)
	spent.CreatedAt = income.CreatedAt
	exchange := fifoTransfer(5, 3, 5, 2, "RUB", "AMD", 50, 100)
	expense := fifoExpense(6, 4, 2, "AMD", 100, true)
	history := fifoHistory(topup, fee, income, spent, exchange, expense)
	history.Accounts = append(history.Accounts, model.ExpenseCostAccount{ID: fifoID(5), Currency: "RUB", InitialBalanceDate: fifoDate(1)})
	result := s.calculate(history, model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Nil(result.StorageBaseAmount)
	s.Contains(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
}

func (s *ExpenseCostSuite) TestOrderProofPreservesForeignIncomeAmbiguity() {
	topup := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100)
	income := model.ExpenseCostEvent{ID: fifoID(2), Type: model.TransactionTypeIncome, AccountID: fifoID(2), Currency: "AMD", Amount: 100, Date: fifoDate(3), CreatedAt: fifoDate(3)}
	left, right := fifoExpense(3, 3, 2, "AMD", 80, false), fifoExpense(4, 3, 2, "AMD", 80, true)
	left.CreatedAt, right.CreatedAt = income.CreatedAt, income.CreatedAt
	result := s.calculate(fifoHistory(topup, income, left, right), model.ExpenseCostFilter{ExpenseIDs: []string{right.ID}}).Expenses[0]
	s.Nil(result.StorageBaseAmount)
	s.Contains(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
}

func (s *ExpenseCostSuite) TestOrderPreviewCancellation() {
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	history := fifoHistory(fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 100))
	s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", gomock.Any()).Return(history, nil)
	_, err := s.svc.Preview(ctx, "user", model.ExpenseCostPreview{AccountID: fifoID(2), Date: fifoDate(3), Amount: 50})
	s.ErrorIs(err, context.Canceled)
}
