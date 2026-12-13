package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (s *TransactionDraftService) PrepareTransactionEdit(ctx context.Context, userID, id string, edit model.TransactionEdit) (model.DraftPackage, error) {
	if reflect.ValueOf(edit).IsZero() {
		return model.DraftPackage{}, fmt.Errorf("provide at least one transaction field: %w", apperr.ErrValidation)
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		return w.prepareTransactionEdit(ctx, userID, id, edit)
	})
}

func (w draftWork) prepareTransactionEdit(ctx context.Context, userID, id string, edit model.TransactionEdit) (model.DraftPackage, error) {
	proposal := model.DraftProposal{
		ID: uuid.NewString(), Status: model.DraftPending, Kind: "update",
		Change: model.DraftProposalInput{TransactionID: id, Update: &edit},
	}
	// Preparation locks the transaction through commit, serializing retries against the same revision.
	if err := w.prepare(ctx, userID, &proposal); err != nil {
		return model.DraftPackage{}, err
	}
	existing, err := w.repo.OpenTransactionEdit(ctx, userID, proposal.Change)
	if !errors.Is(err, apperr.ErrNotFound) {
		return existing, err
	}
	return w.repo.Create(ctx, model.DraftPackage{
		DraftPackageSummary: model.DraftPackageSummary{AuthorID: userID, Source: model.TransactionEditDraftSource},
		Proposals:           []model.DraftProposal{proposal},
	})
}
