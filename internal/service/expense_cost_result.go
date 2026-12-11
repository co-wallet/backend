package service

import (
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"slices"
	"strconv"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

func resultExpenseCost(event model.ExpenseCostEvent, baseCurrency string, basis [sha256.Size]byte, lots []expenseLot, issues []model.ExpenseCostIssue) model.ExpenseCost {
	result := model.ExpenseCost{
		ExpenseID: event.ID, Revision: event.Revision, AccountID: event.AccountID, Date: event.Date,
		Currency: event.Currency, BaseCurrency: baseCurrency, Amount: event.Amount, ShareAmount: event.ShareAmount,
		Parts: make([]model.ExpenseCostPart, 0, len(lots)), Issues: append([]model.ExpenseCostIssue{}, issues...),
	}
	known, unknown := new(big.Rat), moneyRat(event.Amount)
	for _, lot := range lots {
		part := model.ExpenseCostPart{Amount: moneyFloat(lot.native), Sources: lot.sources, Issues: lot.issues}
		if lot.basePerNative != nil {
			partBase := new(big.Rat).Mul(lot.native, lot.basePerNative)
			part.BaseAmount = ptr.To(moneyFloat(partBase))
			part.Rate = expenseTransferRate(baseCurrency, event.Currency, ratFloat(new(big.Rat).Inv(lot.basePerNative)))
			known.Add(known, partBase)
			unknown.Sub(unknown, lot.native)
		}
		result.Parts = append(result.Parts, part)
		result.Issues = mergeExpenseIssues(result.Issues, lot.issues)
	}
	result.KnownBaseAmount, result.UnknownAmount = moneyFloat(known), moneyFloat(unknown)
	if event.ShareAmount != nil {
		share := new(big.Rat).Quo(moneyRat(*event.ShareAmount), moneyRat(event.Amount))
		result.KnownShareBaseAmount = ptr.To(moneyFloat(new(big.Rat).Mul(known, share)))
		result.UnknownShareAmount = ptr.To(moneyFloat(new(big.Rat).Mul(unknown, share)))
		basis = expenseBasis(basis, *event.ShareAmount)
	}
	if len(result.Issues) == 0 && unknown.Sign() == 0 {
		units, err := strconv.ParseInt(known.FloatString(0), 10, 64)
		if err == nil && units <= 999999999999999 {
			result.StorageBaseAmount = expenseMoneyPointer(units)
		} else {
			result.Issues = addExpenseIssue(result.Issues, model.ExpenseCostIssue{Code: model.ExpenseCostAmountOutOfRange})
		}
	}
	basis = expenseBasis("expense-cost-v1", basis, result.Issues)
	result.BasisFingerprint = hex.EncodeToString(basis[:])
	return result
}

func addExpenseIssue(issues []model.ExpenseCostIssue, issue model.ExpenseCostIssue) []model.ExpenseCostIssue {
	if slices.Contains(issues, issue) {
		return issues
	}
	return append(issues, issue)
}

func mergeExpenseIssues(first, second []model.ExpenseCostIssue) []model.ExpenseCostIssue {
	if len(second) == 0 {
		return first
	}
	issues := slices.Clone(first)
	for _, issue := range second {
		issues = addExpenseIssue(issues, issue)
	}
	return issues
}
