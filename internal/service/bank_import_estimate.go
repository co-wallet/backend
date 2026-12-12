package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

// EstimateBankImportBalances previews known movements without preparing transactions.
func (s *TransactionDraftService) EstimateBankImportBalances(ctx context.Context, userID, id string, version int64) ([]model.DraftBalanceProjection, error) {
	packageID, err := uuid.Parse(id)
	if err != nil {
		return nil, apperr.ErrNotFound
	}
	if version < 1 {
		return nil, fmt.Errorf("version is required: %w", apperr.ErrValidation)
	}
	var balances []model.DraftBalanceProjection
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		changes, err := s.scoped(tx).estimateBankImportChanges(ctx, userID, packageID.String(), version)
		if err != nil {
			return err
		}
		balances, err = s.account.WithTx(tx).ProjectBalances(ctx, userID, changes)
		return err
	})
	return balances, err
}

func (w draftWork) estimateBankImportChanges(ctx context.Context, userID, id string, version int64) ([]model.DraftBalanceChange, error) {
	draft, err := w.bankImportTarget(ctx, userID, id, "", "")
	if err != nil {
		return nil, err
	}
	if err := requireOpenBankImport(draft, version); err != nil {
		return nil, err
	}
	if err := w.bankImportAccess(ctx, draft); err != nil {
		return nil, err
	}
	report, err := readBankImportReport(draft)
	if err != nil {
		return nil, err
	}
	changes := make([]model.DraftBalanceChange, 0, 2*len(report.Rows))
	for _, row := range report.Rows {
		if *row.Selected {
			changes = appendEstimatedBankMovements(changes, row)
		}
	}
	return changes, nil
}

func appendEstimatedBankMovements(changes []model.DraftBalanceChange, row bankImportRowDiagnostic) []model.DraftBalanceChange {
	var date time.Time
	if row.Date != nil {
		date = *row.Date
	}
	changes = appendEstimatedBalanceChange(changes, row.AccountID, date, estimatedBankSource(row))
	return appendEstimatedBalanceChange(changes, row.ToAccountID, date, estimatedBankCredit(row))
}

func estimatedBankSource(row bankImportRowDiagnostic) *float64 {
	if row.Type == model.TransactionTypeTransfer && row.SignedAmount != nil {
		return ptr.To(-math.Abs(*row.SignedAmount))
	}
	return row.SignedAmount
}

func estimatedBankCredit(row bankImportRowDiagnostic) *float64 {
	if row.Type != model.TransactionTypeTransfer {
		return nil
	}
	if row.ToAmount != nil {
		if *row.ToAmount < 0 {
			return nil
		}
		return row.ToAmount
	}
	if row.SignedAmount != nil && row.ToCurrency != "" && row.ToCurrency == row.Currency {
		return ptr.To(math.Abs(*row.SignedAmount))
	}
	return nil
}

func appendEstimatedBalanceChange(changes []model.DraftBalanceChange, accountID string, date time.Time, amount *float64) []model.DraftBalanceChange {
	if accountID == "" || amount == nil || (*amount != 0 && !draftAmountFits(math.Abs(*amount), 4)) {
		return changes
	}
	return append(changes, model.DraftBalanceChange{AccountID: accountID, Date: date, Amount: *amount})
}
