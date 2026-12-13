package service

import (
	"context"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (w draftWork) prepareDeleteProposal(ctx context.Context, userID string, p *model.DraftProposal) error {
	before, err := w.tx.getForUpdate(ctx, p.Change.TransactionID)
	if err != nil {
		return err
	}
	if p.Change.ExpectedRevision != nil && *p.Change.ExpectedRevision != before.Revision {
		return apperr.ErrConflict
	}
	if err := w.requireSavedTransactionAccess(ctx, userID, before); err != nil {
		return err
	}

	before.Tags, err = w.tx.tags.ListForTransaction(ctx, before.ID)
	if err != nil {
		return err
	}
	before, err = w.tx.transactionForView(ctx, userID, before)
	if err != nil {
		return err
	}
	if p.Before == nil {
		p.Before = &before
		p.Change.ExpectedRevision = &before.Revision
	}
	p.After = nil
	return nil
}
