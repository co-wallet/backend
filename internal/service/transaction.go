package service

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/repository"
)

//go:generate mockgen -destination=mocks/mock_transaction_repo.go -package=mocks github.com/co-wallet/backend/internal/service TransactionRepo
type TransactionRepo interface {
	Create(ctx context.Context, tx model.Transaction) (model.Transaction, error)
	GetByID(ctx context.Context, id string) (model.Transaction, error)
	List(ctx context.Context, userID string, f model.TransactionFilter) ([]model.Transaction, error)
	Update(ctx context.Context, tx model.Transaction) (model.Transaction, error)
	Delete(ctx context.Context, id string) error
	GetMemberDefaults(ctx context.Context, accountID string) ([]model.AccountMember, error)
}

//go:generate mockgen -destination=mocks/mock_account_repo_tx.go -package=mocks github.com/co-wallet/backend/internal/service AccountRepoForTx
type AccountRepoForTx interface {
	GetTransferAccount(ctx context.Context, id string) (model.Account, error)
	GetByID(ctx context.Context, id string) (model.Account, error)
	IsMember(ctx context.Context, accountID, userID string) (bool, error)
}

type TransactionService struct {
	withTx          func(context.Context, func(*TransactionService) error) error
	getForUpdate    func(context.Context, string) (model.Transaction, error)
	repo            TransactionRepo
	accounts        AccountRepoForTx
	tags            TagRepo
	expenseCosts    *ExpenseCostService
	lockExpenseCost func(context.Context, time.Time, float64) (time.Time, float64, error)
}

func NewTransactionService(pool *pgxpool.Pool, repo *repository.TransactionRepository, accounts *repository.AccountRepository, tags *repository.TagRepository) *TransactionService {
	return &TransactionService{repo: repo, accounts: accounts, tags: tags, expenseCosts: NewExpenseCostService(repo).WithVisibleEvidence(), withTx: func(ctx context.Context, fn func(*TransactionService) error) error {
		return db.WithTx(ctx, pool, func(tx pgx.Tx) error {
			return fn(transactionServiceInTx(tx, repo, accounts, tags))
		})
	}}
}

func transactionServiceInTx(tx pgx.Tx, repo *repository.TransactionRepository, accounts *repository.AccountRepository, tags *repository.TagRepository) *TransactionService {
	scoped := repo.WithTx(tx)
	return &TransactionService{
		repo: scoped, getForUpdate: scoped.GetForUpdate, accounts: accounts.WithTx(tx), tags: tags.WithTx(tx),
		expenseCosts: NewExpenseCostService(scoped).WithVisibleEvidence(), lockExpenseCost: scoped.LockExpenseCostCreate,
	}
}

func (s *TransactionService) Create(ctx context.Context, userID string, req model.CreateTransactionReq) (model.Transaction, error) {
	if s.withTx != nil {
		var result model.Transaction
		err := s.withTx(ctx, func(scoped *TransactionService) error {
			var err error
			result, err = scoped.Create(ctx, userID, req)
			return err
		})
		return result, err
	}

	tx, err := s.prepareCreate(ctx, userID, req)
	if err != nil {
		return model.Transaction{}, err
	}
	if err := s.priceExpenseOnCreate(ctx, &tx); err != nil {
		return model.Transaction{}, err
	}
	return s.writeCreate(ctx, userID, tx, req.Tags)
}

