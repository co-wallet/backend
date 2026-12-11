package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

// PrepareBankImport reviews a complete submission or replacement and keeps it
// in the existing draft workflow. Only that workflow can apply transactions.
func (s *TransactionDraftService) PrepareBankImport(ctx context.Context, userID string, req model.BankImportRequest, version int64) (model.DraftPackage, error) {
	id, err := bankImportRevision(req.ExistingPackageID, version)
	if err != nil {
		return model.DraftPackage{}, err
	}
	req.ExistingPackageID = ""
	if err := validateBankImportBatch(req); err != nil {
		return model.DraftPackage{}, err
	}
	key, err := bankImportSubmissionKey(req)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		return w.prepareBankImport(ctx, userID, id, key, req, version)
	})
}

func bankImportSubmissionKey(req model.BankImportRequest) (string, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("encode bank import submission: %w", err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (w draftWork) prepareBankImport(ctx context.Context, userID, id, key string, req model.BankImportRequest, version int64) (model.DraftPackage, error) {
	if err := w.repo.LockBankImportPreparation(ctx, userID); err != nil {
		return model.DraftPackage{}, err
	}
	draft, err := w.bankImportTarget(ctx, userID, id, key)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.ID != "" {
		if id == "" || draft.BankImport.CurrentKey == key {
			return w.visible(ctx, draft)
		}
		if draft.AppliedAt != nil || draft.Version != version {
			return model.DraftPackage{}, fmt.Errorf("bank import package is finalized or changed: %w", apperr.ErrConflict)
		}
	}
	req.ExistingPackageID = draft.ID
	return w.saveBankImport(ctx, draft, req, key)
}

func bankImportRevision(packageID string, version int64) (string, error) {
	if packageID == "" && version == 0 {
		return "", nil
	}
	id, err := uuid.Parse(packageID)
	if err != nil || id == uuid.Nil || version < 1 {
		return "", fmt.Errorf("a valid packageId and version are required together: %w", apperr.ErrValidation)
	}
	return id.String(), nil
}

func (w draftWork) bankImportTarget(ctx context.Context, userID, id, key string) (model.DraftPackage, error) {
	if id == "" {
		var err error
		id, err = w.repo.BankImportPackageID(ctx, userID, key)
		if errors.Is(err, apperr.ErrNotFound) {
			return model.DraftPackage{
				DraftPackageSummary: model.DraftPackageSummary{AuthorID: userID, Source: model.BankImportDraftSource},
				BankImport:          &model.DraftBankImportState{InitialKey: key},
			}, nil
		}
		if err != nil {
			return model.DraftPackage{}, err
		}
	}
	draft, err := w.repo.Get(ctx, userID, id, true)
	if err == nil && draft.BankImport == nil {
		err = apperr.ErrNotFound
	}
	return draft, err
}

func (w draftWork) saveBankImport(ctx context.Context, draft model.DraftPackage, req model.BankImportRequest, key string) (model.DraftPackage, error) {
	review, err := w.bankImport.Review(ctx, draft.AuthorID, req)
	if err != nil {
		return model.DraftPackage{}, err
	}
	draft.BankImport.CurrentKey, draft.BankImport.AccountIDs = key, review.EvidenceAccountIDs
	req.ExistingPackageID = ""
	draft.BankImport.Submission = &req
	if err := w.bankImportAccess(ctx, draft); err != nil {
		return model.DraftPackage{}, err
	}
	draft.Diagnostics, err = json.Marshal(bankImportDiagnostics(req.Rows, review))
	if err != nil {
		return model.DraftPackage{}, fmt.Errorf("encode bank import diagnostics: %w", err)
	}
	draft.Proposals, err = w.prepareBankImportProposals(ctx, draft.AuthorID, review.Proposals)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.ID == "" {
		return w.repo.Create(ctx, draft)
	}
	return w.repo.Save(ctx, draft, false)
}

func (w draftWork) prepareBankImportProposals(ctx context.Context, userID string, inputs []model.DraftProposalInput) ([]model.DraftProposal, error) {
	result := make([]model.DraftProposal, len(inputs))
	for i, input := range inputs {
		proposal := model.DraftProposal{ID: uuid.NewString(), Kind: "create", Status: model.DraftPending, Change: input}
		if err := w.prepare(ctx, userID, &proposal); err != nil {
			return nil, err
		}
		result[i] = proposal
	}
	return result, nil
}

func (w draftWork) bankImportAccess(ctx context.Context, draft model.DraftPackage) error {
	if draft.BankImport != nil {
		for _, id := range draft.BankImport.AccountIDs {
			if err := w.requireAccount(ctx, draft.AuthorID, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w draftWork) hideInaccessibleBankImport(ctx context.Context, draft *model.DraftPackage) error {
	err := w.bankImportAccess(ctx, *draft)
	if errors.Is(err, apperr.ErrForbidden) {
		draft.Diagnostics = nil
		return nil
	}
	return err
}
