package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/service/mocks"
)

type TransactionServiceSuite struct {
	suite.Suite
	ctrl        *gomock.Controller
	repo        *mocks.MockTransactionRepo
	accountRepo *mocks.MockAccountRepoForTx
	tagRepo     *mocks.MockTagRepo
	svc         *TransactionService
}

func (s *TransactionServiceSuite) SetupTest() {
	s.ctrl = gomock.NewController(s.T())
	s.repo = mocks.NewMockTransactionRepo(s.ctrl)
	s.accountRepo = mocks.NewMockAccountRepoForTx(s.ctrl)
	s.tagRepo = mocks.NewMockTagRepo(s.ctrl)
	s.svc = &TransactionService{repo: s.repo, accounts: s.accountRepo, tags: s.tagRepo}
}

func (s *TransactionServiceSuite) TearDownTest() {
	s.ctrl.Finish()
}

func TestTransactionServiceSuite(t *testing.T) {
	suite.Run(t, new(TransactionServiceSuite))
}

// --- Create ---

func (s *TransactionServiceSuite) TestCreate_PersonalAccount_SingleShare() {
	ctx := context.Background()
	userID := "user-1"
	req := model.CreateTransactionReq{
		AccountID: "acc-1",
		Type:      model.TransactionTypeExpense,
		Amount:    100.00,
		Currency:  "RUB",
		Date:      time.Now(),
	}

	s.accountRepo.EXPECT().IsMember(ctx, req.AccountID, userID).Return(true, nil)
	// single member → one share equal to full amount (required for analytics JOIN on transaction_shares)
	s.repo.EXPECT().GetMemberDefaults(ctx, req.AccountID).Return([]model.AccountMember{
		{UserID: userID, DefaultShare: 1.0},
	}, nil)
	s.repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Require().Len(tx.Shares, 1, "single-member account should produce one share for full amount")
		s.Equal(userID, tx.Shares[0].UserID)
		s.Equal(100.0, tx.Shares[0].Amount)
		s.Equal(userID, tx.CreatedBy)
		tx.ID = "tx-1"
		return tx, nil
	})

	tx, err := s.svc.Create(ctx, userID, req)
	s.NoError(err)
	s.Equal("tx-1", tx.ID)
}

func (s *TransactionServiceSuite) TestCreate_SharedAccount_AutoShares() {
	ctx := context.Background()
	userID := "user-1"
	req := model.CreateTransactionReq{
		AccountID: "acc-shared",
		Type:      model.TransactionTypeExpense,
		Amount:    100.00,
		Currency:  "RUB",
		Date:      time.Now(),
	}

	s.accountRepo.EXPECT().IsMember(ctx, req.AccountID, userID).Return(true, nil)
	s.repo.EXPECT().GetMemberDefaults(ctx, req.AccountID).Return([]model.AccountMember{
		{UserID: "user-1", DefaultShare: 0.5},
		{UserID: "user-2", DefaultShare: 0.5},
	}, nil)
	s.repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Require().Len(tx.Shares, 2)
		s.Equal(50.00, tx.Shares[0].Amount)
		s.Equal(50.00, tx.Shares[1].Amount)
		s.False(tx.Shares[0].IsCustom)
		tx.ID = "tx-2"
		return tx, nil
	})

	tx, err := s.svc.Create(ctx, userID, req)
	s.NoError(err)
	s.Equal("tx-2", tx.ID)
}

func (s *TransactionServiceSuite) TestCreate_CustomShares() {
	ctx := context.Background()
	userID := "user-1"
	req := model.CreateTransactionReq{
		AccountID: "acc-shared",
		Type:      model.TransactionTypeExpense,
		Amount:    100.00,
		Currency:  "RUB",
		Date:      time.Now(),
		Shares: []model.ShareReq{
			{UserID: "user-1", Amount: 70.00},
			{UserID: "user-2", Amount: 30.00},
		},
	}

	s.accountRepo.EXPECT().IsMember(ctx, req.AccountID, userID).Return(true, nil)
	s.repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Require().Len(tx.Shares, 2)
		s.True(tx.Shares[0].IsCustom)
		s.Equal(70.00, tx.Shares[0].Amount)
		tx.ID = "tx-3"
		return tx, nil
	})

	tx, err := s.svc.Create(ctx, userID, req)
	s.NoError(err)
	s.Equal("tx-3", tx.ID)
}

