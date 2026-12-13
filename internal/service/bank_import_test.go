package service_test

import (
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

type bankImportSuite struct {
	suite.Suite
	accounts *mocks.MockBankImportAccounts
	lookup   *mocks.MockBankImportLookup
	review   *service.BankImportService
}

var bankDay = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

func TestBankImportService(t *testing.T) {
	suite.Run(t, new(bankImportSuite))
}

func (s *bankImportSuite) SetupTest() {
	ctrl := gomock.NewController(s.T())
	s.accounts, s.lookup = mocks.NewMockBankImportAccounts(ctrl), mocks.NewMockBankImportLookup(ctrl)
	s.accounts.EXPECT().ListAvailableTransferAccounts(gomock.Any(), "user").Return(nil, nil).AnyTimes()
	s.review = service.NewBankImportService(s.accounts, s.lookup)
}

func bankRow(account, currency string, amount float64, screenshot string, row int) model.BankImportRow {
	return model.BankImportRow{
		AccountID: account, Date: bankDay, Currency: currency, Type: model.TransactionTypeExpense,
		SignedAmount: ptr.To(amount), ScreenshotID: screenshot, ScreenshotRow: row,
	}
}

func (s *bankImportSuite) TestScreenshotRetryOverlapAndTotals() {
	rows := []model.BankImportRow{
		bankRow("rub", "RUB", -25.0123, "photo-1", 1),
		bankRow("rub", "RUB", -25.0123, "photo-1", 1),
		bankRow("rub", "RUB", -25.0123, "photo-2", 1),
		bankRow("rub", "RUB", -25.0123, "photo-1", 2),
		bankRow("rub", "RUB", -25.0123, "photo-3", 1),
		bankRow("eur", "eur", 4.56, "photo-4", 1),
	}
	rows[0].Bank, rows[0].BankOperationID, rows[0].Description = "bank-a", "1234", "Cafe"
	rows[1] = rows[0]
	rows[2].Bank, rows[2].BankOperationID, rows[2].Description = "BANK-A", "1234", "Café"
	rows[3].Description, rows[3].Bank, rows[3].BankOperationID = "Cafe", "bank-a", "5678"
	rows[4].Description = "Cafe"
	rows[5].Type = model.TransactionTypeIncome
	rows[5].Date = time.Date(2026, 12, 10, 0, 30, 0, 0, time.FixedZone("UTC+3", 3*60*60))
	rub := model.BankImportGroup{Currency: "RUB", Type: model.TransactionTypeExpense}
	s.accounts.EXPECT().ListByUser(gomock.Any(), "user").Return([]model.Account{{ID: "rub", Currency: "RUB"}, {ID: "eur", Currency: "EUR"}}, nil)
	s.lookup.EXPECT().Candidates(gomock.Any(), "user", "", []string{"eur", "rub"}, []time.Time{bankDay}, gomock.Any()).Return(nil, nil)
	result, err := s.review.Review(s.T().Context(), "user", model.BankImportRequest{
		Rows: rows,
		Controls: []model.BankImportControl{
			{BankImportGroup: rub, ScreenshotID: "photo-1", Amount: "50.0246"},
			{BankImportGroup: rub, ScreenshotID: "photo-2", Amount: "25"},
			{BankImportGroup: rub, Amount: "75.0369"},
		},
	})
	s.Require().NoError(err)
	s.Require().Len(result.Proposals, 2)
	s.Equal(bankDay, result.Proposals[1].Create.Date)
	s.Equal(model.BankImportSelected, result.Rows[0].Status)
	s.Equal(model.BankImportAlreadyAccounted, result.Rows[1].Status)
	s.False(result.Rows[1].Selected)
	s.Equal(model.BankImportAlreadyAccounted, result.Rows[2].Status)
	s.Equal(model.BankImportPossibleDuplicate, result.Rows[3].Status)
	s.Equal(model.BankImportPossibleDuplicate, result.Rows[4].Status)
	s.False(result.Rows[4].Selected)
	s.NotEmpty(result.Rows[4].Matches)
	s.Equal(model.BankImportSelected, result.Rows[5].Status)
	s.Equal(2, result.Rows[5].ProposalPosition)
	s.Equal(model.BankImportTotals{
		BankImportGroup: rub, Recognized: model.BankImportAmount{Count: 5, Amount: "125.0615"},
		AlreadyAccounted: model.BankImportAmount{Count: 2, Amount: "50.0246"},
		Excluded:         model.BankImportAmount{Amount: "0.0000"}, Selected: model.BankImportAmount{Count: 1, Amount: "25.0123"},
	}, result.Totals[1])
	s.Equal("4.5600", result.Totals[0].Selected.Amount)
	s.Equal("unavailable", result.Reconciliation[0].Status)
	s.Equal("incomplete", result.Reconciliation[1].Status)
	s.Equal("matched", result.Reconciliation[2].Status)
	s.Equal("mismatch", result.Reconciliation[3].Status)
	s.Equal("0.0123", result.Reconciliation[3].Difference)
}

func (s *bankImportSuite) TestIncompleteAndUnmappedRows() {
	rows := []model.BankImportRow{
		{AccountName: "repeated", Type: model.TransactionTypeIncome, Currency: "RUB"},
		bankRow("foreign", "RUB", -12, "photo", 1),
		bankRow("rub", "EUR", 2, "photo", 2),
		bankRow("rub", "$", -3.12345, "photo", 3),
		bankRow("", "RUB", -4, "photo", 4),
	}
	rows[4].Type = model.TransactionTypeTransfer
	rows[4].AccountID, rows[4].ToAccountID = "rub", "eur"
	s.accounts.EXPECT().ListByUser(gomock.Any(), "user").Return([]model.Account{
		{ID: "rub", Name: "Repeated", Currency: "RUB"}, {ID: "rub-2", Name: "Repeated", Currency: "RUB"}, {ID: "eur", Currency: "EUR"},
	}, nil)
	result, err := s.review.Review(s.T().Context(), "user", model.BankImportRequest{Rows: rows, Controls: []model.BankImportControl{{
		BankImportGroup: model.BankImportGroup{Currency: "RUB", Type: model.TransactionTypeIncome},
		Amount:          "9",
	}}})
	s.Require().NoError(err)
	s.Empty(result.Proposals)
	for _, row := range result.Rows {
		s.Equal(model.BankImportNeedsClarification, row.Status)
		s.True(row.Selected)
	}
	s.ElementsMatch([]string{"invalid_date", "invalid_amount", "account_ambiguous"}, result.Rows[0].Reasons)
	s.Equal([]string{"account_unavailable"}, result.Rows[1].Reasons)
	s.ElementsMatch([]string{"sign_mismatch", "account_currency_mismatch"}, result.Rows[2].Reasons)
	s.ElementsMatch([]string{"invalid_currency", "invalid_amount"}, result.Rows[3].Reasons)
	s.Equal([]string{"destination_amount_required"}, result.Rows[4].Reasons)
	s.Equal("incomplete", result.Reconciliation[2].Status)
	s.Empty(result.Reconciliation[2].Difference)
}

func (s *bankImportSuite) TestConflictingSourceAndIgnoredSubmissionFlags() {
	rows := []model.BankImportRow{
		bankRow("rub", "RUB", -24, "photo", 1),
		bankRow("rub", "RUB", -25, "photo", 1),
		bankRow("rub", "RUB", -26, "photo", 2),
		bankRow("rub", "RUB", -28, "photo", 3),
	}
	rows[1].IncludePossibleDuplicate, rows[2].IncludePossibleDuplicate, rows[3].Excluded = true, true, true
	s.accounts.EXPECT().ListByUser(gomock.Any(), "user").Return([]model.Account{{ID: "rub", Currency: "RUB"}}, nil)
	s.lookup.EXPECT().Candidates(gomock.Any(), "user", "", []string{"rub"}, []time.Time{bankDay}, gomock.Any()).Return([]model.BankImportCandidate{{
		TransactionID: "saved", AccountID: "rub", Currency: "RUB", Amount: 26, Date: bankDay, Type: model.TransactionTypeExpense,
	}}, nil)
	result, err := s.review.Review(s.T().Context(), "user", model.BankImportRequest{Rows: rows})
	s.Require().NoError(err)
	s.Require().Len(result.Proposals, 1)
	s.Equal(28.0, result.Proposals[0].Create.Amount)
	s.Equal([]string{"source_identity_conflict"}, result.Rows[0].Reasons)
	s.Equal(model.BankImportNeedsClarification, result.Rows[1].Status)
	s.Equal(model.BankImportPossibleDuplicate, result.Rows[2].Status)
	s.Require().Len(result.Rows[2].Matches, 1)
	s.Equal("saved", result.Rows[2].Matches[0].TransactionID)
	s.Equal(model.BankImportSelected, result.Rows[3].Status)
}

func (s *bankImportSuite) TestRejectsDuplicateAndInvalidControls() {
	control := model.BankImportControl{BankImportGroup: model.BankImportGroup{Currency: "RUB", Type: model.TransactionTypeExpense}, Amount: "0"}
	for _, invalid := range [][]model.BankImportControl{{control, control}, {{BankImportGroup: control.BankImportGroup, Amount: "1.00001"}}} {
		_, err := s.review.Review(s.T().Context(), "user", model.BankImportRequest{Rows: []model.BankImportRow{{}}, Controls: invalid})
		s.ErrorIs(err, apperr.ErrValidation)
	}
}

func (s *bankImportSuite) TestTransferUsesOnlyExplicitAccountsAndAmount() {
	row := bankRow("", "RUB", -100, "", 0)
	row.Type, row.AccountName, row.ToAccountName, row.ToCurrency, row.ToAmount = model.TransactionTypeTransfer, "Wallet", "Wallet", "EUR", ptr.To(1.1)
	s.accounts.EXPECT().ListByUser(gomock.Any(), "user").Return([]model.Account{
		{ID: "rub", Name: "Wallet", Currency: "RUB"}, {ID: "eur", Name: "Wallet", Currency: "EUR"},
	}, nil)
	s.lookup.EXPECT().Candidates(gomock.Any(), "user", "", []string{"rub"}, []time.Time{bankDay}, gomock.Any()).Return(nil, nil)
	result, err := s.review.Review(s.T().Context(), "user", model.BankImportRequest{Rows: []model.BankImportRow{row}})
	s.Require().NoError(err)
	s.Require().Len(result.Proposals, 1)
	create := result.Proposals[0].Create
	s.Equal("rub", create.AccountID)
	s.Equal(ptr.To("eur"), create.ToAccountID)
	s.Equal(100.0, create.Amount)
	s.Equal(ptr.To(1.1), create.ToAmount)
}
