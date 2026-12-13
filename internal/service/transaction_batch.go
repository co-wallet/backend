package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

type batchSubmission struct {
	RequestKey  string `json:"requestKey"`
	PayloadHash string `json:"payloadHash"`
}

func (s *TransactionDraftService) PrepareTransactionBatch(ctx context.Context, userID, key string, inputs []model.DraftProposalInput) (model.DraftPackage, error) {
	key = strings.TrimSpace(key)
	if key == "" || !validImportText(key, 200) {
		return model.DraftPackage{}, apperr.ErrValidation
	}
	payload, err := json.Marshal(inputs)
	if err != nil {
		return model.DraftPackage{}, apperr.ErrValidation
	}
	digest := sha256.Sum256(payload)
	submission := batchSubmission{RequestKey: key, PayloadHash: hex.EncodeToString(digest[:])}
	diagnostics, err := json.Marshal(submission)
	if err != nil {
		return model.DraftPackage{}, err
	}
	draft, err := newTransactionDraft(userID, "transaction_batch", diagnostics, inputs)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		return w.prepareOrReuseBatch(ctx, userID, draft, submission)
	})
}

func (w draftWork) prepareOrReuseBatch(ctx context.Context, userID string, draft model.DraftPackage, submission batchSubmission) (model.DraftPackage, error) {
	if err := w.repo.LockTransactionBatch(ctx, userID); err != nil {
		return model.DraftPackage{}, err
	}
	existing, err := w.repo.TransactionBatch(ctx, userID, submission.RequestKey)
	if err == nil {
		var saved batchSubmission
		if err := json.Unmarshal(existing.Diagnostics, &saved); err != nil {
			return model.DraftPackage{}, err
		}
		if saved.PayloadHash != submission.PayloadHash {
			return model.DraftPackage{}, apperr.ErrConflict
		}
		return w.visible(ctx, existing)
	}
	if !errors.Is(err, apperr.ErrNotFound) {
		return model.DraftPackage{}, err
	}
	return w.prepareNewDraft(ctx, userID, draft)
}
