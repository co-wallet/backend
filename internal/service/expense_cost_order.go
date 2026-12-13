package service

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/co-wallet/backend/internal/model"
)

// Bound counterfactual work. If the proof is too large, retain the original
// warning rather than accepting an unproven cost or blocking the request.
const maxExpenseOrderStates = 4096

func (l *expenseCostLedger) replay(ctx context.Context, events []model.ExpenseCostEvent, preview *model.ExpenseCostEvent) ([]model.ExpenseCost, error) {
	initial := l.fork()
	results, err := l.replayOrdered(ctx, events, preview)
	if err != nil || !hasExpenseOrderIssue(results) {
		return results, err
	}
	proof := expenseOrderProof{prices: l.prices, stable: make(map[string]bool)}
	for _, result := range results {
		proof.stable[result.ExpenseID] = true
	}
	if !proof.check(ctx, initial, events, preview) {
		return results, ctx.Err()
	}
	initial.stableOrders = proof.stable
	return initial.replayOrdered(ctx, events, preview)
}

func hasExpenseOrderIssue(results []model.ExpenseCost) bool {
	return slices.ContainsFunc(results, func(result model.ExpenseCost) bool {
		return slices.Contains(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
	})
}

func withoutExpenseOrderIssue(issues []model.ExpenseCostIssue) []model.ExpenseCostIssue {
	return slices.DeleteFunc(slices.Clone(issues), func(issue model.ExpenseCostIssue) bool {
		return issue.Code == model.ExpenseCostOrderUncertain
	})
}

// Exact total cost and non-order diagnostics define monetary equivalence.
// Provenance is retained by the canonical replay, not by counterfactuals.
func expenseOrderPrice(lots []expenseLot, issues []model.ExpenseCostIssue) string {
	known, unknown := new(big.Rat), new(big.Rat)
	for _, lot := range lots {
		if lot.basePerNative == nil {
			unknown.Add(unknown, lot.native)
		} else {
			known.Add(known, new(big.Rat).Mul(lot.native, lot.basePerNative))
		}
		issues = mergeExpenseIssues(issues, lot.issues)
	}
	return known.RatString() + "|" + unknown.RatString() + expenseOrderIssues(issues)
}

func expenseOrderIssues(issues []model.ExpenseCostIssue) string {
	keys := make([]string, 0, len(issues))
	for _, issue := range withoutExpenseOrderIssue(issues) {
		keys = append(keys, fmt.Sprint(issue))
	}
	slices.Sort(keys)
	return fmt.Sprint(slices.Compact(keys))
}

func (l *expenseCostLedger) fork() *expenseCostLedger {
	copy := *l
	copy.accounts = make(map[string]*expenseAccountLedger, len(l.accounts))
	copy.prices = maps.Clone(l.prices)
	for id, account := range l.accounts {
		state := *account
		state.debt = new(big.Rat).Set(account.debt)
		state.lots = slices.Clone(account.lots)
		state.issues = slices.Clone(account.issues)
		copy.accounts[id] = &state
	}
	return &copy
}

type expenseOrderProof struct {
	prices map[string]string
	stable map[string]bool
	steps  int
}

func (p *expenseOrderProof) check(ctx context.Context, initial *expenseCostLedger, events []model.ExpenseCostEvent, preview *model.ExpenseCostEvent) bool {
	start := initial.fork()
	start.orderTies = nil
	states := []*expenseCostLedger{start}
	for len(events) > 0 {
		if preview != nil && events[0].Date.After(preview.Date) {
			break
		}
		end := expenseOrderGroupEnd(events)
		var ok bool
		states, ok = p.group(ctx, states, events[:end])
		if !ok {
			return false
		}
		events = events[end:]
	}
	if preview != nil {
		for _, state := range states {
			p.apply(state, *preview)
		}
	}
	return true
}

func (p *expenseOrderProof) apply(state *expenseCostLedger, event model.ExpenseCostEvent) {
	state.applyEvent(event)
	if expected, selected := p.prices[event.ID]; selected && state.prices[event.ID] != expected {
		p.stable[event.ID] = false
	}
}

func expenseOrderGroupEnd(events []model.ExpenseCostEvent) int {
	end := 1
	for end < len(events) && events[end].Date.Equal(events[0].Date) && events[end].CreatedAt.Equal(events[0].CreatedAt) {
		end++
	}
	return end
}

func (p *expenseOrderProof) group(ctx context.Context, states []*expenseCostLedger, events []model.ExpenseCostEvent) ([]*expenseCostLedger, bool) {
	unique := make(map[string]*expenseCostLedger)
	for _, state := range states {
		pending := p.independent(state, events)
		if !p.permute(ctx, state, pending, make(map[string]bool), unique) {
			return nil, false
		}
	}
	return slices.Collect(maps.Values(unique)), true
}

func (p *expenseOrderProof) permute(ctx context.Context, state *expenseCostLedger, events []model.ExpenseCostEvent, seen map[string]bool, results map[string]*expenseCostLedger) bool {
	if ctx.Err() != nil || p.steps >= maxExpenseOrderStates {
		return false
	}
	key := state.orderState()
	if len(events) == 0 {
		results[key] = state
		return true
	}
	for _, event := range events {
		key += event.ID
	}
	if seen[key] {
		return true
	}
	seen[key] = true
	p.steps++
	for i, event := range events {
		next := state.fork()
		p.apply(next, event)
		if !p.permute(ctx, next, slices.Delete(slices.Clone(events), i, i+1), seen, results) {
			return false
		}
	}
	return true
}

func (l *expenseCostLedger) orderState() string {
	var key strings.Builder
	for _, id := range slices.Sorted(maps.Keys(l.accounts)) {
		account := l.accounts[id]
		fmt.Fprint(&key, id, ":", account.debt.RatString(), expenseOrderIssues(account.issues))
		var previous string
		amount := new(big.Rat)
		for _, lot := range account.lots {
			price := fmt.Sprint(lot.basePerNative, expenseOrderIssues(lot.issues))
			if price != previous {
				fmt.Fprint(&key, previous, ":", amount.RatString(), ";")
				previous, amount = price, new(big.Rat)
			}
			amount.Add(amount, lot.native)
		}
		fmt.Fprint(&key, previous, ":", amount.RatString(), ";")
	}
	return key.String()
}

// Pure unselected debits leave the same FIFO suffix in every order. Ordinary
// base-currency movements also commute while all affected funds cost one.
func (p *expenseOrderProof) independent(state *expenseCostLedger, events []model.ExpenseCostEvent) []model.ExpenseCostEvent {
	onlyDebits := !slices.ContainsFunc(events, func(event model.ExpenseCostEvent) bool {
		return event.Type != model.TransactionTypeExpense || event.Selected
	})
	base := state.nativeBaseAccounts(events)
	var pending []model.ExpenseCostEvent
	for _, event := range events {
		independent := base[event.AccountID] && (event.ToAccountID == "" || base[event.ToAccountID])
		if onlyDebits || independent || state.allocatedFees[event.ID] != "" {
			p.apply(state, event)
		} else {
			pending = append(pending, event)
		}
	}
	return pending
}

func (l *expenseCostLedger) nativeBaseAccounts(events []model.ExpenseCostEvent) map[string]bool {
	base := make(map[string]bool)
	for id, account := range l.accounts {
		base[id] = account.nativeBase(l.baseCurrency)
	}
	for l.invalidateNonNativeTransfers(events, base) {
	}
	return base
}

func (a *expenseAccountLedger) nativeBase(currency string) bool {
	return a.account.Currency == currency && len(a.issues) == 0 && !slices.ContainsFunc(a.lots, func(lot expenseLot) bool {
		return lot.basePerNative == nil || lot.basePerNative.Cmp(big.NewRat(1, 1)) != 0 || len(lot.issues) > 0
	})
}

func (l *expenseCostLedger) invalidateNonNativeTransfers(events []model.ExpenseCostEvent, base map[string]bool) bool {
	changed := false
	for _, event := range events {
		if event.Type == model.TransactionTypeTransfer && base[event.ToAccountID] && !l.nativeBaseTransfer(event, base) {
			base[event.ToAccountID], changed = false, true
		}
	}
	return changed
}

func (l *expenseCostLedger) nativeBaseTransfer(event model.ExpenseCostEvent, base map[string]bool) bool {
	fees := l.transferFees[event.ID]
	return base[event.AccountID] && event.ToAmount != nil && positiveTransferAmount(*event.ToAmount) &&
		transferMoneyUnits(event.Amount)+fees.debit == transferMoneyUnits(*event.ToAmount)-fees.credit && len(fees.issues) == 0
}
