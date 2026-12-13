package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/co-wallet/backend/internal/model"
)

type expenseCostLedger struct {
	baseCurrency  string
	accounts      map[string]*expenseAccountLedger
	transferFees  map[string]expenseCostFees
	allocatedFees map[string]string
	orderTies     map[expenseEventOrder]int
	creditTies    map[expenseEventOrder]bool
	stableOrders  map[string]bool
	prices        map[string]string
}

type expenseAccountLedger struct {
	account model.ExpenseCostAccount
	lots    []expenseLot
	debt    *big.Rat
	basis   [sha256.Size]byte
	issues  []model.ExpenseCostIssue
}

// Native amounts are expressed in units of 0.0001. Fractional units can
// occur when a transfer combines lots. No part is rounded during replay.
type expenseLot struct {
	native        *big.Rat
	basePerNative *big.Rat
	sources       []model.ExpenseCostSource
	issues        []model.ExpenseCostIssue
}

type expenseEventOrder struct {
	accountID string
	date      time.Time
	createdAt time.Time
}

func newExpenseCostLedger(history model.ExpenseCostHistory, fees []model.TransferRateSelection) (*expenseCostLedger, error) {
	l := &expenseCostLedger{
		baseCurrency: history.BaseCurrency, accounts: make(map[string]*expenseAccountLedger, len(history.Accounts)),
		transferFees: make(map[string]expenseCostFees), allocatedFees: make(map[string]string),
		orderTies: make(map[expenseEventOrder]int), creditTies: make(map[expenseEventOrder]bool),
		prices: make(map[string]string),
	}
	for _, account := range history.Accounts {
		state := &expenseAccountLedger{
			account: account, debt: new(big.Rat),
			basis: expenseBasis(account.ID, account.Currency, account.InitialBalance, account.InitialBalanceDate),
		}
		if account.OpeningBaseRate != nil {
			state.basis = expenseBasis(state.basis, "opening-rate", *account.OpeningBaseRate)
		}
		if account.InitialBalance < 0 {
			state.debt = moneyRat(-account.InitialBalance)
		} else if account.InitialBalance > 0 {
			lot := unknownExpenseLot(moneyRat(account.InitialBalance), model.ExpenseCostOpeningBalance)
			if account.Currency == l.baseCurrency {
				lot = nativeExpenseLot(lot.native)
			} else if account.OpeningBaseRate != nil {
				ratio := big.NewRat(int64(math.Round(*account.OpeningBaseRate*1e6)), 1e6)
				lot = expenseLot{native: lot.native, basePerNative: ratio}
			}
			state.credit(lot)
		}
		l.accounts[account.ID] = state
	}
	if err := l.linkFees(history.Events, fees); err != nil {
		return nil, err
	}
	for _, event := range history.Events {
		if l.allocatedFees[event.ID] != "" {
			continue
		}
		for _, accountID := range []string{event.AccountID, event.ToAccountID} {
			if account := l.accountAt(accountID, event.Date); account != nil {
				order := expenseOrderFor(accountID, event)
				l.orderTies[order]++
				if event.Type == model.TransactionTypeTransfer && accountID == event.ToAccountID {
					l.creditTies[order] = true
				}
			}
		}
	}
	return l, nil
}

func (l *expenseCostLedger) replayOrdered(ctx context.Context, events []model.ExpenseCostEvent, preview *model.ExpenseCostEvent) ([]model.ExpenseCost, error) {
	results := []model.ExpenseCost{}
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if preview != nil && event.Date.After(preview.Date) {
			break
		}
		result := l.applyEvent(event)
		if event.Type == model.TransactionTypeExpense && event.Selected {
			results = append(results, result)
		}
	}
	if preview != nil {
		results = append(results, l.expense(*preview))
	}
	return results, nil
}

func (l *expenseCostLedger) applyEvent(event model.ExpenseCostEvent) model.ExpenseCost {
	switch event.Type {
	case model.TransactionTypeExpense:
		return l.expense(event)
	case model.TransactionTypeIncome:
		l.income(event)
	case model.TransactionTypeTransfer:
		l.transfer(event)
	}
	return model.ExpenseCost{}
}

func (l *expenseCostLedger) income(event model.ExpenseCostEvent) {
	if account := l.accountAt(event.AccountID, event.Date); account != nil {
		l.advance(account, event, "income")
		lot := unknownExpenseLot(moneyRat(event.Amount), model.ExpenseCostUncostedIncome)
		if account.account.Currency == l.baseCurrency {
			lot = nativeExpenseLot(lot.native)
		}
		account.credit(lot)
	}
}