func (s *TransactionServiceSuite) TestCreate_InvalidShares_ReturnsValidationError() {
	ctx := context.Background()
	userID := "user-1"
	req := model.CreateTransactionReq{
		AccountID: "acc-shared",
		Type:      model.TransactionTypeExpense,
		Amount:    100.00,
		Currency:  "RUB",
		Date:      time.Now(),
		Shares: []model.ShareReq{
			{UserID: "user-1", Amount: 60.00},
			{UserID: "user-2", Amount: 30.00}, // sum = 90, not 100
		},
	}

	s.accountRepo.EXPECT().IsMember(ctx, req.AccountID, userID).Return(true, nil)

	_, err := s.svc.Create(ctx, userID, req)
	s.True(errors.Is(err, apperr.ErrValidation))
}

func (s *TransactionServiceSuite) TestCreate_NotMember_ReturnsForbidden() {
	ctx := context.Background()
	userID := "user-1"
	req := model.CreateTransactionReq{
		AccountID: "acc-1",
		Type:      model.TransactionTypeExpense,
		Amount:    100.00,
		Currency:  "RUB",
		Date:      time.Now(),
	}

	s.accountRepo.EXPECT().IsMember(ctx, req.AccountID, userID).Return(false, nil)

	_, err := s.svc.Create(ctx, userID, req)
	s.True(errors.Is(err, apperr.ErrForbidden))
}

func (s *TransactionServiceSuite) TestCreate_TransferMissingToAccount_ReturnsValidationError() {
	ctx := context.Background()
	req := model.CreateTransactionReq{
		AccountID: "acc-1",
		Type:      model.TransactionTypeTransfer,
		Amount:    100.00,
		Currency:  "RUB",
		Date:      time.Now(),
		// ToAccountID intentionally nil
	}

	_, err := s.svc.Create(ctx, "user-1", req)
	s.True(errors.Is(err, apperr.ErrValidation))
}

// --- GetByID ---

func (s *TransactionServiceSuite) TestGetByID_Success() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{ID: txID, AccountID: "acc-1"}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)
	s.tagRepo.EXPECT().ListForTransaction(ctx, txID).Return(nil, nil)

	tx, err := s.svc.GetByID(ctx, userID, txID)
	s.NoError(err)
	s.Equal(txID, tx.ID)
}

func (s *TransactionServiceSuite) TestGetByID_NotMember_ReturnsForbidden() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-99"

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID:        txID,
		AccountID: "acc-1",
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(false, nil)

	_, err := s.svc.GetByID(ctx, userID, txID)
	s.True(errors.Is(err, apperr.ErrForbidden))
}

func (s *TransactionServiceSuite) TestGetByID_NotFound_ReturnsNotFound() {
	ctx := context.Background()

	s.repo.EXPECT().GetByID(ctx, "tx-missing").Return(model.Transaction{}, apperr.ErrNotFound)

	_, err := s.svc.GetByID(ctx, "user-1", "tx-missing")
	s.True(errors.Is(err, apperr.ErrNotFound))
}

// --- Update ---

func (s *TransactionServiceSuite) TestUpdate_AmountNegative_ReturnsValidationError() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"
	neg := -50.00

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID:        txID,
		AccountID: "acc-1",
		Amount:    100.00,
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)

	_, err := s.svc.Update(ctx, userID, txID, model.UpdateTransactionReq{Amount: &neg})
	s.True(errors.Is(err, apperr.ErrValidation))
}

func (s *TransactionServiceSuite) TestUpdate_CustomShares_InvalidSum_ReturnsValidationError() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID:        txID,
		AccountID: "acc-1",
		Amount:    100.00,
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)

	_, err := s.svc.Update(ctx, userID, txID, model.UpdateTransactionReq{
		Shares: []model.ShareReq{
			{UserID: "u1", Amount: 40.00},
			{UserID: "u2", Amount: 40.00}, // sum = 80, not 100
		},
	})
	s.True(errors.Is(err, apperr.ErrValidation))
}

// --- Delete ---

func (s *TransactionServiceSuite) TestDelete_NotMember_ReturnsForbidden() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID:        txID,
		AccountID: "acc-1",
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(false, nil)

	err := s.svc.Delete(ctx, userID, txID)
	s.True(errors.Is(err, apperr.ErrForbidden))
}