func (s *TransactionService) prepareCreate(ctx context.Context, userID string, req model.CreateTransactionReq) (model.Transaction, error) {
	if err := s.validateCreate(req); err != nil {
		return model.Transaction{}, err
	}

	isMember, err := s.accounts.IsMember(ctx, req.AccountID, userID)
	if err != nil {
		return model.Transaction{}, err
	}
	if !isMember && req.Type != model.TransactionTypeTransfer {
		return model.Transaction{}, fmt.Errorf("not a member of account: %w", apperr.ErrForbidden)
	}

	tx := model.Transaction{
		AccountID:             req.AccountID,
		ToAccountID:           req.ToAccountID,
		ToAmount:              req.ToAmount,
		Type:                  req.Type,
		Amount:                req.Amount,
		Currency:              req.Currency,
		ExchangeRate:          req.ExchangeRate,
		DefaultCurrency:       req.DefaultCurrency,
		DefaultCurrencyAmount: req.DefaultCurrencyAmount,
		CategoryID:            req.CategoryID,
		Description:           req.Description,
		Date:                  req.Date,
		CreatedBy:             userID,
	}

	if tx.Type == model.TransactionTypeTransfer {
		var source model.Account
		if isMember {
			source, err = s.accounts.GetByID(ctx, tx.AccountID)
		} else {
			source, err = s.accounts.GetTransferAccount(ctx, tx.AccountID)
		}
		if err != nil {
			return model.Transaction{}, err
		}
		destination, err := s.accounts.GetTransferAccount(ctx, *tx.ToAccountID)
		if err != nil {
			return model.Transaction{}, err
		}
		member, err := s.accounts.IsMember(ctx, destination.ID, userID)
		if err != nil {
			return model.Transaction{}, err
		}
		if !isMember {
			if !member || source.AccessMode != model.AccountAccessModePersonal || !source.AcceptTransfers {
				return model.Transaction{}, fmt.Errorf("source unavailable: %w", apperr.ErrForbidden)
			}
			if req.Shares != nil || len(req.Tags) > 0 || req.CategoryID != nil || req.ExchangeRate != nil || req.DefaultCurrency != nil || req.DefaultCurrencyAmount != nil {
				return model.Transaction{}, fmt.Errorf("external source metadata cannot be set: %w", apperr.ErrValidation)
			}
		} else if !member && (source.AccessMode == model.AccountAccessModeShared || destination.AccessMode == model.AccountAccessModeShared) {
			return model.Transaction{}, fmt.Errorf("external transfers require personal source and destination accounts: %w", apperr.ErrForbidden)
		}
		if isMember && !member && !destination.AcceptTransfers {
			return model.Transaction{}, fmt.Errorf("destination unavailable: %w", apperr.ErrForbidden)
		}
		if tx.Currency != source.Currency {
			return model.Transaction{}, fmt.Errorf("source currency mismatch: %w", apperr.ErrValidation)
		}
		tx.Account, tx.AccountTo = source, &destination
		if err := validateTransferAmount(tx); err != nil {
			return model.Transaction{}, err
		}
	}

	if isMember {
		tx.Shares, err = s.resolveShares(ctx, req, userID)
	} else {
		tx.Shares = []model.TransactionShare{{UserID: tx.Account.OwnerID, Amount: tx.Amount}}
	}
	if err != nil {
		return model.Transaction{}, err
	}

	tx.ReadOnly = !isMember
	return tx, nil
}

func (s *TransactionService) writeCreate(ctx context.Context, userID string, tx model.Transaction, tags []string) (model.Transaction, error) {
	readOnly := tx.ReadOnly
	tx, err := s.repo.Create(ctx, tx)
	if err != nil {
		return model.Transaction{}, err
	}

	if len(tags) > 0 {
		tx.Tags, err = s.tags.UpsertForTransaction(ctx, tx.ID, userID, tags)
		if err != nil {
			return model.Transaction{}, err
		}
	}
	tx.ReadOnly = readOnly
	return transferView(tx), nil
}

func (s *TransactionService) GetByID(ctx context.Context, userID, id string) (model.Transaction, error) {
	tx, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return model.Transaction{}, err
	}
	if err = s.checkTransactionAccess(ctx, tx, userID); err != nil {
		return model.Transaction{}, err
	}
	tx.Tags, err = s.tags.ListForTransaction(ctx, id)
	if err != nil {
		return model.Transaction{}, err
	}
	return s.transactionForView(ctx, userID, tx)
}

