package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/repository"
)

const (
	maxDraftProposals = 100
	draftPageSize     = 50
)

type DraftProposalConflict struct {
	ProposalID string
	Position   int
	Reason     model.DraftConflictReason
}

type DraftConfirmationConflict struct {
	Proposals []DraftProposalConflict
}

func (*DraftConfirmationConflict) Error() string { return "selected proposals cannot be applied" }
func (*DraftConfirmationConflict) Unwrap() error { return apperr.ErrConflict }

type TransactionDraftService struct {
	pool    *pgxpool.Pool
	drafts  *repository.TransactionDraftRepository
	txRepo  *repository.TransactionRepository
	account *repository.AccountRepository
	tag     *repository.TagRepository
}

func NewTransactionDraftService(pool *pgxpool.Pool, transactions *repository.TransactionRepository, accounts *repository.AccountRepository, tags *repository.TagRepository) *TransactionDraftService {
	return &TransactionDraftService{pool: pool, drafts: repository.NewTransactionDraftRepository(pool), txRepo: transactions, account: accounts, tag: tags}
}

type draftWork struct {
	repo         *repository.TransactionDraftRepository
	tx           *TransactionService
	transactions *repository.TransactionRepository
	bankImport   *BankImportService
}

func (s *TransactionDraftService) scoped(tx pgx.Tx) draftWork {
	return draftWork{
		repo: s.drafts.WithTx(tx), tx: transactionServiceInTx(tx, s.txRepo, s.account, s.tag),
		transactions: s.txRepo.WithTx(tx),
		bankImport:   NewBankImportService(s.account.WithTx(tx), repository.NewBankImportRepository(s.pool).WithTx(tx)),
	}
}

func (s *TransactionDraftService) withTx(ctx context.Context, fn func(draftWork) (model.DraftPackage, error)) (model.DraftPackage, error) {
	var result model.DraftPackage
	err := db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		result, err = fn(s.scoped(tx))
		return err
	})
	if err != nil {
		return model.DraftPackage{}, err
	}
	return result, nil
}

func (s *TransactionDraftService) Create(ctx context.Context, userID, source string, diagnostics json.RawMessage, inputs []model.DraftProposalInput) (model.DraftPackage, error) {
	source = strings.TrimSpace(source)
	if source == "" || source == model.ExpenseCostDraftSource || source == model.TransactionEditDraftSource || utf8.RuneCountInString(source) > 60 || strings.ContainsRune(source, 0) {
		return model.DraftPackage{}, fmt.Errorf("invalid package source: %w", apperr.ErrValidation)
	}
	if len(inputs) == 0 || len(inputs) > maxDraftProposals || !validDraftDiagnostics(diagnostics) {
		return model.DraftPackage{}, fmt.Errorf("invalid proposals or diagnostics: %w", apperr.ErrValidation)
	}
	draft := model.DraftPackage{
		DraftPackageSummary: model.DraftPackageSummary{AuthorID: userID, Source: source},
		Diagnostics:         diagnostics,
		Proposals:           make([]model.DraftProposal, len(inputs)),
	}
	targets := make(map[string]bool)
	for i, input := range inputs {
		kind := "create"
		switch {
		case input.Create != nil && input.Update == nil && input.TransactionID == "" && input.ExpectedRevision == nil:
		case input.Update != nil && input.Create == nil:
			kind = "update"
			id, err := uuid.Parse(input.TransactionID)
			if err != nil || (input.ExpectedRevision != nil && *input.ExpectedRevision < 1) || targets[id.String()] {
				return model.DraftPackage{}, fmt.Errorf("invalid or duplicate transaction target: %w", apperr.ErrValidation)
			}
			input.TransactionID = id.String()
			targets[input.TransactionID] = true
		default:
			return model.DraftPackage{}, fmt.Errorf("each proposal must create or update one transaction: %w", apperr.ErrValidation)
		}
		if !validDraftDiagnostics(input.Diagnostics) {
			return model.DraftPackage{}, fmt.Errorf("invalid proposal diagnostics: %w", apperr.ErrValidation)
		}
		draft.Proposals[i] = model.DraftProposal{ID: uuid.NewString(), Status: model.DraftPending, Kind: kind, Change: input}
	}

	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		for _, i := range draftPreparationOrder(draft.Proposals, nil) {
			p := &draft.Proposals[i]
			if err := w.prepare(ctx, userID, p); err != nil {
				return model.DraftPackage{}, fmt.Errorf("proposal %d: %w", i+1, err)
			}
		}
		return w.repo.Create(ctx, draft)
	})
}