func (s *TransactionServiceSuite) TestUpdate_Success() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"
	newAmount := 200.00

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID: txID, AccountID: "acc-1", Amount: 100.00, CreatedBy: userID,
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)
	// Amount changed without explicit shares → recalcShares calls GetMemberDefaults
	s.repo.EXPECT().GetMemberDefaults(ctx, "acc-1").Return(nil, nil)
	s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Equal(200.00, tx.Amount)
		s.Require().Len(tx.Shares, 1)
		s.Equal(userID, tx.Shares[0].UserID)
		s.Equal(200.00, tx.Shares[0].Amount)
		return tx, nil
	})
	s.tagRepo.EXPECT().ListForTransaction(ctx, txID).Return(nil, nil)

	tx, err := s.svc.Update(ctx, userID, txID, model.UpdateTransactionReq{Amount: &newAmount})
	s.NoError(err)
	s.Equal(200.00, tx.Amount)
}

func (s *TransactionServiceSuite) TestUpdate_AmountChanged_SharedAccount_RecalcShares() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"
	newAmount := 300.00

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID: txID, AccountID: "acc-1", Amount: 100.00, CreatedBy: userID,
		Shares: []model.TransactionShare{
			{UserID: "user-1", Amount: 50.00},
			{UserID: "user-2", Amount: 50.00},
		},
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)
	s.repo.EXPECT().GetMemberDefaults(ctx, "acc-1").Return([]model.AccountMember{
		{UserID: "user-1", DefaultShare: 0.5},
		{UserID: "user-2", DefaultShare: 0.5},
	}, nil)
	s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Equal(300.00, tx.Amount)
		s.Require().Len(tx.Shares, 2)
		s.Equal(150.00, tx.Shares[0].Amount)
		s.Equal(150.00, tx.Shares[1].Amount)
		return tx, nil
	})
	s.tagRepo.EXPECT().ListForTransaction(ctx, txID).Return(nil, nil)

	tx, err := s.svc.Update(ctx, userID, txID, model.UpdateTransactionReq{Amount: &newAmount})
	s.NoError(err)
	s.Equal(300.00, tx.Amount)
}

func (s *TransactionServiceSuite) TestUpdate_AmountChanged_CustomShares_ScalesProportionally() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"
	newAmount := 200.00

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID: txID, AccountID: "acc-1", Amount: 100.00, CreatedBy: userID,
		Shares: []model.TransactionShare{
			{UserID: "user-1", Amount: 70.00, IsCustom: true},
			{UserID: "user-2", Amount: 30.00, IsCustom: true},
		},
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)
	// Custom shares: no GetMemberDefaults call, scales proportionally
	s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Equal(200.00, tx.Amount)
		s.Require().Len(tx.Shares, 2)
		s.Equal(140.00, tx.Shares[0].Amount)
		s.Equal(60.00, tx.Shares[1].Amount)
		return tx, nil
	})
	s.tagRepo.EXPECT().ListForTransaction(ctx, txID).Return(nil, nil)

	tx, err := s.svc.Update(ctx, userID, txID, model.UpdateTransactionReq{Amount: &newAmount})
	s.NoError(err)
	s.Equal(200.00, tx.Amount)
}

func (s *TransactionServiceSuite) TestDelete_Success() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID:        txID,
		AccountID: "acc-1",
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)
	s.repo.EXPECT().Delete(ctx, txID).Return(nil)

	err := s.svc.Delete(ctx, userID, txID)
	s.NoError(err)
}

// --- List ---

func (s *TransactionServiceSuite) TestList_DefaultsApplied() {
	ctx := context.Background()
	userID := "user-1"

	s.repo.EXPECT().List(ctx, userID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, f model.TransactionFilter) ([]model.Transaction, error) {
			s.Equal(50, f.Limit)
			s.Equal(1, f.Page)
			return []model.Transaction{}, nil
		},
	)

	txs, err := s.svc.List(ctx, userID, model.TransactionFilter{})
	s.NoError(err)
	s.Empty(txs)
}

func (s *TransactionServiceSuite) TestList_LoadsTags() {
	ctx := context.Background()
	userID := "user-1"

	s.repo.EXPECT().List(ctx, userID, gomock.Any()).Return([]model.Transaction{
		{ID: "tx-1", AccountID: "acc-1"},
		{ID: "tx-2", AccountID: "acc-1"},
	}, nil)
	s.tagRepo.EXPECT().ListForTransactions(ctx, []string{"tx-1", "tx-2"}).Return(map[string][]model.Tag{
		"tx-1": {{ID: "t1", Name: "food"}},
	}, nil)

	txs, err := s.svc.List(ctx, userID, model.TransactionFilter{})
	s.NoError(err)
	s.Len(txs, 2)
	s.Len(txs[0].Tags, 1)
	s.Equal("food", txs[0].Tags[0].Name)
	s.Empty(txs[1].Tags)
}