func (s *TransactionService) List(ctx context.Context, userID string, f model.TransactionFilter) ([]model.Transaction, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Page <= 0 {
		f.Page = 1
	}
	txs, err := s.repo.List(ctx, userID, f)
	if err != nil {
		return nil, err
	}
	if len(txs) == 0 {
		return txs, nil
	}
	ids := make([]string, len(txs))
	for i := range txs {
		ids[i] = txs[i].ID
	}
	tagsByTx, err := s.tags.ListForTransactions(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range txs {
		txs[i].Tags = tagsByTx[txs[i].ID]
		txs[i] = transferView(txs[i])
	}
	return txs, nil
}

func (s *TransactionService) Update(ctx context.Context, userID, id string, req model.UpdateTransactionReq) (model.Transaction, error) {
	req = normalizeTransactionUpdate(req)
	if s.withTx != nil {
		var result model.Transaction
		err := s.withTx(ctx, func(scoped *TransactionService) error {
			var err error
			result, err = scoped.Update(ctx, userID, id, req)
			return err
		})
		return result, err
	}

	read := s.repo.GetByID
	if s.getForUpdate != nil {
		read = s.getForUpdate
	}
	existing, err := read(ctx, id)
	if err != nil {
		return model.Transaction{}, err
	}
	tx, err := s.prepareUpdate(ctx, userID, existing, req)
	if err != nil {
		return model.Transaction{}, err
	}
	return s.writeUpdate(ctx, userID, tx, req.Tags)
}

func (s *TransactionService) prepareUpdate(ctx context.Context, userID string, existing model.Transaction, req model.UpdateTransactionReq) (model.Transaction, error) {
	isMember, err := s.accounts.IsMember(ctx, existing.AccountID, userID)
	if err != nil {
		return model.Transaction{}, err
	}
	if !isMember {
		return s.prepareRecipientUpdate(ctx, userID, existing, req)
	}

	typeChanged := req.Type != nil && *req.Type != existing.Type
	existing, err = applyTransactionFields(existing, &req)
	if err != nil {
		return model.Transaction{}, err
	}

	accountChanged := req.AccountID != nil && *req.AccountID != existing.AccountID
	destinationChanged := req.ToAccountID != nil && (existing.ToAccountID == nil || *req.ToAccountID != *existing.ToAccountID)
	if req.ToAccountID != nil && existing.Type != model.TransactionTypeTransfer {
		return model.Transaction{}, fmt.Errorf("destination requires a transfer: %w", apperr.ErrValidation)
	}
	if accountChanged {
		member, err := s.accounts.IsMember(ctx, *req.AccountID, userID)
		if err != nil {
			return model.Transaction{}, err
		}
		if !member {
			return model.Transaction{}, fmt.Errorf("not a member of new account: %w", apperr.ErrForbidden)
		}
		account, err := s.accounts.GetByID(ctx, *req.AccountID)
		if err != nil {
			return model.Transaction{}, err
		}
		if account.DeletedAt != nil {
			return model.Transaction{}, apperr.ErrNotFound
		}
		if existing.Currency != account.Currency {
			existing.Currency = account.Currency
			existing.ExchangeRate, existing.DefaultCurrency, existing.DefaultCurrencyAmount = nil, nil, nil
			existing.ToAmount = nil
		}
		existing.AccountID, existing.Account = account.ID, account
	}
	if req.Currency != nil {
		code := strings.ToUpper(strings.TrimSpace(*req.Currency))
		if !validCurrencyCode(code) || code != existing.Account.Currency {
			return model.Transaction{}, apperr.ErrValidation
		}
		existing.Currency = code
	}

	if destinationChanged {
		existing.ToAccountID = req.ToAccountID
	}
	if existing.Type == model.TransactionTypeTransfer && (accountChanged || destinationChanged || typeChanged) {
		if existing.ToAccountID == nil || *existing.ToAccountID == existing.AccountID {
			return model.Transaction{}, fmt.Errorf("accounts must differ: %w", apperr.ErrValidation)
		}
		destination, err := s.accounts.GetTransferAccount(ctx, *existing.ToAccountID)
		if err != nil {
			return model.Transaction{}, err
		}
		member, err := s.accounts.IsMember(ctx, destination.ID, userID)
		if err != nil {
			return model.Transaction{}, err
		}
		if !member && (existing.Account.AccessMode == model.AccountAccessModeShared || destination.AccessMode == model.AccountAccessModeShared || !destination.AcceptTransfers) {
			return model.Transaction{}, fmt.Errorf("destination unavailable: %w", apperr.ErrForbidden)
		}
		if existing.AccountTo == nil || existing.AccountTo.Currency != destination.Currency {
			existing.ToAmount = nil
		}
		existing.AccountTo = &destination
		if destination.Currency == existing.Currency {
			existing.ToAmount = nil
		}
	}

	if req.Amount != nil {
		if *req.Amount <= 0 || math.IsNaN(*req.Amount) || math.IsInf(*req.Amount, 0) {
			return model.Transaction{}, fmt.Errorf("amount must be positive: %w", apperr.ErrValidation)
		}
		existing.Amount = *req.Amount
	}
	if req.ToAmount != nil {
		existing.ToAmount = req.ToAmount
	}
	if existing.Type == model.TransactionTypeTransfer {
		if req.Amount != nil && req.ToAmount == nil && existing.AccountTo != nil && existing.AccountTo.Currency == existing.Currency {
			existing.ToAmount = req.Amount
		}
		if err := validateTransferAmount(existing); err != nil {
			return model.Transaction{}, err
		}
	} else if req.ToAmount != nil {
		return model.Transaction{}, fmt.Errorf("to_amount requires a transfer: %w", apperr.ErrValidation)
	}
	if req.ExchangeRate != nil {
		existing.ExchangeRate = req.ExchangeRate
	}
	if req.DefaultCurrency != nil {
		existing.DefaultCurrency = req.DefaultCurrency
	}
	if req.DefaultCurrencyAmount != nil {
		existing.DefaultCurrencyAmount = req.DefaultCurrencyAmount
	}
	if req.CategoryID != nil {
		existing.CategoryID = req.CategoryID
	}
	if req.Description != nil {
		existing.Description = req.Description
	}
	if req.Date != nil {
		existing.Date = *req.Date
	}

	if accountChanged {
		members, err := s.repo.GetMemberDefaults(ctx, existing.AccountID)
		if err != nil {
			return model.Transaction{}, err
		}
		if len(members) == 0 {
			return model.Transaction{}, apperr.ErrValidation
		}
		allowed := make(map[string]bool, len(members))
		for _, member := range members {
			allowed[member.UserID] = true
		}
		seen := make(map[string]bool, len(req.Shares))
		for _, share := range req.Shares {
			if seen[share.UserID] || share.Amount < 0 || math.IsNaN(share.Amount) || math.IsInf(share.Amount, 0) {
				return model.Transaction{}, fmt.Errorf("invalid account shares: %w", apperr.ErrValidation)
			}
			seen[share.UserID] = true
			if !allowed[share.UserID] {
				return model.Transaction{}, fmt.Errorf("share user is not a member: %w", apperr.ErrValidation)
			}
		}
		existing.Shares, err = calculateShares(existing.Amount, members)
		if err != nil {
			return model.Transaction{}, err
		}
	}

	if req.Shares != nil {
		if err := validateCustomShares(existing.Amount, req.Shares); err != nil {
			return model.Transaction{}, fmt.Errorf("%w: %w", apperr.ErrValidation, err)
		}
		existing.Shares = make([]model.TransactionShare, len(req.Shares))
		for i, sh := range req.Shares {
			existing.Shares[i] = model.TransactionShare{UserID: sh.UserID, Amount: sh.Amount, IsCustom: true}
		}
	} else if req.Amount != nil && !accountChanged {
		// Amount changed but no explicit shares provided — recalculate shares
		// to keep transaction_shares in sync with the new amount.
		existing.Shares, err = s.recalcShares(ctx, existing)
		if err != nil {
			return model.Transaction{}, err
		}
	}

	if slices.Contains(req.ClearFields, "shares") {
		existing.Shares, err = s.resolveShares(ctx, model.CreateTransactionReq{AccountID: existing.AccountID, Amount: existing.Amount}, existing.Account.OwnerID)
		if err != nil {
			return model.Transaction{}, err
		}
	}

	return existing, nil
}

func (s *TransactionService) writeUpdate(ctx context.Context, userID string, existing model.Transaction, tags []string) (model.Transaction, error) {
	tx, err := s.repo.Update(ctx, existing)
	if err != nil {
		return model.Transaction{}, err
	}

	if tags != nil {
		tx.Tags, err = s.tags.UpsertForTransaction(ctx, tx.ID, userID, tags)
		if err != nil {
			return model.Transaction{}, err
		}
	} else {
		tx.Tags, err = s.tags.ListForTransaction(ctx, tx.ID)
		if err != nil {
			return model.Transaction{}, err
		}
	}
	tx.ReadOnly = existing.ReadOnly
	return transferView(tx), nil
}

func (s *TransactionService) Delete(ctx context.Context, userID, id string) error {
	tx, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.checkTransactionAccess(ctx, tx, userID); err != nil {
		return err
	}
	return s.repo.Delete(ctx, id)
}

// checkTransactionAccess verifies the user is a member of the source or destination account.
func (s *TransactionService) checkTransactionAccess(ctx context.Context, tx model.Transaction, userID string) error {
	isMember, err := s.accounts.IsMember(ctx, tx.AccountID, userID)
	if err != nil {
		return err
	}
	if !isMember && tx.ToAccountID != nil {
		isMember, err = s.accounts.IsMember(ctx, *tx.ToAccountID, userID)
		if err != nil {
			return err
		}
	}
	if !isMember {
		return fmt.Errorf("not a member of account: %w", apperr.ErrForbidden)
	}
	return nil
}

// --- internal ---

func (s *TransactionService) validateCreate(req model.CreateTransactionReq) error {
	if !req.Type.IsValid() {
		return fmt.Errorf("invalid transaction type: %w", apperr.ErrValidation)
	}
	if req.Amount <= 0 || math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0) {
		return fmt.Errorf("amount must be positive: %w", apperr.ErrValidation)
	}
	if len(req.Currency) != 3 {
		return fmt.Errorf("currency must be a 3-letter ISO code: %w", apperr.ErrValidation)
	}
	if req.Date.IsZero() {
		return fmt.Errorf("date is required: %w", apperr.ErrValidation)
	}
	if req.Type == model.TransactionTypeTransfer && req.ToAccountID == nil {
		return fmt.Errorf("to_account_id is required for transfer: %w", apperr.ErrValidation)
	}
	if req.Type != model.TransactionTypeTransfer && (req.ToAccountID != nil || req.ToAmount != nil) {
		return fmt.Errorf("destination requires a transfer: %w", apperr.ErrValidation)
	}
	if req.ToAccountID != nil && *req.ToAccountID == req.AccountID {
		return fmt.Errorf("accounts must differ: %w", apperr.ErrValidation)
	}
	return nil
}

