package service

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

type expenseCostFees struct {
	debit     int64
	credit    int64
	fees      []model.TransferRateFee
	issues    []model.ExpenseCostIssue
	confirmed bool
}

type expenseFeeDay struct {
	accountID string
	date      time.Time
}

// A bank-fee expense can carry an existing operation UUID in its description.
// The explicit form is also recognized independently of language or category.
var expenseFeeUUID = regexp.MustCompile(`(?i)\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)
var expenseFeeMarker = regexp.MustCompile(`(?im)^\s*transfer-fee\s*:\s*([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\s*$`)

func expenseFeeEvidence(event model.ExpenseCostEvent) (bool, string) {
	if matches := expenseFeeMarker.FindAllStringSubmatch(event.Description, 2); len(matches) == 1 {
		return true, strings.ToLower(matches[0][1])
	}
	words := strings.FieldsFunc(strings.ToLower(event.Description+" "+event.Category), func(r rune) bool {
		return !unicode.IsLetter(r)
	})
	for _, word := range words {
		if word == "fee" || word == "fees" || word == "commission" || strings.HasPrefix(word, "комисси") {
			ids := expenseFeeUUID.FindAllString(event.Description, 2)
			if len(ids) == 1 {
				return true, strings.ToLower(ids[0])
			}
			return true, ""
		}
	}
	return false, ""
}

func (l *expenseCostLedger) linkFees(events []model.ExpenseCostEvent, selections []model.TransferRateSelection) error {
	byID := make(map[string]model.ExpenseCostEvent, len(events))
	byDay := make(map[expenseFeeDay][]string)
	byTransfer := make(map[string][]string)
	for _, event := range events {
		byID[event.ID] = event
		if event.Type != model.TransactionTypeExpense || event.AccountID == "" {
			continue
		}
		candidate, reference := expenseFeeEvidence(event)
		if candidate {
			key := expenseFeeDay{accountID: event.AccountID, date: event.Date}
			byDay[key] = append(byDay[key], event.ID)
		}
		if reference != "" {
			byTransfer[reference] = append(byTransfer[reference], event.ID)
		}
	}
	confirmed := make(map[string][]string, len(selections))
	explicit := make(map[string]string)
	for _, selection := range selections {
		transfer := byID[selection.TransferID]
		if transfer.ID == "" {
			return fmt.Errorf("transfer unavailable: %w", apperr.ErrNotFound)
		}
		if transfer.Type != model.TransactionTypeTransfer {
			return fmt.Errorf("fee selection must identify a transfer: %w", apperr.ErrValidation)
		}
		if selection.FeeExpenseIDs != nil {
			confirmed[transfer.ID] = selection.FeeExpenseIDs
		}
		for _, id := range selection.FeeExpenseIDs {
			if byID[id].ID == "" || byID[id].AccountID == "" {
				return fmt.Errorf("fee expense unavailable: %w", apperr.ErrNotFound)
			}
			explicit[id] = transfer.ID
		}
	}
	for _, transfer := range events {
		if transfer.Type != model.TransactionTypeTransfer {
			continue
		}
		feeIDs, isConfirmed := confirmed[transfer.ID]
		if !isConfirmed {
			feeIDs = byTransfer[transfer.ID]
		}
		feeIDs = slices.Clone(feeIDs)
		slices.Sort(feeIDs)
		fees := l.allocateFees(transfer, feeIDs, events, byID, explicit)
		fees.confirmed = isConfirmed && len(fees.issues) == 0
		l.transferFees[transfer.ID] = fees
	}
	for _, transfer := range events {
		if transfer.Type != model.TransactionTypeTransfer {
			continue
		}
		if _, isConfirmed := confirmed[transfer.ID]; isConfirmed {
			continue
		}
		fees := l.transferFees[transfer.ID]
		for _, accountID := range []string{transfer.AccountID, transfer.ToAccountID} {
			for offset := -1; offset <= 1; offset++ {
				key := expenseFeeDay{accountID: accountID, date: transfer.Date.AddDate(0, 0, offset)}
				for _, id := range byDay[key] {
					if l.allocatedFees[id] == "" {
						fees.issues = addExpenseIssue(fees.issues, model.ExpenseCostIssue{Code: model.ExpenseCostFeeUncertain, TransferID: transfer.ID, FeeExpenseID: id})
					}
				}
			}
		}
		l.transferFees[transfer.ID] = fees
	}
	return nil
}

func (l *expenseCostLedger) allocateFees(transfer model.ExpenseCostEvent, ids []string, events []model.ExpenseCostEvent, byID map[string]model.ExpenseCostEvent, explicit map[string]string) expenseCostFees {
	var result expenseCostFees
	for _, id := range ids {
		if target := explicit[id]; target != "" && target != transfer.ID {
			continue
		}
		expense := byID[id]
		side := expenseFeeSide(transfer, expense)
		if side == "" {
			result.issues = addExpenseIssue(result.issues, model.ExpenseCostIssue{Code: model.ExpenseCostFeeInvalid, TransferID: transfer.ID, FeeExpenseID: id})
			continue
		}
		if hasInterveningMovements(transfer, expense, events) {
			result.issues = addExpenseIssue(result.issues, model.ExpenseCostIssue{Code: model.ExpenseCostFeeTiming, TransferID: transfer.ID, FeeExpenseID: id})
			continue
		}
		units := transferMoneyUnits(expense.Amount)
		if side == model.TransferRateFeeDebit {
			result.debit += units
		} else {
			result.credit += units
		}
		result.fees = append(result.fees, model.TransferRateFee{
			ExpenseID: id, Revision: expense.Revision, AccountID: expense.AccountID, Currency: expense.Currency,
			Amount: expenseMoneyPointer(units), Side: side,
		})
		l.allocatedFees[id] = transfer.ID
	}
	if result.credit > 0 && (transfer.ToAmount == nil || result.credit >= transferMoneyUnits(*transfer.ToAmount)) {
		result.credit = 0
		kept := result.fees[:0]
		for _, fee := range result.fees {
			if fee.Side == model.TransferRateFeeCredit {
				delete(l.allocatedFees, fee.ExpenseID)
				result.issues = addExpenseIssue(result.issues, model.ExpenseCostIssue{Code: model.ExpenseCostFeeInvalid, TransferID: transfer.ID, FeeExpenseID: fee.ExpenseID})
			} else {
				kept = append(kept, fee)
			}
		}
		result.fees = kept
	}
	return result
}

func expenseFeeSide(transfer, fee model.ExpenseCostEvent) model.TransferRateFeeSide {
	if fee.Type != model.TransactionTypeExpense || fee.AccountID == "" || !positiveTransferAmount(fee.Amount) {
		return ""
	}
	if fee.AccountID == transfer.AccountID && fee.Currency == transfer.Currency {
		return model.TransferRateFeeDebit
	}
	if fee.AccountID == transfer.ToAccountID && fee.Currency == transfer.ToCurrency {
		return model.TransferRateFeeCredit
	}
	return ""
}

// A separately dated fee can be grouped with its transfer if doing so does
// not move it across any other event on that side of the transfer.
func hasInterveningMovements(transfer, fee model.ExpenseCostEvent, events []model.ExpenseCostEvent) bool {
	if transfer.Date.Equal(fee.Date) {
		return false
	}
	first, last := transfer, fee
	if expenseEventBefore(last, first) {
		first, last = last, first
	}
	for _, event := range events {
		if (event.AccountID == fee.AccountID || event.ToAccountID == fee.AccountID) &&
			expenseEventBefore(first, event) && expenseEventBefore(event, last) {
			return true
		}
	}
	return false
}
