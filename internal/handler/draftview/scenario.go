package draftview

import (
	"github.com/co-wallet/backend/internal/model"
	"time"
)

type OpeningBalance struct {
	AccountID    string    `json:"accountId"`
	AccountName  string    `json:"accountName"`
	Currency     string    `json:"currency"`
	Amount       float64   `json:"amount"`
	Date         time.Time `json:"date"`
	BaseCurrency string    `json:"baseCurrency"`
	Rate         float64   `json:"rate"`
}
type ScenarioCost struct {
	BaseCurrency     string           `json:"baseCurrency"`
	Expenses         int              `json:"expenses"`
	InputProposalIDs []string         `json:"inputProposalIds"`
	OpeningBalances  []OpeningBalance `json:"openingBalances"`
}

func Scenario(draft model.DraftPackage) *ScenarioCost {
	if draft.ScenarioCost == nil {
		return nil
	}
	result := &ScenarioCost{InputProposalIDs: draft.ScenarioCost.InputProposalIDs, OpeningBalances: make([]OpeningBalance, len(draft.ScenarioCost.OpeningBalances))}
	for i, item := range draft.ScenarioCost.OpeningBalances {
		result.OpeningBalances[i] = OpeningBalance(item)
	}
	for _, p := range draft.Proposals {
		if p.ExpenseCost == nil {
			continue
		}
		result.Expenses++
		result.BaseCurrency = p.ExpenseCost.Calculation.BaseCurrency
	}
	return result
}
