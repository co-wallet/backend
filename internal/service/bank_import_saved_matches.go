package service

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
)

func (s *TransactionDraftService) SavedBankImportMatches(ctx context.Context, userID, id string, position int) ([]model.SavedBankImportMatch, error) {
	packageID, err := uuid.Parse(id)
	if err != nil || position < 1 {
		return nil, apperr.ErrNotFound
	}
	var matches []model.SavedBankImportMatch
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		matches, err = s.scoped(tx).savedBankImportMatches(ctx, userID, packageID.String(), position)
		return err
	})
	return matches, err
}

func (w draftWork) savedBankImportMatches(ctx context.Context, userID, id string, position int) ([]model.SavedBankImportMatch, error) {
	draft, err := w.repo.Get(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	state := draft.BankImport
	if draft.Status() != model.DraftPackageOpen || state == nil || state.Submission == nil || position > len(state.Submission.Rows) {
		return nil, apperr.ErrNotFound
	}
	if err := w.bankImportAccess(ctx, draft); err != nil {
		return nil, err
	}
	matches, err := w.bankImport.findSavedRowMatches(ctx, draft, position)
	if err != nil {
		return nil, err
	}
	return w.loadSavedMatches(ctx, userID, matches)
}

func (w draftWork) loadSavedMatches(ctx context.Context, userID string, matches []model.BankImportMatch) ([]model.SavedBankImportMatch, error) {
	result := make([]model.SavedBankImportMatch, 0, len(matches))
	seen := make(map[string]bool, len(matches))
	for _, match := range matches {
		if seen[match.TransactionID] {
			continue
		}
		seen[match.TransactionID] = true
		tx, err := w.tx.GetByID(ctx, userID, match.TransactionID)
		if errors.Is(err, apperr.ErrNotFound) || errors.Is(err, apperr.ErrForbidden) {
			continue
		}
		if err != nil {
			return nil, err
		}
		result = append(result, model.SavedBankImportMatch{Reason: match.Reason, Transaction: tx})
	}
	return result, nil
}

// Recheck the row so bank drafts saved before comparisons were available work as well.
func (s *BankImportService) findSavedRowMatches(ctx context.Context, draft model.DraftPackage, position int) ([]model.BankImportMatch, error) {
	accounts, err := s.importAccounts(ctx, draft.AuthorID)
	if err != nil {
		return nil, err
	}
	input := draft.BankImport.Submission.Rows[position-1]
	item := prepareBankImportRow(input, position, accounts.forRow(input))
	if item.create == nil {
		return nil, nil
	}
	item.state = draft.BankImport.Rows[position]
	item.applyTransactionDetails()
	candidates, err := s.findCandidates(ctx, draft.AuthorID, draft.ID, []bankImportItem{item})
	if err != nil {
		return nil, err
	}
	saved := make([]importMatchCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.TransactionID != "" {
			saved = append(saved, candidateMatchData(candidate))
		}
	}
	var matches bankImportMatches
	matches.addSaved(item.matchData(), saved)
	return slices.Concat(matches.accounted, matches.conflicts, matches.possible), nil
}
