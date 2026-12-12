package draftview

import "github.com/co-wallet/backend/internal/model"

type AppliedTotal struct {
	Currency string `json:"currency"`
	Type     string `json:"type"`
	Count    int    `json:"count"`
	Amount   string `json:"amount"`
}

func AppliedTotals(totals []model.DraftAppliedTotal) []AppliedTotal {
	out := make([]AppliedTotal, len(totals))
	for i, total := range totals {
		out[i] = AppliedTotal(total)
	}
	return out
}