func (l *expenseCostLedger) expense(event model.ExpenseCostEvent) model.ExpenseCost {
	amount := moneyRat(event.Amount)
	var lots []expenseLot
	var issues []model.ExpenseCostIssue
	basis := expenseBasis(l.baseCurrency, expenseMovementBasis(event))
	account := l.accountAt(event.AccountID, event.Date)
	if transferID := l.allocatedFees[event.ID]; transferID != "" {
		issues = []model.ExpenseCostIssue{{Code: model.ExpenseCostAllocatedFee, TransferID: transferID, FeeExpenseID: event.ID}}
		lots = []expenseLot{{native: amount, issues: issues}}
	} else if event.Currency == l.baseCurrency {
		lots = []expenseLot{nativeExpenseLot(amount)}
		if account != nil {
			l.advance(account, event, "expense")
			account.take(amount)
		}
	} else if account == nil {
		lots = []expenseLot{unknownExpenseLot(amount, model.ExpenseCostInsufficient)}
	} else {
		l.advance(account, event, "expense")
		issues = account.issues
		lots = account.take(amount)
		basis = expenseBasis(basis, account.basis)
	}
	if !event.Selected && event.ID != "" {
		return model.ExpenseCost{}
	}
	l.prices[event.ID] = expenseOrderPrice(lots, issues)
	if l.stableOrders[event.ID] {
		issues = withoutExpenseOrderIssue(issues)
		for i := range lots {
			lots[i].issues = withoutExpenseOrderIssue(lots[i].issues)
		}
	}
	return resultExpenseCost(event, l.baseCurrency, basis, lots, issues)
}

func (l *expenseCostLedger) transfer(event model.ExpenseCostEvent) {
	fees := l.transferFees[event.ID]
	debited := transferMoneyUnits(event.Amount) + fees.debit
	from := l.accountAt(event.AccountID, event.Date)
	to := l.accountAt(event.ToAccountID, event.Date)
	var origin []expenseLot
	var fromBasis [sha256.Size]byte
	switch {
	case from == nil || !positiveTransferAmount(event.Amount) || from.account.Currency != event.Currency:
		issue := model.ExpenseCostUnavailable
		if from != nil || event.AccountID != "" {
			issue = model.ExpenseCostIncomplete
		}
		origin = []expenseLot{unknownExpenseLot(big.NewRat(max(debited, 1), 1), issue)}
	default:
		l.advance(from, event, expenseFeeBasis(fees, model.TransferRateFeeDebit))
		issues := from.issues
		origin = from.take(big.NewRat(debited, 1))
		for i := range origin {
			if event.Currency == l.baseCurrency && origin[i].basePerNative == nil {
				// The recorded debit itself establishes cost in the base currency.
				origin[i] = nativeExpenseLot(origin[i].native)
			}
			origin[i].issues = mergeExpenseIssues(origin[i].issues, issues)
		}
		fromBasis = from.basis
	}
	if to == nil {
		return
	}
	l.advance(to, event, expenseBasis(fromBasis, expenseFeeBasis(fees, "")))
	if event.ToAmount == nil || !positiveTransferAmount(*event.ToAmount) {
		to.issues = addExpenseIssue(to.issues, model.ExpenseCostIssue{Code: model.ExpenseCostIncomplete, TransferID: event.ID})
		return
	}
	credited := transferMoneyUnits(*event.ToAmount) - fees.credit
	if credited <= 0 {
		return
	}
	nativePerOrigin := big.NewRat(credited, max(debited, 1))
	source := model.ExpenseCostSource{TransferID: event.ID, Revision: event.Revision, Date: event.Date, Fees: fees.fees, FeesConfirmed: fees.confirmed}
	if positiveTransferAmount(event.Amount) && from != nil && from.account.Currency == event.Currency {
		source.Rate = expenseTransferRate(event.Currency, to.account.Currency, float64(credited)/float64(debited))
	}
	for _, lot := range origin {
		lot.native = new(big.Rat).Mul(lot.native, nativePerOrigin)
		if lot.basePerNative != nil {
			lot.basePerNative = new(big.Rat).Quo(lot.basePerNative, nativePerOrigin)
		} else if to.account.Currency == l.baseCurrency {
			// Receipt in the base currency establishes a new basis if the
			// acquisition cost of the foreign funds is unavailable.
			lot.basePerNative, lot.issues = big.NewRat(1, 1), nil
		}
		lot.sources = append(append([]model.ExpenseCostSource(nil), lot.sources...), source)
		lot.issues = mergeExpenseIssues(lot.issues, fees.issues)
		to.credit(lot)
	}
}

func (l *expenseCostLedger) accountAt(id string, date time.Time) *expenseAccountLedger {
	if account := l.accounts[id]; account != nil && !date.Before(account.account.InitialBalanceDate) {
		return account
	}
	return nil
}

