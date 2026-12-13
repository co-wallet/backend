package service

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

func (w draftWork) prepare(ctx context.Context, userID string, p *model.DraftProposal) error {
	input := p.Change
	if input.Delete {
		return w.prepareDeleteProposal(ctx, userID, p)
	}
	var prepared model.Transaction
	var tags []string
	var categoryID *string
	var shares []model.ShareReq
	var recalculateShares bool
	if input.Create != nil {
		req := *input.Create
		req.Currency = strings.ToUpper(req.Currency)
		if err := w.fillDraftBaseCurrency(ctx, userID, nil, &req.DefaultCurrency, req.DefaultCurrencyAmount); err != nil {
			return err
		}
		p.Change.Create = &req
		if err := w.requireAccounts(ctx, userID, req.AccountID, req.ToAccountID); err != nil {
			return err
		}
		account, err := w.tx.accounts.GetByID(ctx, req.AccountID)
		if err != nil {
			return err
		}
		if account.Currency != req.Currency {
			return fmt.Errorf("source currency mismatch: %w", apperr.ErrValidation)
		}
		prepared, err = w.tx.prepareCreate(ctx, userID, req)
		if err != nil {
			return err
		}
		prepared.Account = account
		prepared.ID = ""
		if p.After != nil {
			prepared.CreatedAt = p.After.CreatedAt
			prepared.ID = p.After.ID
		}
		if prepared.ID == "" {
			prepared.ID = uuid.NewString()
		}
		if prepared.CreatedAt.IsZero() {
			prepared.CreatedAt, err = w.repo.TransactionTimestamp(ctx)
			if err != nil {
				return err
			}
		}
		tags, categoryID, shares = req.Tags, req.CategoryID, req.Shares
		recalculateShares = true
	} else {
		req := normalizeTransactionUpdate(*input.Update)
		p.Change.Update = &req
		before, err := w.tx.getForUpdate(ctx, input.TransactionID)
		if err != nil {
			return err
		}
		if err := w.fillDraftBaseCurrency(ctx, userID, before.DefaultCurrency, &req.DefaultCurrency, req.DefaultCurrencyAmount); err != nil {
			return err
		}
		if err = w.requireSavedTransactionAccess(ctx, userID, before); err != nil {
			return err
		}
		if input.ExpectedRevision != nil && *input.ExpectedRevision != before.Revision {
			return fmt.Errorf("transaction has changed: %w", apperr.ErrConflict)
		}
		accountID, toAccountID := before.AccountID, before.ToAccountID
		if req.AccountID != nil {
			accountID = *req.AccountID
		}
		if req.ToAccountID != nil {
			toAccountID = req.ToAccountID
		}
		if err = w.requireAccounts(ctx, userID, accountID, toAccountID); err != nil {
			return err
		}
		before.Tags, err = w.tx.tags.ListForTransaction(ctx, before.ID)
		if err != nil {
			return err
		}
		prepared, err = w.tx.prepareUpdate(ctx, userID, before, req)
		if err != nil {
			return err
		}
		before.ReadOnly = prepared.ReadOnly
		if p.Before == nil {
			p.Before, p.Change.ExpectedRevision = &before, &before.Revision
		}
		tags, categoryID, shares = req.Tags, req.CategoryID, req.Shares
		recalculateShares = req.Amount != nil || before.AccountID != prepared.AccountID
	}
	if err := w.validateMetadata(ctx, &prepared, input, categoryID, shares); err != nil {
		return err
	}
	if recalculateShares && shares == nil {
		balanceDraftShares(&prepared)
	}
	if tags != nil {
		normalized, err := prepareDraftTags(tags)
		if err != nil {
			return err
		}
		prepared.Tags = normalized
	}
	p.After = &prepared
	return nil
}

func (w draftWork) requireSnapshotAccess(ctx context.Context, userID string, p model.DraftProposal) error {
	for _, snapshot := range []*model.Transaction{p.Before, p.After} {
		if snapshot != nil {
			if err := w.requireSavedTransactionAccess(ctx, userID, *snapshot); err != nil {
				return err
			}
			visible, err := w.tx.transactionForView(ctx, userID, *snapshot)
			if err != nil {
				return err
			}
			*snapshot = visible
		}
	}
	return nil
}

func (w draftWork) requireAccount(ctx context.Context, userID, id string) error {
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return fmt.Errorf("invalid account ID: %w", apperr.ErrValidation)
	}
	return w.repo.RequireAccountAccess(ctx, id, userID)
}

