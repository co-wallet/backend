package service

import (
	"context"
	"reflect"
	"slices"
	"strings"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/google/uuid"
)

type TransactionProposalEdit struct {
	ProposalID string
	Create     *model.CreateTransactionReq
	Update     *model.UpdateTransactionReq
	Excluded   *bool
}

func (s *TransactionDraftService) EditTransactionBatch(ctx context.Context, userID, id string, version int64, edits []TransactionProposalEdit) (model.DraftPackage, error) {
	packageID, err := uuid.Parse(id)
	if err != nil || version < 1 || len(edits) == 0 || len(edits) > maxDraftProposals {
		return model.DraftPackage{}, apperr.ErrValidation
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		return w.editTransactionBatch(ctx, userID, packageID.String(), version, edits)
	})
}

func (w draftWork) editTransactionBatch(ctx context.Context, userID, id string, version int64, edits []TransactionProposalEdit) (model.DraftPackage, error) {
	draft, err := w.repo.Get(ctx, userID, id, true)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if draft.Source != "transaction_batch" || draft.Status() != model.DraftPackageOpen || draft.Version != version {
		return model.DraftPackage{}, apperr.ErrConflict
	}
	changed, err := applyBatchEdits(&draft, edits)
	if err != nil {
		return model.DraftPackage{}, err
	}
	for _, i := range draftPreparationOrder(draft.Proposals, changed) {
		if err := w.prepare(ctx, userID, &draft.Proposals[i]); err != nil {
			return model.DraftPackage{}, err
		}
	}
	saved, err := w.repo.Save(ctx, draft, model.DraftPackageOpen)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return w.visible(ctx, saved)
}

func applyBatchEdits(draft *model.DraftPackage, edits []TransactionProposalEdit) (map[string]bool, error) {
	targets := make(map[string]bool, len(edits))
	changed := make(map[string]bool, len(edits))
	for _, edit := range edits {
		parsed, err := uuid.Parse(edit.ProposalID)
		if err != nil || targets[parsed.String()] {
			return nil, apperr.ErrValidation
		}
		targets[parsed.String()] = true
		index := slices.IndexFunc(draft.Proposals, func(p model.DraftProposal) bool { return p.ID == parsed.String() })
		if index < 0 {
			return nil, apperr.ErrNotFound
		}
		if err := changeBatchProposal(&draft.Proposals[index], edit); err != nil {
			return nil, err
		}
		if draft.Proposals[index].ExpenseCost == nil {
			changed[parsed.String()] = true
		}
	}
	return changed, nil
}

func changeBatchProposal(p *model.DraftProposal, edit TransactionProposalEdit) error {
	if err := validateBatchEdit(p, edit); err != nil {
		return err
	}
	if err := validateBatchEditKind(p, edit); err != nil {
		return err
	}

	if edit.Create != nil {
		p.Change.Create = edit.Create
	}
	if edit.Update != nil {
		merged := mergeTransactionUpdate(*p.Change.Update, *edit.Update)
		p.Change.Update = &merged
	}
	if edit.Excluded != nil {
		p.Status = model.DraftPending
		if *edit.Excluded {
			p.Status = model.DraftExcluded
		}
	}
	return nil
}

// Optional pointers and slices carry presence; values supplied by a later edit
// replace only those fields, preserving the rest of the planned patch.
func mergeTransactionUpdate(base, delta model.UpdateTransactionReq) model.UpdateTransactionReq {
	result := reflect.ValueOf(&base).Elem()
	patch := reflect.ValueOf(delta)
	for i := 0; i < patch.NumField(); i++ {
		field := patch.Type().Field(i).Name
		if field == "ClearFields" || patch.Field(i).IsZero() {
			continue
		}
		result.Field(i).Set(patch.Field(i))
		name := strings.ToLower(field[:1]) + strings.ReplaceAll(field[1:], "ID", "Id")
		base.ClearFields = slices.DeleteFunc(base.ClearFields, func(value string) bool {
			return supersededClear(value, name)
		})
	}
	if delta.ClearFields != nil {
		if len(delta.ClearFields) == 0 {
			base.ClearFields = nil
		}
		for _, field := range delta.ClearFields {
			if !slices.Contains(base.ClearFields, field) {
				base.ClearFields = append(base.ClearFields, field)
			}
		}
	}
	return base
}

func validateBatchEdit(p *model.DraftProposal, edit TransactionProposalEdit) error {
	if p.Status == model.DraftApplied || p.Kind == "review" {
		return apperr.ErrConflict
	}
	if edit.Create == nil && edit.Update == nil && edit.Excluded == nil {
		return apperr.ErrValidation
	}
	if edit.Create != nil && edit.Update != nil {
		return apperr.ErrValidation
	}
	return nil
}
func validateBatchEditKind(p *model.DraftProposal, edit TransactionProposalEdit) error {
	kind := ""
	if edit.Create != nil {
		kind = "create"
	}
	if edit.Update != nil {
		kind = "update"
	}
	if kind == "" {
		return nil
	}
	if p.Kind != kind || p.ExpenseCost != nil {
		return apperr.ErrValidation
	}
	return nil
}

func supersededClear(value, name string) bool {
	return value == name || (name == "defaultCurrencyAmount" && value == "defaultCurrency")
}