func (s *TransactionDraftService) List(ctx context.Context, userID string, page int, view model.DraftListView) ([]model.DraftPackageSummary, error) {
	if page < 1 || page > 10000 {
		return nil, fmt.Errorf("invalid page: %w", apperr.ErrValidation)
	}
	if view != "" && view != model.DraftListActive && view != model.DraftListHistory {
		return nil, fmt.Errorf("invalid draft list view: %w", apperr.ErrValidation)
	}
	return s.drafts.List(ctx, userID, draftPageSize, (page-1)*draftPageSize, view)
}

func (s *TransactionDraftService) Get(ctx context.Context, userID, id string) (model.DraftPackage, error) {
	packageID, err := uuid.Parse(id)
	if err != nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		draft, err := w.repo.Get(ctx, userID, packageID.String(), false)
		if err != nil {
			return model.DraftPackage{}, err
		}
		return w.visible(ctx, draft)
	})
}

func (s *TransactionDraftService) EditProposal(ctx context.Context, userID, id, proposalID string, edit model.DraftProposalEdit) (model.DraftPackage, error) {
	packageID, err := uuid.Parse(id)
	if err != nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	pid, err := uuid.Parse(proposalID)
	if err != nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	if edit.Version < 1 || !validDraftDiagnostics(edit.Diagnostics) ||
		(edit.Create == nil && edit.Update == nil && edit.Diagnostics == nil && edit.Excluded == nil) {
		return model.DraftPackage{}, fmt.Errorf("invalid proposal edit: %w", apperr.ErrValidation)
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		draft, err := w.repo.Get(ctx, userID, packageID.String(), true)
		if err != nil {
			return model.DraftPackage{}, err
		}
		if draft.Status() != model.DraftPackageOpen || draft.Version != edit.Version {
			return model.DraftPackage{}, fmt.Errorf("package is finalized or has changed: %w", apperr.ErrConflict)
		}
		if draft.BankImport != nil && draft.BankImport.Submission != nil {
			return model.DraftPackage{}, fmt.Errorf("edit recognized operations through bank rows: %w", apperr.ErrValidation)
		}
		i := slices.IndexFunc(draft.Proposals, func(p model.DraftProposal) bool { return p.ID == pid.String() })
		if i < 0 {
			return model.DraftPackage{}, apperr.ErrNotFound
		}
		p := &draft.Proposals[i]
		if draft.ExpenseCostFilter != nil {
			if p.Kind != "update" || edit.Create != nil || edit.Update != nil || edit.Diagnostics != nil {
				return model.DraftPackage{}, fmt.Errorf("recalculate the expense cost to change this proposal: %w", apperr.ErrValidation)
			}
			p.Status = model.DraftPending
			if *edit.Excluded {
				p.Status = model.DraftExcluded
			}
			draft, err = w.repo.Save(ctx, draft, model.DraftPackageOpen)
			if err != nil {
				return model.DraftPackage{}, err
			}
			return w.visible(ctx, draft)
		}
		if (edit.Create != nil && p.Kind != "create") || (edit.Update != nil && p.Kind != "update") {
			return model.DraftPackage{}, fmt.Errorf("proposal kind cannot change: %w", apperr.ErrValidation)
		}
		actionOnlyExcludes := edit.Excluded != nil && *edit.Excluded && edit.Create == nil && edit.Update == nil && edit.Diagnostics == nil
		if !actionOnlyExcludes {
			if err := w.requireSnapshotAccess(ctx, userID, *p); err != nil {
				return model.DraftPackage{}, err
			}
			if edit.Create != nil {
				p.Change.Create = edit.Create
			}
			if edit.Update != nil {
				p.Change.Update = edit.Update
			}
			if edit.Diagnostics != nil {
				p.Change.Diagnostics = edit.Diagnostics
			}
			if err := w.prepare(ctx, userID, p); err != nil {
				return model.DraftPackage{}, err
			}
		}
		if edit.Excluded != nil {
			p.Status = model.DraftPending
			if *edit.Excluded {
				p.Status = model.DraftExcluded
			}
		}
		draft, err = w.repo.Save(ctx, draft, model.DraftPackageOpen)
		if err != nil {
			return model.DraftPackage{}, err
		}
		return w.visible(ctx, draft)
	})
}

