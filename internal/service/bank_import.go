package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

//go:generate mockgen -source=bank_import.go -destination=mocks/mock_bank_import.go -package=mocks

type BankImportAccounts interface {
	ListByUser(ctx context.Context, userID string) ([]model.Account, error)
	ListAvailableTransferAccounts(ctx context.Context, userID string) ([]model.TransferAccount, error)
}

type BankImportLookup interface {
	Candidates(ctx context.Context, userID, existingPackageID string, accountIDs []string, dates []time.Time, identities []string) ([]model.BankImportCandidate, error)
}

type BankImportService struct {
	accounts BankImportAccounts
	lookup   BankImportLookup
}

func NewBankImportService(accounts BankImportAccounts, lookup BankImportLookup) *BankImportService {
	return &BankImportService{accounts: accounts, lookup: lookup}
}

type bankImportIdentity struct {
	Operation     string `json:"bankOperationKey,omitempty"`
	Bank          string `json:"bankKey,omitempty"`
	ScreenshotRow string `json:"screenshotRowKey,omitempty"`
	Screenshot    string `json:"screenshotKey,omitempty"`
	SourceRow     string `json:"sourceRowKey,omitempty"`
}

type bankImportItem struct {
	model.BankImportRow
	model.BankImportRowReview
	group       model.BankImportGroup
	units       int64
	create      *model.CreateTransactionReq
	identity    bankImportIdentity
	duplicateOf int
	state       model.BankImportRowState
}

func (s *BankImportService) Review(ctx context.Context, userID string, req model.BankImportRequest) (model.BankImportReview, error) {
	states := make(map[int]model.BankImportRowState)
	applyBankImportSelection(states, req.Selection)
	return s.review(ctx, userID, req, states)
}

func (s *BankImportService) review(ctx context.Context, userID string, req model.BankImportRequest, states map[int]model.BankImportRowState) (model.BankImportReview, error) {
	req, controls, err := normalizeBankImportBatch(req)
	if err != nil {
		return model.BankImportReview{}, err
	}
	accounts, err := s.importAccounts(ctx, userID)
	if err != nil {
		return model.BankImportReview{}, fmt.Errorf("list accounts for bank import: %w", err)
	}
	items := make([]bankImportItem, len(req.Rows))
	for i, row := range req.Rows {
		items[i] = prepareBankImportRow(row, i+1, accounts.forRow(row))
		items[i].state = states[i+1]
		items[i].applyTransactionDetails()
	}
	candidates, err := s.findCandidates(ctx, userID, req.ExistingPackageID, items)
	if err != nil {
		return model.BankImportReview{}, fmt.Errorf("find bank import candidates: %w", err)
	}
	matchBankImportRows(items, candidates)
	result := model.BankImportReview{Rows: make([]model.BankImportRowReview, len(items)), Proposals: []model.DraftProposalInput{}}
	for i, item := range items {
		result.Rows[i] = item.BankImportRowReview
		if !item.Selected || item.create == nil {
			continue
		}
		result.Rows[i].ProposalPosition = len(result.Proposals) + 1
		diagnostics, err := json.Marshal(item.identity)
		if err != nil {
			return model.BankImportReview{}, fmt.Errorf("encode bank import identity: %w", err)
		}
		result.Proposals = append(result.Proposals, model.DraftProposalInput{Create: item.create, Diagnostics: diagnostics})
	}
	result.Totals, result.Reconciliation = summarizeBankImport(items, controls)
	result.EvidenceAccountIDs = bankImportEvidence(items)
	return result, nil
}

func normalizeBankImportBatch(req model.BankImportRequest) (model.BankImportRequest, map[importControlKey]int64, error) {
	if err := validateBankImportBatch(req); err != nil {
		return req, nil, err
	}
	if req.ExistingPackageID != "" {
		id, err := uuid.Parse(req.ExistingPackageID)
		if err != nil {
			return req, nil, fmt.Errorf("invalid existing package ID: %w", apperr.ErrValidation)
		}
		req.ExistingPackageID = id.String()
	}
	controls, err := bankImportControls(req.Controls)
	return req, controls, err
}

