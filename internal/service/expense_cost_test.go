package service_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/service"
	"github.com/co-wallet/backend/internal/service/mocks"
)

type ExpenseCostSuite struct {
	suite.Suite
	repo *mocks.MockExpenseCostRepository
	svc  *service.ExpenseCostService
}

func TestExpenseCostSuite(t *testing.T) {
	suite.Run(t, new(ExpenseCostSuite))
}

func (s *ExpenseCostSuite) SetupTest() {
	s.repo = mocks.NewMockExpenseCostRepository(gomock.NewController(s.T()))
	s.svc = service.NewExpenseCostService(s.repo)
}

func (s *ExpenseCostSuite) TestOldestLotsAndOneRoundAtTheEnd() {
	first, second := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 3200), fifoTransfer(2, 3, 1, 2, "RUB", "AMD", 3000, 10200)
	expense := fifoExpense(3, 4, 2, "AMD", 5000, true)
	expense.ShareAmount = ptr.To(1250.0)
	result := s.calculate(fifoHistory(expense, second, first), model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Require().Len(result.Parts, 2)
	s.Equal(3200.0, result.Parts[0].Amount)
	s.Equal(1800.0, result.Parts[1].Amount)
	s.Equal(first.ID, result.Parts[0].Sources[0].TransferID)
	s.Equal(second.ID, result.Parts[1].Sources[0].TransferID)
	s.Equal(model.DirectedTransferRate{FromCurrency: "RUB", ToCurrency: "AMD", ToPerFrom: 3.2}, *result.Parts[0].Rate)
	s.Require().NotNil(result.StorageBaseAmount)
	s.Equal(1529.4118, *result.StorageBaseAmount)
	s.Equal("1529.41", fmt.Sprintf("%.2f", result.KnownBaseAmount))
	s.InDelta(382.352941176, *result.KnownShareBaseAmount, 1e-8)
	s.Zero(result.UnknownAmount)
}

func (s *ExpenseCostSuite) TestEarlierExpensesAndExternalTransfersConsumeTheSameHistory() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 3200)
	second := fifoTransfer(2, 3, 1, 2, "RUB", "AMD", 3000, 10200)
	old := fifoExpense(3, 4, 2, "AMD", 1000, false)
	outgoing := model.ExpenseCostEvent{
		ID: fifoID(4), Date: fifoDate(5), CreatedAt: fifoDate(5), AccountID: fifoID(2), Type: model.TransactionTypeTransfer,
		Currency: "AMD", Amount: 1000,
	}
	selected := fifoExpense(5, 6, 2, "AMD", 2200, true)
	later := fifoExpense(6, 7, 2, "AMD", 100, true)
	filter := model.ExpenseCostFilter{DateFrom: fifoDate(6), DateTo: fifoDate(7)}
	result := s.calculate(fifoHistory(later, second, outgoing, old, first, selected), filter)
	s.Equal(fifoDate(6), result.DateFrom)
	s.Equal(fifoDate(7), result.DateTo)
	s.Equal("RUB", result.BaseCurrency)
	s.Require().Len(result.Expenses, 2)
	s.Equal([]float64{1200, 1000}, []float64{result.Expenses[0].Parts[0].Amount, result.Expenses[0].Parts[1].Amount})
	s.Equal(669.1176, *result.Expenses[0].StorageBaseAmount)
	s.Equal(29.4118, *result.Expenses[1].StorageBaseAmount)
}

func (s *ExpenseCostSuite) TestPartialCrossCurrencyAndSameCurrencyTransfers() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 3200)
	same := fifoTransfer(2, 3, 2, 3, "AMD", "AMD", 1600, 1600)
	last := fifoTransfer(3, 4, 3, 4, "AMD", "EUR", 800, 20)
	expense := fifoExpense(4, 5, 4, "EUR", 10, true)
	result := s.calculate(fifoHistory(first, same, last, expense), model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Require().NotNil(result.StorageBaseAmount)
	s.Equal(125.0, *result.StorageBaseAmount)
	s.Require().Len(result.Parts, 1)
	s.Require().Len(result.Parts[0].Sources, 3)
	s.Equal(first.ID, result.Parts[0].Sources[0].TransferID)
	s.Equal(same.ID, result.Parts[0].Sources[1].TransferID)
	s.Equal(1.0, result.Parts[0].Sources[1].Rate.ToPerFrom)
	s.Equal(last.ID, result.Parts[0].Sources[2].TransferID)
	s.Equal(0.08, result.Parts[0].Rate.ToPerFrom)
}

