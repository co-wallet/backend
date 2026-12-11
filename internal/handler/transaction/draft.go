package transactionhandler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/co-wallet/backend/internal/httputil"
	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/service"
)

type draftService interface {
	Create(context.Context, string, string, json.RawMessage, []model.DraftProposalInput) (model.DraftPackage, error)
	PrepareExpenseCost(context.Context, string, model.ExpenseCostFilter) (model.DraftPackage, error)
	RefreshExpenseCost(context.Context, string, string, int64) (model.DraftPackage, error)
	EditBankImportRow(context.Context, string, string, model.BankImportRowEdit) (model.DraftPackage, error)
	List(context.Context, string, int) ([]model.DraftPackageSummary, error)
	Get(context.Context, string, string) (model.DraftPackage, error)
	EditProposal(context.Context, string, string, string, model.DraftProposalEdit) (model.DraftPackage, error)
	Confirm(context.Context, string, string, int64, []string) (model.DraftPackage, error)
	ProjectBalances(context.Context, string, string, int64, []string) ([]model.DraftBalanceProjection, error)
}

type DraftHandler struct {
	drafts draftService
}

func NewDraftHandler(drafts draftService) *DraftHandler { return &DraftHandler{drafts: drafts} }

func (h *DraftHandler) Routes(r chi.Router) {
	r.Use(noStoreDraft)
	r.Get("/", h.list)
	r.Post("/", h.create)
	r.Post("/expense-cost", h.prepareExpenseCost)
	r.Get("/{packageID}", h.get)
	r.Patch("/{packageID}/proposals/{proposalID}", h.edit)
	r.Patch("/{packageID}/bank-rows/{position}", h.editBankRow)
	r.Post("/{packageID}/refresh-expense-cost", h.refreshExpenseCost)
	r.Post("/{packageID}/confirm", h.confirm)
	r.Post("/{packageID}/balance-preview", h.balancePreview)
}