func (l *expenseCostLedger) advance(account *expenseAccountLedger, event model.ExpenseCostEvent, basis any) {
	order := expenseOrderFor(account.account.ID, event)
	tied := l.orderTies[order] > 1 && (account.account.Currency != l.baseCurrency || l.creditTies[order] || account.hasTransferLots())
	if tied {
		account.issues = addExpenseIssue(account.issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain})
	}
	account.basis = expenseBasis(account.basis, expenseMovementBasis(event), basis, tied)
}

func (a *expenseAccountLedger) hasTransferLots() bool {
	return slices.ContainsFunc(a.lots, func(lot expenseLot) bool { return len(lot.sources) > 0 })
}

func (a *expenseAccountLedger) credit(lot expenseLot) {
	if a.debt.Sign() > 0 {
		covered := minRat(a.debt, lot.native)
		a.debt = new(big.Rat).Sub(a.debt, covered)
		lot.native = new(big.Rat).Sub(lot.native, covered)
	}
	if lot.native.Sign() > 0 {
		a.lots = append(a.lots, lot)
	}
	a.clearSettledOrderIssue()
}

func (a *expenseAccountLedger) take(amount *big.Rat) []expenseLot {
	var debited []expenseLot
	remainder := amount
	for remainder.Sign() > 0 && len(a.lots) > 0 {
		lot := a.lots[0]
		if lot.native.Cmp(remainder) <= 0 {
			a.lots[0] = expenseLot{}
			a.lots = a.lots[1:]
		} else {
			a.lots[0].native = new(big.Rat).Sub(lot.native, remainder)
			lot.native = remainder
		}
		debited = append(debited, lot)
		remainder = new(big.Rat).Sub(remainder, lot.native)
	}
	if remainder.Sign() > 0 {
		a.debt.Add(a.debt, remainder)
		debited = append(debited, unknownExpenseLot(remainder, model.ExpenseCostInsufficient))
	}
	a.clearSettledOrderIssue()
	return debited
}

func (a *expenseAccountLedger) clearSettledOrderIssue() {
	if len(a.lots) == 0 && a.debt.Sign() == 0 && slices.Contains(a.issues, model.ExpenseCostIssue{Code: model.ExpenseCostOrderUncertain}) {
		a.issues = slices.DeleteFunc(slices.Clone(a.issues), func(issue model.ExpenseCostIssue) bool {
			return issue.Code == model.ExpenseCostOrderUncertain
		})
	}
}

func expenseOrderFor(accountID string, event model.ExpenseCostEvent) expenseEventOrder {
	return expenseEventOrder{accountID: accountID, date: event.Date, createdAt: event.CreatedAt}
}

func unknownExpenseLot(amount *big.Rat, code model.ExpenseCostIssueCode) expenseLot {
	return expenseLot{native: amount, issues: []model.ExpenseCostIssue{{Code: code}}}
}

func nativeExpenseLot(amount *big.Rat) expenseLot {
	return expenseLot{native: amount, basePerNative: big.NewRat(1, 1)}
}

func moneyRat(amount float64) *big.Rat {
	return big.NewRat(transferMoneyUnits(amount), 1)
}

func moneyFloat(amount *big.Rat) float64 {
	return ratFloat(amount) / 10000
}

func ratFloat(amount *big.Rat) float64 {
	value, _ := amount.Float64()
	return value
}

func minRat(a, b *big.Rat) *big.Rat {
	if a.Cmp(b) < 0 {
		return a
	}
	return b
}

func expenseBasis(values ...any) [sha256.Size]byte {
	return sha256.Sum256([]byte(fmt.Sprintln(values...)))
}

func expenseMovementBasis(event model.ExpenseCostEvent) [sha256.Size]byte {
	var credited int64
	if event.ToAmount != nil {
		credited = transferMoneyUnits(*event.ToAmount)
	}
	return expenseBasis(event.ID, event.Revision, event.Type, event.Date, event.CreatedAt,
		event.AccountID, event.ToAccountID, event.Currency, event.ToCurrency, transferMoneyUnits(event.Amount), credited)
}

func expenseFeeBasis(fees expenseCostFees, onlySide model.TransferRateFeeSide) [sha256.Size]byte {
	basis := expenseBasis(onlySide)
	if onlySide == "" {
		basis = expenseBasis(basis, fees.issues, fees.confirmed)
	}
	for _, fee := range fees.fees {
		if onlySide == "" || fee.Side == onlySide {
			basis = expenseBasis(basis, fee.ExpenseID, fee.Revision, fee.Side, *fee.Amount)
		}
	}
	return basis
}
