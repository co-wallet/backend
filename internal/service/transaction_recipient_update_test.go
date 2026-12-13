package service

import (
	"context"
	"math"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

func (s *TransactionServiceSuite) TestRecipientRejectsInvalidAmounts() {
	for _, amount := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		s.Run("invalid amount", func() {
			s.SetupTest()
			ctx := context.Background()
			tx := model.Transaction{ID: "tx", AccountID: "source", ToAccountID: ptr.To("dest"), AccountTo: &model.Account{ID: "dest", Currency: "EUR"}, Type: model.TransactionTypeTransfer, Amount: 100, Currency: "USD", ToAmount: ptr.To(90.0)}
			s.repo.EXPECT().GetByID(ctx, "tx").Return(tx, nil)
			s.accountRepo.EXPECT().IsMember(ctx, "source", "recipient").Return(false, nil)
			s.accountRepo.EXPECT().IsMember(ctx, "dest", "recipient").Return(true, nil)
			_, err := s.svc.Update(ctx, "recipient", "tx", model.UpdateTransactionReq{Amount: &amount})
			s.ErrorIs(err, apperr.ErrValidation)
		})
	}
}

func (s *TransactionServiceSuite) TestRecipientCannotEditNonTransferWithDestination() {
	ctx := context.Background()
	s.repo.EXPECT().GetByID(ctx, "tx").Return(model.Transaction{ID: "tx", AccountID: "source", Type: model.TransactionTypeExpense, ToAccountID: ptr.To("dest")}, nil)
	s.accountRepo.EXPECT().IsMember(ctx, "source", "recipient").Return(false, nil)
	_, err := s.svc.Update(ctx, "recipient", "tx", model.UpdateTransactionReq{Description: ptr.To("No")})
	s.ErrorIs(err, apperr.ErrForbidden)
}