func (s *TransactionDraftService) Confirm(ctx context.Context, userID, id string, version int64, proposalIDs []string) (model.DraftPackage, error) {
	packageID, err := uuid.Parse(id)
	if err != nil {
		return model.DraftPackage{}, apperr.ErrNotFound
	}
	selected, err := draftSelection(version, proposalIDs)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		draft, err := w.repo.Get(ctx, userID, packageID.String(), true)
		if err != nil {
			return model.DraftPackage{}, err
		}
		if draft.BankImport != nil && draft.BankImport.Submission != nil {
			return w.confirmBankImport(ctx, draft, version, selected)
		}
		if selected == nil {
			return model.DraftPackage{}, missingDraftSelection()
		}
		if draft.AppliedAt != nil {
			for _, p := range draft.Proposals {
				if selected[p.ID] != (p.Status == model.DraftApplied) {
					return model.DraftPackage{}, fmt.Errorf("package already confirmed with a different selection: %w", apperr.ErrConflict)
				}
			}
			if err := validateSelectedIDs(draft.Proposals, selected); err != nil {
				return model.DraftPackage{}, err
			}
			return w.visible(ctx, draft)
		}
		order, err := w.prepareSelection(ctx, &draft, version, selected)
		if err != nil {
			return model.DraftPackage{}, err
		}
		if err := w.writeDraftSelection(ctx, draft, order); err != nil {
			return model.DraftPackage{}, err
		}
		for i := range draft.Proposals {
			if draft.Proposals[i].Status == model.DraftPending {
				draft.Proposals[i].Status = model.DraftSkipped
			}
		}
		draft, err = w.repo.Save(ctx, draft, model.DraftPackageApplied)
		if err != nil {
			return model.DraftPackage{}, err
		}
		return w.visible(ctx, draft)
	})
}

func (w draftWork) writeDraftSelection(ctx context.Context, draft model.DraftPackage, order []int) error {
	for _, i := range order {
		p := &draft.Proposals[i]
		applied, err := w.writeDraftProposal(ctx, draft, *p)
		if err != nil {
			return err
		}
		p.AppliedTransactionID, p.Status, p.After = applied.ID, model.DraftApplied, &applied
	}
	return nil
}

func (w draftWork) writeDraftProposal(ctx context.Context, draft model.DraftPackage, p model.DraftProposal) (model.Transaction, error) {
	if draft.ExpenseCostFilter != nil {
		return w.transactions.UpdateExpenseBaseAmount(ctx, *p.After)
	}
	if p.Change.Create != nil {
		return w.tx.writeCreate(ctx, draft.AuthorID, *p.After, draftTagNames(p.After.Tags))
	}
	tags := p.Change.Update.Tags
	if tags != nil {
		tags = draftTagNames(p.After.Tags)
	}
	return w.tx.writeUpdate(ctx, draft.AuthorID, *p.After, tags)
}

func (w draftWork) prepareSelection(ctx context.Context, draft *model.DraftPackage, version int64, selected map[string]bool) ([]int, error) {
	if draft.Status() != model.DraftPackageOpen || draft.Version != version {
		return nil, fmt.Errorf("package is finalized or has changed: %w", apperr.ErrConflict)
	}
	if draft.BankImport != nil && draft.BankImport.Submission != nil {
		return w.prepareBankImportSelection(ctx, draft, selected)
	}
	if selected == nil {
		return nil, missingDraftSelection()
	}
	if err := validateSelectedIDs(draft.Proposals, selected); err != nil {
		return nil, err
	}
	order := draftPreparationOrder(draft.Proposals, selected)
	if draft.ExpenseCostFilter != nil {
		return w.prepareExpenseCostSelection(ctx, *draft, order)
	}
	conflict := &DraftConfirmationConflict{}
	for _, i := range order {
		p := &draft.Proposals[i]
		if p.Status != model.DraftPending {
			conflict.Proposals = append(conflict.Proposals, DraftProposalConflict{ProposalID: p.ID, Reason: model.DraftNotPending})
			continue
		}
		err := w.requireSnapshotAccess(ctx, draft.AuthorID, *p)
		if err == nil {
			err = w.prepare(ctx, draft.AuthorID, p)
		}
		if err == nil {
			continue
		}
		reason := draftConflictReason(err)
		if reason == "" {
			return nil, err
		}
		conflict.Proposals = append(conflict.Proposals, DraftProposalConflict{ProposalID: p.ID, Reason: reason})
	}
	if len(conflict.Proposals) > 0 {
		return nil, conflict
	}
	return order, nil
}

