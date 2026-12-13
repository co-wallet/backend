package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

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
	legacyKey, err := bankImportSubmissionKey(req)
	if err != nil {
		return model.DraftPackage{}, err
	}
	req.Rows = slices.Clone(req.Rows)
	for i := range req.Rows {
		req.Rows[i].Excluded, req.Rows[i].IncludePossibleDuplicate = false, false
	}
	key, err := bankImportSubmissionKey(req)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		return w.prepareBankImport(ctx, userID, id, key, legacyKey, req, version)
	})
}

func bankImportSubmissionKey(req model.BankImportRequest) (string, error) {
	data, err := json.Marshal(struct {
		Rows              []model.BankImportRow
		Controls          []model.BankImportControl
		ExistingPackageID string
	}{req.Rows, req.Controls, req.ExistingPackageID})
	if err != nil {
		return "", fmt.Errorf("encode bank import submission: %w", err)
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func (w draftWork) prepareBankImport(ctx context.Context, userID, id, key, legacyKey string, req model.BankImportRequest, version int64) (model.DraftPackage, error) {
	if err := w.repo.LockBankImportPreparation(ctx, userID); err != nil {
		return model.DraftPackage{}, err
	}
	draft, err := w.bankImportTarget(ctx, userID, id, key, legacyKey)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if id != "" && draft.Status() != model.DraftPackageOpen {
		return model.DraftPackage{}, fmt.Errorf("bank import package is finalized or changed: %w", apperr.ErrConflict)
	}
	if reuseBankImport(draft, id, key, legacyKey, req.Selection) {
		return w.visible(ctx, draft)
	}
	if err := w.reviseBankImport(ctx, draft, req.Rows, version); err != nil {
		return model.DraftPackage{}, err
	}
	if draft.BankImport.CurrentKey != "" {
		draft.BankImport.SubmissionKeys = append(draft.BankImport.SubmissionKeys, draft.BankImport.CurrentKey)
	}
	draft.BankImport.CurrentKey = key
	draft.BankImport.Submission = &req
	applyBankImportSelection(bankImportRowStates(draft.BankImport), req.Selection)
	return w.saveBankImport(ctx, draft)
}

func (w draftWork) reviseBankImport(ctx context.Context, draft model.DraftPackage, rows []model.BankImportRow, version int64) error {
	if draft.ID == "" {
		return nil
	}
	if err := requireOpenBankImport(draft, version); err != nil {
		return err
	}
	if err := w.bankImportAccess(ctx, draft); err != nil {
		return err
	}
	return preserveBankImportEdits(draft.BankImport, rows)
}

func requireOpenBankImport(draft model.DraftPackage, version int64) error {
	if draft.Status() != model.DraftPackageOpen || draft.Version != version {
		return fmt.Errorf("bank import package is finalized or changed: %w", apperr.ErrConflict)
	}
	return nil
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

func (w draftWork) bankImportTarget(ctx context.Context, userID, id, key, legacyKey string) (model.DraftPackage, error) {
	if id == "" {
		var err error
		id, err = w.repo.BankImportPackageID(ctx, userID, key, legacyKey)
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
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.BankImport == nil || draft.BankImport.Submission == nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if err := describeLegacyBankImport(&draft); err != nil {
		return model.DraftPackage{}, err
	}
	return draft, nil
}

func (w draftWork) saveBankImport(ctx context.Context, draft model.DraftPackage) (model.DraftPackage, error) {
	req := *draft.BankImport.Submission
	req.ExistingPackageID = draft.ID
	review, err := w.bankImport.review(ctx, draft.AuthorID, req, draft.BankImport.Rows)
	if err != nil {
		return model.DraftPackage{}, err
	}
	draft.BankImport.AccountIDs = review.EvidenceAccountIDs
	if err := w.bankImportAccess(ctx, draft); err != nil {
		return model.DraftPackage{}, err
	}
	proposals, err := w.prepareBankImportProposals(ctx, draft, &review)
	if err != nil {
		return model.DraftPackage{}, err
	}
	report := bankImportDiagnostics(req.Rows, review)
	if err := setBankImportReport(&draft, report); err != nil {
		return model.DraftPackage{}, err
	}
	draft.Proposals = proposals
	if draft.ID == "" {
		return w.repo.Create(ctx, draft)
	}
	return w.repo.Save(ctx, draft, model.DraftPackageOpen)
}

func knownBankImportSubmission(state *model.DraftBankImportState, key string) bool {
	return key == state.InitialKey || key == state.CurrentKey || slices.Contains(state.SubmissionKeys, key)
}

func preserveBankImportEdits(state *model.DraftBankImportState, incoming []model.BankImportRow) error {
	if state.Submission == nil {
		return nil
	}
	for position, rowState := range bankImportRowStates(state) {
		old := state.Submission.Rows[position-1]
		if position > len(incoming) || !sameBankImportSource(old, incoming[position-1]) {
			return fmt.Errorf("a reviewed bank row was removed or moved: %w", apperr.ErrConflict)
		}
		if rowState.Corrected || rowState.AppliedProposalID != "" {
			incoming[position-1] = old
		}
	}
	return nil
}

func sameBankImportSource(a, b model.BankImportRow) bool {
	return a.ScreenshotID == b.ScreenshotID && a.ScreenshotRow == b.ScreenshotRow &&
		a.Bank == b.Bank && a.BankOperationID == b.BankOperationID
}

func bankImportRowStates(state *model.DraftBankImportState) map[int]model.BankImportRowState {
	if state.Rows == nil {
		state.Rows = make(map[int]model.BankImportRowState)
		for i, row := range state.Submission.Rows {
			switch {
			case row.Excluded:
				state.Rows[i+1] = model.BankImportRowState{Decision: model.BankImportLegacyReview}
			case row.IncludePossibleDuplicate:
				state.Rows[i+1] = model.BankImportRowState{Decision: model.BankImportRestore}
			}
		}
	}
	return state.Rows
}

func (w draftWork) prepareBankImportProposals(ctx context.Context, draft model.DraftPackage, review *model.BankImportReview) ([]model.DraftProposal, error) {
	old := make(map[string]model.DraftProposal, len(draft.Proposals))
	for _, proposal := range draft.Proposals {
		old[proposal.ID] = proposal
	}
	result := make([]model.DraftProposal, 0, len(review.Rows))
	for i := range review.Rows {
		row := &review.Rows[i]
		var proposal model.DraftProposal
		switch {
		case row.Status == model.BankImportApplied:
			proposal = old[draft.BankImport.Rows[row.Position].AppliedProposalID]
		case row.ProposalPosition > 0:
			proposal = model.DraftProposal{ID: uuid.NewString(), Kind: "create", Status: model.DraftPending, Change: review.Proposals[row.ProposalPosition-1]}
			if err := w.prepare(ctx, draft.AuthorID, &proposal); err != nil {
				if !errors.Is(err, apperr.ErrValidation) {
					return nil, err
				}
				row.ProposalPosition = 0
				row.Status = model.BankImportNeedsClarification
				row.Reasons = append(row.Reasons, string(model.DraftInvalid))
				continue
			}
		default:
			continue
		}
		result = append(result, proposal)
		row.ProposalPosition = len(result)
	}
	review.Proposals = make([]model.DraftProposalInput, 0, len(result))
	for _, proposal := range result {
		if proposal.Status == model.DraftPending {
			review.Proposals = append(review.Proposals, proposal.Change)
		}
	}
	return result, nil
}

func (w draftWork) bankImportAccess(ctx context.Context, draft model.DraftPackage) error {
	if draft.BankImport != nil {
		for _, id := range draft.BankImport.AccountIDs {
			if err := w.requireBankImportAccount(ctx, draft.AuthorID, id); err != nil {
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
		for i := range draft.Proposals {
			draft.Proposals[i].Change.Diagnostics = nil
		}
		return nil
	}
	return err
}

func reuseBankImport(draft model.DraftPackage, id, key, legacyKey string, selection map[int]bool) bool {
	if draft.ID == "" {
		return false
	}
	if id == "" {
		return true
	}
	return len(selection) == 0 && (knownBankImportSubmission(draft.BankImport, key) || knownBankImportSubmission(draft.BankImport, legacyKey))
}

func applyBankImportSelection(states map[int]model.BankImportRowState, selection map[int]bool) {
	for position, selected := range selection {
		state := states[position]
		state.Decision = model.BankImportExclude
		if selected {
			state.Decision = model.BankImportRestore
		}
		states[position] = state
	}
}