func (s *TransactionServiceSuite) TestList_EmptyResult_NoBatchTagCall() {
	ctx := context.Background()
	s.repo.EXPECT().List(ctx, "user-1", gomock.Any()).Return([]model.Transaction{}, nil)

	txs, err := s.svc.List(ctx, "user-1", model.TransactionFilter{})
	s.NoError(err)
	s.Empty(txs)
}

func (s *TransactionServiceSuite) TestList_RepoError_Propagated() {
	ctx := context.Background()
	repoErr := errors.New("db error")

	s.repo.EXPECT().List(ctx, "user-1", gomock.Any()).Return(nil, repoErr)

	_, err := s.svc.List(ctx, "user-1", model.TransactionFilter{})
	s.ErrorIs(err, repoErr)
}

func (s *TransactionServiceSuite) TestCreate_DefaultCurrencyAmount_Stored() {
	ctx := context.Background()
	userID := "user-1"
	defCur := "RUB"
	defAmt := 9000.00
	req := model.CreateTransactionReq{
		AccountID:             "acc-1",
		Type:                  model.TransactionTypeExpense,
		Amount:                100.00,
		Currency:              "USD",
		Date:                  time.Now(),
		DefaultCurrency:       &defCur,
		DefaultCurrencyAmount: &defAmt,
	}

	s.accountRepo.EXPECT().IsMember(ctx, req.AccountID, userID).Return(true, nil)
	s.repo.EXPECT().GetMemberDefaults(ctx, req.AccountID).Return([]model.AccountMember{
		{UserID: userID, DefaultShare: 1.0},
	}, nil)
	s.repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Require().NotNil(tx.DefaultCurrency)
		s.Equal("RUB", *tx.DefaultCurrency)
		s.Require().NotNil(tx.DefaultCurrencyAmount)
		s.Equal(9000.00, *tx.DefaultCurrencyAmount)
		tx.ID = "tx-dc"
		return tx, nil
	})

	tx, err := s.svc.Create(ctx, userID, req)
	s.NoError(err)
	s.Equal("tx-dc", tx.ID)
}

func (s *TransactionServiceSuite) TestUpdate_DefaultCurrencyAmount_Updated() {
	ctx := context.Background()
	userID := "user-1"
	txID := "tx-1"
	defCur := "RUB"
	oldAmt := 8000.00
	newAmt := 9500.00

	s.repo.EXPECT().GetByID(ctx, txID).Return(model.Transaction{
		ID:                    txID,
		AccountID:             "acc-1",
		Amount:                100.00,
		Currency:              "USD",
		DefaultCurrency:       &defCur,
		DefaultCurrencyAmount: &oldAmt,
	}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "acc-1", userID).Return(true, nil)
	s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Require().NotNil(tx.DefaultCurrencyAmount)
		s.Equal(9500.00, *tx.DefaultCurrencyAmount)
		return tx, nil
	})
	s.tagRepo.EXPECT().ListForTransaction(ctx, txID).Return(nil, nil)

	_, err := s.svc.Update(ctx, userID, txID, model.UpdateTransactionReq{DefaultCurrencyAmount: &newAmt})
	s.NoError(err)
}

