package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/google/uuid"
)

type scenarioCostWork struct {
	draft    model.DraftPackage
	filter   model.ExpenseCostFilter
	business []model.DraftProposal
	selected []model.DraftProposal
	report   model.ExpenseCostReport
	history  model.ExpenseCostHistory
	version  int64
	key      string
	retry    bool
}

func (s *TransactionDraftService) PrepareExpenseCostForDraft(ctx context.Context, userID, id string, version int64, ids []string, input model.ExpenseCostFilter) (model.DraftPackage, error) {
	filter, err := normalizeDraftCostFilter(input)
	if err != nil {
		return model.DraftPackage{}, err
	}
	packageID, err := uuid.Parse(id)
	if err != nil || version < 1 {
		return model.DraftPackage{}, apperr.ErrValidation
	}
	return s.withTx(ctx, func(w draftWork) (model.DraftPackage, error) {
		return w.prepareScenarioCost(ctx, userID, packageID.String(), version, ids, filter, input.OpeningRates == nil)
	})
}

func (w draftWork) prepareScenarioCost(ctx context.Context, userID, id string, version int64, ids []string, filter model.ExpenseCostFilter, reuseOpening bool) (model.DraftPackage, error) {
	draft, err := w.repo.Get(ctx, userID, id, true)
	if err != nil {
		return model.DraftPackage{}, err
	}
	work, err := newScenarioCostWork(draft, version, ids, filter, reuseOpening)
	if err != nil {
		return model.DraftPackage{}, err
	}
	if work.retry {
		return w.visible(ctx, draft)
	}
	if err := w.prepareScenarioInputs(ctx, userID, &work); err != nil {
		return model.DraftPackage{}, err
	}
	if err := w.priceScenarioWork(ctx, userID, &work); err != nil {
		return model.DraftPackage{}, err
	}
	if err := w.addScenarioCostProposals(ctx, &work); err != nil {
		return model.DraftPackage{}, err
	}
	saved, err := w.repo.Save(ctx, work.draft, model.DraftPackageOpen)
	if err != nil {
		return model.DraftPackage{}, err
	}
	return w.visible(ctx, saved)
}

func newScenarioCostWork(draft model.DraftPackage, version int64, ids []string, filter model.ExpenseCostFilter, reuseOpening bool) (scenarioCostWork, error) {
	if draft.Source != "transaction_batch" || draft.Status() != model.DraftPackageOpen {
		return scenarioCostWork{}, apperr.ErrConflict
	}
	if reuseOpening && draft.ScenarioCost != nil {
		filter.OpeningRates = draft.ScenarioCost.Filter.OpeningRates
	}
	business := withoutScenarioCosts(draft.Proposals)
	selected, err := scenarioProposalSelection(business, ids)
	if err != nil {
		return scenarioCostWork{}, err
	}
	key, err := scenarioRequestKey(filter, selected)
	if err != nil {
		return scenarioCostWork{}, err
	}
	retry, err := scenarioPreparationVersion(draft, version, key)
	return scenarioCostWork{draft: draft, filter: filter, business: business, selected: selected, version: version, key: key, retry: retry}, err
}

func scenarioPreparationVersion(draft model.DraftPackage, version int64, key string) (bool, error) {
	if draft.Version == version {
		return false, nil
	}
	if draft.Version != version+1 || draft.ScenarioCost == nil {
		return false, apperr.ErrConflict
	}
	if draft.ScenarioCost.PreparedVersion != version || draft.ScenarioCost.RequestKey != key {
		return false, apperr.ErrConflict
	}
	return true, nil
}

func (w draftWork) prepareScenarioInputs(ctx context.Context, userID string, work *scenarioCostWork) error {
	if err := w.repo.LockExpenseCostHistory(ctx, true); err != nil {
		return err
	}
	for _, i := range draftPreparationOrder(work.selected, nil) {
		if err := w.prepare(ctx, userID, &work.selected[i]); err != nil {
			return err
		}
	}
	current := make(map[string]model.DraftProposal, len(work.selected))
	for _, p := range work.selected {
		current[p.ID] = p
	}
	for i, p := range work.business {
		if updated, ok := current[p.ID]; ok {
			work.business[i] = updated
		}
	}
	return nil
}

func (w draftWork) priceScenarioWork(ctx context.Context, userID string, work *scenarioCostWork) error {
	report, history, err := w.scenarioCostReport(ctx, userID, work.filter, work.selected)
	if err != nil {
		return err
	}
	if len(report.Expenses) == 0 {
		return apperr.ErrNotFound
	}
	if len(work.business)+len(report.Expenses) > maxDraftProposals {
		return apperr.ErrValidation
	}
	work.report, work.history = report, history
	return nil
}

func (w draftWork) addScenarioCostProposals(ctx context.Context, work *scenarioCostWork) error {
	evidence := scenarioEvidence(work.history.Events)
	work.draft.Proposals = work.business
	for _, cost := range work.report.Expenses {
		proposal, err := w.scenarioCostProposal(ctx, cost, work.selected, evidence)
		if err != nil {
			return err
		}
		work.draft.Proposals = append(work.draft.Proposals, proposal)
	}
	work.draft.ScenarioCost = &model.DraftScenarioCost{Filter: work.filter, InputProposalIDs: proposalIDs(work.selected), OpeningBalances: openingAssumptions(work.history, work.filter.OpeningRates), PreparedVersion: work.version, RequestKey: work.key}
	return nil
}