func (s *TransactionService) recalcShares(ctx context.Context, tx model.Transaction) ([]model.TransactionShare, error) {
	hasCustom := false
	for _, sh := range tx.Shares {
		if sh.IsCustom {
			hasCustom = true
			break
		}
	}
	if hasCustom {
		// Custom shares: scale proportionally to the new amount.
		oldTotal := 0.0
		for _, sh := range tx.Shares {
			oldTotal += sh.Amount
		}
		if oldTotal == 0 {
			oldTotal = 1
		}
		shares := make([]model.TransactionShare, len(tx.Shares))
		var distributed float64
		for i, sh := range tx.Shares {
			shares[i] = model.TransactionShare{UserID: sh.UserID, IsCustom: true}
			if i < len(tx.Shares)-1 {
				shares[i].Amount = math.Round(sh.Amount/oldTotal*tx.Amount*100) / 100
				distributed += shares[i].Amount
			} else {
				shares[i].Amount = math.Round((tx.Amount-distributed)*100) / 100
			}
		}
		return shares, nil
	}

	// Default shares: recalculate from member defaults.
	members, err := s.repo.GetMemberDefaults(ctx, tx.AccountID)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return []model.TransactionShare{{UserID: tx.CreatedBy, Amount: tx.Amount}}, nil
	}
	return calculateShares(tx.Amount, members)
}

func (s *TransactionService) resolveShares(ctx context.Context, req model.CreateTransactionReq, createdBy string) ([]model.TransactionShare, error) {
	if req.Shares != nil {
		if err := validateCustomShares(req.Amount, req.Shares); err != nil {
			return nil, fmt.Errorf("%w: %w", apperr.ErrValidation, err)
		}
		shares := make([]model.TransactionShare, len(req.Shares))
		for i, s := range req.Shares {
			shares[i] = model.TransactionShare{UserID: s.UserID, Amount: s.Amount, IsCustom: true}
		}
		return shares, nil
	}

	members, err := s.repo.GetMemberDefaults(ctx, req.AccountID)
	if err != nil {
		return nil, err
	}
	// Personal account or shared with only one member: full amount goes to the creator.
	if len(members) <= 1 {
		return []model.TransactionShare{{UserID: createdBy, Amount: req.Amount}}, nil
	}
	return calculateShares(req.Amount, members)
}