func (s *TransactionServiceSuite) TestCreate_TransferDestinations() {
	for _, tc := range []struct {
		name            string
		enabled, member bool
		currency        string
		toAmount        *float64
		want            error
		sourceMode      model.AccountAccessMode
		destinationMode model.AccountAccessMode
	}{
		{"external open", true, false, "EUR", ptr.To(90.0), nil, model.AccountAccessModePersonal, model.AccountAccessModePersonal},
		{"external hidden", false, false, "USD", nil, apperr.ErrForbidden, model.AccountAccessModePersonal, model.AccountAccessModePersonal},
		{"own hidden", false, true, "USD", nil, nil, model.AccountAccessModePersonal, model.AccountAccessModePersonal},
		{"missing converted amount", true, false, "EUR", nil, apperr.ErrValidation, model.AccountAccessModePersonal, model.AccountAccessModePersonal},
		{"negative converted amount", true, false, "EUR", ptr.To(-2.0), apperr.ErrValidation, model.AccountAccessModePersonal, model.AccountAccessModePersonal},
		{"same currency mismatch", true, false, "USD", ptr.To(90.0), apperr.ErrValidation, model.AccountAccessModePersonal, model.AccountAccessModePersonal},
		{"shared external rejected", true, false, "USD", nil, apperr.ErrForbidden, model.AccountAccessModeShared, model.AccountAccessModePersonal},
		{"shared own allowed", false, true, "USD", nil, nil, model.AccountAccessModeShared, model.AccountAccessModePersonal},
		{"external shared destination rejected", true, false, "USD", nil, apperr.ErrForbidden, model.AccountAccessModePersonal, model.AccountAccessModeShared},
		{"member shared destination allowed", false, true, "USD", nil, nil, model.AccountAccessModePersonal, model.AccountAccessModeShared},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			ctx := context.Background()
			s.accountRepo.EXPECT().IsMember(ctx, "source", "sender").Return(true, nil)
			s.accountRepo.EXPECT().GetByID(ctx, "source").Return(model.Account{ID: "source", Currency: "USD", AccessMode: tc.sourceMode}, nil)
			s.accountRepo.EXPECT().GetTransferAccount(ctx, "dest").Return(model.Account{ID: "dest", OwnerID: "recipient", Currency: tc.currency, AcceptTransfers: tc.enabled, AccessMode: tc.destinationMode}, nil)
			s.accountRepo.EXPECT().IsMember(ctx, "dest", "sender").Return(tc.member, nil)
			if tc.want == nil {
				s.repo.EXPECT().GetMemberDefaults(ctx, "source").Return(nil, nil)
				s.repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
					s.Equal(100.0, tx.Shares[0].Amount)
					return tx, nil
				})
			}
			_, err := s.svc.Create(ctx, "sender", model.CreateTransactionReq{AccountID: "source", ToAccountID: ptr.To("dest"), Type: model.TransactionTypeTransfer, Amount: 100, Currency: "USD", Date: time.Now(), ToAmount: tc.toAmount})
			if tc.want == nil {
				s.NoError(err)
			} else {
				s.ErrorIs(err, tc.want)
			}
		})
	}
}
func (s *TransactionServiceSuite) TestCreate_DeletedDestination() {
	ctx := context.Background()
	s.accountRepo.EXPECT().IsMember(ctx, "source", "sender").Return(true, nil)
	s.accountRepo.EXPECT().GetByID(ctx, "source").Return(model.Account{Currency: "USD"}, nil)
	s.accountRepo.EXPECT().GetTransferAccount(ctx, "gone").Return(model.Account{}, apperr.ErrNotFound)
	_, err := s.svc.Create(ctx, "sender", model.CreateTransactionReq{AccountID: "source", ToAccountID: ptr.To("gone"), Type: model.TransactionTypeTransfer, Amount: 100, Currency: "USD", Date: time.Now()})
	s.ErrorIs(err, apperr.ErrNotFound)
}