func noStoreDraft(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type draftUpdateRequest struct {
	updateTransactionReq
	ExchangeRate *float64 `json:"exchangeRate"`
}

type draftChangeRequest struct {
	Create      *createTransactionReq `json:"create"`
	Update      *draftUpdateRequest   `json:"update"`
	Diagnostics json.RawMessage       `json:"diagnostics"`
}

func (r draftChangeRequest) change() (create *model.CreateTransactionReq, update *model.UpdateTransactionReq) {
	if r.Create != nil {
		result := r.Create.toModelReq()
		create = &result
	}
	if r.Update != nil {
		result := r.Update.toModelReq()
		result.ExchangeRate = r.Update.ExchangeRate
		update = &result
	}
	return create, update
}

type createDraftRequest struct {
	Source      string          `json:"source"`
	Diagnostics json.RawMessage `json:"diagnostics"`
	Proposals   []struct {
		draftChangeRequest
		TransactionID    string `json:"transactionId"`
		ExpectedRevision *int64 `json:"expectedRevision"`
	} `json:"proposals"`
}

type editDraftRequest struct {
	draftChangeRequest
	Version  int64 `json:"version"`
	Excluded *bool `json:"excluded"`
}

type confirmDraftRequest struct {
	Version     int64    `json:"version"`
	ProposalIDs []string `json:"proposalIds"`
}

func decodeDraft(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dst) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		httputil.JSONError(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

func (h *DraftHandler) create(w http.ResponseWriter, r *http.Request) {
	var req createDraftRequest
	if !decodeDraft(w, r, &req) {
		return
	}
	proposals := make([]model.DraftProposalInput, len(req.Proposals))
	for i, row := range req.Proposals {
		create, update := row.change()
		proposals[i] = model.DraftProposalInput{
			TransactionID: row.TransactionID, ExpectedRevision: row.ExpectedRevision, Create: create, Update: update, Diagnostics: row.Diagnostics,
		}
	}
	result, err := h.drafts.Create(r.Context(), middleware.UserIDFromCtx(r.Context()), req.Source, req.Diagnostics, proposals)
	writeDraft(w, result, http.StatusCreated, err)
}

func (h *DraftHandler) list(w http.ResponseWriter, r *http.Request) {
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil {
			httputil.JSONError(w, "invalid page", http.StatusBadRequest)
			return
		}
	}
	drafts, err := h.drafts.List(r.Context(), middleware.UserIDFromCtx(r.Context()), page)
	if err != nil {
		httputil.HandleServiceError(w, err)
		return
	}
	responses := make([]draftSummaryResponse, len(drafts))
	for i, draft := range drafts {
		responses[i] = toDraftSummary(draft)
	}
	httputil.JSONResponse(w, responses, http.StatusOK)
}

func (h *DraftHandler) get(w http.ResponseWriter, r *http.Request) {
	result, err := h.drafts.Get(r.Context(), middleware.UserIDFromCtx(r.Context()), chi.URLParam(r, "packageID"))
	writeDraft(w, result, http.StatusOK, err)
}

func (h *DraftHandler) edit(w http.ResponseWriter, r *http.Request) {
	var req editDraftRequest
	if !decodeDraft(w, r, &req) {
		return
	}
	create, update := req.change()
	edit := model.DraftProposalEdit{Version: req.Version, Create: create, Update: update, Diagnostics: req.Diagnostics, Excluded: req.Excluded}
	result, err := h.drafts.EditProposal(r.Context(), middleware.UserIDFromCtx(r.Context()),
		chi.URLParam(r, "packageID"), chi.URLParam(r, "proposalID"), edit)
	writeDraft(w, result, http.StatusOK, err)
}

func (h *DraftHandler) confirm(w http.ResponseWriter, r *http.Request) {
	var req confirmDraftRequest
	if !decodeDraft(w, r, &req) {
		return
	}
	result, err := h.drafts.Confirm(r.Context(), middleware.UserIDFromCtx(r.Context()), chi.URLParam(r, "packageID"), req.Version, req.ProposalIDs)
	writeDraft(w, result, http.StatusOK, err)
}

func (h *DraftHandler) balancePreview(w http.ResponseWriter, r *http.Request) {
	var req confirmDraftRequest
	if !decodeDraft(w, r, &req) {
		return
	}
	rows, err := h.drafts.ProjectBalances(r.Context(), middleware.UserIDFromCtx(r.Context()), chi.URLParam(r, "packageID"), req.Version, req.ProposalIDs)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	result := make([]draftBalanceResponse, len(rows))
	for i, row := range rows {
		result[i] = draftBalanceResponse{row.AccountID, row.AccountName, row.Currency, row.Current, row.Change, row.Projected}
	}
	httputil.JSONResponse(w, result, http.StatusOK)
}

type draftBalanceResponse struct {
	AccountID   string `json:"accountId"`
	AccountName string `json:"accountName"`
	Currency    string `json:"currency"`
	Current     string `json:"current"`
	Change      string `json:"change"`
	Projected   string `json:"projected"`
}

type draftSummaryResponse struct {
	ID        string     `json:"id"`
	AuthorID  string     `json:"authorId"`
	Source    string     `json:"source"`
	Status    string     `json:"status"`
	Version   int64      `json:"version"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
	AppliedAt *time.Time `json:"appliedAt"`
}

type draftProposalResponse struct {
	ID                   string                    `json:"id"`
	Kind                 string                    `json:"kind"`
	Status               model.DraftProposalStatus `json:"status"`
	Conflict             model.DraftConflictReason `json:"conflict,omitempty"`
	ExpectedRevision     *int64                    `json:"expectedRevision,omitempty"`
	Diagnostics          any                       `json:"diagnostics,omitempty"`
	Before               *TransactionResponse      `json:"before"`
	After                *TransactionResponse      `json:"after"`
	AppliedTransactionID string                    `json:"appliedTransactionId,omitempty"`
}

type draftResponse struct {
	draftSummaryResponse
	BankRowsEditable bool                    `json:"bankRowsEditable,omitempty"`
	Diagnostics      any                     `json:"diagnostics,omitempty"`
	Proposals        []draftProposalResponse `json:"proposals"`
}

type proposalConflictResponse struct {
	ProposalID string                    `json:"proposalId"`
	Reason     model.DraftConflictReason `json:"reason"`
}

func toDraftSummary(draft model.DraftPackageSummary) draftSummaryResponse {
	status := "draft"
	if draft.AppliedAt != nil {
		status = "applied"
	}
	return draftSummaryResponse{draft.ID, draft.AuthorID, draft.Source, status, draft.Version, draft.CreatedAt, draft.UpdatedAt, draft.AppliedAt}
}

func draftSnapshot(tx *model.Transaction) *TransactionResponse {
	if tx == nil {
		return nil
	}
	resp := toTransactionResponse(*tx)
	return &resp
}

func draftDiagnostics(raw json.RawMessage) json.RawMessage {
	if string(raw) == "null" {
		return nil
	}
	return raw
}

func writeDraft(w http.ResponseWriter, draft model.DraftPackage, status int, err error) {
	if err != nil {
		writeDraftError(w, err)
		return
	}
	proposals := make([]draftProposalResponse, len(draft.Proposals))
	for i, p := range draft.Proposals {
		proposals[i] = draftProposalResponse{
			ID: p.ID, Kind: p.Kind, Status: p.Status, Conflict: p.Conflict, ExpectedRevision: p.Change.ExpectedRevision,
			Diagnostics: proposalDiagnostics(p), Before: draftSnapshot(p.Before), After: draftSnapshot(p.After),
			AppliedTransactionID: p.AppliedTransactionID,
		}
	}
	httputil.JSONResponse(w, draftResponse{
		draftSummaryResponse: toDraftSummary(draft.DraftPackageSummary), Diagnostics: packageDiagnostics(draft), Proposals: proposals,
		BankRowsEditable: draft.AppliedAt == nil && draft.BankImport != nil && draft.BankImport.Submission != nil && len(draft.Diagnostics) > 0,
	}, status)
}

func writeDraftError(w http.ResponseWriter, err error) {
	var conflict *service.DraftConfirmationConflict
	if !errors.As(err, &conflict) {
		httputil.HandleServiceError(w, err)
		return
	}
	proposals := make([]proposalConflictResponse, len(conflict.Proposals))
	for i, p := range conflict.Proposals {
		proposals[i] = proposalConflictResponse{p.ProposalID, p.Reason}
	}
	httputil.JSONResponse(w, struct {
		Error     string                     `json:"error"`
		Conflicts []proposalConflictResponse `json:"conflicts"`
	}{conflict.Error(), proposals}, http.StatusConflict)
}