func draftSelection(version int64, ids []string) (map[string]bool, error) {
	if version < 1 || len(ids) > maxDraftProposals || (ids != nil && len(ids) == 0) {
		return nil, missingDraftSelection()
	}
	if ids == nil {
		return nil, nil
	}
	selected := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil || selected[id.String()] {
			return nil, fmt.Errorf("invalid or duplicate proposal ID: %w", apperr.ErrValidation)
		}
		selected[id.String()] = true
	}
	return selected, nil
}

func missingDraftSelection() error {
	return fmt.Errorf("version and selected proposals are required: %w", apperr.ErrValidation)
}

func validateSelectedIDs(proposals []model.DraftProposal, selected map[string]bool) error {
	count := 0
	for _, p := range proposals {
		if selected[p.ID] {
			count++
		}
	}
	if count != len(selected) {
		return fmt.Errorf("proposal is not part of this package: %w", apperr.ErrValidation)
	}
	return nil
}

// All batches acquire locks on existing transactions in the same order.
func draftPreparationOrder(proposals []model.DraftProposal, selected map[string]bool) []int {
	order := make([]int, 0, len(proposals))
	for i, p := range proposals {
		if selected == nil || selected[p.ID] {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(i, j int) int {
		return strings.Compare(proposals[i].Change.TransactionID, proposals[j].Change.TransactionID)
	})
	return order
}

func draftConflictReason(err error) model.DraftConflictReason {
	switch {
	case errors.Is(err, apperr.ErrForbidden):
		return model.DraftAccessChanged
	case errors.Is(err, apperr.ErrConflict), errors.Is(err, apperr.ErrNotFound):
		return model.DraftStale
	case errors.Is(err, apperr.ErrValidation):
		return model.DraftInvalid
	default:
		return ""
	}
}

func (w draftWork) visible(ctx context.Context, draft model.DraftPackage) (model.DraftPackage, error) {
	if err := w.hideInaccessibleBankImport(ctx, &draft); err != nil {
		return model.DraftPackage{}, err
	}
	if err := describeLegacyBankImport(&draft); err != nil {
		return model.DraftPackage{}, err
	}
	accessLost := false
	evidenceAccess := make(map[string]error)
	for i := range draft.Proposals {
		p := &draft.Proposals[i]
		err := w.requireSnapshotAccess(ctx, draft.AuthorID, *p)
		if errors.Is(err, apperr.ErrForbidden) {
			p.Before, p.After, p.AppliedTransactionID, p.Change = nil, nil, "", model.DraftProposalInput{}
			p.ExpenseCost = nil
			p.Conflict = model.DraftAccessChanged
			accessLost = true
			if p.Status == model.DraftPending {
				p.Status = model.DraftConflict
			}
			continue
		}
		if err != nil {
			return model.DraftPackage{}, err
		}
		if p.ExpenseCost != nil {
			for _, accountID := range p.ExpenseCost.EvidenceAccountIDs {
				err, checked := evidenceAccess[accountID]
				if !checked {
					err = w.requireAccount(ctx, draft.AuthorID, accountID)
					evidenceAccess[accountID] = err
				}
				if errors.Is(err, apperr.ErrForbidden) {
					p.ExpenseCost, p.After = nil, nil
					p.Conflict = model.DraftAccessChanged
					if p.Status == model.DraftPending {
						p.Status = model.DraftConflict
					}
					break
				}
				if err != nil {
					return model.DraftPackage{}, err
				}
			}
		}
		if p.Status == model.DraftPending && p.Change.ExpectedRevision != nil {
			revision, err := w.repo.TransactionRevision(ctx, p.Change.TransactionID)
			if err != nil && !errors.Is(err, apperr.ErrNotFound) {
				return model.DraftPackage{}, err
			}
			if revision != *p.Change.ExpectedRevision {
				p.Status, p.Conflict = model.DraftConflict, model.DraftStale
			}
		}
	}
	if accessLost {
		draft.Diagnostics = nil
		for i := range draft.Proposals {
			draft.Proposals[i].Change.Diagnostics = nil
		}
	}
	if draft.ExpenseCostFilter != nil {
		draft.ExpenseCost = summarizeDraftExpenseCost(draft.Proposals)
	} else if draft.AppliedAt != nil || draft.BankImport != nil {
		draft.AppliedTotals = summarizeAppliedDraft(draft.Proposals)
	}
	return draft, nil
}

func validDraftDiagnostics(raw json.RawMessage) bool {
	return len(raw) == 0 || (len(raw) <= 64*1024 && json.Valid(raw))
}