func (s *TransactionServiceSuite) TestCreate_ExternalSource() {
	for _, tc := range []struct {
		name        string
		source      model.Account
		destination model.Account
		member      bool
		modify      func(*model.CreateTransactionReq)
		want        error
	}{
		{name: "personal destination", member: true},
		{name: "shared destination", member: true, destination: model.Account{AccessMode: model.AccountAccessModeShared}},
		{name: "disabled source", member: true, source: model.Account{AccessMode: model.AccountAccessModePersonal}, want: apperr.ErrForbidden},
		{name: "shared source", member: true, source: model.Account{AccessMode: model.AccountAccessModeShared, AcceptTransfers: true}, want: apperr.ErrForbidden},
		{name: "foreign destination", want: apperr.ErrForbidden},
		{name: "wrong currency", member: true, modify: func(r *model.CreateTransactionReq) { r.Currency = "RUB" }, want: apperr.ErrValidation},
		{name: "missing converted amount", member: true, modify: func(r *model.CreateTransactionReq) { r.ToAmount = nil }, want: apperr.ErrValidation},
		{name: "custom shares", member: true, modify: func(r *model.CreateTransactionReq) { r.Shares = []model.ShareReq{{UserID: "recipient", Amount: 100}} }, want: apperr.ErrValidation},
		{name: "private tags", member: true, modify: func(r *model.CreateTransactionReq) { r.Tags = []string{"injected"} }, want: apperr.ErrValidation},
		{name: "private category", member: true, modify: func(r *model.CreateTransactionReq) { r.CategoryID = ptr.To("category") }, want: apperr.ErrValidation},
		{name: "private base amount", member: true, modify: func(r *model.CreateTransactionReq) { r.DefaultCurrencyAmount = ptr.To(100.0) }, want: apperr.ErrValidation},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			ctx := context.Background()
			source := tc.source
			if source.AccessMode == "" {
				source = model.Account{AccessMode: model.AccountAccessModePersonal, AcceptTransfers: true}
			}
			source.ID, source.OwnerID, source.Currency = "source", "owner", "USD"
			destination := tc.destination
			destination.ID, destination.Currency = "dest", "EUR"
			req := model.CreateTransactionReq{AccountID: "source", ToAccountID: ptr.To("dest"), Type: model.TransactionTypeTransfer, Amount: 100, Currency: "USD", ToAmount: ptr.To(90.0), Date: time.Now()}
			if tc.modify != nil {
				tc.modify(&req)
			}
			s.accountRepo.EXPECT().IsMember(ctx, "source", "recipient").Return(false, nil)
			s.accountRepo.EXPECT().GetTransferAccount(ctx, "source").Return(source, nil)
			s.accountRepo.EXPECT().GetTransferAccount(ctx, "dest").Return(destination, nil)
			s.accountRepo.EXPECT().IsMember(ctx, "dest", "recipient").Return(tc.member, nil)
			if tc.want == nil {
				s.repo.EXPECT().Create(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
					s.Equal("recipient", tx.CreatedBy)
					s.Equal([]model.TransactionShare{{UserID: "owner", Amount: 100}}, tx.Shares)
					return tx, nil
				})
			}
			created, err := s.svc.Create(ctx, "recipient", req)
			if tc.want == nil {
				s.NoError(err)
				s.True(created.ReadOnly)
				s.Empty(created.Shares)
			} else {
				s.ErrorIs(err, tc.want)
			}
		})
	}
}

func (s *TransactionServiceSuite) TestCreate_ExternalSourceLookupErrors() {
	for _, failure := range []error{apperr.ErrNotFound, errors.New("database offline")} {
		s.Run(failure.Error(), func() {
			s.SetupTest()
			ctx := context.Background()
			s.accountRepo.EXPECT().IsMember(ctx, "source", "recipient").Return(false, nil)
			s.accountRepo.EXPECT().GetTransferAccount(ctx, "source").Return(model.Account{}, failure)
			_, err := s.svc.Create(ctx, "recipient", model.CreateTransactionReq{AccountID: "source", ToAccountID: ptr.To("dest"), Type: model.TransactionTypeTransfer, Amount: 100, Currency: "USD", Date: time.Now()})
			s.ErrorIs(err, failure)
		})
	}
}

