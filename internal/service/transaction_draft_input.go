package service

import (
	"encoding/json"
	"fmt"
	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/google/uuid"
	"reflect"
	"strings"
	"unicode/utf8"
)

func validDraftSource(source string) bool {
	return source != "" && source != model.ExpenseCostDraftSource && source != model.TransactionEditDraftSource && utf8.RuneCountInString(source) <= 60 && !strings.ContainsRune(source, 0)
}
func validateDraftInput(source string, diagnostics json.RawMessage, inputs []model.DraftProposalInput) error {
	if !validDraftSource(source) {
		return fmt.Errorf("invalid package source: %w", apperr.ErrValidation)
	}
	if len(inputs) == 0 || len(inputs) > maxDraftProposals || !validDraftDiagnostics(diagnostics) {
		return fmt.Errorf("invalid proposals or diagnostics: %w", apperr.ErrValidation)
	}
	return nil
}
func draftActionKind(input model.DraftProposalInput) (string, error) {
	kind := ""
	for _, action := range []struct {
		name    string
		present bool
	}{{"create", input.Create != nil}, {"update", input.Update != nil}, {"delete", input.Delete}} {
		if !action.present {
			continue
		}
		if kind != "" {
			return "", apperr.ErrValidation
		}
		kind = action.name
	}
	if kind == "" {
		return "", fmt.Errorf("each proposal must create, update or delete one transaction: %w", apperr.ErrValidation)
	}
	return kind, nil
}
func normalizeDraftProposal(input model.DraftProposalInput, targets map[string]bool) (model.DraftProposal, error) {
	kind, err := draftActionKind(input)
	if err != nil {
		return model.DraftProposal{}, err
	}
	if kind == "create" {
		if input.TransactionID != "" || input.ExpectedRevision != nil {
			return model.DraftProposal{}, apperr.ErrValidation
		}
	} else {
		id, err := savedDraftTarget(input, targets)
		if err != nil {
			return model.DraftProposal{}, err
		}
		input.TransactionID = id
		targets[id] = true
	}
	if !validDraftDiagnostics(input.Diagnostics) {
		return model.DraftProposal{}, apperr.ErrValidation
	}
	status := model.DraftPending
	if input.Excluded {
		status = model.DraftExcluded
	}
	return model.DraftProposal{ID: uuid.NewString(), Status: status, Kind: kind, Change: input}, nil
}
func savedDraftTarget(input model.DraftProposalInput, targets map[string]bool) (string, error) {
	id, err := uuid.Parse(input.TransactionID)
	if err != nil || id == uuid.Nil || targets[id.String()] {
		return "", fmt.Errorf("invalid or duplicate transaction target: %w", apperr.ErrValidation)
	}
	if input.ExpectedRevision != nil && *input.ExpectedRevision < 1 {
		return "", apperr.ErrValidation
	}
	if input.Update != nil && reflect.ValueOf(*input.Update).IsZero() {
		return "", apperr.ErrValidation
	}
	return id.String(), nil
}
