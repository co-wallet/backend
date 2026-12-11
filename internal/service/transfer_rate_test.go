package service_test

import (
	"context"
	"math"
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

const (
	transferOne   = "f5695d81-65e4-46dc-b271-654fb4471421"
	transferTwo   = "bea7c89d-7452-433c-bd44-c98d1a51429f"
	transferThree = "d28111cb-945b-461b-838f-31eb6bc0492e"
	transferFee   = "dba32b2e-fa25-4567-9f9b-b4ce0ca1910e"
	creditFee     = "a608dadd-d38b-4639-8f55-19bac79e8cb1"
)

type TransferRateSuite struct {
	suite.Suite
	repo *mocks.MockTransferRateRepository
	svc  *service.TransferRateService
}

func TestTransferRateSuite(t *testing.T) { suite.Run(t, new(TransferRateSuite)) }

func (s *TransferRateSuite) SetupTest() {
	s.repo = mocks.NewMockTransferRateRepository(gomock.NewController(s.T()))
	s.svc = service.NewTransferRateService(s.repo)
}

func (s *TransferRateSuite) TestChainWithSeparatelyRecordedFees() {
	first, second := rateTransfers()
	second.Amount = 39990
	debit := model.TransferRateEntry{ID: transferFee, Type: model.TransactionTypeExpense, FromAccountID: "rub", FromCurrency: "RUB", Amount: 100, Revision: 2}
	credit := model.TransferRateEntry{ID: creditFee, Type: model.TransactionTypeExpense, FromAccountID: "amd", FromCurrency: "AMD", Amount: 10}
	s.repo.EXPECT().ListForTransferRate(gomock.Any(), "user", []string{transferTwo, transferOne, transferFee, creditFee}).
		Return([]model.TransferRateEntry{credit, second, debit, first}, nil)
	out, err := s.svc.Calculate(context.Background(), "user", []model.TransferRateSelection{
		{TransferID: transferTwo, FeeExpenseIDs: []string{}},
		{TransferID: transferOne, FeeExpenseIDs: []string{transferFee, creditFee}},
	})
	s.Require().NoError(err)
	s.Require().Len(out.Stages, 2)
	s.Require().NotNil(out.Rate)
	s.True(out.FeesConfirmed)
	s.Empty(out.Issues)
	s.Equal(transferOne, out.Stages[0].TransferID)
	s.Equal(transferTwo, out.Stages[1].TransferID)
	s.Equal(int64(3), out.Stages[0].Revision)
	s.Equal(10000.0, *out.Stages[0].RecordedDebit)
	s.Equal(40000.0, *out.Stages[0].RecordedCredit)
	s.Equal(10100.0, *out.Debited)
	s.Equal(95.0, *out.Credited)
	s.Equal(model.TransferRateFeeDebit, out.Stages[0].Fees[0].Side)
	s.Equal(model.TransferRateFeeCredit, out.Stages[0].Fees[1].Side)
	s.Equal("AMD", out.Stages[0].Fees[1].Currency)
	s.Equal(int64(2), out.Stages[0].Fees[0].Revision)
	s.InDelta(39990.0/10100, out.Stages[0].Rate.ToPerFrom, 1e-12)
	s.InDelta(95.0/39990, out.Stages[1].Rate.ToPerFrom, 1e-12)
	s.Equal("RUB", out.Rate.FromCurrency)
	s.Equal("EUR", out.Rate.ToCurrency)
	s.InDelta(95.0/10100, out.Rate.ToPerFrom, 1e-12)
}

func (s *TransferRateSuite) TestUnknownFeesAndLegacySameCurrencyTransfer() {
	first, _ := rateTransfers()
	first.ToCurrency, first.ToAmount = "RUB", nil
	s.repo.EXPECT().ListForTransferRate(gomock.Any(), "user", []string{transferOne}).Return([]model.TransferRateEntry{first}, nil)
	out, err := s.svc.Calculate(context.Background(), "user", []model.TransferRateSelection{{TransferID: transferOne}})
	s.Require().NoError(err)
	s.Require().NotNil(out.Rate)
	s.False(out.FeesConfirmed)
	s.Equal(model.DirectedTransferRate{FromCurrency: "RUB", ToCurrency: "RUB", ToPerFrom: 1}, *out.Rate)
	s.Equal([]model.TransferRateIssue{{Code: model.TransferRateFeesUnconfirmed, TransferIDs: []string{transferOne}}}, out.Issues)
}

func (s *TransferRateSuite) TestInvalidChainEvidence() {
	for _, tc := range []struct {
		name   string
		adjust func(*model.TransferRateEntry, *model.TransferRateEntry) []model.TransferRateEntry
		code   model.TransferRateIssueCode
	}{
		{"missing cross currency credit", func(first, _ *model.TransferRateEntry) []model.TransferRateEntry {
			first.ToAmount = nil
			return nil
		}, model.TransferRateMissingCredit},
		{"branch", func(_, second *model.TransferRateEntry) []model.TransferRateEntry {
			third := *second
			third.ID, third.ToAccountID = transferThree, "other-eur"
			return []model.TransferRateEntry{third}
		}, model.TransferRateAmbiguousChain},
		{"intermediate accounts differ", func(_, second *model.TransferRateEntry) []model.TransferRateEntry {
			second.FromAccountID = "other-amd"
			return nil
		}, model.TransferRateAmbiguousChain},
		{"intermediate amount differs at saved precision", func(_, second *model.TransferRateEntry) []model.TransferRateEntry {
			second.Amount = 40000.0001
			return nil
		}, model.TransferRateUnmatchedAmounts},
		{"dates go backwards", func(first, second *model.TransferRateEntry) []model.TransferRateEntry {
			second.Date = first.Date.AddDate(0, 0, -1)
			return nil
		}, model.TransferRateDifferentDates},
	} {
		s.Run(tc.name, func() {
			first, second := rateTransfers()
			extra := tc.adjust(&first, &second)
			ids := []string{transferOne, transferTwo}
			selection := []model.TransferRateSelection{{TransferID: transferOne, FeeExpenseIDs: []string{}}, {TransferID: transferTwo, FeeExpenseIDs: []string{}}}
			for _, entry := range extra {
				ids = append(ids, entry.ID)
				selection = append(selection, model.TransferRateSelection{TransferID: entry.ID, FeeExpenseIDs: []string{}})
			}
			s.repo.EXPECT().ListForTransferRate(gomock.Any(), "user", ids).Return(append([]model.TransferRateEntry{first, second}, extra...), nil)
			out, err := s.svc.Calculate(context.Background(), "user", selection)
			s.Require().NoError(err)
			s.Nil(out.Rate)
			s.Require().Len(out.Issues, 1)
			s.Equal(tc.code, out.Issues[0].Code)
		})
	}
}

func (s *TransferRateSuite) TestRejectsUnallocatedFee() {
	first, _ := rateTransfers()
	fee := model.TransferRateEntry{ID: transferFee, Type: model.TransactionTypeExpense, FromAccountID: "unrelated", FromCurrency: "USD", Amount: 5}
	s.repo.EXPECT().ListForTransferRate(gomock.Any(), "user", []string{transferOne, transferFee}).Return([]model.TransferRateEntry{first, fee}, nil)
	out, err := s.svc.Calculate(context.Background(), "user", []model.TransferRateSelection{{TransferID: transferOne, FeeExpenseIDs: []string{transferFee}}})
	s.Require().NoError(err)
	s.Nil(out.Rate)
	s.False(out.FeesConfirmed)
	s.Equal([]model.TransferRateIssue{{Code: model.TransferRateFeeUnallocated, TransferIDs: []string{transferOne}, FeeExpenseID: transferFee}}, out.Issues)
	s.Equal(ptr.To(5.0), out.Stages[0].Fees[0].Amount)
}

func (s *TransferRateSuite) TestInvalidFeeAmountIsOmitted() {
	first, _ := rateTransfers()
	fee := model.TransferRateEntry{ID: transferFee, Type: model.TransactionTypeExpense, FromAccountID: "rub", FromCurrency: "RUB", Amount: math.NaN()}
	s.repo.EXPECT().ListForTransferRate(gomock.Any(), "user", []string{transferOne, transferFee}).Return([]model.TransferRateEntry{first, fee}, nil)
	out, err := s.svc.Calculate(context.Background(), "user", []model.TransferRateSelection{{TransferID: transferOne, FeeExpenseIDs: []string{transferFee}}})
	s.Require().NoError(err)
	s.Nil(out.Rate)
	s.Nil(out.Stages[0].Fees[0].Amount)
	s.Equal([]model.TransferRateIssue{{Code: model.TransferRateFeeUnallocated, TransferIDs: []string{transferOne}, FeeExpenseID: transferFee}}, out.Issues)
}

func (s *TransferRateSuite) TestRejectsUnavailableOrDuplicateOperation() {
	s.repo.EXPECT().ListForTransferRate(gomock.Any(), "user", []string{transferOne}).Return(nil, nil)
	out, err := s.svc.Calculate(context.Background(), "user", []model.TransferRateSelection{{TransferID: transferOne}})
	s.ErrorIs(err, apperr.ErrNotFound)
	s.Empty(out.Stages)
	_, err = s.svc.Calculate(context.Background(), "user", []model.TransferRateSelection{{TransferID: transferOne, FeeExpenseIDs: []string{transferOne}}})
	s.ErrorIs(err, apperr.ErrValidation)
}

func rateTransfers() (model.TransferRateEntry, model.TransferRateEntry) {
	date := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	return model.TransferRateEntry{ID: transferOne, Type: model.TransactionTypeTransfer, Date: date, Revision: 3,
			FromAccountID: "rub", FromCurrency: "RUB", Amount: 10000, ToAccountID: "amd", ToCurrency: "AMD", ToAmount: ptr.To(40000.0)},
		model.TransferRateEntry{ID: transferTwo, Type: model.TransactionTypeTransfer, Date: date.AddDate(0, 0, 1),
			FromAccountID: "amd", FromCurrency: "AMD", Amount: 40000, ToAccountID: "eur", ToCurrency: "EUR", ToAmount: ptr.To(95.0)}
}