func (s *TransactionServiceSuite) TestDelete_ExternallyCreatedTransferOwner() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "source", CreatedBy: "recipient", ToAccountID: ptr.To("dest"), Type: model.TransactionTypeTransfer}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "source", "owner").Return(true, nil)
	s.repo.EXPECT().Delete(ctx, "tx").Return(nil)
	s.NoError(s.svc.Delete(ctx, "owner", "tx"))
}
func (s *TransactionServiceSuite) TestStrangerCannotDeleteOrEditTransfer() {
	ctx := context.Background()
	tx := model.Transaction{ID: "tx", AccountID: "source", ToAccountID: ptr.To("dest"), Type: model.TransactionTypeTransfer}
	s.repo.EXPECT().GetByID(ctx, "tx").Return(tx, nil).Times(2)
	s.accountRepo.EXPECT().IsMember(ctx, "source", "recipient").Return(false, nil).Times(2)
	s.accountRepo.EXPECT().IsMember(ctx, "dest", "recipient").Return(false, nil).Times(2)
	s.ErrorIs(s.svc.Delete(ctx, "recipient", "tx"), apperr.ErrForbidden)
	_, err := s.svc.Update(ctx, "recipient", "tx", model.UpdateTransactionReq{Amount: ptr.To(1.0)})
	s.ErrorIs(err, apperr.ErrForbidden)
}
func (s *TransactionServiceSuite) TestTransferRecipientPrivacy() {
	ctx := context.Background()
	tx := model.Transaction{ID: "tx", AccountID: "source", ToAccountID: ptr.To("dest"), Type: model.TransactionTypeTransfer,
		Shares: []model.TransactionShare{{UserID: "sender", Amount: 100}}, ToAmount: ptr.To(90.0), CategoryID: ptr.To("private")}
	s.repo.EXPECT().GetByID(ctx, "tx").Return(tx, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "source", "recipient").Return(false, nil).Times(2)
	s.accountRepo.EXPECT().IsMember(ctx, "dest", "recipient").Return(true, nil)
	s.tagRepo.EXPECT().ListForTransaction(ctx, "tx").Return([]model.Tag{{Name: "private"}}, nil)
	result, err := s.svc.GetByID(ctx, "recipient", "tx")
	s.NoError(err)
	s.True(result.ReadOnly)
	s.Empty(result.Shares)
	s.Empty(result.Tags)
	s.Nil(result.CategoryID)
	s.Equal(90.0, *result.ToAmount)
	tx.ReadOnly = true
	s.repo.EXPECT().List(ctx, "recipient", gomock.Any()).Return([]model.Transaction{tx}, nil)
	s.tagRepo.EXPECT().ListForTransactions(ctx, []string{"tx"}).Return(map[string][]model.Tag{"tx": {{Name: "private"}}}, nil)
	listed, err := s.svc.List(ctx, "recipient", model.TransactionFilter{})
	s.NoError(err)
	s.Empty(listed[0].Shares)
	s.Empty(listed[0].Tags)
	s.Equal(90.0, *listed[0].ToAmount)
}

func (s *TransactionServiceSuite) TestUpdate_TransferRequiresDestinationRelation() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "source", Type: model.TransactionTypeTransfer, Currency: "USD", Amount: 100}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "source", "sender").Return(true, nil)
	_, err := s.svc.Update(ctx, "sender", "tx", model.UpdateTransactionReq{Amount: ptr.To(200.0)})
	s.ErrorIs(err, apperr.ErrValidation)
}

func (s *TransactionServiceSuite) TestUpdate_MoveAccount_ReplacesHistoricalSharesAndCurrency() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old", Type: model.TransactionTypeExpense, Amount: 100, Currency: "USD", CreatedBy: "former", ExchangeRate: ptr.To(2.0), DefaultCurrency: ptr.To("EUR"), DefaultCurrencyAmount: ptr.To(90.0), Shares: []model.TransactionShare{{UserID: "former", Amount: 100, IsCustom: true}}}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(true, nil)
	s.accountRepo.EXPECT().GetByID(ctx, "new").Return(model.Account{ID: "new", Currency: "EUR"}, nil)
	s.repo.EXPECT().GetMemberDefaults(ctx, "new").Return([]model.AccountMember{{UserID: "editor", DefaultShare: 0.25}, {UserID: "other", DefaultShare: 0.75}}, nil)
	s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Equal("new", tx.AccountID)
		s.Equal("EUR", tx.Currency)
		s.Equal("former", tx.CreatedBy)
		s.Nil(tx.ExchangeRate)
		s.Nil(tx.DefaultCurrency)
		s.Nil(tx.DefaultCurrencyAmount)
		s.Equal([]model.TransactionShare{{UserID: "editor", Amount: 50}, {UserID: "other", Amount: 150}}, tx.Shares)
		return tx, nil
	})
	s.tagRepo.EXPECT().ListForTransaction(ctx, "tx").Return(nil, nil)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{AccountID: ptr.To("new"), Amount: ptr.To(200.0)})
	s.Require().NoError(err)
}

func (s *TransactionServiceSuite) TestUpdate_MoveAccount_Forbidden() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old"}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(false, nil)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{AccountID: ptr.To("new")})
	s.ErrorIs(err, apperr.ErrForbidden)
}

func (s *TransactionServiceSuite) TestUpdate_MoveAccount_Deleted() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old"}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(true, nil)
	s.accountRepo.EXPECT().GetByID(ctx, "new").Return(model.Account{}, apperr.ErrNotFound)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{AccountID: ptr.To("new")})
	s.ErrorIs(err, apperr.ErrNotFound)
}