func (i *bankImportItem) applyTransactionDetails() {
	i.Details = i.BankImportTransactionDetails
	if i.state.Corrected {
		i.Details = i.state.Details
	}
	if i.create == nil {
		return
	}
	if i.state.SourceAccountID != "" {
		i.identity = importIdentity(i.BankImportRow, i.state.SourceAccountID)
	}
	if d := i.Details; d != nil {
		i.create.CategoryID, i.create.Tags, i.create.Shares = d.CategoryID, d.Tags, d.Shares
		i.create.ExchangeRate, i.create.DefaultCurrency, i.create.DefaultCurrencyAmount = d.ExchangeRate, d.DefaultCurrency, d.DefaultCurrencyAmount
	}
}

func validateBankImportBatch(req model.BankImportRequest) error {
	if len(req.Rows) == 0 || len(req.Rows) > maxDraftProposals || len(req.Controls) > maxDraftProposals {
		return fmt.Errorf("invalid bank import batch size: %w", apperr.ErrValidation)
	}
	return nil
}

func bankImportEvidence(items []bankImportItem) []string {
	ids := make([]string, 0)
	for _, item := range items {
		for _, id := range []string{item.SourceAccount.ID, item.DestinationAccount.ID, item.state.SourceAccountID} {
			if id != "" {
				ids = append(ids, id)
			}
		}
		for _, match := range item.Matches {
			for _, id := range []string{match.SourceAccountID, match.DestinationAccountID} {
				if id != "" {
					ids = append(ids, id)
				}
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (s *BankImportService) findCandidates(ctx context.Context, userID, existingPackageID string, items []bankImportItem) ([]model.BankImportCandidate, error) {
	accounts := make([]string, 0)
	dates := make([]time.Time, 0)
	identities := make([]string, 0)
	for _, item := range items {
		if item.create == nil {
			continue
		}
		accounts = append(accounts, item.create.AccountID)
		dates = append(dates, item.create.Date)
		for _, key := range item.identity.keys() {
			if key != "" {
				identities = append(identities, key)
			}
		}
	}
	if len(accounts) == 0 {
		return nil, nil
	}
	slices.Sort(accounts)
	slices.SortFunc(dates, time.Time.Compare)
	slices.Sort(identities)
	return s.lookup.Candidates(ctx, userID, existingPackageID, slices.Compact(accounts), slices.Compact(dates), slices.Compact(identities))
}

func prepareBankImportRow(row model.BankImportRow, position int, accounts []model.Account) bankImportItem {
	item := bankImportItem{BankImportRow: row, BankImportRowReview: model.BankImportRowReview{Position: position}}
	item.Currency = strings.ToUpper(strings.TrimSpace(row.Currency))
	if validCurrencyCode(item.Currency) {
		item.group.Currency = item.Currency
		item.RecognizedCurrency = item.Currency
	} else {
		item.Reasons = append(item.Reasons, "invalid_currency")
	}
	if row.Type.IsValid() {
		item.group.Type = row.Type
	} else {
		item.Reasons = append(item.Reasons, "invalid_type")
	}
	if row.Date.IsZero() || row.Date.Year() < 1 || row.Date.Year() > 9999 {
		item.Reasons = append(item.Reasons, "invalid_date")
	}
	if row.SignedAmount == nil || !draftAmountFits(math.Abs(*row.SignedAmount), 4) {
		item.Reasons = append(item.Reasons, "invalid_amount")
	} else {
		item.units = draftMoneyUnits(math.Abs(*row.SignedAmount))
		if row.Type.IsValid() && (*row.SignedAmount > 0) != (row.Type == model.TransactionTypeIncome) {
			item.Reasons = append(item.Reasons, "sign_mismatch")
			item.units = 0
		}
	}
	if !validImportText(row.Description, 2000) {
		item.Reasons = append(item.Reasons, "invalid_description")
	}
	if !validBankImportIdentity(row) {
		item.Reasons = append(item.Reasons, "invalid_source_identity")
	}
	account, reason := bankImportAccount(accounts, row.AccountID, row.AccountName, item.group.Currency)
	if reason != "" {
		item.Reasons = append(item.Reasons, reason)
	}
	item.SourceAccount = account
	toID, toAmount := item.transferDestination(accounts, account)
	if len(item.Reasons) != 0 {
		return item
	}
	year, month, day := row.Date.Date()
	item.create = &model.CreateTransactionReq{
		AccountID: account.ID, ToAccountID: toID, ToAmount: toAmount, Type: row.Type,
		Amount: math.Abs(*row.SignedAmount), Currency: item.Currency, Date: time.Date(year, month, day, 0, 0, 0, 0, time.UTC),
	}
	if description := strings.TrimSpace(row.Description); description != "" {
		item.create.Description = ptr.To(description)
	}
	item.identity = importIdentity(row, account.ID)
	return item
}

func (i *bankImportItem) transferDestination(accounts []model.Account, source model.Account) (*string, *float64) {
	if i.Type != model.TransactionTypeTransfer {
		if i.ToAccountID != "" || i.ToAccountName != "" || i.ToCurrency != "" || i.ToAmount != nil {
			i.Reasons = append(i.Reasons, "unexpected_transfer_destination")
		}
		return nil, nil
	}
	code := strings.ToUpper(strings.TrimSpace(i.ToCurrency))
	if code != "" && !validCurrencyCode(code) {
		i.Reasons = append(i.Reasons, "destination_invalid_currency")
	}
	destination, reason := bankImportAccount(accounts, i.ToAccountID, i.ToAccountName, code)
	if reason != "" {
		i.Reasons = append(i.Reasons, "destination_"+reason)
		return nil, nil
	}
	i.DestinationAccount = destination
	if source.ID == destination.ID {
		i.Reasons = append(i.Reasons, "same_transfer_account")
	}
	if i.ToAmount != nil && !draftAmountFits(*i.ToAmount, 4) {
		i.Reasons = append(i.Reasons, "destination_invalid_amount")
	} else if destination.Currency == i.Currency {
		if i.ToAmount != nil && draftMoneyUnits(*i.ToAmount) != i.units {
			i.Reasons = append(i.Reasons, "destination_amount_mismatch")
		}
		return &destination.ID, nil
	} else if i.ToAmount == nil {
		i.Reasons = append(i.Reasons, "destination_amount_required")
	}
	return &destination.ID, i.ToAmount
}

func bankImportAccount(accounts []model.Account, id, name, currency string) (model.Account, string) {
	name = strings.TrimSpace(name)
	if id == "" && name == "" {
		return model.Account{}, "account_required"
	}
	var matching []model.Account
	nameFound := false
	for _, account := range accounts {
		nameMatches := name == "" || strings.EqualFold(name, strings.TrimSpace(account.Name))
		if id != "" && account.ID != id || id == "" && !nameMatches {
			continue
		}
		if !nameMatches {
			return model.Account{}, "account_name_mismatch"
		}
		nameFound = true
		if currency == "" || account.Currency == currency {
			matching = append(matching, account)
		}
	}
	switch {
	case len(matching) == 1:
		return matching[0], ""
	case len(matching) > 1:
		return model.Account{}, "account_ambiguous"
	case nameFound:
		return model.Account{}, "account_currency_mismatch"
	default:
		return model.Account{}, "account_unavailable"
	}
}

func validImportText(text string, maxRunes int) bool {
	return utf8.ValidString(text) && utf8.RuneCountInString(text) <= maxRunes && !strings.ContainsRune(text, 0)
}

func validBankImportIdentity(row model.BankImportRow) bool {
	return validImportText(row.Bank, 128) && validImportText(row.BankOperationID, 128) && validImportText(row.ScreenshotID, 128) &&
		(row.BankOperationID == "" || strings.TrimSpace(row.Bank) != "" && strings.TrimSpace(row.BankOperationID) != "") &&
		(row.ScreenshotID == "" && row.ScreenshotRow == 0 || strings.TrimSpace(row.ScreenshotID) != "" && row.ScreenshotRow > 0)
}

func importIdentity(row model.BankImportRow, accountID string) bankImportIdentity {
	var identity bankImportIdentity
	if row.BankOperationID != "" {
		identity.Bank = bankImportKey(accountID, strings.ToLower(strings.TrimSpace(row.Bank)))
		identity.Operation = bankImportKey(identity.Bank, strings.TrimSpace(row.BankOperationID))
	}
	if row.ScreenshotID != "" {
		identity.Screenshot = bankImportKey(accountID, row.ScreenshotID)
		identity.ScreenshotRow = bankImportKey(identity.Screenshot, fmt.Sprint(row.ScreenshotRow))
		identity.SourceRow = bankImportKey("screenshot-row", row.ScreenshotID, fmt.Sprint(row.ScreenshotRow))
	}
	return identity
}

func (i bankImportIdentity) keys() []string {
	return []string{i.Operation, i.ScreenshotRow, i.SourceRow}
}

func bankImportKey(parts ...string) string {
	key := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(key[:])
}