func (w draftWork) validateMetadata(ctx context.Context, tx *model.Transaction, input model.DraftProposalInput, categoryID *string, shares []model.ShareReq) error {
	create := input.Create != nil
	if !draftAmountFits(tx.Amount, 4) ||
		(tx.ToAmount != nil && (create || input.Update.ToAmount != nil) && !draftAmountFits(*tx.ToAmount, 4)) ||
		(tx.DefaultCurrencyAmount != nil && (create || input.Update.DefaultCurrencyAmount != nil) && !draftAmountFits(*tx.DefaultCurrencyAmount, 4)) ||
		(tx.ExchangeRate != nil && (create || input.Update.ExchangeRate != nil) && !draftAmountFits(*tx.ExchangeRate, 6)) {
		return fmt.Errorf("amount or rate outside supported precision: %w", apperr.ErrValidation)
	}
	if tx.DefaultCurrency != nil && (create || input.Update.DefaultCurrency != nil) {
		if !validCurrencyCode(*tx.DefaultCurrency) {
			return fmt.Errorf("invalid default currency: %w", apperr.ErrValidation)
		}
		if err := w.repo.RequireCurrency(ctx, *tx.DefaultCurrency); err != nil {
			return err
		}
	}
	if tx.Date.IsZero() || (tx.Description != nil && strings.ContainsRune(*tx.Description, 0)) {
		return fmt.Errorf("invalid date or description: %w", apperr.ErrValidation)
	}
	if categoryID != nil {
		if _, err := uuid.Parse(*categoryID); err != nil {
			return fmt.Errorf("invalid category ID: %w", apperr.ErrValidation)
		}
		category, err := w.repo.Category(ctx, *categoryID)
		if err != nil {
			return err
		}
		if string(category.Type) != string(tx.Type) {
			return fmt.Errorf("category type mismatch: %w", apperr.ErrValidation)
		}
		tx.CategoryName = &category.Name
	}
	if len(shares) == 0 {
		return nil
	}
	members, err := w.tx.repo.GetMemberDefaults(ctx, tx.AccountID)
	if err != nil {
		return err
	}
	available := map[string]bool{tx.Account.OwnerID: true}
	for _, member := range members {
		available[member.UserID] = true
	}
	var units int64
	for _, share := range shares {
		if !available[share.UserID] {
			return fmt.Errorf("share user is unavailable: %w", apperr.ErrValidation)
		}
		delete(available, share.UserID)
		if share.Amount != 0 && !draftAmountFits(share.Amount, 4) {
			return fmt.Errorf("share amount outside supported precision: %w", apperr.ErrValidation)
		}
		units += draftMoneyUnits(share.Amount)
	}
	if units != draftMoneyUnits(tx.Amount) {
		return fmt.Errorf("share amounts must equal the transaction amount: %w", apperr.ErrValidation)
	}
	return nil
}

func draftAmountFits(amount float64, scale int) bool {
	if amount <= 0 || amount >= math.Pow10(15-scale) || math.IsNaN(amount) {
		return false
	}
	_, decimals, _ := strings.Cut(strconv.FormatFloat(amount, 'f', -1, 64), ".")
	return len(decimals) <= scale
}

func draftMoneyUnits(amount float64) int64 { return int64(math.Round(amount * 10000)) }

// The ordinary split rounds to cents. Keep that policy and distribute any
// residual in database units so a sub-cent total is not lost in the balance.
func balanceDraftShares(tx *model.Transaction) {
	if len(tx.Shares) == 0 {
		return
	}
	left := draftMoneyUnits(tx.Amount)
	for i := range tx.Shares {
		units := max(0, draftMoneyUnits(tx.Shares[i].Amount))
		tx.Shares[i].Amount = float64(units) / 10000
		left -= units
	}
	for i := len(tx.Shares) - 1; i >= 0; i-- {
		units := draftMoneyUnits(tx.Shares[i].Amount)
		change := max(left, -units)
		tx.Shares[i].Amount = float64(units+change) / 10000
		left -= change
		if left == 0 {
			break
		}
	}
}

func validCurrencyCode(code string) bool {
	return len(code) == 3 && strings.IndexFunc(code, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0
}

func prepareDraftTags(names []string) ([]model.Tag, error) {
	if len(names) > 10 {
		return nil, fmt.Errorf("too many tags: %w", apperr.ErrValidation)
	}
	clean := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || utf8.RuneCountInString(name) > 50 || strings.ContainsRune(name, 0) {
			return nil, fmt.Errorf("invalid tag name: %w", apperr.ErrValidation)
		}
		clean = append(clean, name)
	}
	slices.Sort(clean)
	clean = slices.Compact(clean)
	result := make([]model.Tag, len(clean))
	for i, name := range clean {
		result[i].Name = name
	}
	return result, nil
}

func draftTagNames(tags []model.Tag) []string {
	names := make([]string, len(tags))
	for i, tag := range tags {
		names[i] = tag.Name
	}
	return names
}