func (s *ExpenseCostSuite) TestSameBaseCurrencyTransferPreservesFeeCost() {
	baseTopUp := fifoTransfer(1, 2, 1, 5, "RUB", "RUB", 100, 100)
	baseFee := fifoExpense(2, 2, 1, "RUB", 10, false)
	baseFee.Description = "Комиссия за перевод " + baseTopUp.ID
	exchange := fifoTransfer(3, 3, 5, 2, "RUB", "AMD", 50, 160)
	expense := fifoExpense(4, 4, 2, "AMD", 160, true)
	history := fifoHistory(baseTopUp, baseFee, exchange, expense)
	history.Accounts = append(history.Accounts, model.ExpenseCostAccount{ID: fifoID(5), Currency: "RUB", InitialBalanceDate: fifoDate(1)})
	result := s.calculate(history, model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Require().NotNil(result.StorageBaseAmount)
	s.Equal(55.0, *result.StorageBaseAmount)
	s.Require().Len(result.Parts[0].Sources, 2)
	s.Equal(baseFee.ID, result.Parts[0].Sources[0].Fees[0].ExpenseID)
}

func (s *ExpenseCostSuite) TestSavedFeesAreAllocatedOnce() {
	transfer := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 3200)
	debitFee := fifoExpense(2, 2, 1, "RUB", 20, true)
	debitFee.Description = "Комиссия за перевод " + transfer.ID
	creditFee := fifoExpense(3, 2, 2, "AMD", 200, true)
	creditFee.Description = "transfer-fee: " + transfer.ID
	expense := fifoExpense(4, 3, 2, "AMD", 3000, true)
	result := s.calculate(fifoHistory(transfer, debitFee, creditFee, expense), model.ExpenseCostFilter{DateFrom: fifoDate(2), DateTo: fifoDate(3)})
	s.Require().Len(result.Expenses, 3)
	for _, fee := range result.Expenses[:2] {
		s.Nil(fee.StorageBaseAmount)
		s.Zero(fee.KnownBaseAmount)
		s.Contains(fee.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostAllocatedFee, TransferID: transfer.ID, FeeExpenseID: fee.ExpenseID})
	}
	priced := result.Expenses[2]
	s.Require().NotNil(priced.StorageBaseAmount)
	s.Equal(1020.0, *priced.StorageBaseAmount)
	fees := priced.Parts[0].Sources[0].Fees
	s.Require().Len(fees, 2)
	s.Equal(model.TransferRateFeeDebit, fees[0].Side)
	s.Equal(model.TransferRateFeeCredit, fees[1].Side)
}

func (s *ExpenseCostSuite) TestCandidateNeedsExplicitBindingButMatchingAmountAloneDoesNot() {
	transfer := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1100, 3200)
	candidate := fifoExpense(2, 2, 1, "RUB", 20, false)
	candidate.Category = "Банковские комиссии"
	ordinary := fifoExpense(3, 2, 1, "RUB", 20, false)
	expense := fifoExpense(4, 3, 2, "AMD", 400, true)
	history := fifoHistory(transfer, candidate, ordinary, expense)
	filter := model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}
	priced := s.calculate(history, filter).Expenses[0]
	s.Nil(priced.StorageBaseAmount)
	s.Equal(137.5, priced.KnownBaseAmount)
	s.Equal([]model.ExpenseCostIssue{{Code: model.ExpenseCostFeeUncertain, TransferID: transfer.ID, FeeExpenseID: candidate.ID}}, priced.Issues)

	filter.Fees = []model.TransferRateSelection{{TransferID: transfer.ID, FeeExpenseIDs: []string{candidate.ID}}}
	priced = s.calculate(history, filter).Expenses[0]
	s.Require().NotNil(priced.StorageBaseAmount)
	s.Equal(140.0, *priced.StorageBaseAmount)
	s.True(priced.Parts[0].Sources[0].FeesConfirmed)
	filter.Fees[0].FeeExpenseIDs = []string{}
	priced = s.calculate(history, filter).Expenses[0]
	s.Require().NotNil(priced.StorageBaseAmount)
	s.Equal(137.5, *priced.StorageBaseAmount)
}

