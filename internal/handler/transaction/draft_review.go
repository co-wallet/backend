package transactionhandler

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/httputil"
	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
)

type draftBankRowRequest struct {
	AccountID                string                `json:"accountId"`
	Date                     string                `json:"date"`
	Type                     model.TransactionType `json:"type"`
	SignedAmount             *float64              `json:"signedAmount"`
	Currency                 string                `json:"currency"`
	ToAccountID              string                `json:"toAccountId"`
	ToCurrency               string                `json:"toCurrency"`
	ToAmount                 *float64              `json:"toAmount"`
	Description              string                `json:"description"`
	CategoryID               *string               `json:"categoryId"`
	Tags                     []string              `json:"tags"`
	ExchangeRate             *float64              `json:"exchangeRate"`
	DefaultCurrency          *string               `json:"defaultCurrency"`
	DefaultCurrencyAmount    *float64              `json:"defaultCurrencyAmount"`
	Shares                   []shareReq            `json:"shares"`
	IncludePossibleDuplicate bool                  `json:"includePossibleDuplicate"`
}

func (r *draftBankRowRequest) row() *model.BankImportRow {
	if r == nil {
		return nil
	}
	// Нераспознанная дата остаётся предупреждением при повторной сверке.
	date, _ := time.Parse(time.DateOnly, r.Date)
	return &model.BankImportRow{
		AccountID: r.AccountID, Date: date, Type: r.Type, SignedAmount: r.SignedAmount, Currency: r.Currency,
		ToAccountID: r.ToAccountID, ToCurrency: r.ToCurrency, ToAmount: r.ToAmount, Description: r.Description,
	}
}

func (h *DraftHandler) editBankRow(w http.ResponseWriter, r *http.Request) {
	position, err := strconv.Atoi(chi.URLParam(r, "position"))
	if err != nil {
		httputil.HandleServiceError(w, apperr.ErrNotFound)
		return
	}
	var input struct {
		Version  int64                `json:"version"`
		Row      *draftBankRowRequest `json:"row"`
		Excluded *bool                `json:"excluded"`
	}
	if !decodeDraft(w, r, &input) {
		return
	}
	edit := model.BankImportRowEdit{Version: input.Version, Position: position, Row: input.Row.row(), Excluded: input.Excluded}
	if row := input.Row; row != nil {
		details := createTransactionReq{Shares: row.Shares}.modelShares()
		edit.Details = &model.BankImportTransactionDetails{
			CategoryID: row.CategoryID, Tags: row.Tags, ExchangeRate: row.ExchangeRate, DefaultCurrency: row.DefaultCurrency,
			DefaultCurrencyAmount: row.DefaultCurrencyAmount, Shares: details,
		}
		edit.RestorePossibleDuplicate = row.IncludePossibleDuplicate
	}
	result, err := h.drafts.EditBankImportRow(r.Context(), middleware.UserIDFromCtx(r.Context()), chi.URLParam(r, "packageID"), edit)
	writeDraft(w, result, http.StatusOK, err)
}

type savedBankMatchResponse struct {
	Reason      string                    `json:"reason"`
	Transaction *draftTransactionResponse `json:"transaction"`
}

func (h *DraftHandler) savedBankMatches(w http.ResponseWriter, r *http.Request) {
	position, err := strconv.Atoi(chi.URLParam(r, "position"))
	if err != nil {
		httputil.HandleServiceError(w, apperr.ErrNotFound)
		return
	}
	matches, err := h.drafts.SavedBankImportMatches(r.Context(), middleware.UserIDFromCtx(r.Context()), chi.URLParam(r, "packageID"), position)
	if err != nil {
		httputil.HandleServiceError(w, err)
		return
	}
	response := make([]savedBankMatchResponse, 0, len(matches))
	for _, match := range matches {
		response = append(response, savedBankMatchResponse{Reason: match.Reason, Transaction: draftSnapshot(&match.Transaction)})
	}
	httputil.JSONResponse(w, response, http.StatusOK)
}