func (s *TransactionServiceSuite) TestUpdate_MoveAccount_RejectsOldParticipant() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old", Amount: 100}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(true, nil)
	s.accountRepo.EXPECT().GetByID(ctx, "new").Return(model.Account{ID: "new"}, nil)
	s.repo.EXPECT().GetMemberDefaults(ctx, "new").Return([]model.AccountMember{{UserID: "editor", DefaultShare: 1}}, nil)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{AccountID: ptr.To("new"), Shares: []model.ShareReq{{UserID: "former", Amount: 100}}})
	s.ErrorIs(err, apperr.ErrValidation)
}

func (s *TransactionServiceSuite) TestUpdate_Transfer_SameAccountRejected() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old", Type: model.TransactionTypeTransfer, ToAccountID: ptr.To("dest")}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{ToAccountID: ptr.To("old")})
	s.ErrorIs(err, apperr.ErrValidation)
}

func (s *TransactionServiceSuite) TestUpdate_Transfer_NewDestination() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old", Type: model.TransactionTypeTransfer, Amount: 100, Currency: "USD", ToAccountID: ptr.To("dest"), AccountTo: &model.Account{Currency: "USD"}}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
	s.accountRepo.EXPECT().GetTransferAccount(ctx, "new").Return(model.Account{ID: "new", Currency: "EUR"}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(true, nil)
	s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Equal("new", *tx.ToAccountID)
		s.Equal(90.0, *tx.ToAmount)
		return tx, nil
	})
	s.tagRepo.EXPECT().ListForTransaction(ctx, "tx").Return(nil, nil)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{ToAccountID: ptr.To("new"), ToAmount: ptr.To(90.0)})
	s.NoError(err)
}

func (s *TransactionServiceSuite) TestUpdate_Transfer_ExternalDestinationDisabled() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old", Type: model.TransactionTypeTransfer, ToAccountID: ptr.To("dest")}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
	s.accountRepo.EXPECT().GetTransferAccount(ctx, "new").Return(model.Account{ID: "new"}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(false, nil)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{ToAccountID: ptr.To("new")})
	s.ErrorIs(err, apperr.ErrForbidden)
}

func (s *TransactionServiceSuite) TestUpdate_MoveAccount_CustomShares() {
	for _, tc := range []struct {
		name   string
		shares []model.ShareReq
		valid  bool
	}{
		{"valid", []model.ShareReq{{UserID: "editor", Amount: 100}}, true},
		{"duplicate", []model.ShareReq{{UserID: "editor", Amount: 50}, {UserID: "editor", Amount: 50}}, false},
		{"negative", []model.ShareReq{{UserID: "editor", Amount: -1}}, false},
	} {
		s.Run(tc.name, func() {
			ctx := context.Background()
			s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "old", Amount: 100}, nil)
			s.accountRepo.EXPECT().IsMember(ctx, "old", "editor").Return(true, nil)
			s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(true, nil)
			s.accountRepo.EXPECT().GetByID(ctx, "new").Return(model.Account{ID: "new"}, nil)
			s.repo.EXPECT().GetMemberDefaults(ctx, "new").Return([]model.AccountMember{{UserID: "editor", DefaultShare: 1}}, nil)
			if tc.valid {
				s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
					s.Equal([]model.TransactionShare{{UserID: "editor", Amount: 100, IsCustom: true}}, tx.Shares)
					return tx, nil
				})
				s.tagRepo.EXPECT().ListForTransaction(ctx, "tx").Return(nil, nil)
			}
			_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{AccountID: ptr.To("new"), Shares: tc.shares})
			if tc.valid {
				s.NoError(err)
			} else {
				s.ErrorIs(err, apperr.ErrValidation)
			}
		})
	}
}

func (s *TransactionServiceSuite) TestUpdate_MovedTransaction_KeepsNewAccountParticipant() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "new", CreatedBy: "former", Amount: 100, Shares: []model.TransactionShare{{UserID: "editor", Amount: 100}}}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "new", "editor").Return(true, nil)
	s.repo.EXPECT().GetMemberDefaults(ctx, "new").Return([]model.AccountMember{{UserID: "editor", DefaultShare: 1}}, nil)
	s.repo.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, tx model.Transaction) (model.Transaction, error) {
		s.Equal([]model.TransactionShare{{UserID: "editor", Amount: 200}}, tx.Shares)
		return tx, nil
	})
	s.tagRepo.EXPECT().ListForTransaction(ctx, "tx").Return(nil, nil)
	_, err := s.svc.Update(ctx, "editor", "tx", model.UpdateTransactionReq{Amount: ptr.To(200.0)})
	s.NoError(err)
}