func withoutScenarioCosts(input []model.DraftProposal) []model.DraftProposal {
	result := make([]model.DraftProposal, 0, len(input))
	for _, p := range input {
		if p.ExpenseCost == nil {
			result = append(result, p)
		}
	}
	return result
}

func scenarioProposalSelection(input []model.DraftProposal, ids []string) ([]model.DraftProposal, error) {
	if ids != nil {
		parsed, err := expenseCostIDs(ids)
		if err != nil {
			return nil, err
		}
		ids = parsed
	}
	result := []model.DraftProposal{}
	for _, p := range input {
		chosen := p.Status == model.DraftPending
		if ids != nil {
			chosen = slices.Contains(ids, p.ID)
		}
		if !chosen {
			continue
		}
		if p.Status != model.DraftPending {
			return nil, apperr.ErrConflict
		}
		result = append(result, p)
	}
	if ids != nil && len(result) != len(ids) {
		return nil, apperr.ErrValidation
	}
	return result, nil
}

func proposalIDs(proposals []model.DraftProposal) []string {
	result := make([]string, len(proposals))
	for i, p := range proposals {
		result[i] = p.ID
	}
	slices.Sort(result)
	return result
}

func scenarioRequestKey(filter model.ExpenseCostFilter, input []model.DraftProposal) (string, error) {
	data, err := json.Marshal(struct {
		Filter model.ExpenseCostFilter
		IDs    []string
	}{filter, proposalIDs(input)})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (w draftWork) scenarioCostReport(ctx context.Context, userID string, filter model.ExpenseCostFilter, proposals []model.DraftProposal) (model.ExpenseCostReport, model.ExpenseCostHistory, error) {
	priced, err := scenarioPriceFilter(filter, proposals)
	if err != nil {
		return model.ExpenseCostReport{}, model.ExpenseCostHistory{}, err
	}
	repo := &scenarioCostRepository{base: w.transactions, proposals: proposals}
	report, err := NewExpenseCostService(repo).Calculate(ctx, userID, priced)
	return report, repo.history, err
}

func scenarioEvidence(events []model.ExpenseCostEvent) map[string][]string {
	evidence := make(map[string][]string, len(events))
	for _, event := range events {
		if !expenseCostEventVisible(event) {
			continue
		}
		evidence[event.ID] = []string{event.AccountID}
		if event.ToAccountID != "" {
			evidence[event.ID] = append(evidence[event.ID], event.ToAccountID)
		}
	}
	return evidence
}

func (w draftWork) scenarioCostProposal(ctx context.Context, calculation model.ExpenseCost, changes []model.DraftProposal, evidence map[string][]string) (model.DraftProposal, error) {
	var before model.Transaction
	found := false
	for _, p := range changes {
		if p.After != nil && p.After.ID == calculation.ExpenseID {
			before = *p.After
			found = true
			break
		}
	}
	if !found {
		var err error
		before, err = w.transactions.GetByID(ctx, calculation.ExpenseID)
		if err != nil {
			return model.DraftProposal{}, err
		}
	}
	safe := safeDraftExpenseCost(calculation, evidence)
	p := model.DraftProposal{ID: uuid.NewString(), Kind: "review", Status: model.DraftSkipped, Before: &before, ExpenseCost: &safe, Change: model.DraftProposalInput{TransactionID: before.ID, ExpectedRevision: ptr.To(before.Revision)}}
	if safe.Calculation.StorageBaseAmount == nil {
		return p, nil
	}
	after := before
	after.DefaultCurrency = ptr.To(calculation.BaseCurrency)
	after.DefaultCurrencyAmount = safe.Calculation.StorageBaseAmount
	p.Kind, p.Status, p.After = "update", model.DraftPending, &after
	p.Change.Update = &model.UpdateTransactionReq{DefaultCurrency: after.DefaultCurrency, DefaultCurrencyAmount: after.DefaultCurrencyAmount}
	return p, nil
}

func openingAssumptions(history model.ExpenseCostHistory, rates []model.OpeningBalanceRate) []model.OpeningBalanceAssumption {
	result := []model.OpeningBalanceAssumption{}
	for _, rate := range rates {
		for _, account := range history.Accounts {
			if account.ID != rate.AccountID {
				continue
			}
			result = append(result, model.OpeningBalanceAssumption{AccountID: account.ID, AccountName: account.Name, Currency: account.Currency, Amount: account.InitialBalance, Date: account.InitialBalanceDate, BaseCurrency: rate.BaseCurrency, Rate: rate.Rate})
		}
	}
	slices.SortFunc(result, func(a, b model.OpeningBalanceAssumption) int { return strings.Compare(a.AccountID, b.AccountID) })
	return result
}

func scenarioPriceFilter(filter model.ExpenseCostFilter, proposals []model.DraftProposal) (model.ExpenseCostFilter, error) {
	if len(filter.ExpenseIDs) == 0 {
		return filter, nil
	}
	deleted := make(map[string]bool)
	for _, p := range proposals {
		if p.Change.Delete {
			deleted[p.Change.TransactionID] = true
		}
	}
	ids := make([]string, 0, len(filter.ExpenseIDs))
	for _, id := range filter.ExpenseIDs {
		if !deleted[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return model.ExpenseCostFilter{}, apperr.ErrValidation
	}
	filter.ExpenseIDs = ids
	return filter, nil
}