func (s *ExpenseCostSuite) TestMixedDocumentedAndUnknownFunds() {
	first := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 3200)
	foreign := fifoTransfer(2, 3, 1, 2, "RUB", "AMD", 1000, 250)
	foreign.AccountID, foreign.Currency, foreign.Amount = "", "", 0
	income := model.ExpenseCostEvent{ID: fifoID(4), Type: model.TransactionTypeIncome, AccountID: fifoID(2), Date: fifoDate(1), Currency: "AMD", Amount: 200}
	expense := fifoExpense(3, 4, 2, "AMD", 3750, true)
	history := fifoHistory(foreign, income, first, expense)
	history.Accounts[1].InitialBalance = 100
	priced := s.calculate(history, model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Equal(1000.0, priced.KnownBaseAmount)
	s.Equal(550.0, priced.UnknownAmount)
	s.Nil(priced.StorageBaseAmount)
	s.Require().Len(priced.Parts, 4)
	s.Nil(priced.Parts[0].BaseAmount)
	s.Nil(priced.Parts[1].BaseAmount)
	s.Nil(priced.Parts[3].BaseAmount)
	s.Nil(priced.Parts[3].Sources[0].Rate)
	s.Contains(priced.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOpeningBalance})
	s.Contains(priced.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostUncostedIncome})
	s.Contains(priced.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostUnavailable})
}

func (s *ExpenseCostSuite) TestMissingCreditAndTiedOrderRemainVisible() {
	missing := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 100, 250)
	missing.ToAmount = nil
	transfer := fifoTransfer(2, 3, 1, 2, "RUB", "AMD", 1000, 3200)
	expense := fifoExpense(3, 3, 2, "AMD", 100, true)
	// The deterministic ID order is used only as a fallback for identical timestamps.
	expense.CreatedAt = transfer.CreatedAt
	priced := s.calculate(fifoHistory(expense, missing, transfer), model.ExpenseCostFilter{ExpenseIDs: []string{expense.ID}}).Expenses[0]
	s.Equal(31.25, priced.KnownBaseAmount)
	s.Nil(priced.StorageBaseAmount)
	s.Contains(priced.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostIncomplete, TransferID: missing.ID})
	s.Contains(priced.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
}

func (s *ExpenseCostSuite) TestBasisChangesWhenHistoryChangesAndPreviewReusesLots() {
	transfer := fifoTransfer(1, 2, 1, 2, "RUB", "AMD", 1000, 3200)
	selected := fifoExpense(3, 4, 2, "AMD", 2600, true)
	prior := fifoExpense(2, 3, 2, "AMD", 1000, false)
	filter := model.ExpenseCostFilter{ExpenseIDs: []string{selected.ID}}
	initial := s.calculate(fifoHistory(transfer, selected), filter).Expenses[0]
	withPrior := s.calculate(fifoHistory(transfer, selected, prior), filter).Expenses[0]
	s.NotEqual(initial.BasisFingerprint, withPrior.BasisFingerprint)
	s.Equal(400.0, withPrior.UnknownAmount)
	prior.Revision++
	revised := s.calculate(fifoHistory(transfer, selected, prior), filter).Expenses[0]
	s.NotEqual(withPrior.BasisFingerprint, revised.BasisFingerprint)
	unrelated := fifoExpense(5, 3, 4, "EUR", 100, false)
	unchanged := s.calculate(fifoHistory(transfer, selected, prior, unrelated), filter).Expenses[0]
	s.Equal(revised.BasisFingerprint, unchanged.BasisFingerprint)

	s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", model.ExpenseCostScope{
		PreviewAccountID: ptr.To(fifoID(2)), PreviewDate: ptr.To(fifoDate(4)),
	}).Return(fifoHistory(transfer, prior), nil)
	preview, err := s.svc.Preview(s.T().Context(), "user", model.ExpenseCostPreview{AccountID: fifoID(2), Date: fifoDate(4), Amount: 2600})
	s.Require().NoError(err)
	s.Empty(preview.ExpenseID)
	s.Equal(withPrior.KnownBaseAmount, preview.KnownBaseAmount)
	s.Equal(withPrior.UnknownAmount, preview.UnknownAmount)
}

