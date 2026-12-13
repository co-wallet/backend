package service_test

import (
	"errors"

	"go.uber.org/mock/gomock"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (s *bankImportSuite) TestExternalAccountsAreAvailableOnlyForTransfers() {
	s.accounts.EXPECT().ListByUser(gomock.Any(), "transfer-user").Return([]model.Account{{ID: "owned", Name: "Mine", Currency: "RUB"}}, nil)
	s.accounts.EXPECT().ListAvailableTransferAccounts(gomock.Any(), "transfer-user").Return([]model.TransferAccount{{ID: "external", Name: "Other", Currency: "RUB", OwnerUsername: "other"}}, nil)
	s.lookup.EXPECT().Candidates(gomock.Any(), "transfer-user", "", []string{"external", "owned"}, gomock.Any(), gomock.Any()).Return(nil, nil)
	expense := bankRow("external", "RUB", -10, "", 0)
	incoming := expense
	incoming.Type, incoming.ToAccountID = model.TransactionTypeTransfer, "owned"
	outgoing := incoming
	outgoing.AccountID, outgoing.ToAccountID = "owned", "external"
	result, err := s.review.Review(s.T().Context(), "transfer-user", model.BankImportRequest{Rows: []model.BankImportRow{expense, incoming, outgoing}})
	s.Require().NoError(err)
	s.Require().Len(result.Proposals, 2)
	s.Equal([]string{"account_unavailable"}, result.Rows[0].Reasons)
	s.Equal("external", result.Proposals[0].Create.AccountID)
	s.Equal("owned", *result.Proposals[0].Create.ToAccountID)
	s.Equal("owned", result.Proposals[1].Create.AccountID)
	s.Equal("external", *result.Proposals[1].Create.ToAccountID)
}

func (s *bankImportSuite) TestTransferCatalogError() {
	failure := errors.New("catalog unavailable")
	s.accounts.EXPECT().ListByUser(gomock.Any(), "transfer-user").Return(nil, nil)
	s.accounts.EXPECT().ListAvailableTransferAccounts(gomock.Any(), "transfer-user").Return(nil, failure)
	_, err := s.review.Review(s.T().Context(), "transfer-user", model.BankImportRequest{Rows: []model.BankImportRow{bankRow("owned", "RUB", -10, "", 0)}})
	s.ErrorIs(err, failure)
}

func (s *bankImportSuite) TestOwnedAccountCatalogError() {
	failure := errors.New("accounts unavailable")
	s.accounts.EXPECT().ListByUser(gomock.Any(), "transfer-user").Return(nil, failure)
	_, err := s.review.Review(s.T().Context(), "transfer-user", model.BankImportRequest{Rows: []model.BankImportRow{bankRow("owned", "RUB", -10, "", 0)}})
	s.ErrorIs(err, failure)
}

func (s *bankImportSuite) TestInvalidExistingPackageID() {
	_, err := s.review.Review(s.T().Context(), "transfer-user", model.BankImportRequest{ExistingPackageID: "invalid", Rows: []model.BankImportRow{{}}})
	s.ErrorIs(err, apperr.ErrValidation)
}

func (s *bankImportSuite) TestNormalizesExistingPackageID() {
	const raw = "F5075F32-58B3-469C-A5F3-FA5D7CFA5F3A"
	const canonical = "f5075f32-58b3-469c-a5f3-fa5d7cfa5f3a"
	s.accounts.EXPECT().ListByUser(gomock.Any(), "transfer-user").Return([]model.Account{{ID: "owned", Currency: "RUB"}}, nil)
	s.accounts.EXPECT().ListAvailableTransferAccounts(gomock.Any(), "transfer-user").Return(nil, nil)
	s.lookup.EXPECT().Candidates(gomock.Any(), "transfer-user", canonical, []string{"owned"}, gomock.Any(), gomock.Any()).Return(nil, nil)
	result, err := s.review.Review(s.T().Context(), "transfer-user", model.BankImportRequest{ExistingPackageID: raw, Rows: []model.BankImportRow{bankRow("owned", "RUB", -10, "", 0)}})
	s.Require().NoError(err)
	s.Len(result.Proposals, 1)
}
