package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

func TestBankImportReviewFindsVisibleDraftsAndSavedOperations(t *testing.T) {
	f := newDraftTestFixture(t)
	svc := service.NewBankImportService(f.accounts, repository.NewBankImportRepository(f.pool))
	drafts := service.NewTransactionDraftService(f.pool, repository.NewTransactionRepository(f.pool), f.accounts, repository.NewTagRepository(f.pool))
	ctx := t.Context()
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	line := model.BankImportRow{
		AccountID: f.shared, Date: day, Type: model.TransactionTypeExpense,
		SignedAmount: ptr.To(-42.0001), Currency: "RUB", Description: "Bakery", Bank: "example-bank", BankOperationID: "row-42",
		ScreenshotID: "receipt-1", ScreenshotRow: 1,
	}
	review := func(user, packageID string, row model.BankImportRow) model.BankImportReview {
		t.Helper()
		result, err := svc.Review(ctx, user, model.BankImportRequest{ExistingPackageID: packageID, Rows: []model.BankImportRow{row}})
		require.NoError(t, err)
		return result
	}
	initial := review(f.ownerID, "", line)
	require.Equal(t, model.BankImportSelected, initial.Rows[0].Status)
	require.Zero(t, f.count(t))
	draft, err := drafts.Create(ctx, f.ownerID, model.BankImportDraftSource, nil, initial.Proposals)
	require.NoError(t, err)
	resend := review(f.ownerID, "", line)
	require.Equal(t, model.BankImportAlreadyAccounted, resend.Rows[0].Status)
	require.Equal(t, draft.ID, resend.Rows[0].Matches[0].PackageID)
	require.Equal(t, "42.0001", resend.Totals[0].AlreadyAccounted.Amount)
	require.Empty(t, resend.Proposals)
	require.Equal(t, model.BankImportSelected, review(f.ownerID, draft.ID, line).Rows[0].Status)
	require.Equal(t, model.BankImportSelected, review(f.otherID, "", line).Rows[0].Status)

	overlap := line
	overlap.ScreenshotID = "receipt-2"
	overlap.BankOperationID = ""
	possible := review(f.ownerID, "", overlap)
	require.Equal(t, model.BankImportPossibleDuplicate, possible.Rows[0].Status)
	require.Equal(t, draft.ID, possible.Rows[0].Matches[0].PackageID)
	conflicting := line
	conflicting.Date = day.AddDate(0, 0, 1)
	require.Equal(t, []string{"source_identity_conflict"}, review(f.ownerID, "", conflicting).Rows[0].Reasons)

	_, err = drafts.Confirm(ctx, f.ownerID, draft.ID, draft.Version, []string{draft.Proposals[0].ID})
	require.NoError(t, err)
	require.Equal(t, 1, f.count(t))
	saved := review(f.ownerID, "", line)
	require.Equal(t, model.BankImportAlreadyAccounted, saved.Rows[0].Status)
	require.NotEmpty(t, saved.Rows[0].Matches[0].TransactionID)
	require.Equal(t, saved.Rows[0].Matches[0].TransactionID, review(f.otherID, "", line).Rows[0].Matches[0].TransactionID)
	require.Equal(t, model.BankImportPossibleDuplicate, review(f.otherID, "", line).Rows[0].Status)
	require.Empty(t, review(f.otherID, "", line).Rows[0].Matches[0].PackageID)
	otherMerchant := overlap
	otherMerchant.Description = "Transit"
	require.Equal(t, model.BankImportPossibleDuplicate, review(f.ownerID, "", otherMerchant).Rows[0].Status)

	_, err = f.pool.Exec(ctx, `DELETE FROM account_members WHERE account_id = $1 AND user_id = $2`, f.shared, f.otherID)
	require.NoError(t, err)
	denied := review(f.otherID, "", line)
	require.Equal(t, []string{"account_unavailable"}, denied.Rows[0].Reasons)
	require.Empty(t, denied.Rows[0].Matches)
	require.Empty(t, denied.Proposals)
}
