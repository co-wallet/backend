package transactionhandler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
)

type expenseCostPreviewReq struct {
	AccountID string  `json:"accountId"`
	Amount    float64 `json:"amount"`
	Date      string  `json:"date"`
}

func (h *Handler) PreviewExpenseCost(w http.ResponseWriter, r *http.Request) {
	var req expenseCostPreviewReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	date, err := time.Parse(time.DateOnly, req.Date)
	if err != nil {
		jsonError(w, "date must use YYYY-MM-DD", http.StatusBadRequest)
		return
	}
	cost, err := h.service.PreviewExpenseCost(r.Context(), middleware.UserIDFromCtx(r.Context()), model.ExpenseCostPreview{
		AccountID: req.AccountID, Date: date, Amount: req.Amount,
	})
	if err != nil {
		handleServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonResponse(w, expensecost.Describe(cost), http.StatusOK)
}
