package service

import (
	"context"
	"fmt"
	"math"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

//go:generate mockgen -source=transfer_rate.go -destination=mocks/mock_transfer_rate.go -package=mocks

type TransferRateRepository interface {
	ListForTransferRate(ctx context.Context, userID string, ids []string) ([]model.TransferRateEntry, error)
}

type TransferRateService struct {
	repo TransferRateRepository
}

func NewTransferRateService(repo TransferRateRepository) *TransferRateService {
	return &TransferRateService{repo: repo}
}

// Calculate reads a user-selected set of transfers. It uses the actual whole-account
// debit and credit; a transfer's reporting-currency rate and shares are irrelevant.
func (s *TransferRateService) Calculate(ctx context.Context, userID string, selection []model.TransferRateSelection) (model.TransferRateResult, error) {
	selection, ids, err := validateTransferRateSelection(selection)
	if err != nil {
		return model.TransferRateResult{}, err
	}
	entries, err := s.repo.ListForTransferRate(ctx, userID, ids)
	if err != nil {
		return model.TransferRateResult{}, fmt.Errorf("read transfer rate entries: %w", err)
	}
	byID := make(map[string]model.TransferRateEntry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	for _, id := range ids {
		if _, exists := byID[id]; !exists {
			return model.TransferRateResult{}, fmt.Errorf("transfer or fee expense unavailable: %w", apperr.ErrNotFound)
		}
	}

	result := model.TransferRateResult{
		Stages: make([]model.TransferRateStage, 0, len(selection)), Issues: []model.TransferRateIssue{}, FeesConfirmed: true,
	}
	for _, selected := range selection {
		entry := byID[selected.TransferID]
		if entry.Type != model.TransactionTypeTransfer {
			return model.TransferRateResult{}, fmt.Errorf("selected operation must be a transfer: %w", apperr.ErrValidation)
		}
		stage, issues := transferRateStage(entry, selected.FeeExpenseIDs, byID)
		result.Stages = append(result.Stages, stage)
		result.Issues = append(result.Issues, issues...)
		result.FeesConfirmed = result.FeesConfirmed && stage.FeesConfirmed
	}
	finishTransferRateChain(&result)
	return result, nil
}

func validateTransferRateSelection(raw []model.TransferRateSelection) ([]model.TransferRateSelection, []string, error) {
	const maxEntries = 100
	if len(raw) == 0 || len(raw) > maxEntries {
		return nil, nil, fmt.Errorf("select between 1 and %d transfers and fee expenses: %w", maxEntries, apperr.ErrValidation)
	}
	seen := make(map[uuid.UUID]bool, len(raw))
	ids := make([]string, 0, len(raw))
	add := func(rawID string) (string, error) {
		if len(ids) == maxEntries {
			return "", fmt.Errorf("select at most %d transfers and fee expenses: %w", maxEntries, apperr.ErrValidation)
		}
		id, err := uuid.Parse(rawID)
		if err != nil || id == uuid.Nil || seen[id] {
			return "", fmt.Errorf("select valid, distinct operation IDs: %w", apperr.ErrValidation)
		}
		seen[id] = true
		canonical := id.String()
		ids = append(ids, canonical)
		return canonical, nil
	}
	selection := make([]model.TransferRateSelection, len(raw))
	for i, item := range raw {
		transferID, err := add(item.TransferID)
		if err != nil {
			return nil, nil, err
		}
		selection[i].TransferID = transferID
		if item.FeeExpenseIDs != nil {
			if len(item.FeeExpenseIDs) > maxEntries-len(ids) {
				return nil, nil, fmt.Errorf("select at most %d transfers and fee expenses: %w", maxEntries, apperr.ErrValidation)
			}
			feeIDs := make([]string, 0, len(item.FeeExpenseIDs))
			for _, rawID := range item.FeeExpenseIDs {
				id, err := add(rawID)
				if err != nil {
					return nil, nil, err
				}
				feeIDs = append(feeIDs, id)
			}
			selection[i].FeeExpenseIDs = feeIDs
		}
	}
	return selection, ids, nil
}

func transferRateStage(entry model.TransferRateEntry, feeIDs []string, byID map[string]model.TransferRateEntry) (model.TransferRateStage, []model.TransferRateIssue) {
	stage := model.TransferRateStage{
		TransferID: entry.ID, Revision: entry.Revision, Date: entry.Date,
		FromAccountID: entry.FromAccountID, FromCurrency: entry.FromCurrency, ToAccountID: entry.ToAccountID, ToCurrency: entry.ToCurrency,
		Fees: make([]model.TransferRateFee, 0, len(feeIDs)), FeesConfirmed: feeIDs != nil,
	}
	var issues []model.TransferRateIssue
	addIssue := func(code model.TransferRateIssueCode, feeID string) {
		issues = append(issues, model.TransferRateIssue{Code: code, TransferIDs: []string{entry.ID}, FeeExpenseID: feeID})
	}
	if feeIDs == nil {
		addIssue(model.TransferRateFeesUnconfirmed, "")
	}
	var debitUnits, creditUnits int64
	if positiveTransferAmount(entry.Amount) && entry.FromCurrency != "" {
		stage.RecordedDebit = ptr.To(entry.Amount)
		debitUnits = transferMoneyUnits(entry.Amount)
	} else {
		addIssue(model.TransferRateMissingDebit, "")
	}
	credit := entry.ToAmount
	if entry.ToAccountID == "" || entry.ToCurrency == "" {
		addIssue(model.TransferRateMissingTarget, "")
	} else {
		if credit == nil && entry.FromCurrency == entry.ToCurrency {
			credit = stage.RecordedDebit
		}
		if credit != nil && positiveTransferAmount(*credit) {
			stage.RecordedCredit = credit
			creditUnits = transferMoneyUnits(*credit)
		} else {
			addIssue(model.TransferRateMissingCredit, "")
		}
	}

	feesAllocated := true
	for _, id := range feeIDs {
		entry := byID[id]
		fee := model.TransferRateFee{ExpenseID: id, Revision: entry.Revision, AccountID: entry.FromAccountID, Currency: entry.FromCurrency}
		if positiveTransferAmount(entry.Amount) {
			fee.Amount = ptr.To(entry.Amount)
		}
		if entry.Type == model.TransactionTypeExpense && fee.Amount != nil {
			switch {
			case fee.AccountID == stage.FromAccountID && fee.Currency == stage.FromCurrency:
				fee.Side = model.TransferRateFeeDebit
				debitUnits += transferMoneyUnits(entry.Amount)
			case fee.AccountID == stage.ToAccountID && fee.Currency == stage.ToCurrency:
				fee.Side = model.TransferRateFeeCredit
				creditUnits -= transferMoneyUnits(entry.Amount)
			}
		}
		if fee.Side == "" {
			addIssue(model.TransferRateFeeUnallocated, id)
			feesAllocated = false
		}
		stage.Fees = append(stage.Fees, fee)
	}
	stage.FeesConfirmed = stage.FeesConfirmed && feesAllocated
	if !feesAllocated {
		return stage, issues
	}
	if stage.RecordedDebit != nil {
		stage.DebitWithFees = ptr.To(float64(debitUnits) / 10000)
	}
	if stage.RecordedCredit != nil {
		stage.CreditAfterFees = ptr.To(float64(creditUnits) / 10000)
		if creditUnits <= 0 {
			addIssue(model.TransferRateNonPositiveNet, "")
		}
	}
	if stage.DebitWithFees != nil && stage.CreditAfterFees != nil && debitUnits > 0 && creditUnits > 0 {
		stage.Rate = &model.DirectedTransferRate{FromCurrency: entry.FromCurrency, ToCurrency: entry.ToCurrency, ToPerFrom: float64(creditUnits) / float64(debitUnits)}
	}
	return stage, issues
}

func positiveTransferAmount(amount float64) bool {
	return amount > 0 && !math.IsInf(amount, 0)
}

func transferMoneyUnits(amount float64) int64 {
	return int64(math.Round(amount * 10000))
}
