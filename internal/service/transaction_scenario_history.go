package service

import (
	"context"
	"slices"
	"time"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

type scenarioCostRepository struct {
	base      ExpenseCostRepository
	proposals []model.DraftProposal
	history   model.ExpenseCostHistory
}

func (r *scenarioCostRepository) ReadExpenseCostHistory(ctx context.Context, userID string, scope model.ExpenseCostScope) (model.ExpenseCostHistory, error) {
	selection := scope
	scope.AllVisible = true
	cutoff := scenarioHistoryCutoff(scope, r.proposals)
	scope.PreviewDate = &cutoff
	history, err := r.base.ReadExpenseCostHistory(ctx, userID, scope)
	if err != nil {
		return model.ExpenseCostHistory{}, err
	}
	events := scenarioHistoryEvents(history, r.proposals, userID)
	history.Events = make([]model.ExpenseCostEvent, 0, len(events))
	for _, event := range events {
		event.Selected = scenarioExpenseSelected(event, selection)
		history.Events = append(history.Events, event)
	}
	r.history = history
	return history, nil
}

func scenarioExpenseSelected(event model.ExpenseCostEvent, scope model.ExpenseCostScope) bool {
	if event.Type != model.TransactionTypeExpense || event.AccountID == "" {
		return false
	}
	if len(scope.ExpenseIDs) > 0 {
		return slices.Contains(scope.ExpenseIDs, event.ID)
	}
	if !scenarioDateSelected(event.Date, scope) {
		return false
	}
	return event.ShareAmount != nil && (len(scope.AccountIDs) == 0 || slices.Contains(scope.AccountIDs, event.AccountID))
}

func scenarioEvent(tx model.Transaction, userID string, accounts map[string]model.ExpenseCostAccount) model.ExpenseCostEvent {
	event := model.ExpenseCostEvent{ID: tx.ID, Revision: tx.Revision, Date: calendarDate(tx.Date), CreatedAt: tx.CreatedAt, Type: tx.Type}
	populateScenarioSource(&event, tx, userID, accounts)
	populateScenarioDestination(&event, tx, accounts)
	return event
}

func scenarioHistoryCutoff(scope model.ExpenseCostScope, proposals []model.DraftProposal) time.Time {
	cutoff := calendarDate(time.Now())
	if scope.DateTo != nil {
		cutoff = *scope.DateTo
	}
	for _, p := range proposals {
		if p.After != nil && p.After.Date.After(cutoff) {
			cutoff = calendarDate(p.After.Date)
		}
	}
	return cutoff
}
func scenarioHistoryEvents(history model.ExpenseCostHistory, proposals []model.DraftProposal, userID string) map[string]model.ExpenseCostEvent {
	accounts := make(map[string]model.ExpenseCostAccount, len(history.Accounts))
	for _, account := range history.Accounts {
		accounts[account.ID] = account
	}
	events := make(map[string]model.ExpenseCostEvent, len(history.Events))
	for _, event := range history.Events {
		events[event.ID] = event
	}
	for _, p := range proposals {
		if p.ExpenseCost != nil {
			continue
		}
		if p.Change.Delete {
			delete(events, p.Change.TransactionID)
			continue
		}
		if p.After != nil {
			events[p.After.ID] = scenarioEvent(*p.After, userID, accounts)
		}
	}
	return events
}

func scenarioDateSelected(date time.Time, scope model.ExpenseCostScope) bool {
	return scope.DateFrom != nil && scope.DateTo != nil && !date.Before(*scope.DateFrom) && !date.After(*scope.DateTo)
}

func populateScenarioSource(event *model.ExpenseCostEvent, tx model.Transaction, userID string, accounts map[string]model.ExpenseCostAccount) {
	if _, visible := accounts[tx.AccountID]; !visible {
		return
	}
	event.AccountID, event.Amount, event.Currency = tx.AccountID, tx.Amount, tx.Currency
	if tx.Description != nil && tx.Type == model.TransactionTypeExpense {
		event.Description = *tx.Description
	}
	if tx.CategoryName != nil {
		event.Category = *tx.CategoryName
	}
	for _, share := range tx.Shares {
		if share.UserID == userID {
			event.ShareAmount = ptr.To(share.Amount)
		}
	}
}
func populateScenarioDestination(event *model.ExpenseCostEvent, tx model.Transaction, accounts map[string]model.ExpenseCostAccount) {
	if tx.Type != model.TransactionTypeTransfer || tx.ToAccountID == nil {
		return
	}
	account, visible := accounts[*tx.ToAccountID]
	if !visible {
		return
	}
	event.ToAccountID, event.ToCurrency, event.ToAmount = *tx.ToAccountID, account.Currency, tx.ToAmount
	if event.ToAmount == nil && tx.Currency == account.Currency {
		event.ToAmount = ptr.To(tx.Amount)
	}
}