func (s *ExpenseCostSuite) TestRejectsInvisibleExpensesAndInvalidFilters() {
	_, err := s.svc.Calculate(s.T().Context(), "user", model.ExpenseCostFilter{ExpenseIDs: []string{fifoID(1)}, DateTo: fifoDate(4)})
	s.ErrorIs(err, apperr.ErrValidation)
	_, err = s.svc.Preview(s.T().Context(), "user", model.ExpenseCostPreview{AccountID: fifoID(2), Date: fifoDate(4), Amount: 0.00123})
	s.ErrorIs(err, apperr.ErrValidation)
	s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", gomock.Any()).Return(model.ExpenseCostHistory{BaseCurrency: "RUB"}, nil)
	_, err = s.svc.Calculate(s.T().Context(), "user", model.ExpenseCostFilter{ExpenseIDs: []string{fifoID(1)}})
	s.ErrorIs(err, apperr.ErrNotFound)
}

func (s *ExpenseCostSuite) calculate(history model.ExpenseCostHistory, filter model.ExpenseCostFilter) model.ExpenseCostReport {
	s.T().Helper()
	s.repo.EXPECT().ReadExpenseCostHistory(gomock.Any(), "user", gomock.Any()).Return(history, nil)
	result, err := s.svc.Calculate(s.T().Context(), "user", filter)
	s.Require().NoError(err)
	return result
}

func fifoHistory(events ...model.ExpenseCostEvent) model.ExpenseCostHistory {
	return model.ExpenseCostHistory{BaseCurrency: "RUB", Events: events, Accounts: []model.ExpenseCostAccount{
		{ID: fifoID(1), Currency: "RUB", InitialBalanceDate: fifoDate(1)}, {ID: fifoID(2), Currency: "AMD", InitialBalanceDate: fifoDate(1)},
		{ID: fifoID(3), Currency: "AMD", InitialBalanceDate: fifoDate(1)}, {ID: fifoID(4), Currency: "EUR", InitialBalanceDate: fifoDate(1)},
	}}
}

func fifoTransfer(id, day, from, to int, currency, toCurrency string, amount, received float64) model.ExpenseCostEvent {
	return model.ExpenseCostEvent{ID: fifoID(id), Type: model.TransactionTypeTransfer, Date: fifoDate(day), CreatedAt: fifoDate(day),
		AccountID: fifoID(from), ToAccountID: fifoID(to), Currency: currency, ToCurrency: toCurrency, Amount: amount, ToAmount: &received, Revision: 1}
}

func fifoExpense(id, day, from int, currency string, amount float64, selected bool) model.ExpenseCostEvent {
	return model.ExpenseCostEvent{ID: fifoID(id), Type: model.TransactionTypeExpense, Date: fifoDate(day), CreatedAt: fifoDate(day).Add(time.Second),
		AccountID: fifoID(from), Currency: currency, Amount: amount, Selected: selected, Revision: 1}
}

func fifoDate(day int) time.Time {
	return time.Date(2026, time.November, day, 0, 0, 0, 0, time.UTC)
}

func fifoID(id int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012x", id)
}
