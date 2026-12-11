package transactionhandler

import (
	"net/http"

	"github.com/co-wallet/backend/internal/handler/expensecost"
	"github.com/co-wallet/backend/internal/httputil"
	"github.com/co-wallet/backend/internal/middleware"
)

func (h *DraftHandler) prepareExpenseCost(w http.ResponseWriter, r *http.Request) {
	var req expensecost.Selection
	if !decodeDraft(w, r, &req) {
		return
	}
	filter, err := req.Filter()
	if err != nil {
		httputil.HandleServiceError(w, err)
		return
	}
	result, err := h.drafts.PrepareExpenseCost(r.Context(), middleware.UserIDFromCtx(r.Context()), filter)
	writeDraft(w, result, http.StatusOK, err)
}
